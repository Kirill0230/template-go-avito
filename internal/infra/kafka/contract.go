package kafka

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

type recordProducer interface {
	ProduceSync(context.Context, ...*kgo.Record) kgo.ProduceResults
}

type commandHandler interface {
	Handle(context.Context, []byte) (bool, error)
}
