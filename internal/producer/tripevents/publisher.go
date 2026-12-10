package tripevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/infra/kafka"
)

const completed = "trip.completed"

type Publisher struct {
	broker    publisher
	topic     string
	logger    *slog.Logger
	published metric.Int64Counter
}

type completedEvent struct {
	EventID    uuid.UUID `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func New(broker publisher, topic string, logger *slog.Logger, meter metric.Meter) (*Publisher, error) {
	published, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("метрика публикации событий: %w", err)
	}
	return &Publisher{broker: broker, topic: topic, logger: logger, published: published}, nil
}

func (p *Publisher) PublishCompleted(ctx context.Context, completedTrip trip.Trip) {
	state := completedTrip.Snapshot()
	result := "ok"
	if err := p.publish(ctx, state); err != nil {
		result = "error"
		attrs := append([]slog.Attr{slog.String("trip_id", state.ID.String()), slog.String("topic", p.topic)}, diagnostic.Attributes(err)...)
		p.logger.LogAttrs(ctx, slog.LevelError, "Не удалось опубликовать завершение поездки", attrs...)
	}
	p.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", completed), attribute.String("result", result)))
}

func (p *Publisher) publish(ctx context.Context, state trip.State) error {
	if state.FinishedAt == nil {
		return errors.New("событию завершения требуется finished_at")
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("идентификатор события: %w", err)
	}
	body, err := json.Marshal(completedEvent{
		EventID: id, EventType: completed, TripID: state.ID, UserID: state.UserID, DriverID: state.DriverID,
		Price: state.Price, StartedAt: state.StartedAt.UTC(), FinishedAt: state.FinishedAt.UTC(), OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("кодирование события: %w", err)
	}
	return p.broker.Publish(ctx, kafka.Message{
		Topic: p.topic, Key: []byte(state.ID.String()), Value: body,
		Headers: []kafka.Header{
			{Key: "event_type", Value: []byte(completed)},
			{Key: "event_id", Value: []byte(id.String())},
			{Key: "content-type", Value: []byte("application/json")},
		},
	})
}
