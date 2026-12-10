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
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"

	"github.com/oant25/go_course/internal/gateway/push"
	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/infra/telemetry"
	"github.com/oant25/go_course/internal/worker/positions"
)

type App struct {
	telemetry       *telemetry.Runtime
	server          *http.Server
	grpcServer      *grpc.Server
	grpcAddr        string
	pool            *pgxpool.Pool
	poller          *positions.Pool
	push            *push.Client
	publisher       *kafka.Publisher
	consumer        *kafka.Consumer
	lag             metric.Registration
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
	grpcListener, err := listenerConfig.Listen(ctx, "tcp", a.grpcAddr)
	if err != nil {
		return errors.Join(fmt.Errorf("listen gRPC: %w", err), listener.Close())
	}
	workCtx := context.WithoutCancel(ctx)
	a.poller.Start(workCtx)
	a.consumer.Start(workCtx)
	a.logger.InfoContext(ctx, "service started", "address", listener.Addr().String(), "grpc_address", grpcListener.Addr().String())
	type serveResult struct {
		name string
		err  error
	}
	stopped := make(chan serveResult, 2)
	go func() { stopped <- serveResult{name: "HTTP", err: a.server.Serve(listener)} }()
	go func() { stopped <- serveResult{name: "gRPC", err: a.grpcServer.Serve(grpcListener)} }()
	select {
	case <-ctx.Done():
		return nil
	case result := <-stopped:
		if ctx.Err() != nil {
			return nil
		}
		if result.err == nil {
			return fmt.Errorf("%s server stopped unexpectedly", result.name)
		}
		return fmt.Errorf("serve %s: %w", result.name, result.err)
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
	result := a.shutdownTransports(ctx)
	consumerDone := make(chan error, 1)
	go func() { consumerDone <- a.consumer.Shutdown(ctx) }()
	if err := a.poller.Shutdown(ctx); err != nil {
		result = errors.Join(result, fmt.Errorf("остановка опроса координат: %w", err))
	}
	if err := <-consumerDone; err != nil {
		result = errors.Join(result, fmt.Errorf("остановка консьюмера: %w", err))
	}
	if err := a.push.Close(); err != nil {
		result = errors.Join(result, fmt.Errorf("закрытие клиента Push Service: %w", err))
	}
	if err := a.telemetry.Shutdown(ctx); err != nil {
		result = errors.Join(result, fmt.Errorf("shutdown telemetry: %w", err))
	}
	result = errors.Join(result, a.lag.Unregister())
	a.publisher.Close()
	return errors.Join(result, closePool(ctx, a.pool))
}

func (a *App) shutdownTransports(ctx context.Context) error {
	grpcDone := make(chan struct{})
	go func() {
		a.grpcServer.GracefulStop()
		close(grpcDone)
	}()
	var result error
	if err := a.server.Shutdown(ctx); err != nil {
		result = fmt.Errorf("shutdown HTTP: %w", err)
		if closeErr := a.server.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close HTTP: %w", closeErr))
		}
	}
	select {
	case <-grpcDone:
	case <-ctx.Done():
		a.grpcServer.Stop()
		result = errors.Join(result, fmt.Errorf("shutdown gRPC: %w", ctx.Err()))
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
