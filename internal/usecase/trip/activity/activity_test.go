package activity

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

func TestSubscriptions(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctrl := gomock.NewController(t)
	creator, finisher := NewMockpositionCreator(ctrl), NewMocktripFinisher(ctrl)
	getter, publisher := NewMocktripGetter(ctrl), NewMockcompletedPublisher(ctrl)
	service := New(creator, finisher, getter, publisher)
	id := uuid.New()
	getter.EXPECT().GetTrip(gomock.Any(), id).Return(&model.Trip{Id: id, Status: model.Active}, nil).Times(2)
	creator.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, position model.TripPosition) (*model.TripPosition, error) {
			return &position, nil
		},
	).Times(positionBuffer + 1)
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
	completed := model.Trip{Id: id, Status: model.Completed}
	finisher.EXPECT().FinishTrip(gomock.Any(), id).Return(&completed, nil)
	publisher.EXPECT().PublishCompleted(gomock.Any(), completed)
	if _, err := service.FinishTrip(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	assertClosed(t, fast.Positions())
	getter.EXPECT().GetTrip(gomock.Any(), id).Return(&completed, nil)
	assertClosed(t, subscribe(t, service, id).Positions())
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
