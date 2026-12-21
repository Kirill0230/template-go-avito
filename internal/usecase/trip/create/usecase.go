package create

import (
	"context"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/Kirill0230/template-go-avito/internal/domain/trip"
	"github.com/Kirill0230/template-go-avito/internal/model"
	tripmapper "github.com/Kirill0230/template-go-avito/internal/usecase/trip"
)

type Service struct {
	tripRepo              tripRepository
	tripStatusHistoryRepo tripStatusHistoryRepository
	idempotencyRepo       idempotencyKeyRepository
	tx                    txManager
	metrics               tripMetrics
	invalidate            func(context.Context, uuid.UUID)
}

func NewService(
	tripRepo tripRepository,
	tripStatusHistoryRepo tripStatusHistoryRepository,
	idempotencyRepo idempotencyKeyRepository,
	tx txManager,
	metrics tripMetrics,
) *Service {
	return &Service{
		tripRepo:              tripRepo,
		tripStatusHistoryRepo: tripStatusHistoryRepo,
		idempotencyRepo:       idempotencyRepo,
		tx:                    tx,
		metrics:               metrics,
	}
}

func (s *Service) SetInvalidator(invalidate func(context.Context, uuid.UUID)) {
	s.invalidate = invalidate
}

func (s *Service) created(ctx context.Context, id uuid.UUID) {
	if s.invalidate != nil {
		s.invalidate(ctx, id)
	}
	s.metrics.TripCreated(ctx)
}

func (s *Service) CreateTrip(ctx context.Context, modelTrip model.Trip, idempotencyKey *uuid.UUID) (*model.Trip, bool, error) {
	result, created, err := s.createTrip(ctx, modelTrip, idempotencyKey)
	if err == nil && created {
		s.created(ctx, result.Id)
	}
	return result, created, err
}

func (s *Service) createTrip(ctx context.Context, modelTrip model.Trip, idempotencyKey *uuid.UUID) (*model.Trip, bool, error) {
	newTripID := uuid.New()
	now := time.Now()

	newTrip, err := domaintrip.CreateTrip(
		newTripID,
		modelTrip.UserId,
		modelTrip.DriverId,
		modelTrip.Price,
		domaintrip.Point{
			Latitude:  modelTrip.StartPoint.Latitude,
			Longitude: modelTrip.StartPoint.Longitude,
		},
		domaintrip.Point{
			Latitude:  modelTrip.EndPoint.Latitude,
			Longitude: modelTrip.EndPoint.Longitude,
		},
		now,
	)
	if err != nil {
		return nil, false, err
	}

	mappedTrip := tripmapper.DomainToModel(newTrip)
	resultTrip := &mappedTrip
	created := true

	err = s.tx.Do(ctx, func(ctx context.Context) error {
		if idempotencyKey != nil {
			claimed, err := s.idempotencyRepo.Claim(ctx, *idempotencyKey, newTripID)
			if err != nil {
				return err
			}
			if !claimed {
				tripID, err := s.idempotencyRepo.Get(ctx, *idempotencyKey)
				if err != nil {
					return err
				}
				existing, err := s.tripRepo.Get(ctx, tripID)
				if err != nil {
					return err
				}

				alreadyTrip, err := tripmapper.ModelToDomain(*existing)
				if err != nil {
					return err
				}

				if !alreadyTrip.SameRequest(newTrip) {
					return domaintrip.ErrIdempotencyConflict
				}

				mappedTrip := tripmapper.DomainToModel(alreadyTrip)
				resultTrip = &mappedTrip

				created = false
				return nil
			}
		}

		err := s.tripRepo.Save(ctx, mappedTrip)
		if err != nil {
			return err
		}

		resultTrip = &mappedTrip

		return s.tripStatusHistoryRepo.Add(ctx, newTrip.Id(), "", model.Active, now)
	})
	if err != nil {
		return nil, false, err
	}

	return resultTrip, created, nil
}
