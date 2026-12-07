package listpositions

import (
	"context"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

type Service interface {
	List(context.Context, uuid.UUID) ([]model.TripPosition, error)
}

func Handle(ctx context.Context, svc Service, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := transport.ParseID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	from, to, err := positionRange(request)
	if err != nil {
		return nil, err
	}
	values, err := svc.List(ctx, id)
	if err != nil {
		return nil, transport.StatusError(err)
	}
	return &tripv1.ListPositionsResponse{
		Positions: filterPositions(values, from, to, int(request.GetLimit())),
	}, nil
}

func positionRange(request *tripv1.ListPositionsRequest) (*time.Time, *time.Time, error) {
	from, err := transport.ParseTime(request.GetFrom())
	if err != nil {
		return nil, nil, err
	}
	to, err := transport.ParseTime(request.GetTo())
	if err != nil {
		return nil, nil, err
	}
	if request.GetLimit() < 0 || (from != nil && to != nil && to.Before(*from)) {
		return nil, nil, status.Error(codes.InvalidArgument, "invalid position range or limit")
	}
	return from, to, nil
}

func filterPositions(values []model.TripPosition, from, to *time.Time, limit int) []*tripv1.Position {
	capacity := len(values)
	if limit > 0 {
		capacity = min(capacity, limit)
	}
	out := make([]*tripv1.Position, 0, capacity)
	for _, value := range values {
		if (from != nil && value.RecordedAt.Before(*from)) || (to != nil && value.RecordedAt.After(*to)) {
			continue
		}
		out = append(out, transport.Position(&value))
		if len(out) == limit {
			break
		}
	}
	return out
}
