package addposition

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

type Service interface {
	Create(context.Context, model.TripPosition) (*model.TripPosition, error)
}

func Handle(ctx context.Context, svc Service, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	input, err := FromRequest(request)
	if err != nil {
		return nil, err
	}
	value, err := svc.Create(ctx, input)
	if err != nil {
		return nil, transport.StatusError(err)
	}
	return transport.Position(value), nil
}

func FromRequest(request *tripv1.AddPositionRequest) (model.TripPosition, error) {
	id, err := transport.ParseID(request.GetTripId(), "trip_id")
	if err != nil {
		return model.TripPosition{}, err
	}
	point, err := transport.ParsePoint(request.GetCoordinates())
	if err != nil {
		return model.TripPosition{}, err
	}
	t, err := transport.ParseTime(request.GetRecordedAt())
	if err != nil {
		return model.TripPosition{}, err
	}
	if t == nil || t.IsZero() {
		return model.TripPosition{}, status.Error(codes.InvalidArgument, "recorded_at is required")
	}
	return model.TripPosition{TripID: id, Coordinates: point, RecordedAt: *t}, nil
}
