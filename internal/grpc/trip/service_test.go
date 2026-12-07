package trip

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/Kirill0230/template-go-avito/internal/domain/trip"
	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/addposition"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/create"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/transport"
	"github.com/Kirill0230/template-go-avito/internal/model"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
)

type tripStub struct {
	value model.Trip
	err   error
}

func (s tripStub) CreateTrip(context.Context, model.Trip, *uuid.UUID) (*model.Trip, bool, error) {
	return &s.value, true, s.err
}

func (s tripStub) GetTrip(context.Context, uuid.UUID) (*model.Trip, error) {
	return &s.value, s.err
}

func (s tripStub) FinishTrip(context.Context, uuid.UUID) (*model.Trip, error) {
	return &s.value, s.err
}

func (s tripStub) Create(_ context.Context, position model.TripPosition) (*model.TripPosition, error) {
	return &position, s.err
}

func (s tripStub) List(context.Context, uuid.UUID) ([]model.TripPosition, error) {
	return []model.TripPosition{{TripID: s.value.Id}}, s.err
}

func (tripStub) Subscribe(context.Context, uuid.UUID) (*activity.Subscription, func(), error) {
	panic("unexpected Subscribe")
}

func TestUnaryMethods(t *testing.T) {
	id := uuid.New()
	create := &tripv1.CreateTripRequest{
		UserId: uuid.NewString(), DriverId: uuid.NewString(), Price: 100,
		StartPoint: &tripv1.Coordinates{}, EndPoint: &tripv1.Coordinates{},
	}
	add := &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{}, RecordedAt: timestamppb.Now()}
	methods := map[string]func(*Service) (any, error){
		"CreateTrip": func(s *Service) (any, error) { return s.CreateTrip(t.Context(), create) },
		"GetTrip": func(s *Service) (any, error) {
			return s.GetTrip(t.Context(), &tripv1.GetTripRequest{TripId: id.String()})
		},
		"FinishTrip": func(s *Service) (any, error) {
			return s.FinishTrip(t.Context(), &tripv1.FinishTripRequest{TripId: id.String()})
		},
		"AddPosition": func(s *Service) (any, error) { return s.AddPosition(t.Context(), add) },
		"ListPositions": func(s *Service) (any, error) {
			return s.ListPositions(t.Context(), &tripv1.ListPositionsRequest{TripId: id.String()})
		},
	}
	for name, call := range methods {
		for _, test := range []struct {
			code codes.Code
			err  error
		}{
			{codes.OK, nil},
			{codes.InvalidArgument, domain.ErrInvalidCoordinates},
			{codes.NotFound, domain.ErrTripNotFound},
			{codes.FailedPrecondition, domain.ErrTripCompleted},
			{codes.AlreadyExists, domain.ErrDriverBusy},
			{codes.Internal, errors.New("private database error")},
		} {
			t.Run(name+"/"+test.code.String(), func(t *testing.T) {
				stub := tripStub{value: model.Trip{Id: id, Status: model.Active}}
				if test.err != nil {
					stub.err = fmt.Errorf("wrapped: %w", test.err)
				}
				out, err := call(NewService(t.Context(), stub, stub, stub, stub))
				if status.Code(err) != test.code {
					t.Fatalf("got %v, want %s", err, test.code)
				}
				if test.code == codes.OK && out == nil {
					t.Fatal("empty result")
				}
				if test.code == codes.Internal && status.Convert(err).Message() != "internal server error" {
					t.Fatalf("internal error leaked: %v", err)
				}
			})
		}
	}
}

func TestProtoConversion(t *testing.T) {
	now := time.Now().UTC()
	zero := time.Time{}
	if transport.Trip(nil) != nil || transport.Position(nil) != nil || transport.Timestamp(nil) != nil || transport.Timestamp(&zero) != nil {
		t.Fatal("nil and unset output timestamps must remain absent")
	}
	if value, err := transport.ParseTime(nil); value != nil || err != nil {
		t.Fatalf("transport.ParseTime(nil) = %v, %v", value, err)
	}
	if value, err := transport.ParseTime(timestamppb.New(zero)); err != nil || !value.IsZero() {
		t.Fatalf("parse zero timestamp = %v, %v", value, err)
	}
	if _, err := transport.ParseTime(&timestamppb.Timestamp{Nanos: -1}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid timestamp: %v", err)
	}
	tripID := uuid.New()
	original := model.TripPosition{TripID: tripID, Coordinates: model.Point{Latitude: 1, Longitude: 2}, RecordedAt: now}
	wire := transport.Position(&original)
	converted, err := addposition.FromRequest(&tripv1.AddPositionRequest{
		TripId: wire.GetTripId(), Coordinates: wire.GetCoordinates(), RecordedAt: wire.GetRecordedAt(),
	})
	if err != nil || converted.TripID != original.TripID || converted.Coordinates != original.Coordinates || !converted.RecordedAt.Equal(now) {
		t.Fatalf("position round trip = %+v, %v", converted, err)
	}
	if _, err := addposition.FromRequest(nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil position request: %v", err)
	}
}

func TestCreateConversion(t *testing.T) {
	user, driver, key := uuid.New(), uuid.New(), uuid.New()
	zero := time.Time{}
	original := model.Trip{
		UserId: user, DriverId: driver, Price: 900, Status: model.Completed,
		StartPoint: model.Point{Latitude: 59, Longitude: 30},
		EndPoint:   model.Point{Latitude: 60, Longitude: 31},
		StartedAt:  &zero,
	}
	wire := transport.Trip(&original)
	converted, gotKey, err := create.FromRequest(&tripv1.CreateTripRequest{
		UserId: wire.GetUserId(), DriverId: wire.GetDriverId(), Price: wire.GetPrice(),
		StartPoint: wire.GetStartPoint(), EndPoint: wire.GetEndPoint(), IdempotencyKey: key.String(),
	})
	if err != nil || *gotKey != key || converted.UserId != user || converted.DriverId != driver ||
		converted.Price != original.Price || converted.StartPoint != original.StartPoint || converted.EndPoint != original.EndPoint {
		t.Fatalf("create conversion = %+v, key %v, error %v", converted, gotKey, err)
	}
	if wire.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED || wire.GetStartedAt() != nil {
		t.Fatalf("completed trip conversion: %v", wire)
	}
	if _, _, err := create.FromRequest(nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil create request: %v", err)
	}
}
