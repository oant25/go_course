package positions

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/model"
)

const testDeadline = 5 * time.Second

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

type manualTicker struct {
	ticks   chan time.Time
	stopped chan struct{}
}

func (t manualTicker) Ticks() <-chan time.Time { return t.ticks }
func (t manualTicker) Stop()                   { close(t.stopped) }

type fixture struct {
	pool   *Pool
	reader *MockstaleReader
	sender *MockpushSender
	ticker manualTicker
	meter  *sdkmetric.ManualReader
	spans  *tracetest.SpanRecorder
}

func newFixture(t *testing.T, workers, size int) fixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := fixture{
		reader: NewMockstaleReader(ctrl), sender: NewMockpushSender(ctrl),
		ticker: manualTicker{ticks: make(chan time.Time), stopped: make(chan struct{})},
		meter:  sdkmetric.NewManualReader(), spans: tracetest.NewSpanRecorder(),
	}
	traceProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(f.spans))
	metricProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(f.meter))
	cfg := Config{CheckInterval: time.Hour, StaleAfter: time.Minute, RequestTimeout: testDeadline, Workers: workers, QueueSize: size}
	var err error
	f.pool, err = New(cfg, f.reader, f.sender, slog.New(slog.NewTextHandler(io.Discard, nil)), traceProvider.Tracer("test"), metricProvider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	f.pool.newTicker = func(got time.Duration) ticker {
		if got != cfg.CheckInterval {
			t.Errorf("Интервал сканирования %v, ожидается %v", got, cfg.CheckInterval)
		}
		return f.ticker
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
		defer cancel()
		if err := f.pool.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		if err := errors.Join(metricProvider.Shutdown(ctx), traceProvider.Shutdown(ctx)); err != nil {
			t.Error(err)
		}
	})
	return f
}

func waitFor[V any](t *testing.T, events <-chan V) V {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	select {
	case value := <-events:
		return value
	case <-ctx.Done():
		t.Fatal("Не дождались события", ctx.Err())
		var zero V
		return zero
	}
}

func (f fixture) tick(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	select {
	case f.ticker.ticks <- time.Now():
	case <-ctx.Done():
		t.Fatal("Сканер не принял следующий тик", ctx.Err())
	}
}

func (f fixture) shutdown(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	if err := f.pool.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) read(trips ...model.StaleTrip) *gomock.Call {
	return f.reader.EXPECT().FindStale(gomock.Any(), time.Minute).Return(trips, nil)
}

func (f fixture) counter(t *testing.T, name string) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := f.meter.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	values := make(map[string]int64)
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("Метрика %s имеет тип %T", name, metric.Data)
			}
			for _, point := range sum.DataPoints {
				label, _ := point.Attributes.Value("result")
				values[label.AsString()] = point.Value
			}
		}
	}
	return values
}

func newTrip() model.StaleTrip {
	return model.StaleTrip{TripID: uuid.New(), DriverID: uuid.New()}
}

func TestScannerDeduplicatesAndDrops(t *testing.T) {
	f := newFixture(t, 1, 1)
	first, next, overflow := newTrip(), newTrip(), newTrip()
	sending := make(chan struct{})
	release := make(chan struct{})
	f.sender.EXPECT().RequestPosition(gomock.Any(), first.DriverID, first.TripID).
		DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
			close(sending)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	f.sender.EXPECT().RequestPosition(gomock.Any(), next.DriverID, next.TripID).Return(nil)
	gomock.InOrder(f.read(first), f.read(next), f.read(next, first, overflow))
	f.read().MaxTimes(1)
	f.pool.Start(t.Context())
	f.tick(t)
	waitFor(t, sending)
	f.tick(t)
	f.tick(t)
	f.tick(t)
	counts := f.counter(t, "tripgo.stale_checks")
	if counts[queued] != 2 || counts[duplicate] != 2 || counts[dropped] != 1 {
		t.Fatalf("Результаты постановки: %v", counts)
	}
	close(release)
	f.shutdown(t)
}

func TestCancelledTicketDoesNotReviveAfterRequeue(t *testing.T) {
	f := newFixture(t, 1, 2)
	original := newTrip()
	replacement := original
	replacement.DriverID = uuid.New()
	gomock.InOrder(f.read(original), f.read(replacement))
	f.pool.scan(t.Context())
	f.pool.Cancel(original.TripID)
	f.pool.scan(t.Context())
	f.sender.EXPECT().RequestPosition(gomock.Any(), replacement.DriverID, replacement.TripID).Return(nil)
	f.pool.Start(t.Context())
	f.shutdown(t)
	counts := f.counter(t, "tripgo.position_requests")
	if counts[cancelled] != 1 || counts[success] != 1 {
		t.Fatalf("Результаты запросов: %v", counts)
	}
	assertWorkerLink(t, f.spans.Ended())
}

func assertWorkerLink(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	if len(spans) != 3 {
		t.Fatalf("Получено %d спанов, ожидается 3", len(spans))
	}
	worker := spans[2]
	if worker.Name() != "positions.request" || worker.Parent().IsValid() || len(worker.Links()) != 1 || !worker.Links()[0].SpanContext.Equal(spans[1].SpanContext()) {
		t.Fatalf("Спан воркера не связан со сканированием: %s, родитель %v, связи %v", worker.Name(), worker.Parent(), worker.Links())
	}
}

