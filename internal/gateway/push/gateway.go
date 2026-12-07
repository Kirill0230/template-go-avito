package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/Kirill0230/template-go-avito/internal/generated/push/v1"
	"github.com/Kirill0230/template-go-avito/internal/infra/rpc"
	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
)

type Gateway struct {
	conn     *grpc.ClientConn
	client   pushv1.PushServiceClient
	timeout  time.Duration
	duration rpc.Duration
	logger   *slog.Logger
}

func NewGateway(address string, timeout time.Duration, duration rpc.Duration, logger *slog.Logger) (*Gateway, error) {
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{
		conn: conn, client: pushv1.NewPushServiceClient(conn),
		timeout: timeout, duration: duration, logger: logger,
	}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	const method = pushv1.PushService_SendPush_FullMethodName
	ctx, span := otel.Tracer("tripgo/push").Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	otel.GetTextMapPropagator().Inject(ctx, rpc.MetadataCarrier(md))
	ctx = metadata.NewOutgoingContext(ctx, md)
	start := time.Now()

	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID.String(),
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID.String()},
	})
	g.duration.Record(ctx, method, start, err)
	if err != nil {
		span.RecordError(err)
		telemetry.WithTrace(ctx, g.logger).ErrorContext(ctx, "push gRPC call failed", "grpc_code", status.Code(err).String(), "error", err)
		return fmt.Errorf("send position push: %w", err)
	}
	return nil
}

func (g *Gateway) Close() error {
	return g.conn.Close()
}
