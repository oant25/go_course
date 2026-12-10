package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"

	"github.com/oant25/go_course/internal/config"
	"github.com/oant25/go_course/internal/consumer/tripcommands"
	"github.com/oant25/go_course/internal/gateway/push"
	grpctransport "github.com/oant25/go_course/internal/grpc"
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
	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/infra/postgres"
	"github.com/oant25/go_course/internal/infra/postgres/transaction"
	"github.com/oant25/go_course/internal/infra/telemetry"
	"github.com/oant25/go_course/internal/producer/tripevents"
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
	var publisher *kafka.Publisher
	var lag metric.Registration
	abort := func(cause error) (*App, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		cleanupErr := monitoring.Shutdown(cleanupCtx)
		if lag != nil {
			cleanupErr = errors.Join(cleanupErr, lag.Unregister())
		}
		if publisher != nil {
			publisher.Close()
		}
		if pushClient != nil {
			cleanupErr = errors.Join(cleanupErr, pushClient.Close())
		}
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
	pushClient, err = push.New(cfg.Positions.PushAddr, cfg.Positions.RequestTimeout, monitoring.Traces, monitoring.Meters.Meter("tripgo.push"))
	if err != nil {
		return abort(fmt.Errorf("инициализация клиента Push Service: %w", err))
	}
	poller, err := newPositionPoller(cfg.Positions, repo, pushClient, logger, monitoring)
	if err != nil {
		return abort(fmt.Errorf("инициализация опроса координат: %w", err))
	}
	brokerTracer := monitoring.Traces.Tracer("tripgo.kafka")
	brokerMeter := monitoring.Meters.Meter("tripgo.kafka")
	publisher, err = kafka.NewPublisher(cfg.Broker.Brokers, cfg.Broker.Timeout, brokerTracer, brokerMeter)
	if err != nil {
		return abort(err)
	}
	events, err := tripevents.New(publisher, cfg.Broker.EventsTopic, logger, brokerMeter)
	if err != nil {
		return abort(err)
	}
	scenarios := newScenarios(repo, pool, cfg, poller, monitoring, events)
	processor, err := tripcommands.New(scenarios.create, publisher, cfg.Broker.DLQTopic, logger, brokerMeter)
	if err != nil {
		return abort(err)
	}
	consumerCfg := kafka.ConsumerConfig{
		Brokers: cfg.Broker.Brokers, Topic: cfg.Broker.CommandsTopic,
		Group: cfg.Broker.Group, Workers: cfg.Broker.Workers, Timeout: cfg.Broker.Timeout,
	}
	lag, err = publisher.RegisterLag(consumerCfg, brokerMeter, monitoring.Reporter)
	if err != nil {
		return abort(fmt.Errorf("регистрация lag консьюмера: %w", err))
	}
	consumer := kafka.NewConsumer(consumerCfg, processor, logger, brokerTracer)
	router, err := transport.NewRouter(scenarios.httpHandlers(pool, cfg), logger, cfg.HTTP.ResponseBufferBytes,
		middleware.Providers{Traces: monitoring.Traces, Meters: monitoring.Meters})
	if err != nil {
		return abort(fmt.Errorf("create HTTP router: %w", err))
	}
	grpcServer, err := grpctransport.New(logger, monitoring.Traces, monitoring.Meters.Meter("tripgo.grpc"),
		scenarios.create, scenarios.get, scenarios.finish, scenarios.add, scenarios.list)
	if err != nil {
		return abort(fmt.Errorf("инициализация сервера gRPC: %w", err))
	}
	server := &http.Server{
		Addr: cfg.HTTP.Addr, Handler: router,
		ReadTimeout: cfg.HTTP.ReadTimeout, ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout, IdleTimeout: cfg.HTTP.IdleTimeout,
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	return &App{
		server: server, grpcServer: grpcServer, grpcAddr: cfg.GRPCAddr,
		pool: pool, poller: poller, push: pushClient, consumer: consumer, publisher: publisher, lag: lag,
		telemetry: monitoring, logger: logger, shutdownTimeout: cfg.ShutdownTimeout,
	}, nil
}

func newPositionPoller(cfg config.Positions, repo *triprepo.Repository, client *push.Client, logger *slog.Logger, monitoring *telemetry.Runtime) (*positions.Pool, error) {
	return positions.New(positions.Config{
		CheckInterval: cfg.CheckInterval, StaleAfter: cfg.StaleAfter, RequestTimeout: cfg.RequestTimeout,
		Workers: cfg.Workers, QueueSize: cfg.QueueSize,
	}, repo, client, logger, monitoring.Traces.Tracer("tripgo.positions"), monitoring.Meters.Meter("tripgo.positions"))
}

type tripScenarios struct {
	create *create.Usecase
	get    *get.Usecase
	finish *finish.Usecase
	add    *saveposition.Usecase
	list   *listpositions.Usecase
}

func newScenarios(repo *triprepo.Repository, pool *pgxpool.Pool, cfg config.Config, poller *positions.Pool, monitoring *telemetry.Runtime, events *tripevents.Publisher) tripScenarios {
	tx := transaction.New(pool, cfg.DB.QueryTimeout)
	systemClock := clock.System{}
	return tripScenarios{
		create: create.NewWithInbox(repo, tx, systemClock, identifier.UUID{}, monitoring.Business),
		get:    get.New(repo),
		finish: finish.NewWithPublisher(repo, tx, systemClock, monitoring.Business, events),
		add:    saveposition.New(repo, tx, systemClock, poller, monitoring.Business),
		list:   listpositions.New(repo),
	}
}

func (s tripScenarios) httpHandlers(pool *pgxpool.Pool, cfg config.Config) *transport.Server {
	return transport.NewServer(
		createhttp.New(s.create), gethttp.New(s.get), finishhttp.New(s.finish),
		health.New(), ready.New(pool, cfg.DB.QueryTimeout),
		savepositionhttp.New(s.add), listpositionshttp.New(s.list),
	)
}
