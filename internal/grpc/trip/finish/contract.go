package finish

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type service interface {
	FinishTrip(context.Context, uuid.UUID) (*model.Trip, error)
}
