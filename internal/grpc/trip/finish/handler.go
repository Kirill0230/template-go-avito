package finish

import (
	"context"

	"github.com/google/uuid"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

type Service interface {
	FinishTrip(context.Context, uuid.UUID) (*model.Trip, error)
}

func Handle(ctx context.Context, svc Service, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := transport.ParseID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	value, err := svc.FinishTrip(ctx, id)
	if err != nil {
		return nil, transport.StatusError(err)
	}
	return transport.Trip(value), nil
}
