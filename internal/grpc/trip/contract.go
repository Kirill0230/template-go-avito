package trip

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=trip

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
)

type tripCreator interface {
	CreateTrip(context.Context, model.Trip, *uuid.UUID) (*model.Trip, bool, error)
}

type tripGetter interface {
	GetTrip(context.Context, uuid.UUID) (*model.Trip, error)
}

type positionLister interface {
	List(context.Context, uuid.UUID) ([]model.TripPosition, error)
}

type tripActivity interface {
	FinishTrip(context.Context, uuid.UUID) (*model.Trip, error)
	Create(context.Context, model.TripPosition) (*model.TripPosition, error)
	Subscribe(context.Context, uuid.UUID) (*activity.Subscription, func(), error)
}
