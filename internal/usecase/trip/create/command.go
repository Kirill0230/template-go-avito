package create

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type processedCommands interface {
	AlreadyProcessed(context.Context, uuid.UUID) (bool, error)
	Save(context.Context, uuid.UUID, uuid.UUID) error
}

type CommandService struct {
	trips    *Service
	commands processedCommands
}

func NewCommandService(trips *Service, commands processedCommands) *CommandService {
	return &CommandService{trips: trips, commands: commands}
}

func (s *CommandService) CreateFromCommand(ctx context.Context, id uuid.UUID, input model.Trip) (bool, error) {
	var duplicate bool
	var tripID uuid.UUID
	err := s.trips.tx.Do(ctx, func(ctx context.Context) error {
		processed, err := s.commands.AlreadyProcessed(ctx, id)
		if err != nil {
			return err
		}
		if processed {
			duplicate = true
			return nil
		}
		t, _, err := s.trips.createTrip(ctx, input, nil)
		if err != nil {
			return err
		}
		tripID = t.Id
		return s.commands.Save(ctx, id, tripID)
	})
	if err != nil {
		return false, err
	}
	if !duplicate {
		s.trips.created(ctx, tripID)
	}
	return duplicate, nil
}
