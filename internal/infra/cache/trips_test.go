package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func testCache(t *testing.T, now func() time.Time, load LoadTrip) *Trips {
	t.Helper()
	cache, err := NewTrips(load, time.Second, 1, 2, now, noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return cache
}

func TestTripCacheHitAndInvalidate(t *testing.T) {
	now := time.Unix(1, 0)
	id := uuid.New()
	current := model.Trip{Id: id, Status: model.Active, StartedAt: &now}
	loads := 0
	cache := testCache(t, func() time.Time { return now }, func(context.Context, uuid.UUID) (*model.Trip, error) {
		loads++
		trip := current
		return &trip, nil
	})
	get := func(status model.Status) *model.Trip {
		t.Helper()
		trip, err := cache.GetTrip(t.Context(), id)
		if err != nil || trip.Status != status {
			t.Fatalf("trip=%v err=%v", trip, err)
		}
		return trip
	}
	get(model.Active)
	hit := get(model.Active)
	*hit.StartedAt = time.Time{}
	if loads != 1 || get(model.Active).StartedAt.IsZero() {
		t.Fatalf("cache hit loads=%d or mutated stored trip", loads)
	}
	current.Status = model.Completed
	cache.Invalidate(t.Context(), id)
	get(model.Completed)
	if loads != 2 {
		t.Fatalf("loads=%d, want 2", loads)
	}
	now = now.Add(time.Second)
	cache.expire(t.Context())
	if len(cache.shard(id).entries) != 0 {
		t.Fatal("expired entry remains")
	}
	get(model.Completed)
	if loads != 3 {
		t.Fatalf("loads=%d, want 3", loads)
	}
}

func TestTripCacheEvictsLeastRecentlyUsed(t *testing.T) {
	now := time.Unix(1, 0)
	first, second, third := uuid.New(), uuid.New(), uuid.New()
	loads := make(map[uuid.UUID]int)
	cache := testCache(t, func() time.Time { return now }, func(_ context.Context, id uuid.UUID) (*model.Trip, error) {
		loads[id]++
		return &model.Trip{Id: id}, nil
	})
	for _, id := range []uuid.UUID{first, second, first, third, first, second} {
		if _, err := cache.GetTrip(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if loads[first] != 1 || loads[second] != 2 || loads[third] != 1 {
		t.Fatalf("unexpected loads %v", loads)
	}
}

type waitingContext struct {
	context.Context
	waiting chan<- struct{}
}

func (c waitingContext) Done() <-chan struct{} {
	c.waiting <- struct{}{}
	return c.Context.Done()
}

func TestTripCacheCoalescesConcurrentMisses(t *testing.T) {
	id := uuid.New()
	now := time.Unix(1, 0)
	entered, release := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	cache := testCache(t, func() time.Time { return now }, func(_ context.Context, id uuid.UUID) (*model.Trip, error) {
		if loads.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &model.Trip{Id: id}, nil
	})
	var wg sync.WaitGroup
	get := func(ctx context.Context) {
		trip, err := cache.GetTrip(ctx, id)
		if err != nil || trip.Id != id {
			t.Errorf("trip=%v err=%v", trip, err)
		}
	}
	wg.Go(func() { get(t.Context()) })
	<-entered
	waiting := make(chan struct{}, 99)
	returned := make(chan struct{}, 99)
	for range 99 {
		wg.Go(func() {
			get(waitingContext{Context: t.Context(), waiting: waiting})
			returned <- struct{}{}
		})
	}
	for range 99 {
		select {
		case <-waiting:
		case <-returned:
			close(release)
			wg.Wait()
			t.Fatal("request returned before the in-flight load")
		}
	}
	close(release)
	wg.Wait()
	if got := loads.Load(); got != 1 {
		t.Fatalf("loads=%d, want 1", got)
	}
}

func TestTripCacheInvalidationDuringLoad(t *testing.T) {
	id := uuid.New()
	now := time.Unix(1, 0)
	entered, release := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	cache := testCache(t, func() time.Time { return now }, func(context.Context, uuid.UUID) (*model.Trip, error) {
		if loads.Add(1) == 1 {
			close(entered)
			<-release
			return &model.Trip{Id: id, Status: model.Active}, nil
		}
		return &model.Trip{Id: id, Status: model.Completed}, nil
	})
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = cache.GetTrip(t.Context(), id) })
	<-entered
	cache.Invalidate(t.Context(), id)
	close(release)
	wg.Wait()
	trip, err := cache.GetTrip(t.Context(), id)
	if err != nil || trip.Status != model.Completed || loads.Load() != 2 {
		t.Fatalf("trip=%v err=%v loads=%d", trip, err, loads.Load())
	}
}
