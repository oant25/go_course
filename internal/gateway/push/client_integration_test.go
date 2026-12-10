//go:build integration

package push_test

import (
	"context"
	"errors"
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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/oant25/go_course/internal/gateway/push"
	pushv1 "github.com/oant25/go_course/internal/generated/push/v1"
)

type stubService struct {
	pushv1.UnimplementedPushServiceServer
	send func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (s stubService) SendPush(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return s.send(ctx, req)
}

func startServer(t *testing.T, service stubService) string {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pushv1.RegisterPushServiceServer(server, service)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Error(err)
		}
	})
	return listener.Addr().String()
}

func newClient(t *testing.T, addr string, tracer trace.TracerProvider, meter metric.Meter) *push.Client {
	t.Helper()
	client, err := push.New(addr, time.Second, tracer, meter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

type receivedCall struct {
	request     *pushv1.SendPushRequest
	remoteAddr  string
	traceparent string
	clientTag   string
}

func TestRequestPosition(t *testing.T) {
	seen := make(chan receivedCall, 2)
	addr := startServer(t, stubService{send: func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		remote, _ := peer.FromContext(ctx)
		calls := metadata.ValueFromIncomingContext(ctx, "traceparent")
		if remote == nil || len(calls) != 1 {
			return nil, status.Error(codes.Internal, "отсутствует контекст вызова")
		}
		seen <- receivedCall{
			request: req, remoteAddr: remote.Addr.String(), traceparent: calls[0],
			clientTag: strings.Join(metadata.ValueFromIncomingContext(ctx, "x-test-client"), ","),
		}
		return &pushv1.SendPushResponse{MessageId: uuid.NewString()}, nil
	}})
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() {
		if err := tracer.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})

	client := newClient(t, addr, tracer, metricnoop.NewMeterProvider().Meter("test"))
	ctx, parent := tracer.Tracer("test").Start(t.Context(), "positions.request")
	defer parent.End()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-test-client", "yes", "traceparent", "old")
	driverID, tripID := uuid.New(), uuid.New()
	for range 2 {
		if err := client.RequestPosition(ctx, driverID, tripID); err != nil {
			t.Fatal(err)
		}
	}
	first, second := <-seen, <-seen
	if first.remoteAddr != second.remoteAddr {
		t.Fatalf("вызовы использовали разные соединения: %s и %s", first.remoteAddr, second.remoteAddr)
	}
	if first.request.GetRequestId() == second.request.GetRequestId() {
		t.Fatal("у двух команд один request_id")
	}
	calls := []receivedCall{first, second}
	completed := spans.Ended()
	if len(completed) != len(calls) {
		t.Fatalf("получено %d клиентских спанов, ожидается %d", len(completed), len(calls))
	}
	for i, call := range calls {
		checkRequest(t, call, driverID, tripID, parent.SpanContext(), completed[i])
	}
}

func checkRequest(t *testing.T, call receivedCall, driverID, tripID uuid.UUID, parent trace.SpanContext, span sdktrace.ReadOnlySpan) {
	t.Helper()
	req := call.request
	if id, err := uuid.Parse(req.GetRequestId()); err != nil || id == uuid.Nil {
		t.Fatalf("некорректный request_id: %q", req.GetRequestId())
	}
	if req.GetRecipientId() != driverID.String() || req.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || req.GetData()["trip_id"] != tripID.String() {
		t.Fatalf("некорректная команда: %v", req)
	}
	if span.SpanKind() != trace.SpanKindClient || !span.Parent().Equal(parent) {
		t.Fatalf("клиентский спан не связан с родителем: %v", span.Parent())
	}
	wantTraceparent := "00-" + parent.TraceID().String() + "-" + span.SpanContext().SpanID().String() + "-01"
	if call.traceparent != wantTraceparent || call.clientTag != "yes" {
		t.Fatalf("некорректные метаданные: traceparent=%q, x-test-client=%q", call.traceparent, call.clientTag)
	}
}

func TestRequestPositionStatusMetrics(t *testing.T) {
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			const privateDetail = "внутренние данные заглушки Push Service"
			addr := startServer(t, stubService{send: func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				return nil, status.Error(code, privateDetail)
			}})
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.WithoutCancel(t.Context())); err != nil {
					t.Error(err)
				}
			})
			client := newClient(t, addr, tracenoop.NewTracerProvider(), provider.Meter("test"))
			err := client.RequestPosition(t.Context(), uuid.New(), uuid.New())
			if status.Code(err) != code || strings.Contains(err.Error(), privateDetail) || status.Code(errors.Unwrap(err)) != code {
				t.Fatalf("некорректная ошибка вызова: %v", err)
			}
			checkDuration(t, reader, code)
		})
	}
}

func checkDuration(t *testing.T, reader *sdkmetric.ManualReader, code codes.Code) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.ScopeMetrics) != 1 || len(data.ScopeMetrics[0].Metrics) != 1 {
		t.Fatalf("ожидалась метрика длительности gRPC, получено %+v", data)
	}
	measure := data.ScopeMetrics[0].Metrics[0]
	histogram, ok := measure.Data.(metricdata.Histogram[float64])
	if measure.Name != "rpc.client.duration" || measure.Unit != "s" || !ok || len(histogram.DataPoints) != 1 {
		t.Fatalf("некорректная метрика длительности gRPC: %+v", measure)
	}
	point := histogram.DataPoints[0]
	method, methodOK := point.Attributes.Value("rpc.method")
	result, resultOK := point.Attributes.Value("rpc.grpc.status_code")
	if point.Count != 1 || !methodOK || method.AsString() != "SendPush" || !resultOK || result.AsInt64() != int64(code) {
		t.Fatalf("некорректное измерение длительности: %+v", point)
	}
}

func TestRequestPositionDeadline(t *testing.T) {
	seen := make(chan bool, 1)
	addr := startServer(t, stubService{send: func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		_, hasDeadline := ctx.Deadline()
		seen <- hasDeadline
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	}})
	client := newClient(t, addr, tracenoop.NewTracerProvider(), metricnoop.NewMeterProvider().Meter("test"))
	err := client.RequestPosition(t.Context(), uuid.New(), uuid.New())
	if status.Code(err) != codes.DeadlineExceeded || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ожидалось истечение дедлайна gRPC, получено %v", err)
	}
	select {
	case hasDeadline := <-seen:
		if !hasDeadline {
			t.Fatal("дедлайн не дошёл до сервера")
		}
	default:
		t.Fatal("вызов не дошёл до тестового сервера")
	}
}

func TestCancelledRequestPosition(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := newClient(t, "127.0.0.1:1", tracenoop.NewTracerProvider(), metricnoop.NewMeterProvider().Meter("test"))
	err := client.RequestPosition(ctx, uuid.New(), uuid.New())
	if status.Code(err) != codes.Canceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидалась отмена вызова gRPC, получено %v", err)
	}
}
