package create

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type service interface {
	CreateTrip(context.Context, model.Trip, *uuid.UUID) (*model.Trip, bool, error)
}
