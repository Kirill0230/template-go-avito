package create

import (
	"context"

	"github.com/google/uuid"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

type Service interface {
	CreateTrip(context.Context, model.Trip, *uuid.UUID) (*model.Trip, bool, error)
}

func Handle(ctx context.Context, svc Service, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	input, key, err := FromRequest(request)
	if err != nil {
		return nil, err
	}
	value, _, err := svc.CreateTrip(ctx, input, key)
	if err != nil {
		return nil, transport.StatusError(err)
	}
	return transport.Trip(value), nil
}

func FromRequest(request *tripv1.CreateTripRequest) (model.Trip, *uuid.UUID, error) {
	var value model.Trip
	var err error
	if value.UserId, err = transport.ParseID(request.GetUserId(), "user_id"); err != nil {
		return value, nil, err
	}
	if value.DriverId, err = transport.ParseID(request.GetDriverId(), "driver_id"); err != nil {
		return value, nil, err
	}
	if value.StartPoint, err = transport.ParsePoint(request.GetStartPoint()); err != nil {
		return value, nil, err
	}
	if value.EndPoint, err = transport.ParsePoint(request.GetEndPoint()); err != nil {
		return value, nil, err
	}
	value.Price = request.GetPrice()
	if request.GetIdempotencyKey() == "" {
		return value, nil, nil
	}
	key, err := transport.ParseID(request.GetIdempotencyKey(), "idempotency_key")
	return value, &key, err
}
