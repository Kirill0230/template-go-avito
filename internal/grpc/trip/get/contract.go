package get

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type service interface {
	GetTrip(context.Context, uuid.UUID) (*model.Trip, error)
}
