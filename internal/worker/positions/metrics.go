package positions

import (
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	queued    = "queued"
	duplicate = "duplicate"
	dropped   = "dropped"
	success   = "success"
	failed    = "error"
	cancelled = "cancelled"
)

type instruments struct {
	checks   metric.Int64Counter
	queue    metric.Int64Gauge
	active   metric.Int64Gauge
	requests metric.Int64Counter
	duration metric.Float64Histogram
}

func newInstruments(meter metric.Meter) (instruments, error) {
	var m instruments
	var err error
	if m.checks, err = meter.Int64Counter("tripgo.stale_checks"); err != nil {
		return instruments{}, err
	}
	if m.queue, err = meter.Int64Gauge("tripgo.position_requests.queue.size"); err != nil {
		return instruments{}, err
	}
	if m.active, err = meter.Int64Gauge("tripgo.position_requests.workers.active"); err != nil {
		return instruments{}, err
	}
	if m.requests, err = meter.Int64Counter("tripgo.position_requests"); err != nil {
		return instruments{}, err
	}
	m.duration, err = meter.Float64Histogram("tripgo.position_requests.duration", metric.WithUnit("s"))
	return m, err
}

func resultAttribute(result string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("result", result))
}
