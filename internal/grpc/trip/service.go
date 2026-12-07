package trip

import (
	"context"

	tripv1 "github.com/Kirill0230/template-go-avito/internal/generated/trip/v1"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/addposition"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/create"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/finish"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/get"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/listpositions"
	"github.com/Kirill0230/template-go-avito/internal/grpc/trip/watchpositions"
)

type tripActivity interface {
	finish.Service
	addposition.Service
	watchpositions.Service
}

type Service struct {
	tripv1.UnimplementedTripServiceServer
	create   create.Service
	get      get.Service
	activity tripActivity
	list     listpositions.Service
	shutdown context.Context
}

func NewService(shutdown context.Context, create create.Service, get get.Service, current tripActivity, list listpositions.Service) *Service {
	return &Service{shutdown: shutdown, create: create, get: get, activity: current, list: list}
}

func (s *Service) CreateTrip(ctx context.Context, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return create.Handle(ctx, s.create, request)
}

func (s *Service) GetTrip(ctx context.Context, request *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return get.Handle(ctx, s.get, request)
}

func (s *Service) FinishTrip(ctx context.Context, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return finish.Handle(ctx, s.activity, request)
}

func (s *Service) AddPosition(ctx context.Context, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return addposition.Handle(ctx, s.activity, request)
}

func (s *Service) ListPositions(ctx context.Context, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return listpositions.Handle(ctx, s.list, request)
}

func (s *Service) WatchTripPositions(request *tripv1.WatchTripPositionsRequest, stream tripv1.TripService_WatchTripPositionsServer) error {
	return watchpositions.Handle(s.shutdown, s.activity, request, stream)
}
