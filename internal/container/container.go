package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oant25/go_course/internal/config"
	"github.com/oant25/go_course/internal/gateway/push"
	transport "github.com/oant25/go_course/internal/http"
	"github.com/oant25/go_course/internal/http/health"
	"github.com/oant25/go_course/internal/http/middleware"
	savepositionhttp "github.com/oant25/go_course/internal/http/positions/create"
	listpositionshttp "github.com/oant25/go_course/internal/http/positions/list"
	"github.com/oant25/go_course/internal/http/ready"
	createhttp "github.com/oant25/go_course/internal/http/trip/create"
	finishhttp "github.com/oant25/go_course/internal/http/trip/finish"
	gethttp "github.com/oant25/go_course/internal/http/trip/get"
	"github.com/oant25/go_course/internal/infra/clock"
	"github.com/oant25/go_course/internal/infra/identifier"
	"github.com/oant25/go_course/internal/infra/postgres"
	"github.com/oant25/go_course/internal/infra/postgres/transaction"
	"github.com/oant25/go_course/internal/infra/telemetry"
	triprepo "github.com/oant25/go_course/internal/repository/trip"
	saveposition "github.com/oant25/go_course/internal/usecase/positions/create"
	listpositions "github.com/oant25/go_course/internal/usecase/positions/list"
	"github.com/oant25/go_course/internal/usecase/trip/create"
	"github.com/oant25/go_course/internal/usecase/trip/finish"
	"github.com/oant25/go_course/internal/usecase/trip/get"
	"github.com/oant25/go_course/internal/worker/positions"
)

func New(ctx context.Context, cfg config.Config) (*App, error) {
	logger := telemetry.NewLogger(os.Stdout, cfg.ServiceName, cfg.LogLevel)
	monitoring, err := telemetry.New(ctx, cfg, logger)
	if err != nil {
		return nil, fmt.Errorf("initialize telemetry: %w", err)
	}
	var pool *pgxpool.Pool
	var pushClient *push.Client
	abort := func(cause error) (*App, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		if pushClient != nil {
			pushClient.Close()
		}
		cleanupErr := monitoring.Shutdown(cleanupCtx)
		if pool != nil {
			cleanupErr = errors.Join(cleanupErr, closePool(cleanupCtx, pool))
		}
		return nil, errors.Join(cause, cleanupErr)
	}
	poolCfg, err := postgres.PoolConfig(cfg.DB)
	if err != nil {
		return abort(fmt.Errorf("configure PostgreSQL: %w", err))
	}
	tracer, err := telemetry.NewDBTracer(monitoring.Traces, monitoring.Meters)
	if err != nil {
		return abort(fmt.Errorf("configure PostgreSQL tracing: %w", err))
	}
	poolCfg.ConnConfig.Tracer = tracer
	connectCtx, cancel := context.WithTimeout(ctx, cfg.DB.ConnectTimeout)
	defer cancel()
	pool, err = pgxpool.NewWithConfig(connectCtx, poolCfg)
	if err != nil {
		return abort(fmt.Errorf("create PostgreSQL pool: %w", err))
	}
	if err := pool.Ping(connectCtx); err != nil {
		return abort(fmt.Errorf("connect PostgreSQL: %w", err))
	}
	repo := triprepo.New(pool, cfg.DB.QueryTimeout)
	if err := monitoring.RegisterActive(repo, cfg); err != nil {
		return abort(fmt.Errorf("register active trips: %w", err))
	}
	pushClient = push.New(cfg.Positions.PushURL, cfg.Positions.RequestTimeout, monitoring.Traces)
	poller, err := newPositionPoller(cfg.Positions, repo, pushClient, logger, monitoring)
	if err != nil {
		return abort(fmt.Errorf("инициализация опроса координат: %w", err))
	}
	handlers := newHandlers(repo, pool, cfg, poller, monitoring)
	router, err := transport.NewRouter(handlers, logger, cfg.HTTP.ResponseBufferBytes, middleware.Providers{Traces: monitoring.Traces, Meters: monitoring.Meters})
	if err != nil {
		return abort(fmt.Errorf("create HTTP router: %w", err))
	}
	server := &http.Server{
		Addr: cfg.HTTP.Addr, Handler: router,
		ReadTimeout: cfg.HTTP.ReadTimeout, ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout, IdleTimeout: cfg.HTTP.IdleTimeout,
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	return &App{server: server, pool: pool, poller: poller, push: pushClient, telemetry: monitoring, logger: logger, shutdownTimeout: cfg.ShutdownTimeout}, nil
}

func newPositionPoller(cfg config.Positions, repo *triprepo.Repository, client *push.Client, logger *slog.Logger, monitoring *telemetry.Runtime) (*positions.Pool, error) {
	return positions.New(positions.Config{
		CheckInterval: cfg.CheckInterval, StaleAfter: cfg.StaleAfter, RequestTimeout: cfg.RequestTimeout,
		Workers: cfg.Workers, QueueSize: cfg.QueueSize,
	}, repo, client, logger, monitoring.Traces.Tracer("tripgo.positions"), monitoring.Meters.Meter("tripgo.positions"))
}

func newHandlers(repo *triprepo.Repository, pool *pgxpool.Pool, cfg config.Config, poller *positions.Pool, monitoring *telemetry.Runtime) *transport.Server {
	tx := transaction.New(pool, cfg.DB.QueryTimeout)
	systemClock := clock.System{}
	return transport.NewServer(
		createhttp.New(create.New(repo, tx, systemClock, identifier.UUID{}, monitoring.Business)),
		gethttp.New(get.New(repo)),
		finishhttp.New(finish.New(repo, tx, systemClock, monitoring.Business)),
		health.New(), ready.New(pool, cfg.DB.QueryTimeout),
		savepositionhttp.New(saveposition.New(repo, tx, systemClock, poller, monitoring.Business)),
		listpositionshttp.New(listpositions.New(repo)),
	)
}
