package push

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/oant25/go_course/internal/generated/push/v1"
)

type Client struct {
	conn     *grpc.ClientConn
	push     pushv1.PushServiceClient
	timeout  time.Duration
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

type rpcError struct {
	code  codes.Code
	cause error
}

func (e *rpcError) Error() string { return fmt.Sprintf("Push Service вернул код %s", e.code) }
func (e *rpcError) Unwrap() error { return e.cause }

func (e *rpcError) GRPCStatus() *status.Status {
	return status.New(e.code, e.Error())
}

func (e *rpcError) Is(target error) bool {
	return e.code == codes.Canceled && target == context.Canceled ||
		e.code == codes.DeadlineExceeded && target == context.DeadlineExceeded
}

func New(addr string, timeout time.Duration, traces trace.TracerProvider, meter metric.Meter) (*Client, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10))
	if err != nil {
		return nil, fmt.Errorf("создание метрики вызовов Push Service: %w", err)
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		return nil, fmt.Errorf("создание gRPC-клиента Push Service: %w", err)
	}
	return &Client{
		conn: conn, push: pushv1.NewPushServiceClient(conn), timeout: timeout,
		tracer: traces.Tracer("tripgo.push"), duration: duration,
	}, nil
}

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("создание идентификатора команды: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	method := attribute.String("rpc.method", "SendPush")
	ctx, span := c.tracer.Start(ctx, strings.TrimPrefix(pushv1.PushService_SendPush_FullMethodName, "/"),
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(method, attribute.String("rpc.system", "grpc"),
			attribute.String("rpc.service", pushv1.PushService_ServiceDesc.ServiceName)),
	)
	defer span.End()

	start := time.Now()
	_, err = c.push.SendPush(withTraceMetadata(ctx), &pushv1.SendPushRequest{
		RequestId: id.String(), RecipientId: driverID.String(), Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": tripID.String()},
	})
	code := status.Code(err)
	codeAttr := attribute.Int("rpc.grpc.status_code", int(code))
	c.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(method, codeAttr))
	span.SetAttributes(codeAttr)
	if err != nil {
		span.SetStatus(otelcodes.Error, code.String())
		return &rpcError{code: code, cause: err}
	}
	return nil
}

func withTraceMetadata(ctx context.Context) context.Context {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = make(metadata.MD, len(carrier))
	}
	for key, value := range carrier {
		md.Set(key, value)
	}
	return metadata.NewOutgoingContext(ctx, md)
}

func (c *Client) Close() error { return c.conn.Close() }
