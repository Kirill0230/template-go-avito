package watchpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
)

type service interface {
	Subscribe(context.Context, uuid.UUID) (*activity.Subscription, func(), error)
}
