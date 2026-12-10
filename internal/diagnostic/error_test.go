package diagnostic_test

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/oant25/go_course/internal/diagnostic"
)

func TestQueryDiagnostics(t *testing.T) {
	const known = "SELECT id FROM trips WHERE status = 'active' AND id = $1"
	cause := &pgconn.PgError{Code: "23505", Message: "secret_marker", Detail: "secret_marker"}
	for _, tc := range []struct{ query, logged string }{
		{known, known},
		{"SELECT id FROM trips WHERE status = 'secret_marker'", ""},
	} {
		err := fmt.Errorf("чтение поездки: %w", diagnostic.WithQuery(cause, tc.query))
		var dbErr *pgconn.PgError
		if !errors.As(err, &dbErr) || dbErr != cause {
			t.Fatal("потеряна исходная ошибка")
		}
		var log strings.Builder
		logger := slog.New(slog.NewJSONHandler(&log, nil))
		logger.LogAttrs(t.Context(), slog.LevelError, "ошибка запроса", diagnostic.Attributes(err)...)
		out := log.String()
		if strings.Contains(out, "secret_marker") || !strings.Contains(out, `"sqlstate":"23505"`) || !strings.Contains(out, "нарушение уникальности") {
			t.Fatalf("некорректная запись журнала: %s", out)
		}
		if tc.logged == "" && strings.Contains(out, "db_query") || tc.logged != "" && !strings.Contains(out, tc.logged) {
			t.Fatalf("некорректный шаблон запроса: %s", out)
		}
	}
}

func TestRPCDiagnostics(t *testing.T) {
	const privateDetail = "внутренний ответ Push Service"
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		err := fmt.Errorf("запрос координаты: %w", status.Error(code, privateDetail))
		var log strings.Builder
		logger := slog.New(slog.NewJSONHandler(&log, nil))
		logger.LogAttrs(t.Context(), slog.LevelWarn, "ошибка запроса", diagnostic.Attributes(err)...)
		out := log.String()
		if !strings.Contains(out, `"grpc_status":"`+code.String()+`"`) || strings.Contains(out, privateDetail) {
			t.Fatalf("некорректная запись журнала: %s", out)
		}
	}
}
