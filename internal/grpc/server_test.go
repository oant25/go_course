package grpcserver_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oant25/go_course/internal/domain/trip"
	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	grpcserver "github.com/oant25/go_course/internal/grpc"
	"github.com/oant25/go_course/internal/infra/telemetry"
	"github.com/oant25/go_course/internal/model"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

type fixture struct {
	conn   *grpc.ClientConn
	client tripv1.TripServiceClient
	create *MockCreator
	get    *MockGetter
	finish *MockFinisher
	add    *MockPositionAdder
	list   *MockPositionLister
}

func testService(t *testing.T) fixture {
	t.Helper()
	return startService(t, slog.New(slog.NewJSONHandler(io.Discard, nil)),
		tracenoop.NewTracerProvider(), metricnoop.NewMeterProvider().Meter("test"))
}

func startService(t *testing.T, logger *slog.Logger, traces trace.TracerProvider, meter metric.Meter) fixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := fixture{
		create: NewMockCreator(ctrl), get: NewMockGetter(ctrl), finish: NewMockFinisher(ctrl),
		add: NewMockPositionAdder(ctrl), list: NewMockPositionLister(ctrl),
	}
	server, err := grpcserver.New(logger, traces, meter, f.create, f.get, f.finish, f.add, f.list)
	if err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1 << 20)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Error(err)
		}
	})
	f.conn, err = grpc.NewClient("passthrough:///trip-service-test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.conn.Close(); err != nil {
			t.Error(err)
		}
	})
	f.client = tripv1.NewTripServiceClient(f.conn)
	return f
}

func TestTripMethods(t *testing.T) {
	f := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := uuid.New()
	details := trip.Details{
		UserID: uuid.New(), DriverID: uuid.New(), Price: 750,
		Start: trip.Point{Latitude: 58, Longitude: 32}, End: trip.Point{Latitude: 57, Longitude: 30},
	}
	at := time.Date(2026, 8, 24, 12, 0, 0, 1500, time.UTC)
	recorded := at.Add(time.Minute)
	finishedAt := recorded.Add(time.Second)
	active, err := trip.New(id, details, at)
	if err != nil {
		t.Fatal(err)
	}
	state := active.Snapshot()
	state.LastPositionAt = &recorded
	located, err := trip.Restore(state)
	if err != nil {
		t.Fatal(err)
	}
	completed := located
	if err := completed.Finish(finishedAt); err != nil {
		t.Fatal(err)
	}
	position := model.Position{ID: 42, TripID: id, Latitude: 57.5, Longitude: 31, RecordedAt: recorded}
	createInput := model.CreateTripInput{
		UserID: details.UserID, DriverID: details.DriverID, Start: details.Start, End: details.End, Price: details.Price,
	}
	f.create.EXPECT().Execute(gomock.Any(), createInput).Return(active, nil)
	f.get.EXPECT().Execute(gomock.Any(), id).Return(located, nil)
	f.finish.EXPECT().Execute(gomock.Any(), id).Return(completed, nil)
	f.add.EXPECT().Execute(gomock.Any(), model.SavePositionInput{
		TripID: id, Latitude: position.Latitude, Longitude: position.Longitude, RecordedAt: recorded,
	}).Return(position, nil)
	f.list.EXPECT().Execute(gomock.Any(), id).Return([]model.Position{position}, nil)

	createReq := &tripv1.CreateTripRequest{
		UserId: details.UserID.String(), DriverId: details.DriverID.String(), Price: details.Price,
		StartPoint: &tripv1.Coordinates{Latitude: 58, Longitude: 32},
		EndPoint:   &tripv1.Coordinates{Latitude: 57, Longitude: 30},
	}
	want := &tripv1.Trip{
		Id: id.String(), UserId: createReq.GetUserId(), DriverId: createReq.GetDriverId(),
		StartPoint: createReq.GetStartPoint(), EndPoint: createReq.GetEndPoint(),
		Status: tripv1.TripStatus_TRIP_STATUS_ACTIVE, Price: createReq.GetPrice(), StartedAt: timestamppb.New(at),
	}
	created, err := f.client.CreateTrip(ctx, createReq)
	requireReply(t, created, err, want)
	want.LastPositionAt = timestamppb.New(recorded)
	got, err := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id.String()})
	requireReply(t, got, err, want)
	want.Status, want.FinishedAt = tripv1.TripStatus_TRIP_STATUS_COMPLETED, timestamppb.New(finishedAt)
	closed, err := f.client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id.String()})
	requireReply(t, closed, err, want)

	wantPoint := &tripv1.Position{
		Id: position.ID, TripId: id.String(), RecordedAt: timestamppb.New(recorded),
		Coordinates: &tripv1.Coordinates{Latitude: position.Latitude, Longitude: position.Longitude},
	}
	added, err := f.client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId: id.String(), Coordinates: wantPoint.GetCoordinates(), RecordedAt: wantPoint.GetRecordedAt(),
	})
	requireReply(t, added, err, wantPoint)
	listed, err := f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id.String()})
	requireReply(t, listed, err, &tripv1.ListPositionsResponse{Positions: []*tripv1.Position{wantPoint}})
}

