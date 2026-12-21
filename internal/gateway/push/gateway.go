package push

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/Kirill0230/template-go-avito/internal/generated/push/v1"
	"github.com/Kirill0230/template-go-avito/internal/infra/resilience"
	"github.com/Kirill0230/template-go-avito/internal/infra/rpc"
)

type Gateway struct {
	conn      *grpc.ClientConn
	client    pushv1.PushServiceClient
	timeout   time.Duration
	duration  rpc.Duration
	retry     resilience.Retry
	bucket    *resilience.Bucket
	decisions metric.Int64Counter
}

func NewGateway(address string, timeout time.Duration, duration rpc.Duration) (*Gateway, error) {
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{
		conn: conn, client: pushv1.NewPushServiceClient(conn),
		timeout: timeout, duration: duration,
	}, nil
}

func (g *Gateway) ConfigureResilience(policy resilience.Policy, rps float64, burst int, meter metric.Meter) error {
	decisions, err := meter.Int64Counter("tripgo.ratelimit.decisions")
	if err != nil {
		return err
	}
	g.retry = resilience.NewRetry(policy)
	g.bucket = resilience.NewBucket(rps, burst, time.Now)
	g.decisions = decisions
	return nil
}

var ErrRateLimited = errors.New("push rate limit exceeded")

func (g *Gateway) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	request := &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID.String(),
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID.String()},
	}
	var after *time.Duration
	err := g.retry.Do(ctx, func(err error) resilience.Decision {
		switch status.Code(err) {
		case codes.ResourceExhausted:
			return resilience.Decision{Retry: true, After: after}
		case codes.Unavailable, codes.DeadlineExceeded, codes.Internal:
			return resilience.Decision{Retry: true}
		default:
			return resilience.Decision{}
		}
	}, func(ctx context.Context) error {
		if g.bucket != nil {
			if !g.bucket.Allow() {
				g.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "rejected")))
				return ErrRateLimited
			}
			g.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "allowed")))
		}
		var err error
		after, err = g.send(ctx, request)
		return err
	})
	if err != nil {
		return fmt.Errorf("send position push: %w", err)
	}
	return nil
}

func (g *Gateway) send(ctx context.Context, request *pushv1.SendPushRequest) (*time.Duration, error) {
	const method = pushv1.PushService_SendPush_FullMethodName
	ctx, span := otel.Tracer("tripgo/push").Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	otel.GetTextMapPropagator().Inject(ctx, rpc.MetadataCarrier(md))
	ctx = metadata.NewOutgoingContext(ctx, md)

	var headers, trailers metadata.MD
	start := time.Now()
	_, err := g.client.SendPush(ctx, request, grpc.Header(&headers), grpc.Trailer(&trailers))
	g.duration.Record(ctx, method, start, err)
	if err != nil {
		span.RecordError(err)
	}
	if status.Code(err) == codes.ResourceExhausted {
		for _, fields := range []metadata.MD{headers, trailers} {
			for _, value := range fields.Get("retry-after") {
				if delay, ok := retryAfter(value, time.Now()); ok {
					return &delay, err
				}
			}
		}
	}
	return nil, err
}

func retryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		const maxDuration = time.Duration(1<<63 - 1)
		return time.Duration(min(seconds, uint64(maxDuration/time.Second))) * time.Second, true
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	return max(0, date.Sub(now)), true
}

func (g *Gateway) Close() error {
	return g.conn.Close()
}
