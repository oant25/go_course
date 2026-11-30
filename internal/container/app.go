package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oant25/go_course/internal/gateway/push"
	"github.com/oant25/go_course/internal/infra/telemetry"
	"github.com/oant25/go_course/internal/worker/positions"
)

type App struct {
	telemetry       *telemetry.Runtime
	server          *http.Server
	pool            *pgxpool.Pool
	poller          *positions.Pool
	push            *push.Client
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

func (a *App) Run(ctx context.Context) (runErr error) {
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.shutdownTimeout)
		defer cancel()
		normalExit := runErr == nil
		err := awaitShutdown(shutdownCtx, func(ctx context.Context) error {
			a.logger.InfoContext(ctx, "service stopping")
			err := a.shutdown(ctx)
			if err == nil && normalExit {
				a.logger.InfoContext(ctx, "service stopped")
			}
			return err
		})
		runErr = errors.Join(runErr, err)
	}()
	var listenerConfig net.ListenConfig
	listener, err := listenerConfig.Listen(ctx, "tcp", a.server.Addr)
	if err != nil {
		return fmt.Errorf("listen HTTP: %w", err)
	}
	a.poller.Start(context.WithoutCancel(ctx))
	a.logger.InfoContext(ctx, "service started", "address", listener.Addr().String())
	stopped := make(chan error, 1)
	go func() { stopped <- a.server.Serve(listener) }()
	select {
	case <-ctx.Done():
		return nil
	case err := <-stopped:
		if errors.Is(err, http.ErrServerClosed) && ctx.Err() != nil {
			return nil
		}
		if err == nil {
			return errors.New("HTTP server stopped unexpectedly")
		}
		return fmt.Errorf("serve HTTP: %w", err)
	}
}

func awaitShutdown(ctx context.Context, shutdown func(context.Context) error) error {
	done := make(chan error, 1)
	go func() { done <- shutdown(ctx) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("shutdown budget exhausted: %w", ctx.Err())
	}
}

func (a *App) shutdown(ctx context.Context) error {
	var result error
	if err := a.server.Shutdown(ctx); err != nil {
		result = fmt.Errorf("shutdown HTTP: %w", err)
		if closeErr := a.server.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close HTTP: %w", closeErr))
		}
	}
	if err := a.poller.Shutdown(ctx); err != nil {
		result = errors.Join(result, fmt.Errorf("остановка опроса координат: %w", err))
	}
	a.push.Close()
	if err := a.telemetry.Shutdown(ctx); err != nil {
		result = errors.Join(result, fmt.Errorf("shutdown telemetry: %w", err))
	}
	if err := closePool(ctx, a.pool); err != nil {
		result = errors.Join(result, err)
	}
	return result
}

func closePool(ctx context.Context, pool *pgxpool.Pool) error {
	closed := make(chan struct{})
	go func() { pool.Close(); close(closed) }()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("close PostgreSQL pool: %w", ctx.Err())
	}
}