func requireReply(t *testing.T, got proto.Message, err error, want proto.Message) {
	t.Helper()
	if err != nil || !proto.Equal(got, want) {
		t.Fatalf("ответ %v, ошибка %v, ожидался %v", got, err, want)
	}
}

func TestDomainErrorCodes(t *testing.T) {
	f := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := uuid.NewString()
	for _, tc := range []struct {
		cause error
		code  codes.Code
	}{
		{&trip.ValidationError{Field: "price", Reason: "укажите положительное значение"}, codes.InvalidArgument},
		{trip.ErrTripNotFound, codes.NotFound},
		{trip.ErrTripCompleted, codes.FailedPrecondition},
		{trip.ErrDriverBusy, codes.AlreadyExists},
		{errors.New(privateDetail), codes.Internal},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			cause := fmt.Errorf("ошибка сценария: %w", tc.cause)
			f.expectError(cause)
			_, err := f.client.CreateTrip(ctx, &tripv1.CreateTripRequest{
				UserId: uuid.NewString(), DriverId: uuid.NewString(),
				StartPoint: &tripv1.Coordinates{}, EndPoint: &tripv1.Coordinates{},
			})
			requireStatus(t, err, tc.code)
			_, err = f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id})
			requireStatus(t, err, tc.code)
			_, err = f.client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id})
			requireStatus(t, err, tc.code)
			_, err = f.client.AddPosition(ctx, &tripv1.AddPositionRequest{
				TripId: id, Coordinates: &tripv1.Coordinates{}, RecordedAt: &timestamppb.Timestamp{},
			})
			requireStatus(t, err, tc.code)
			_, err = f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id})
			requireStatus(t, err, tc.code)
		})
	}
}

func (f fixture) expectError(err error) {
	f.create.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(trip.Trip{}, err)
	f.get.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(trip.Trip{}, err)
	f.finish.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(trip.Trip{}, err)
	f.add.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(model.Position{}, err)
	f.list.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(nil, err)
}

const privateDetail = "внутренние данные хранилища"

func requireStatus(t *testing.T, err error, want codes.Code) {
	t.Helper()
	reply := status.Convert(err)
	if reply.Code() != want || strings.Contains(reply.Message(), privateDetail) {
		t.Fatalf("код %v, сообщение %q, ожидался код %v", reply.Code(), reply.Message(), want)
	}
}

