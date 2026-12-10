package grpcserver

import (
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/trip"
)

func New(logger *slog.Logger, traces trace.TracerProvider, meter metric.Meter, create trip.Creator, get trip.Getter,
	finish trip.Finisher, add trip.PositionAdder, list trip.PositionLister,
) (*grpc.Server, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("инициализация метрики gRPC-сервера: %w", err)
	}
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(
		traceRequests(traces.Tracer("tripgo.grpc")),
		measureRequests(duration),
		logRequests(logger),
		recoverRequest,
	))
	tripv1.RegisterTripServiceServer(server, trip.New(create, get, finish, add, list))
	healthService := health.NewServer()
	healthService.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, healthService)
	reflection.Register(server)
	return server, nil
}
