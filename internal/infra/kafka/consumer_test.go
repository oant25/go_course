package kafka

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
)

func TestProcessBatchKeepsPartitionOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handler := NewMockprocessor(gomock.NewController(t))
	consumer := Consumer{processor: handler, tracer: tracenoop.NewTracerProvider().Tracer("test")}
	const topic = "commands"
	records := []*kgo.Record{
		{Topic: topic, Partition: 0, Offset: 0},
		{Topic: topic, Partition: 0, Offset: 1},
		{Topic: topic, Partition: 0, Offset: 2},
		{Topic: topic, Partition: 1, Offset: 0},
	}
	otherPartitionDone := make(chan struct{})
	failure := errors.New("DLQ недоступна")
	gomock.InOrder(
		handler.EXPECT().Process(gomock.Any(), Message{Topic: topic, Headers: []Header{}}),
		handler.EXPECT().Process(gomock.Any(), Message{Topic: topic, Offset: 1, Headers: []Header{}}).
			DoAndReturn(func(ctx context.Context, _ Message) error {
				select {
				case <-otherPartitionDone:
					return failure
				case <-ctx.Done():
					return ctx.Err()
				}
			}),
	)
	handler.EXPECT().Process(gomock.Any(), Message{Topic: topic, Partition: 1, Headers: []Header{}}).
		DoAndReturn(func(context.Context, Message) error {
			close(otherPartitionDone)
			return nil
		})
	last, err := consumer.processBatch(ctx, ctx, records)
	if !errors.Is(err, failure) {
		t.Fatalf("ожидалась ошибка DLQ, получено %v", err)
	}
	if len(last) != 2 || last[0].Offset != 0 || last[1].Offset != 0 || last[0].Partition == last[1].Partition {
		t.Fatalf("неверные смещения для коммита: %v", last)
	}
}
