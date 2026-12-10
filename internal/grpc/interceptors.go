package grpcserver

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/grpc/grpcerror"
)

const (
	rpcMethod     = "rpc.method"
	rpcStatusCode = "rpc.grpc.status_code"
)

func traceRequests(tracer trace.Tracer) grpc.UnaryServerInterceptor {
	propagator := propagation.TraceContext{}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		carrier := propagation.MapCarrier{}
		for _, field := range propagator.Fields() {
			if values := md.Get(field); len(values) != 0 {
				carrier.Set(field, values[0])
			}
		}
		ctx = propagator.Extract(ctx, carrier)
		ctx, span := tracer.Start(ctx, strings.TrimPrefix(info.FullMethod, "/"), trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String(rpcMethod, info.FullMethod)))
		defer span.End()
		response, err := next(ctx, req)
		code := status.Code(err)
		span.SetAttributes(attribute.Int(rpcStatusCode, int(code)))
		if err != nil {
			span.SetStatus(otelcodes.Error, code.String())
		}
		return response, err
	}
}

func measureRequests(duration metric.Float64Histogram) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		response, err := next(ctx, req)
		duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
			attribute.String(rpcMethod, info.FullMethod),
			attribute.Int(rpcStatusCode, int(status.Code(err))),
		))
		return response, err
	}
}

func logRequests(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		response, err := next(ctx, req)
		mapped := grpcerror.Status(err)
		code := status.Code(mapped)
		level := slog.LevelInfo
		attrs := []slog.Attr{
			slog.String(rpcMethod, info.FullMethod),
			slog.Int(rpcStatusCode, int(code)),
			slog.Float64("duration_ms", float64(time.Since(started))/float64(time.Millisecond)),
		}
		if code == codes.Internal {
			level = slog.LevelError
			attrs = append(attrs, diagnostic.Attributes(err)...)
		}
		var panicErr *handlerPanic
		if errors.As(err, &panicErr) {
			attrs = append(attrs, slog.String("stack", string(panicErr.stack)))
		}
		logger.LogAttrs(ctx, level, "Обработан запрос gRPC", attrs...)
		return response, mapped
	}
}

type handlerPanic struct{ stack []byte }

func (*handlerPanic) Error() string { return "паника в обработчике gRPC" }

func recoverRequest(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (response any, err error) {
	defer func() {
		if recover() != nil {
			response, err = nil, &handlerPanic{stack: debug.Stack()}
		}
	}()
	return next(ctx, req)
}
