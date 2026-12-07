package tripcommands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

var (
	ErrInvalidJSON    = errors.New("invalid JSON")
	ErrInvalidCommand = errors.New("invalid command")
)

type tripCreator interface {
	CreateFromCommand(context.Context, uuid.UUID, model.Trip) (bool, error)
}

type Handler struct {
	trips tripCreator
}

func New(trips tripCreator) *Handler {
	return &Handler{trips: trips}
}

type point struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func (p *point) valid() bool {
	return p != nil && p.Latitude != nil && p.Longitude != nil
}

type createTripCommand struct {
	ID       uuid.UUID `json:"command_id"`
	DriverID uuid.UUID `json:"driver_id"`
	UserID   uuid.UUID `json:"user_id"`
	Price    *int64    `json:"price"`
	Start    *point    `json:"start_point"`
	End      *point    `json:"end_point"`
	IssuedAt time.Time `json:"issued_at"`
}

func (c createTripCommand) validate() error {
	switch {
	case c.ID == uuid.Nil || c.DriverID == uuid.Nil || c.UserID == uuid.Nil:
		return fmt.Errorf("%w: command_id, driver_id and user_id must be nonzero UUIDs", ErrInvalidCommand)
	case c.Price == nil || !c.Start.valid() || !c.End.valid():
		return fmt.Errorf("%w: price and both pairs of coordinates are required", ErrInvalidCommand)
	case c.IssuedAt.IsZero():
		return fmt.Errorf("%w: issued_at is required", ErrInvalidCommand)
	default:
		return nil
	}
}

func (h *Handler) Handle(ctx context.Context, payload []byte) (bool, error) {
	var command createTripCommand
	if err := json.Unmarshal(payload, &command); err != nil {
		return false, fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	if err := command.validate(); err != nil {
		return false, err
	}
	return h.trips.CreateFromCommand(ctx, command.ID, model.Trip{
		DriverId:   command.DriverID,
		UserId:     command.UserID,
		Price:      *command.Price,
		StartPoint: model.Point{Latitude: *command.Start.Latitude, Longitude: *command.Start.Longitude},
		EndPoint:   model.Point{Latitude: *command.End.Latitude, Longitude: *command.End.Longitude},
	})
}
