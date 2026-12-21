package transport

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

func ParseID(value, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Errorf(codes.InvalidArgument, "%s must be a nonzero UUID", field)
	}
	return id, nil
}

func ParsePoint(point *tripv1.Coordinates) (model.Point, error) {
	if point == nil {
		return model.Point{}, status.Error(codes.InvalidArgument, "coordinates are required")
	}
	return model.Point{Latitude: point.GetLatitude(), Longitude: point.GetLongitude()}, nil
}

func toProtoPoint(point model.Point) *tripv1.Coordinates {
	return &tripv1.Coordinates{Latitude: point.Latitude, Longitude: point.Longitude}
}

func ParseTime(value *timestamppb.Timestamp) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	if err := value.CheckValid(); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid timestamp")
	}
	t := value.AsTime()
	return &t, nil
}

func Timestamp(value *time.Time) *timestamppb.Timestamp {
	if value == nil || value.IsZero() {
		return nil
	}
	return timestamppb.New(*value)
}

func Trip(value *model.Trip) *tripv1.Trip {
	if value == nil {
		return nil
	}
	tripStatus := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status {
	case model.Active:
		tripStatus = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case model.Completed:
		tripStatus = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &tripv1.Trip{
		Id: value.Id.String(), UserId: value.UserId.String(), DriverId: value.DriverId.String(),
		Price: value.Price, Status: tripStatus, StartPoint: toProtoPoint(value.StartPoint),
		EndPoint: toProtoPoint(value.EndPoint), StartedAt: Timestamp(value.StartedAt),
		FinishedAt: Timestamp(value.FinishedAt), LastPositionAt: Timestamp(value.LastPositionAt),
	}
}

func Position(value *model.TripPosition) *tripv1.Position {
	if value == nil {
		return nil
	}
	return &tripv1.Position{
		Id: value.ID, TripId: value.TripID.String(), Coordinates: toProtoPoint(value.Coordinates),
		RecordedAt: Timestamp(&value.RecordedAt),
	}
}
