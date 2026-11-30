package positions

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"

	"github.com/oant25/go_course/internal/diagnostic"
)

type systemTicker struct{ *time.Ticker }

func newSystemTicker(interval time.Duration) ticker {
	return systemTicker{Ticker: time.NewTicker(interval)}
}

func (t systemTicker) Ticks() <-chan time.Time { return t.C }

func (p *Pool) runScanner(ctx context.Context) {
	defer close(p.queue)
	ticks := p.newTicker(p.cfg.CheckInterval)
	defer ticks.Stop()
	tick := ticks.Ticks()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			p.scan(ctx)
		}
	}
}

func (p *Pool) scan(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	ctx, span := p.tracer.Start(ctx, "positions.scan")
	defer span.End()
	p.beginScan()
	defer p.endScan()
	trips, err := p.reader.FindStale(ctx, p.cfg.StaleAfter)
	if err != nil {
		if ctx.Err() == nil {
			span.SetStatus(codes.Error, "Ошибка выборки устаревших поездок")
			p.logger.LogAttrs(ctx, slog.LevelWarn, "Не удалось выбрать устаревшие поездки", diagnostic.Attributes(err)...)
		}
		return
	}
	for _, trip := range trips {
		if ctx.Err() != nil {
			return
		}
		result := p.enqueue(ctx, &task{trip: trip, scan: span.SpanContext()})
		if result == "" {
			continue
		}
		p.metrics.checks.Add(ctx, 1, resultAttribute(result))
		if result == dropped {
			p.logger.WarnContext(ctx, "Очередь запроса координат заполнена", "trip_id", trip.TripID.String())
		}
	}
}

func (p *Pool) enqueue(ctx context.Context, entry *task) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := entry.trip.TripID
	if _, changed := p.invalidated[id]; changed {
		return ""
	}
	if p.pending[id] != nil || p.now().Before(p.cooldown[id]) {
		return duplicate
	}
	select {
	case p.queue <- entry:
		p.pending[id] = entry
		p.metrics.queue.Record(ctx, int64(len(p.queue)))
		return queued
	default:
		return dropped
	}
}

func (p *Pool) beginScan() {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Координата может сохраниться между чтением снимка БД и постановкой задачи.
	p.invalidated = make(map[uuid.UUID]struct{})
	now := p.now()
	for id, until := range p.cooldown {
		if !now.Before(until) {
			delete(p.cooldown, id)
		}
	}
}

func (p *Pool) endScan() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.invalidated = nil
}
