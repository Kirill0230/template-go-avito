package push_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Kirill0230/template-go-avito/internal/gateway/push"
	pushv1 "github.com/Kirill0230/template-go-avito/internal/generated/push/v1"
	"github.com/Kirill0230/template-go-avito/internal/infra/rpc"
)

type stub struct {
	pushv1.UnimplementedPushServiceServer
	send func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (s stub) SendPush(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return s.send(ctx, req)
}

func servePush(t *testing.T, implementation stub, timeout time.Duration) *push.Gateway {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pushv1.RegisterPushServiceServer(server, implementation)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { server.Stop(); <-done })
	duration, err := rpc.NewDuration(noop.NewMeterProvider().Meter("test"), "rpc.client.duration")
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := push.NewGateway(listener.Addr().String(), timeout, duration, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.Close() })
	return gateway
}

func TestGatewayRequestPosition(t *testing.T) {
	driverID, tripID := uuid.New(), uuid.New()
	requests := make(chan *pushv1.SendPushRequest, 2)
	gateway := servePush(t, stub{send: func(_ context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		requests <- req
		return &pushv1.SendPushResponse{}, nil
	}}, time.Second)

	for range 2 {
		if err := gateway.RequestPosition(t.Context(), driverID, tripID); err != nil {
			t.Fatal(err)
		}
		req := <-requests
		if _, err := uuid.Parse(req.GetRequestId()); err != nil {
			t.Errorf("invalid request ID: %v", err)
		}
		if req.GetRecipientId() != driverID.String() ||
			req.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || req.GetData()["trip_id"] != tripID.String() {
			t.Errorf("unexpected request: %v", req)
		}
	}
}

func TestGatewayDistinguishesStatuses(t *testing.T) {
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			gateway := servePush(t, stub{send: func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				if code == codes.DeadlineExceeded {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, status.Error(code, "test")
			}}, 200*time.Millisecond)
			err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
			if status.Code(err) != code {
				t.Fatalf("got %v, want %s", err, code)
			}
		})
	}
}
