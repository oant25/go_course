package kafka

import (
	"context"
	"errors"
	"fmt"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"go.opentelemetry.io/otel/metric"
)

type warnReporter interface {
	Warn(context.Context, string, error)
}

func (p *Publisher) RegisterLag(cfg ConsumerConfig, meter metric.Meter, reporter warnReporter) (metric.Registration, error) {
	gauge, err := meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("метрика отставания Kafka: %w", err)
	}
	admin := kadm.NewClient(p.client)
	return meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
		lag, err := consumerLag(ctx, admin, cfg.Topic, cfg.Group)
		if err != nil {
			reporter.Warn(ctx, "consumer_lag", err)
			return nil
		}
		obs.ObserveInt64(gauge, lag)
		return nil
	}, gauge)
}

func consumerLag(ctx context.Context, admin *kadm.Client, topic, group string) (int64, error) {
	end, err := admin.ListEndOffsets(ctx, topic)
	if err = errors.Join(err, end.Error()); err != nil {
		return 0, fmt.Errorf("конечные смещения Kafka: %w", err)
	}
	start, err := admin.ListStartOffsets(ctx, topic)
	if err = errors.Join(err, start.Error()); err != nil {
		return 0, fmt.Errorf("начальные смещения Kafka: %w", err)
	}
	committed, err := admin.FetchOffsets(ctx, group)
	if err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
		return 0, fmt.Errorf("смещения группы Kafka: %w", err)
	}
	var lag int64
	for partition, high := range end[topic] {
		low, ok := start.Lookup(topic, partition)
		if !ok {
			return 0, errors.New("начальное смещение партиции отсутствует")
		}
		offset, present := committed.Lookup(topic, partition)
		if offset.Err != nil {
			return 0, fmt.Errorf("смещение группы для партиции: %w", offset.Err)
		}
		if present {
			low.Offset = max(low.Offset, offset.At)
		}
		lag += max(0, high.Offset-low.Offset)
	}
	return lag, nil
}
