package activity

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=activity

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type positionCreator interface {
	Create(context.Context, model.TripPosition) (*model.TripPosition, error)
}

type tripFinisher interface {
	FinishTrip(context.Context, uuid.UUID) (*model.Trip, error)
}

type tripGetter interface {
	GetTrip(context.Context, uuid.UUID) (*model.Trip, error)
}

type completedPublisher interface {
	PublishCompleted(context.Context, model.Trip)
}
