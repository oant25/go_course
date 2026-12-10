//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/oant25/go_course/internal/diagnostic"
)

type ConsumerConfig struct {
	Brokers []string
	Topic   string
	Group   string
	Workers int
	Timeout time.Duration
}

type processor interface {
	Process(context.Context, Message) error
}

type Consumer struct {
	cfg       ConsumerConfig
	processor processor
	logger    *slog.Logger
	tracer    trace.Tracer

	start    sync.Once
	stopPoll context.CancelFunc
	abort    context.CancelFunc
	done     chan struct{}
}

func NewConsumer(cfg ConsumerConfig, processor processor, logger *slog.Logger, tracer trace.Tracer) *Consumer {
	return &Consumer{cfg: cfg, processor: processor, logger: logger, tracer: tracer, done: make(chan struct{})}
}

func (c *Consumer) Start(ctx context.Context) {
	c.start.Do(func() {
		workCtx, abort := context.WithCancel(ctx)
		pollCtx, stopPoll := context.WithCancel(workCtx)
		c.abort, c.stopPoll = abort, stopPoll
		go c.run(pollCtx, workCtx)
	})
}

func (c *Consumer) Shutdown(ctx context.Context) error {
	c.start.Do(func() { close(c.done) })
	if c.stopPoll == nil {
		return nil
	}
	c.stopPoll()
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		c.abort()
		return ctx.Err()
	}
}

func (c *Consumer) run(pollCtx, workCtx context.Context) {
	defer close(c.done)
	defer c.abort()
	c.logger.InfoContext(workCtx, "Консьюмер команд запущен", "topic", c.cfg.Topic, "group", c.cfg.Group)
	defer c.logger.InfoContext(workCtx, "Консьюмер команд остановлен", "topic", c.cfg.Topic)
	for pollCtx.Err() == nil {
		err := c.consume(pollCtx, workCtx)
		if pollCtx.Err() != nil {
			return
		}
		c.logger.LogAttrs(workCtx, slog.LevelWarn, "Сеанс чтения Kafka прерван", diagnostic.Attributes(err)...)
		timer := time.NewTimer(c.cfg.Timeout)
		select {
		case <-pollCtx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (c *Consumer) consume(pollCtx, workCtx context.Context) error {
	client, err := kgo.NewClient(kgo.WithContext(workCtx), kgo.SeedBrokers(c.cfg.Brokers...), kgo.DialTimeout(c.cfg.Timeout),
		kgo.ConsumerGroup(c.cfg.Group), kgo.ConsumeTopics(c.cfg.Topic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return fmt.Errorf("клиент чтения Kafka: %w", err)
	}
	defer c.closeSession(workCtx, client)
	for pollCtx.Err() == nil {
		fetches := client.PollRecords(pollCtx, c.cfg.Workers)
		records, processErr := c.processBatch(pollCtx, workCtx, fetches.Records())
		commitErr := c.commit(workCtx, client, records)
		client.AllowRebalance()
		if err := errors.Join(processErr, commitErr); err != nil {
			return err
		}
		if err := fetches.Err(); err != nil {
			return fmt.Errorf("чтение Kafka: %w", err)
		}
	}
	return nil
}

func (c *Consumer) closeSession(ctx context.Context, client *kgo.Client) {
	client.AllowRebalance()
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	// Ограничиваем выход из группы даже при недоступном брокере.
	_ = client.LeaveGroupContext(ctx)
	client.Close()
}

type partitionOutcome struct {
	last *kgo.Record
	err  error
}

func (c *Consumer) processBatch(pollCtx, workCtx context.Context, records []*kgo.Record) ([]*kgo.Record, error) {
	partitions := make(map[int32][]*kgo.Record)
	for _, record := range records {
		partitions[record.Partition] = append(partitions[record.Partition], record)
	}
	outcomes := make(chan partitionOutcome, len(partitions))
	for _, partition := range partitions {
		go func() { outcomes <- c.processPartition(pollCtx, workCtx, partition) }()
	}
	commits := make([]*kgo.Record, 0, len(partitions))
	var result error
	for range partitions {
		outcome := <-outcomes
		if outcome.last != nil {
			commits = append(commits, outcome.last)
		}
		result = errors.Join(result, outcome.err)
	}
	return commits, result
}

func (c *Consumer) processPartition(pollCtx, workCtx context.Context, records []*kgo.Record) partitionOutcome {
	var last *kgo.Record
	for _, record := range records {
		if pollCtx.Err() != nil {
			break
		}
		if err := c.processRecord(workCtx, record); err != nil {
			return partitionOutcome{last: last, err: err}
		}
		last = record
	}
	return partitionOutcome{last: last}
}

func (c *Consumer) processRecord(ctx context.Context, record *kgo.Record) error {
	ctx = propagation.TraceContext{}.Extract(ctx, recordCarrier{record: record})
	ctx, span := c.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String(destinationName, record.Topic)))
	defer span.End()
	message := Message{
		Topic: record.Topic, Partition: record.Partition, Offset: record.Offset,
		Key: record.Key, Value: record.Value, Headers: make([]Header, 0, len(record.Headers)),
	}
	for _, h := range record.Headers {
		message.Headers = append(message.Headers, Header{Key: h.Key, Value: h.Value})
	}
	if err := c.processor.Process(ctx, message); err != nil {
		span.SetStatus(codes.Error, "Ошибка обработки команды Kafka")
		return fmt.Errorf("обработка команды Kafka: %w", err)
	}
	return nil
}

func (c *Consumer) commit(ctx context.Context, client *kgo.Client, records []*kgo.Record) error {
	if len(records) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	if err := client.CommitRecords(ctx, records...); err != nil {
		return fmt.Errorf("фиксация смещения Kafka: %w", err)
	}
	return nil
}
