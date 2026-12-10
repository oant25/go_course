package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const destinationName = "messaging.destination.name"

type Publisher struct {
	client   *kgo.Client
	timeout  time.Duration
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewPublisher(brokers []string, timeout time.Duration, tracer trace.Tracer, meter metric.Meter) (*Publisher, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("метрика публикации: %w", err)
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.DialTimeout(timeout),
		kgo.RecordDeliveryTimeout(timeout), kgo.RecordRetries(0))
	if err != nil {
		return nil, fmt.Errorf("клиент публикации Kafka: %w", err)
	}
	return &Publisher{client: client, timeout: timeout, tracer: tracer, duration: duration}, nil
}

func (p *Publisher) Publish(ctx context.Context, message Message) error {
	ctx, span := p.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String(destinationName, message.Topic)))
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	record := &kgo.Record{
		Topic: message.Topic, Key: message.Key, Value: message.Value,
		Headers: make([]kgo.RecordHeader, 0, len(message.Headers)+2),
	}
	for _, header := range message.Headers {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: header.Key, Value: header.Value})
	}
	propagation.TraceContext{}.Inject(ctx, recordCarrier{record: record})
	started := time.Now()
	err := p.client.ProduceSync(ctx, record).FirstErr()
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String(destinationName, message.Topic)))
	if err != nil {
		span.SetStatus(codes.Error, "Ошибка публикации Kafka")
		return fmt.Errorf("публикация Kafka: %w", err)
	}
	return nil
}

func (p *Publisher) Close() { p.client.Close() }
