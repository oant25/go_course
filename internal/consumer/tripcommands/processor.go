package tripcommands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/infra/kafka"
)

const (
	invalidJSON     = "invalid_json"
	invalidCommand  = "invalid_command"
	processingError = "processing_error"
)

type Processor struct {
	creator  commandCreator
	dlq      publisher
	dlqTopic string
	logger   *slog.Logger
	consumed metric.Int64Counter
}

func New(creator commandCreator, dlq publisher, dlqTopic string, logger *slog.Logger, meter metric.Meter) (*Processor, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed", metric.WithUnit("{command}"))
	if err != nil {
		return nil, fmt.Errorf("инициализация счётчика команд: %w", err)
	}
	return &Processor{creator: creator, dlq: dlq, dlqTopic: dlqTopic, logger: logger, consumed: consumed}, nil
}

func (p *Processor) Process(ctx context.Context, message kafka.Message) error {
	var cmd createTripCommand
	if err := json.Unmarshal(message.Value, &cmd); err != nil {
		return p.reject(ctx, message, invalidJSON, "не удалось разобрать JSON команды")
	}
	input, err := cmd.input()
	if err != nil {
		return p.reject(ctx, message, invalidCommand, err.Error())
	}
	duplicate, err := p.creator.ExecuteCommand(ctx, cmd.ID, input)
	if err != nil {
		reason, summary := commandError(err)
		return p.reject(ctx, message, reason, summary)
	}
	result := "ok"
	if duplicate {
		result = "duplicate"
	}
	p.record(ctx, result)
	return nil
}

func commandError(err error) (reason, summary string) {
	if errors.Is(err, trip.ErrDriverBusy) {
		return processingError, "driver_busy"
	}
	if validation, ok := errors.AsType[*trip.ValidationError](err); ok && !errors.Is(err, trip.ErrInvalidState) {
		return invalidCommand, validation.Error()
	}
	return processingError, diagnostic.Safe(err).Error()
}

func (p *Processor) reject(ctx context.Context, original kafka.Message, reason, summary string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	headers := make([]kafka.Header, 0, len(original.Headers)+6)
	headers = append(headers, original.Headers...)
	headers = append(headers,
		kafka.Header{Key: "dlq.reason", Value: []byte(reason)},
		kafka.Header{Key: "dlq.error", Value: []byte(summary)},
		kafka.Header{Key: "dlq.original_topic", Value: []byte(original.Topic)},
		kafka.Header{Key: "dlq.original_partition", Value: strconv.AppendInt(nil, int64(original.Partition), 10)},
		kafka.Header{Key: "dlq.original_offset", Value: strconv.AppendInt(nil, original.Offset, 10)},
		kafka.Header{Key: "dlq.occurred_at", Value: time.Now().UTC().AppendFormat(nil, time.RFC3339Nano)},
	)
	message := kafka.Message{Topic: p.dlqTopic, Key: original.Key, Value: original.Value, Headers: headers}
	if err := p.dlq.Publish(ctx, message); err != nil {
		return fmt.Errorf("публикация команды в DLQ: %w", err)
	}
	p.record(ctx, "dlq")
	p.logger.ErrorContext(ctx, "Команда отправлена в DLQ", "topic", original.Topic, "partition", original.Partition,
		"offset", original.Offset, "dlq_topic", p.dlqTopic, "reason", reason, "error", summary)
	return nil
}

func (p *Processor) record(ctx context.Context, result string) {
	p.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}
