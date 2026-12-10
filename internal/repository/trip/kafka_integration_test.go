//go:build integration

package trip_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/oant25/go_course/internal/consumer/tripcommands"
	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/model"
)

func TestKafkaCommandsIntegration(t *testing.T) {
	const timeout = 3 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := database(t)
	applyTestMigrations(t, ctx, pool, commandsMigration)
	suffix := uuid.NewString()
	cfg := kafka.ConsumerConfig{Brokers: testBrokers(t), Topic: "trip.commands.test." + suffix, Group: "trip-service-test-" + suffix, Workers: 2, Timeout: timeout}
	dlqTopic := cfg.Topic + ".dlq"
	admin := commandTestTopics(t, ctx, cfg, dlqTopic)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	meter := metricnoop.NewMeterProvider().Meter("test")
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := traces.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	tracer := traces.Tracer("test")
	writer, err := kafka.NewPublisher(cfg.Brokers, timeout, tracer, meter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	gate := dlqGate{publisher: writer, reached: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	processor, err := tripcommands.New(newService(pool).create, gate, dlqTopic, logger, meter)
	if err != nil {
		t.Fatal(err)
	}

	firstID, lastID := uuid.New(), uuid.New()
	first, last := input(), input()
	initial := commandRecord(t, cfg.Topic, firstID, first)
	invalid := initial
	invalid.Value = []byte("{")
	for _, record := range []kafka.Message{initial, initial, invalid, commandRecord(t, cfg.Topic, lastID, last)} {
		if err := writer.Publish(ctx, record); err != nil {
			t.Fatal(err)
		}
	}

	consumer := kafka.NewConsumer(cfg, processor, logger, tracer)
	consumer.Start(context.WithoutCancel(ctx))
	t.Cleanup(func() {
		release()
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := consumer.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-gate.reached:
	case <-ctx.Done():
		t.Fatal("консьюмер не дошёл до отправки некорректной команды в DLQ")
	}
	if at := committedCommandOffset(t, ctx, admin, cfg); at <= 0 || at > 2 {
		t.Fatalf("смещение до отправки в DLQ: %d", at)
	}
	assertSingleCommandTrip(t, ctx, pool, firstID, first)
	release()

	assertKafkaDLQ(t, ctx, cfg, dlqTopic, invalid)
	waitCommandOffset(t, ctx, admin, cfg, 4)
	assertSingleCommandTrip(t, ctx, pool, lastID, last)
	assertKafkaTracePropagation(t, spans.Ended())
}

type dlqGate struct {
	publisher *kafka.Publisher
	reached   chan struct{}
	release   chan struct{}
}

func (g dlqGate) Publish(ctx context.Context, message kafka.Message) error {
	select {
	case g.reached <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-g.release:
		return g.publisher.Publish(ctx, message)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func testBrokers(t *testing.T) []string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv("BROKER_BROKERS"))
	if value == "" {
		t.Fatal("для Kafka-теста требуется BROKER_BROKERS")
	}
	brokers := strings.Split(value, ",")
	for i := range brokers {
		brokers[i] = strings.TrimSpace(brokers[i])
	}
	return brokers
}

func commandTestTopics(t *testing.T, ctx context.Context, cfg kafka.ConsumerConfig, dlq string) *kadm.Client {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.Timeout))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	admin := kadm.NewClient(client)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		groups, err := admin.DeleteGroups(ctx, cfg.Group)
		if err = errors.Join(err, groups.Error()); err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
			t.Errorf("удаление тестовой группы Kafka: %v", err)
		}
		topics, err := admin.DeleteTopics(ctx, cfg.Topic, dlq)
		if err = errors.Join(err, topics.Error()); err != nil && !errors.Is(err, kerr.UnknownTopicOrPartition) {
			t.Errorf("удаление тестовых топиков Kafka: %v", err)
		}
	})
	topics, err := admin.CreateTopics(ctx, 1, 1, nil, cfg.Topic, dlq)
	if err = errors.Join(err, topics.Error()); err != nil {
		t.Fatal(err)
	}
	return admin
}

