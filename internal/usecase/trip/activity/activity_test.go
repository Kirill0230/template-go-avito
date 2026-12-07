package activity

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/goleak"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type store struct {
	status    model.Status
	published int
}

func (*store) Create(_ context.Context, position model.TripPosition) (*model.TripPosition, error) {
	return &position, nil
}

func (s *store) FinishTrip(_ context.Context, id uuid.UUID) (*model.Trip, error) {
	s.status = model.Completed
	return &model.Trip{Id: id, Status: s.status}, nil
}

func (s *store) GetTrip(_ context.Context, id uuid.UUID) (*model.Trip, error) {
	return &model.Trip{Id: id, Status: s.status}, nil
}

func (s *store) PublishCompleted(context.Context, model.Trip) {
	s.published++
}

func TestSubscriptions(t *testing.T) {
	defer goleak.VerifyNone(t)
	backend := &store{status: model.Active}
	service := New(backend, backend, backend, backend)
	id := uuid.New()
	slow := subscribe(t, service, id)
	fast := subscribe(t, service, id)

	for index := range positionBuffer + 1 {
		position := model.TripPosition{ID: int64(index), TripID: id}
		if _, err := service.Create(t.Context(), position); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-fast.Positions():
			if got != position {
				t.Fatalf("got %+v, want %+v", got, position)
			}
		default:
			t.Fatal("fast subscriber missed a position")
		}
	}
	select {
	case <-slow.Overflow():
	default:
		t.Fatal("slow subscriber still registered")
	}
	if _, err := service.FinishTrip(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	assertClosed(t, fast.Positions())
	assertClosed(t, subscribe(t, service, id).Positions())
	if backend.published != 1 {
		t.Fatalf("published %d events", backend.published)
	}
}

func subscribe(t *testing.T, service *Service, id uuid.UUID) *Subscription {
	t.Helper()
	sub, unsubscribe, err := service.Subscribe(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)
	return sub
}

func assertClosed(t *testing.T, positions <-chan model.TripPosition) {
	t.Helper()
	select {
	case _, ok := <-positions:
		if ok {
			t.Fatal("unexpected position after finish")
		}
	default:
		t.Fatal("subscription still open")
	}
}
