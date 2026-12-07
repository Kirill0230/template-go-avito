package watchpositions

import (
	"context"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
)

type Service interface {
	Subscribe(context.Context, uuid.UUID) (*activity.Subscription, func(), error)
}

func Handle(shutdown context.Context, svc Service, request *tripv1.WatchTripPositionsRequest, stream tripv1.TripService_WatchTripPositionsServer) error {
	id, err := transport.ParseID(request.GetTripId(), "trip_id")
	if err != nil {
		return err
	}
	sub, unsubscribe, err := svc.Subscribe(stream.Context(), id)
	if err != nil {
		return transport.StatusError(err)
	}
	defer unsubscribe()

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()

	// Returning the RPC releases a Send blocked by HTTP/2 flow control.
	sendDone := make(chan error, 1)
	go func() { sendDone <- sendPositions(ctx, stream, sub.Positions()) }()
	select {
	case err := <-sendDone:
		select {
		case <-sub.Overflow():
			return slowSubscriber()
		default:
			return err
		}
	case <-sub.Overflow():
		return slowSubscriber()
	case <-sub.Finished():
		return drainStream(ctx, shutdown, sendDone)
	case <-shutdown.Done():
		return status.Error(codes.Unavailable, "service is shutting down")
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func drainStream(ctx, shutdown context.Context, sendDone <-chan error) error {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case err := <-sendDone:
		return err
	case <-timer.C:
		return slowSubscriber()
	case <-shutdown.Done():
		return status.Error(codes.Unavailable, "service is shutting down")
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func sendPositions(ctx context.Context, stream tripv1.TripService_WatchTripPositionsServer, positions <-chan model.TripPosition) error {
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case position, ok := <-positions:
			if !ok {
				return nil
			}
			if err := stream.Send(transport.Position(&position)); err != nil {
				return err
			}
		}
	}
}

func slowSubscriber() error {
	return status.Error(codes.ResourceExhausted, "subscriber position buffer is full")
}