func commandRecord(t *testing.T, topic string, id uuid.UUID, in model.CreateTripInput) kafka.Message {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"command_id": id, "user_id": in.UserID, "driver_id": in.DriverID, "issued_at": time.Now().UTC(),
		"start_point": map[string]float64{"latitude": in.Start.Latitude, "longitude": in.Start.Longitude},
		"end_point":   map[string]float64{"latitude": in.End.Latitude, "longitude": in.End.Longitude},
		"price":       in.Price,
	})
	if err != nil {
		t.Fatal(err)
	}
	return kafka.Message{
		Topic: topic, Key: []byte(in.DriverID.String()), Value: body,
		Headers: []kafka.Header{{Key: "content-type", Value: []byte("application/json")}},
	}
}

func assertKafkaDLQ(t *testing.T, ctx context.Context, cfg kafka.ConsumerConfig, dlq string, invalid kafka.Message) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.Timeout),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{dlq: {0: kgo.NewOffset().AtStart()}}))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	fetches := client.PollRecords(ctx, 1)
	if err := fetches.Err(); err != nil {
		t.Fatal(err)
	}
	records := fetches.Records()
	if len(records) != 1 || !bytes.Equal(records[0].Key, invalid.Key) || !bytes.Equal(records[0].Value, invalid.Value) {
		t.Fatalf("в DLQ не найдено исходное сообщение с прежним ключом и телом, записей %d", len(records))
	}
	headers := make(map[string]string, len(records[0].Headers))
	for _, h := range records[0].Headers {
		headers[h.Key] = string(h.Value)
	}
	want := map[string]string{
		"content-type": "application/json", "dlq.reason": "invalid_json", "dlq.original_topic": cfg.Topic,
		"dlq.original_partition": "0", "dlq.original_offset": "2",
	}
	for key, value := range want {
		if headers[key] != value {
			t.Fatalf("заголовок %s имеет значение %q вместо %q", key, headers[key], value)
		}
	}
	when, err := time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"])
	if err != nil || when.Location() != time.UTC || headers["dlq.error"] == "" {
		t.Fatal("у сообщения DLQ отсутствует время UTC или причина ошибки")
	}
}

func committedCommandOffset(t *testing.T, ctx context.Context, admin *kadm.Client, cfg kafka.ConsumerConfig) int64 {
	t.Helper()
	offsets, err := admin.FetchOffsets(ctx, cfg.Group)
	if err != nil {
		t.Fatal(err)
	}
	offset, ok := offsets.Lookup(cfg.Topic, 0)
	if offset.Err != nil {
		t.Fatal(offset.Err)
	}
	if !ok {
		return -1
	}
	return offset.At
}

func waitCommandOffset(t *testing.T, ctx context.Context, admin *kadm.Client, cfg kafka.ConsumerConfig, want int64) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		offset := committedCommandOffset(t, ctx, admin, cfg)
		if offset == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("зафиксированное смещение %d вместо ожидаемого %d", offset, want)
		case <-ticker.C:
		}
	}
}

func assertKafkaTracePropagation(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	published := make(map[trace.SpanID]trace.TraceID)
	for _, span := range spans {
		if span.Name() == "publish" {
			published[span.SpanContext().SpanID()] = span.SpanContext().TraceID()
		}
	}
	consumed := 0
	for _, span := range spans {
		if span.Name() != "consume" {
			continue
		}
		consumed++
		parent := span.Parent()
		if !parent.IsRemote() || published[parent.SpanID()] != span.SpanContext().TraceID() {
			t.Fatal("спан обработчика Kafka потерял родительский контекст публикации")
		}
	}
	if consumed != 4 {
		t.Fatalf("ожидается четыре спана обработки Kafka, получено %d", consumed)
	}
}
