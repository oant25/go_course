package positions

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/oant25/go_course/internal/model"
)

type Config struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	RequestTimeout time.Duration
	Workers        int
	QueueSize      int
}

type task struct {
	trip    model.StaleTrip
	scan    trace.SpanContext
	started bool
}

type Pool struct {
	reader    staleReader
	push      pushSender
	logger    *slog.Logger
	tracer    trace.Tracer
	metrics   instruments
	cfg       Config
	newTicker func(time.Duration) ticker
	now       func() time.Time

	queue       chan *task
	mu          sync.Mutex
	pending     map[uuid.UUID]*task
	cooldown    map[uuid.UUID]time.Time
	invalidated map[uuid.UUID]struct{}
	active      int64

	start     sync.Once
	stopScan  context.CancelFunc
	abort     context.CancelFunc
	remaining atomic.Int64
	done      chan struct{}
}

func New(cfg Config, reader staleReader, push pushSender, logger *slog.Logger, tracer trace.Tracer, meter metric.Meter) (*Pool, error) {
	if cfg.CheckInterval <= 0 || cfg.StaleAfter <= 0 || cfg.RequestTimeout <= 0 || cfg.Workers <= 0 || cfg.QueueSize <= 0 {
		return nil, errors.New("интервалы, число воркеров и размер очереди должны быть положительными")
	}
	metrics, err := newInstruments(meter)
	if err != nil {
		return nil, err
	}
	return &Pool{
		reader: reader, push: push, logger: logger, tracer: tracer, metrics: metrics, cfg: cfg,
		queue: make(chan *task, cfg.QueueSize), pending: make(map[uuid.UUID]*task), done: make(chan struct{}),
		cooldown: make(map[uuid.UUID]time.Time), newTicker: newSystemTicker, now: time.Now,
	}, nil
}

func (p *Pool) Start(ctx context.Context) {
	p.start.Do(func() {
		workerCtx, abort := context.WithCancel(ctx)
		scanCtx, stopScan := context.WithCancel(workerCtx)
		p.abort, p.stopScan = abort, stopScan
		p.remaining.Store(int64(p.cfg.Workers))
		p.metrics.queue.Record(ctx, 0)
		p.metrics.active.Record(ctx, 0)
		go p.runScanner(scanCtx)
		for range p.cfg.Workers {
			go p.runWorker(workerCtx)
		}
	})
}

func (p *Pool) Shutdown(ctx context.Context) error {
	p.start.Do(func() { close(p.done) })
	if p.stopScan == nil {
		return nil
	}
	p.stopScan()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		p.abort()
		<-p.done
		return ctx.Err()
	}
}

func (p *Pool) Cancel(tripID uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.invalidated != nil {
		p.invalidated[tripID] = struct{}{}
	}
	if pending := p.pending[tripID]; pending != nil && !pending.started {
		delete(p.pending, tripID)
	}
}
