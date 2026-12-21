package addposition

import (
	"context"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type service interface {
	Create(context.Context, model.TripPosition) (*model.TripPosition, error)
}
