package cache

import (
	"container/list"
	"context"
	"hash/maphash"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type LoadTrip func(context.Context, uuid.UUID) (*model.Trip, error)

type Trips struct {
	load      LoadTrip
	now       func() time.Time
	ttl       time.Duration
	seed      maphash.Seed
	shards    []shard
	requests  metric.Int64Counter
	size      metric.Int64UpDownCounter
	evictions metric.Int64Counter
}

type shard struct {
	mu       sync.Mutex
	capacity int
	lru      list.List
	entries  map[uuid.UUID]*list.Element
	loading  map[uuid.UUID]*flight
}

type entry struct {
	id      uuid.UUID
	trip    *model.Trip
	expires time.Time
}

type flight struct {
	done chan struct{}
	trip *model.Trip
	err  error
}

func NewTrips(load LoadTrip, ttl time.Duration, shards, capacity int, now func() time.Time, meter metric.Meter) (*Trips, error) {
	requests, err := meter.Int64Counter("tripgo.cache.requests")
	if err != nil {
		return nil, err
	}
	size, err := meter.Int64UpDownCounter("tripgo.cache.size")
	if err != nil {
		return nil, err
	}
	evictions, err := meter.Int64Counter("tripgo.cache.evictions")
	if err != nil {
		return nil, err
	}
	c := &Trips{
		load: load, ttl: ttl, now: now, seed: maphash.MakeSeed(), shards: make([]shard, shards),
		requests: requests, size: size, evictions: evictions,
	}
	for i := range c.shards {
		s := &c.shards[i]
		s.capacity = capacity / shards
		if i < capacity%shards {
			s.capacity++
		}
		s.entries = make(map[uuid.UUID]*list.Element)
		s.loading = make(map[uuid.UUID]*flight)
	}
	return c, nil
}

func (c *Trips) shard(id uuid.UUID) *shard {
	return &c.shards[maphash.Bytes(c.seed, id[:])%uint64(len(c.shards))]
}

func (c *Trips) GetTrip(ctx context.Context, id uuid.UUID) (*model.Trip, error) {
	s := c.shard(id)
	s.mu.Lock()
	if elem := s.entries[id]; elem != nil {
		e := elem.Value.(entry)
		if c.now().Before(e.expires) {
			s.lru.MoveToFront(elem)
			s.mu.Unlock()
			c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "hit")))
			return cloneTrip(e.trip), nil
		}
		c.remove(ctx, s, elem, "expired")
	}
	c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))
	if f := s.loading[id]; f != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return cloneTrip(f.trip), f.err
		}
	}

	f := &flight{done: make(chan struct{})}
	s.loading[id] = f
	s.mu.Unlock()

	trip, err := c.load(ctx, id)
	f.trip, f.err = cloneTrip(trip), err

	s.mu.Lock()
	if s.loading[id] == f {
		delete(s.loading, id)
		if err == nil && f.trip != nil {
			if len(s.entries) == s.capacity {
				c.remove(ctx, s, s.lru.Back(), "capacity")
			}
			s.entries[id] = s.lru.PushFront(entry{id: id, trip: f.trip, expires: c.now().Add(c.ttl)})
			c.size.Add(ctx, 1)
		}
	}
	close(f.done)
	s.mu.Unlock()
	return trip, err
}

func (c *Trips) Invalidate(ctx context.Context, id uuid.UUID) {
	s := c.shard(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.loading, id)
	if elem := s.entries[id]; elem != nil {
		c.remove(ctx, s, elem, "invalidated")
	}
}

func (c *Trips) Run(ctx context.Context) {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.expire(ctx)
		}
	}
}

func (c *Trips) expire(ctx context.Context) {
	now := c.now()
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for _, elem := range s.entries {
			if !now.Before(elem.Value.(entry).expires) {
				c.remove(ctx, s, elem, "expired")
			}
		}
		s.mu.Unlock()
	}
}

func (c *Trips) remove(ctx context.Context, s *shard, elem *list.Element, reason string) {
	delete(s.entries, elem.Value.(entry).id)
	s.lru.Remove(elem)
	c.size.Add(ctx, -1)
	c.evictions.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func cloneTrip(trip *model.Trip) *model.Trip {
	if trip == nil {
		return nil
	}
	clone := *trip
	for _, field := range []**time.Time{&clone.StartedAt, &clone.FinishedAt, &clone.LastPositionAt} {
		if *field != nil {
			value := **field
			*field = &value
		}
	}
	return &clone
}
