// Package diagnostic содержит реализацию пакета diagnostic.
package diagnostic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"google.golang.org/grpc/status"
)

func Kind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if SQLState(err) != "" {
		return "database_error"
	}
	if rpcStatus(err) != nil {
		return "grpc_error"
	}
	return "internal_error"
}

func rpcStatus(err error) *status.Status {
	if typed, ok := errors.AsType[interface {
		error
		GRPCStatus() *status.Status
	}](err); ok {
		return typed.GRPCStatus()
	}
	return nil
}

func SQLState(err error) string {
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		value := state.SQLState()
		if len(value) == 5 && strings.IndexFunc(value, func(r rune) bool { return (r < '0' || r > '9') && (r < 'A' || r > 'Z') }) < 0 {
			return value
		}
	}
	return ""
}

func Safe(err error) error {
	if err == nil {
		return nil
	}
	message := Kind(err)
	if state := SQLState(err); state != "" {
		message += " SQLSTATE=" + state
	}
	return errors.New(message)
}

type queryError struct {
	cause error
	sql   string
}

func (e *queryError) Error() string { return e.cause.Error() }
func (e *queryError) Unwrap() error { return e.cause }

func WithQuery(err error, query string) error {
	if err == nil {
		return nil
	}
	return &queryError{cause: err, sql: SafeSQL(query)}
}

func Attributes(err error) []slog.Attr {
	if err == nil {
		return nil
	}
	chain := make([]string, 0, 8)
	var visit func(error, int)
	visit = func(e error, depth int) {
		if e == nil || depth >= 8 || len(chain) >= 8 {
			return
		}
		chain = append(chain, fmt.Sprintf("%T", e))
		if joined, ok := e.(interface{ Unwrap() []error }); ok {
			for _, child := range joined.Unwrap() {
				visit(child, depth+1)
			}
		} else {
			visit(errors.Unwrap(e), depth+1)
		}
	}
	visit(err, 0)
	attrs := []slog.Attr{slog.String("error_type", Kind(err)), slog.Any("error_chain", chain)}
	if rpc := rpcStatus(err); rpc != nil {
		attrs = append(attrs, slog.String("grpc_status", rpc.Code().String()))
	}
	state := SQLState(err)
	if state != "" {
		attrs = append(attrs, slog.String("sqlstate", state), slog.String("db_error", databaseMessage(state)))
	}
	if query, ok := errors.AsType[*queryError](err); ok && query.sql != "" {
		attrs = append(attrs, slog.String("db_query", query.sql))
	}
	return attrs
}

func databaseMessage(state string) string {
	switch state {
	case "23502":
		return "обязательное поле равно NULL"
	case "23503":
		return "нарушение внешнего ключа"
	case "23505":
		return "нарушение уникальности"
	case "23514":
		return "нарушение ограничения CHECK"
	case "40001":
		return "ошибка сериализации транзакции"
	case "40P01":
		return "взаимная блокировка транзакций"
	case "42P01":
		return "таблица не существует"
	case "42703":
		return "колонка не существует"
	case "57014":
		return "запрос отменён PostgreSQL"
	default:
		return "PostgreSQL вернул ошибку"
	}
}
