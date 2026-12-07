package watchpositions_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/watchpositions"
	"github.com/Kirill0230/template-go-avito/internal/model"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
)

type backend struct{}

func (backend) Create(_ context.Context, position model.TripPosition) (*model.TripPosition, error) {
	return &position, nil
}

func (backend) GetTrip(_ context.Context, id uuid.UUID) (*model.Trip, error) {
	return &model.Trip{Id: id, Status: model.Active}, nil
}

func (backend) FinishTrip(_ context.Context, id uuid.UUID) (*model.Trip, error) {
	return &model.Trip{Id: id, Status: model.Completed}, nil
}

func (backend) PublishCompleted(context.Context, model.Trip) {}

type observableActivity struct {
	*activity.Service
	ready chan struct{}
}

func (a observableActivity) Subscribe(ctx context.Context, id uuid.UUID) (*activity.Subscription, func(), error) {
	sub, unsubscribe, err := a.Service.Subscribe(ctx, id)
	close(a.ready)
	return sub, unsubscribe, err
}

type stream struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan *tripv1.Position
}

func (s stream) Context() context.Context { return s.ctx }

func (s stream) Send(position *tripv1.Position) error {
	select {
	case s.sent <- position:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func watch(t *testing.T, shutdown context.Context) (observableActivity, uuid.UUID, context.CancelFunc, <-chan *tripv1.Position, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	id := uuid.New()
	s := stream{ctx: ctx, sent: make(chan *tripv1.Position)}
	b := backend{}
	act := observableActivity{Service: activity.New(b, b, b, b), ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		err := watchpositions.Handle(shutdown, act, &tripv1.WatchTripPositionsRequest{TripId: id.String()}, s)
		cancel() // gRPC closes the per-RPC context when its handler returns.
		done <- err
	}()
	await(t, act.ready)
	return act, id, cancel, s.sent, done
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not make progress")
		var zero T
		return zero
	}
}

func TestWatchSendsPositionAndClosesOnFinish(t *testing.T) {
	defer goleak.VerifyNone(t)
	act, id, _, sent, done := watch(t, t.Context())
	if _, err := act.Create(t.Context(), model.TripPosition{ID: 1, TripID: id}); err != nil {
		t.Fatal(err)
	}
	if got := await(t, sent); got.GetId() != 1 || got.GetTripId() != id.String() {
		t.Fatalf("unexpected position: %v", got)
	}
	if _, err := act.FinishTrip(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestWatchClosesForSlowClient(t *testing.T) {
	defer goleak.VerifyNone(t)
	act, id, _, _, done := watch(t, t.Context())
	for range 64 {
		if _, err := act.Create(t.Context(), model.TripPosition{TripID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := await(t, done); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("got %v, want RESOURCE_EXHAUSTED", err)
	}
}

func TestWatchStopsOnCancellation(t *testing.T) {
	defer goleak.VerifyNone(t)
	t.Run("client", func(t *testing.T) {
		_, _, cancel, _, done := watch(t, t.Context())
		cancel()
		if err := await(t, done); status.Code(err) != codes.Canceled {
			t.Fatalf("got %v, want CANCELED", err)
		}
	})
	t.Run("shutdown", func(t *testing.T) {
		shutdown, stop := context.WithCancel(t.Context())
		defer stop()
		_, _, _, _, done := watch(t, shutdown)
		stop()
		if err := await(t, done); status.Code(err) != codes.Unavailable {
			t.Fatalf("got %v, want UNAVAILABLE", err)
		}
	})
}
