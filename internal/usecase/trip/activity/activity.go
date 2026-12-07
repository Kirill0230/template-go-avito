package activity

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

const positionBuffer = 32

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

type Subscription struct {
	positions chan model.TripPosition
	overflow  chan struct{}
	finished  chan struct{}
}

func (s *Subscription) Positions() <-chan model.TripPosition { return s.positions }
func (s *Subscription) Finished() <-chan struct{}            { return s.finished }
func (s *Subscription) Overflow() <-chan struct{}            { return s.overflow }

type shard struct {
	mu   sync.Mutex
	subs map[uuid.UUID]map[*Subscription]struct{}
}

type Service struct {
	creator   positionCreator
	finisher  tripFinisher
	getter    tripGetter
	publisher completedPublisher
	shards    [64]shard
}

func New(creator positionCreator, finisher tripFinisher, getter tripGetter, publisher completedPublisher) *Service {
	return &Service{creator: creator, finisher: finisher, getter: getter, publisher: publisher}
}

func (s *Service) shard(id uuid.UUID) *shard {
	return &s.shards[int(id[0])%len(s.shards)]
}

func (s *Service) Create(ctx context.Context, position model.TripPosition) (*model.TripPosition, error) {
	shard := s.shard(position.TripID)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	saved, err := s.creator.Create(ctx, position)
	if err != nil {
		return nil, err
	}
	for subscriber := range shard.subs[position.TripID] {
		select {
		case subscriber.positions <- *saved:
		default:
			close(subscriber.overflow)
			close(subscriber.positions)
			delete(shard.subs[position.TripID], subscriber)
		}
	}
	return saved, nil
}

func (s *Service) FinishTrip(ctx context.Context, id uuid.UUID) (*model.Trip, error) {
	completed, err := s.finish(ctx, id)
	if err != nil {
		return nil, err
	}
	s.publisher.PublishCompleted(ctx, *completed)
	return completed, nil
}

func (s *Service) finish(ctx context.Context, id uuid.UUID) (*model.Trip, error) {
	shard := s.shard(id)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	completed, err := s.finisher.FinishTrip(ctx, id)
	if err != nil {
		return nil, err
	}
	for subscriber := range shard.subs[id] {
		close(subscriber.positions)
		close(subscriber.finished)
	}
	delete(shard.subs, id)
	return completed, nil
}

func (s *Service) Subscribe(ctx context.Context, id uuid.UUID) (*Subscription, func(), error) {
	shard := s.shard(id)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	t, err := s.getter.GetTrip(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	sub := &Subscription{
		positions: make(chan model.TripPosition, positionBuffer),
		overflow:  make(chan struct{}),
		finished:  make(chan struct{}),
	}
	if t.Status == model.Completed {
		close(sub.positions)
		close(sub.finished)
		return sub, func() {}, nil
	}
	if shard.subs == nil {
		shard.subs = make(map[uuid.UUID]map[*Subscription]struct{})
	}
	if shard.subs[id] == nil {
		shard.subs[id] = make(map[*Subscription]struct{})
	}
	shard.subs[id][sub] = struct{}{}

	return sub, func() {
		shard.mu.Lock()
		defer shard.mu.Unlock()
		delete(shard.subs[id], sub)
		if len(shard.subs[id]) == 0 {
			delete(shard.subs, id)
		}
	}, nil
}
