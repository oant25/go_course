package container

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestShutdownBudgetDoesNotWaitForStalledCleanup(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	result := make(chan error, 1)
	go func() {
		result <- awaitShutdown(ctx, func(context.Context) error {
			<-release
			return nil
		})
	}()

	testCtx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Ошибка остановки %v, ожидается DeadlineExceeded", err)
		}
	case <-testCtx.Done():
		t.Fatal("Остановка осталась заблокированной после дедлайна")
	}
}
