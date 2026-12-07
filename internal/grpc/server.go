package grpcserver

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/infra/rpc"
	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
)

func New(service tripv1.TripServiceServer, logger *slog.Logger, duration rpc.Duration) (*grpc.Server, *health.Server) {
	m := middleware{logger: logger, duration: duration}
	server := grpc.NewServer(
		grpc.ChainUnaryInterceptor(m.unary),
		grpc.ChainStreamInterceptor(m.stream),
	)
	tripv1.RegisterTripServiceServer(server, service)
	healthServer := health.NewServer()
	healthServer.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, healthServer)
	reflection.Register(server)
	return server, healthServer
}

type middleware struct {
	logger   *slog.Logger
	duration rpc.Duration
}

func (m middleware) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	return m.invoke(ctx, info.FullMethod, func(ctx context.Context) (any, error) {
		return next(ctx, req)
	})
}

func (m middleware) stream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	_, err := m.invoke(stream.Context(), info.FullMethod, func(ctx context.Context) (any, error) {
		return nil, next(srv, contextStream{ServerStream: stream, ctx: ctx})
	})
	return err
}

type contextStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s contextStream) Context() context.Context { return s.ctx }

func (m middleware) invoke(ctx context.Context, method string, next func(context.Context) (any, error)) (response any, err error) {
	start := time.Now()
	md, _ := metadata.FromIncomingContext(ctx)
	ctx = otel.GetTextMapPropagator().Extract(ctx, rpc.MetadataCarrier(md))
	ctx, span := otel.Tracer("tripgo/grpc").Start(ctx, method, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	logger := telemetry.WithTrace(ctx, m.logger)
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.ErrorContext(ctx, "panic in gRPC handler", "method", method, "panic", recovered, "stack", string(debug.Stack()))
			err = status.Error(codes.Internal, "internal server error")
		} else if status.Code(err) == codes.Internal {
			logger.ErrorContext(ctx, "gRPC handler failed", "method", method, "error", err)
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, status.Code(err).String())
		}
		m.duration.Record(ctx, method, start, err)
		logger.InfoContext(ctx, "gRPC request", "method", method, "grpc_code", status.Code(err).String(), "duration", time.Since(start))
	}()
	return next(ctx)
}
