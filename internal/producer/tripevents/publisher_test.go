package tripevents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/producer/tripevents"
)

const (
	eventType = "trip.completed"
	topic     = "trip.events.v1"
	failed    = "error"
)

func TestPublishCompleted(t *testing.T) {
	for _, result := range []string{"ok", failed} {
		t.Run(result, func(t *testing.T) {
			broker := NewMockpublisher(gomock.NewController(t))
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.WithoutCancel(t.Context())); err != nil {
					t.Error(err)
				}
			})
			var logs bytes.Buffer
			publisher, err := tripevents.New(broker, topic, slog.New(slog.NewJSONHandler(&logs, nil)), provider.Meter("test"))
			if err != nil {
				t.Fatal(err)
			}
			at := time.Date(2026, 8, 24, 15, 0, 0, 0, time.FixedZone("MSK", 3*60*60))
			value, err := trip.New(uuid.New(), trip.Details{UserID: uuid.New(), DriverID: uuid.New(), Price: 1450}, at)
			if err != nil {
				t.Fatal(err)
			}
			if err := value.Finish(at.Add(18 * time.Minute)); err != nil {
				t.Fatal(err)
			}
			broker.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message kafka.Message) error {
				checkEvent(t, message, value.Snapshot())
				if result == failed {
					return errors.New("private broker detail")
				}
				return nil
			})
			publisher.PublishCompleted(t.Context(), value)
			if result == failed && (!strings.Contains(logs.String(), `"level":"ERROR"`) || strings.Contains(logs.String(), "private broker detail")) {
				t.Fatalf("некорректная запись ошибки: %s", &logs)
			}
			checkCounter(t, reader, result)
		})
	}
}

func checkEvent(t *testing.T, message kafka.Message, state trip.State) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(message.Value, &body); err != nil {
		t.Fatal(err)
	}
	headers := make(map[string]string, len(message.Headers))
	for _, header := range message.Headers {
		headers[header.Key] = string(header.Value)
	}
	id, err := uuid.Parse(headers["event_id"])
	if err != nil || id == uuid.Nil || body["event_id"] != id.String() {
		t.Fatalf("идентификатор события: заголовки %v, тело %v", headers, body)
	}
	if message.Topic != topic || string(message.Key) != state.ID.String() || headers["event_type"] != eventType || headers["content-type"] != "application/json" {
		t.Fatalf("метаданные события: %v", message)
	}
	want := map[string]any{
		"event_type": eventType, "trip_id": state.ID.String(), "user_id": state.UserID.String(),
		"driver_id": state.DriverID.String(), "price": float64(state.Price),
		"started_at": state.StartedAt.Format(time.RFC3339), "finished_at": state.FinishedAt.Format(time.RFC3339),
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("%s: %v, ожидалось %v", k, body[k], v)
		}
	}
	occurredAt, ok := body["occurred_at"].(string)
	if _, err := time.Parse(time.RFC3339Nano, occurredAt); !ok || err != nil || !strings.HasSuffix(occurredAt, "Z") {
		t.Fatalf("время события: %v", body["occurred_at"])
	}
}

func checkCounter(t *testing.T, reader *sdkmetric.ManualReader, result string) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if values, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "tripgo.events.published" && len(values.DataPoints) == 1 {
				point := values.DataPoints[0]
				got, _ := point.Attributes.Value("result")
				event, _ := point.Attributes.Value("event_type")
				if point.Value == 1 && got.AsString() == result && event.AsString() == eventType {
					return
				}
			}
		}
	}
	t.Fatalf("не найдена метрика публикации с результатом %q", result)
}
