package get

import (
	"context"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
)

func Handle(ctx context.Context, svc service, request *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	id, err := transport.ParseID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	value, err := svc.GetTrip(ctx, id)
	if err != nil {
		return nil, transport.StatusError(err)
	}
	return transport.Trip(value), nil
}
