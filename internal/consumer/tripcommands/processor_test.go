package tripcommands_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/consumer/tripcommands"
	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/model"
)

const (
	commandsTopic = "trip.commands.v1"
	dlqTopic      = "trip.commands.v1.dlq"
	validJSON     = `{
		"command_id":"30000000-0000-0000-0000-000000000003",
		"user_id":"10000000-0000-0000-0000-000000000001",
		"driver_id":"20000000-0000-0000-0000-000000000002",
		"start_point":{"latitude":0,"longitude":37.61,"future_precision":"m"},
		"end_point":{"latitude":59.93,"longitude":30.31},
		"price":0,
		"issued_at":"2026-08-24T12:00:00Z",
		"future_source":"mobile"
	}`
)

func TestProcessCreatesTripAndCountsDuplicate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ctrl := gomock.NewController(t)
	creator := NewMockcommandCreator(ctrl)
	commandID := uuid.MustParse("30000000-0000-0000-0000-000000000003")
	input := model.CreateTripInput{
		UserID: uuid.MustParse("10000000-0000-0000-0000-000000000001"), DriverID: uuid.MustParse("20000000-0000-0000-0000-000000000002"),
		Start: trip.Point{Longitude: 37.61}, End: trip.Point{Latitude: 59.93, Longitude: 30.31},
	}
	gomock.InOrder(
		creator.EXPECT().ExecuteCommand(ctx, commandID, input).Return(false, nil),
		creator.EXPECT().ExecuteCommand(ctx, commandID, input).Return(true, nil),
	)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	p := newProcessor(t, creator, NewMockpublisher(ctrl), provider.Meter("test"))
	message := kafka.Message{Topic: commandsTopic, Key: []byte(input.DriverID.String()), Value: []byte(validJSON)}
	for range 2 {
		if err := p.Process(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	assertConsumed(t, reader, map[string]int64{"ok": 1, "duplicate": 1})
}

func TestProcessSendsInvalidAndFailedCommandsToDLQ(t *testing.T) {
	t.Parallel()
	const (
		invalidCommand = "invalid_command"
		processing     = "processing_error"
	)
	for _, tt := range []struct {
		name, payload, reason, summary string
		processErr                     error
	}{
		{name: "invalid JSON", payload: "{", reason: "invalid_json", summary: "не удалось разобрать JSON команды"},
		{name: "missing price", payload: strings.Replace(validJSON, "\"price\":0,", "", 1), reason: invalidCommand, summary: "price: обязательное поле"},
		{name: "missing coordinate", payload: strings.Replace(validJSON, "\"latitude\":0,", "", 1), reason: invalidCommand, summary: "start_point: обязательны latitude и longitude"},
		{name: "missing timestamp", payload: strings.Replace(validJSON, "\"issued_at\":\"2026-08-24T12:00:00Z\",", "", 1), reason: invalidCommand, summary: "issued_at: обязательное поле"},
		{name: "non-UTC timestamp", payload: strings.Replace(validJSON, "12:00:00Z", "12:00:00+03:00", 1), reason: invalidCommand, summary: "issued_at: ожидается время в UTC"},
		{name: "domain validation", payload: validJSON, reason: invalidCommand, summary: "price: invalid", processErr: &trip.ValidationError{Field: "price", Reason: "invalid"}},
		{name: "driver busy", payload: validJSON, reason: processing, summary: "driver_busy", processErr: trip.ErrDriverBusy},
		{name: "storage failure", payload: validJSON, reason: processing, summary: "internal_error", processErr: errors.New("private storage details")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			creator := NewMockcommandCreator(ctrl)
			sink := NewMockpublisher(ctrl)
			if tt.processErr != nil {
				creator.EXPECT().ExecuteCommand(ctx, gomock.Any(), gomock.Any()).Return(false, tt.processErr)
			}
			original := kafka.Message{
				Topic: commandsTopic, Key: []byte("driver"), Value: []byte(tt.payload),
				Partition: 3, Offset: 14, Headers: []kafka.Header{{Key: "content-type", Value: []byte("application/json")}},
			}
			sink.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got kafka.Message) error {
				assertDLQ(t, original, got, tt.reason, tt.summary)
				return nil
			})
			p := newProcessor(t, creator, sink, metricnoop.NewMeterProvider().Meter("test"))
			if err := p.Process(ctx, original); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestProcessReturnsDLQFailureToPreventCommit(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	sink := NewMockpublisher(ctrl)
	offline := errors.New("broker unavailable")
	sink.EXPECT().Publish(t.Context(), gomock.Any()).Return(offline)
	p := newProcessor(t, NewMockcommandCreator(ctrl), sink, metricnoop.NewMeterProvider().Meter("test"))
	if err := p.Process(t.Context(), kafka.Message{Topic: commandsTopic, Value: []byte("{")}); !errors.Is(err, offline) {
		t.Fatalf("ожидается ошибка отправки в DLQ, получено %v", err)
	}
}

func newProcessor(t *testing.T, creator *MockcommandCreator, sink *Mockpublisher, meter metric.Meter) *tripcommands.Processor {
	t.Helper()
	p, err := tripcommands.New(creator, sink, dlqTopic, slog.New(slog.NewTextHandler(io.Discard, nil)), meter)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func assertDLQ(t *testing.T, original, got kafka.Message, reason, summary string) {
	t.Helper()
	if got.Topic != dlqTopic || !reflect.DeepEqual(got.Key, original.Key) || !reflect.DeepEqual(got.Value, original.Value) {
		t.Fatalf("сообщение DLQ отличается от исходного: %+v", got)
	}
	headers := make(map[string]string, len(got.Headers))
	for _, h := range got.Headers {
		headers[h.Key] = string(h.Value)
	}
	when, err := time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"])
	if err != nil || when.Location() != time.UTC {
		t.Fatalf("некорректное время DLQ %q: %v", headers["dlq.occurred_at"], err)
	}
	delete(headers, "dlq.occurred_at")
	want := map[string]string{
		"content-type": "application/json", "dlq.reason": reason, "dlq.error": summary,
		"dlq.original_topic": commandsTopic, "dlq.original_partition": "3", "dlq.original_offset": "14",
	}
	if !maps.Equal(headers, want) {
		t.Fatalf("заголовки DLQ: %v, ожидается %v", headers, want)
	}
}

func assertConsumed(t *testing.T, reader *sdkmetric.ManualReader, want map[string]int64) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int64)
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "tripgo.commands.consumed" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("метрика команд имеет тип %T", m.Data)
			}
			for _, point := range sum.DataPoints {
				result, _ := point.Attributes.Value("result")
				got[result.AsString()] = point.Value
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("метрика команд: %v, ожидается %v", got, want)
	}
}