func TestTransportValidationAndEmptyRoute(t *testing.T) {
	f := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := uuid.New()
	_, err := f.client.CreateTrip(ctx, &tripv1.CreateTripRequest{UserId: id.String(), DriverId: uuid.NewString()})
	requireStatus(t, err, codes.InvalidArgument)
	_, err = f.client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{}})
	requireStatus(t, err, codes.InvalidArgument)
	_, err = f.client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId: id.String(), Coordinates: &tripv1.Coordinates{}, RecordedAt: &timestamppb.Timestamp{Nanos: -1},
	})
	requireStatus(t, err, codes.InvalidArgument)
	_, err = f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: "не UUID"})
	requireStatus(t, err, codes.InvalidArgument)
	_, err = f.client.FinishTrip(ctx, &tripv1.FinishTripRequest{})
	requireStatus(t, err, codes.InvalidArgument)
	_, err = f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{})
	requireStatus(t, err, codes.InvalidArgument)
	f.list.EXPECT().Execute(gomock.Any(), id).Return(nil, nil)
	response, err := f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id.String()})
	requireReply(t, response, err, &tripv1.ListPositionsResponse{})
}

func TestHealthAndReflection(t *testing.T) {
	f := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service := tripv1.TripService_ServiceDesc.ServiceName
	result, err := healthv1.NewHealthClient(f.conn).Check(ctx, &healthv1.HealthCheckRequest{Service: service})
	requireReply(t, result, err, &healthv1.HealthCheckResponse{Status: healthv1.HealthCheckResponse_SERVING})
	stream, err := reflectionv1.NewServerReflectionClient(f.conn).ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&reflectionv1.ServerReflectionRequest{MessageRequest: &reflectionv1.ServerReflectionRequest_ListServices{}}); err != nil {
		t.Fatal(err)
	}
	description, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range description.GetListServicesResponse().GetService() {
		if entry.GetName() == service {
			return
		}
	}
	t.Fatalf("reflection не вернул %s: %v", service, description)
}

func TestInterceptorsRecoverCorrelateAndMeasure(t *testing.T) {
	var logs bytes.Buffer
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	metrics := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := errors.Join(traces.Shutdown(context.Background()), metrics.Shutdown(context.Background())); err != nil {
			t.Error(err)
		}
	})
	f := startService(t, telemetry.NewLogger(&logs, "trip-service", slog.LevelInfo), traces, metrics.Meter("test"))
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "traceparent", parent)
	id := uuid.New()
	f.get.EXPECT().Execute(gomock.Any(), id).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (trip.Trip, error) {
		if !trace.SpanContextFromContext(ctx).IsValid() {
			t.Error("контекст не содержит спан")
		}
		panic(privateDetail)
	})
	_, err := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id.String()})
	requireStatus(t, err, codes.Internal)
	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("завершено спанов: %d", len(ended))
	}
	span := ended[0]
	if span.Parent().SpanID().String() != "00f067aa0ba902b7" || !span.Parent().IsRemote() {
		t.Fatalf("родитель спана: %v", span.Parent())
	}
	f.get.EXPECT().Execute(gomock.Any(), id).Return(trip.Trip{}, trip.ErrTripNotFound)
	_, err = f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id.String()})
	requireStatus(t, err, codes.NotFound)
	for _, fragment := range []string{
		`"level":"ERROR"`, `"stack":`, `"trace_id":"` + span.SpanContext().TraceID().String() + `"`,
		`"span_id":"` + span.SpanContext().SpanID().String() + `"`,
	} {
		if !strings.Contains(logs.String(), fragment) {
			t.Errorf("в логе отсутствует %q", fragment)
		}
	}
	if strings.Contains(logs.String(), privateDetail) {
		t.Error("исходный текст паники записан в лог")
	}
	assertRequestMetrics(t, reader)
}

func assertRequestMetrics(t *testing.T, reader *sdkmetric.ManualReader) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := make(map[int64]uint64)
	for _, scope := range data.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			if instrument.Name != "rpc.server.duration" {
				continue
			}
			for _, point := range instrument.Data.(metricdata.Histogram[float64]).DataPoints {
				method, _ := point.Attributes.Value("rpc.method")
				code, _ := point.Attributes.Value("rpc.grpc.status_code")
				if method.AsString() == tripv1.TripService_GetTrip_FullMethodName {
					counts[code.AsInt64()] += point.Count
				}
			}
		}
	}
	if counts[int64(codes.Internal)] != 1 || counts[int64(codes.NotFound)] != 1 {
		t.Fatalf("неожиданные результаты метрики: %v", counts)
	}
}
