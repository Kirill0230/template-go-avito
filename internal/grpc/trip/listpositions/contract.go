package listpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type service interface {
	List(context.Context, uuid.UUID) ([]model.TripPosition, error)
}
