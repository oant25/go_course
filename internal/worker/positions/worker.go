package positions

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/oant25/go_course/internal/diagnostic"
)

func (p *Pool) runWorker(ctx context.Context) {
	defer func() {
		if p.remaining.Add(-1) == 0 {
			p.abort()
			close(p.done)
		}
	}()
	for entry := range p.queue {
		p.process(ctx, entry)
	}
}

func (p *Pool) process(ctx context.Context, entry *task) {
	if !p.claim(ctx, entry) {
		return
	}
	ctx, span := p.tracer.Start(ctx, "positions.request", trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: entry.scan}))
	defer span.End()
	defer p.finish(ctx, entry)

	requestCtx, cancel := context.WithTimeout(ctx, p.cfg.RequestTimeout)
	defer cancel()
	start := p.markRequestStart(entry.trip.TripID)
	err := p.push.RequestPosition(requestCtx, entry.trip.DriverID, entry.trip.TripID)
	duration := p.now().Sub(start)
	result := success
	if err != nil {
		result = failed
		span.SetStatus(codes.Error, "Ошибка запроса координаты")
		attrs := append([]slog.Attr{slog.String("trip_id", entry.trip.TripID.String())}, diagnostic.Attributes(err)...)
		if status, ok := errors.AsType[interface {
			error
			HTTPStatusCode() int
		}](err); ok {
			attrs = append(attrs, slog.Int("http_status", status.HTTPStatusCode()))
		}
		p.logger.LogAttrs(ctx, slog.LevelWarn, "Не удалось запросить координату", attrs...)
	}
	p.metrics.requests.Add(ctx, 1, resultAttribute(result))
	p.metrics.duration.Record(ctx, duration.Seconds(), resultAttribute(result))
}

func (p *Pool) markRequestStart(id uuid.UUID) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	started := p.now()
	p.cooldown[id] = started.Add(p.cfg.CheckInterval)
	return started
}

func (p *Pool) claim(ctx context.Context, entry *task) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.metrics.queue.Record(ctx, int64(len(p.queue)))
	id := entry.trip.TripID
	// Сравнение задач защищает от отмены и повторной постановки той же поездки.
	if p.pending[id] != entry {
		p.metrics.requests.Add(ctx, 1, resultAttribute(cancelled))
		return false
	}
	if ctx.Err() != nil {
		delete(p.pending, id)
		return false
	}
	entry.started = true
	p.active++
	p.metrics.active.Record(ctx, p.active)
	return true
}

func (p *Pool) finish(ctx context.Context, entry *task) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pending, entry.trip.TripID)
	p.active--
	p.metrics.active.Record(ctx, p.active)
}