func TestWorkersDrainQueueAfterPushFailure(t *testing.T) {
	const workers, jobs = 2, 5
	f := newFixture(t, workers, jobs)
	trips := make([]model.StaleTrip, 0, jobs)
	for range jobs {
		trips = append(trips, newTrip())
	}
	f.read(trips...)
	sending := make(chan struct{}, jobs)
	release := make(chan struct{})
	for i, trip := range trips {
		f.sender.EXPECT().RequestPosition(gomock.Any(), trip.DriverID, trip.TripID).
			DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
				sending <- struct{}{}
				select {
				case <-release:
					if i == 0 {
						return errors.New("Push Service недоступен")
					}
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
	}
	f.pool.scan(t.Context())
	f.pool.Start(t.Context())
	for range workers {
		waitFor(t, sending)
	}
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- f.pool.Shutdown(ctx) }()
	waitFor(t, f.ticker.stopped)
	close(release)
	if err := waitFor(t, stopped); err != nil {
		t.Fatal(err)
	}
	counts := f.counter(t, "tripgo.position_requests")
	if counts[success] != jobs-1 || counts[failed] != 1 {
		t.Fatalf("Результаты запросов: %v", counts)
	}
}

func TestCancelContextStopsScannerAndWorkers(t *testing.T) {
	f := newFixture(t, 1, 1)
	trip := newTrip()
	pushing, scanning := make(chan struct{}), make(chan struct{})
	f.sender.EXPECT().RequestPosition(gomock.Any(), trip.DriverID, trip.TripID).
		DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
			close(pushing)
			<-ctx.Done()
			return ctx.Err()
		})
	gomock.InOrder(f.read(trip), f.reader.EXPECT().FindStale(gomock.Any(), time.Minute).
		DoAndReturn(func(ctx context.Context, _ time.Duration) ([]model.StaleTrip, error) {
			close(scanning)
			<-ctx.Done()
			return nil, ctx.Err()
		}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.pool.Start(ctx)
	f.tick(t)
	waitFor(t, pushing)
	f.tick(t)
	waitFor(t, scanning)
	cancel()
	waitFor(t, f.pool.done)
	waitFor(t, f.ticker.stopped)
}

func TestExpiredShutdownCancelsPushAndDiscardsRemainingWork(t *testing.T) {
	f := newFixture(t, 1, 2)
	trip, next := newTrip(), newTrip()
	pushing := make(chan struct{})
	f.read(trip, next)
	f.sender.EXPECT().RequestPosition(gomock.Any(), trip.DriverID, trip.TripID).
		DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
			close(pushing)
			<-ctx.Done()
			return ctx.Err()
		})
	f.pool.scan(t.Context())
	f.pool.Start(t.Context())
	waitFor(t, pushing)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	if err := f.pool.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Ошибка остановки %v, ожидается DeadlineExceeded", err)
	}
	waitFor(t, f.pool.done)
	waitFor(t, f.ticker.stopped)
}

func TestCoordinateCommittedDuringScanInvalidatesSnapshot(t *testing.T) {
	f := newFixture(t, 1, 1)
	trip := newTrip()
	snapshot := make(chan struct{})
	release := make(chan struct{})
	gomock.InOrder(f.reader.EXPECT().FindStale(gomock.Any(), time.Minute).
		DoAndReturn(func(ctx context.Context, _ time.Duration) ([]model.StaleTrip, error) {
			close(snapshot)
			select {
			case <-release:
				return []model.StaleTrip{trip}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}), f.read(), f.read(trip))
	f.pool.Start(t.Context())
	f.tick(t)
	waitFor(t, snapshot)
	f.pool.Cancel(trip.TripID)
	close(release)
	f.tick(t)
	if counts := f.counter(t, "tripgo.stale_checks"); counts[queued] != 0 {
		t.Fatalf("В очередь попала поездка из устаревшего снимка: %v", counts)
	}
	pushed := make(chan struct{})
	f.sender.EXPECT().RequestPosition(gomock.Any(), trip.DriverID, trip.TripID).
		DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) error {
			close(pushed)
			return nil
		})
	f.tick(t)
	waitFor(t, pushed)
	f.shutdown(t)
}

func TestRequestCooldownStartsAtDispatch(t *testing.T) {
	f := newFixture(t, 1, 1)
	trip := newTrip()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.pool.now = func() time.Time { return now }
	f.read(trip).Times(3)
	f.sender.EXPECT().RequestPosition(gomock.Any(), trip.DriverID, trip.TripID).Return(nil).Times(2)

	f.pool.scan(t.Context())
	now = now.Add(f.pool.cfg.CheckInterval - time.Second)
	f.pool.process(t.Context(), waitFor(t, f.pool.queue))

	now = now.Add(time.Second)
	f.pool.scan(t.Context())
	if counts := f.counter(t, "tripgo.stale_checks"); counts[queued] != 1 || counts[duplicate] != 1 {
		t.Fatalf("Повтор на следующем тике: %v", counts)
	}

	now = now.Add(f.pool.cfg.CheckInterval - time.Second)
	f.pool.scan(t.Context())
	if len(f.pool.cooldown) != 0 {
		t.Fatal("Истёкшая отметка осталась в памяти")
	}
	f.pool.process(t.Context(), waitFor(t, f.pool.queue))
}
