package resilience

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryBackoffAndLimit(t *testing.T) {
	retry := NewRetry(Policy{Attempts: 5, Initial: 100 * time.Millisecond, Max: 500 * time.Millisecond, Multiplier: 2, Jitter: .2})
	retry.random = func() float64 { return .5 }
	retryable := errors.New("temporary")
	var delays []time.Duration
	retry.wait = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	attempts := 0
	err := retry.Do(t.Context(), func(error) Decision { return Decision{Retry: true} }, func(context.Context) error {
		attempts++
		return retryable
	})
	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 500 * time.Millisecond}
	if attempts != 5 || !errors.Is(err, retryable) || !reflect.DeepEqual(delays, want) {
		t.Fatalf("attempts=%d delays=%v err=%v", attempts, delays, err)
	}
	for _, tc := range []struct {
		random  float64
		attempt int
		want    time.Duration
	}{
		{0, 0, 80 * time.Millisecond},
		{1, 0, 120 * time.Millisecond},
		{1, 3, 500 * time.Millisecond},
	} {
		retry.random = func() float64 { return tc.random }
		if got := retry.delay(tc.attempt); got != tc.want {
			t.Fatalf("delay(%d)=%v, want %v", tc.attempt, got, tc.want)
		}
	}
}

func TestRetryCancellationAndServerDelay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	retry := NewRetry(Policy{Attempts: 3})
	after := time.Minute
	retry.wait = func(ctx context.Context, delay time.Duration) error {
		if delay != after {
			t.Errorf("delay=%v, want %v", delay, after)
		}
		cancel()
		return wait(ctx, delay)
	}
	attempts := 0
	err := retry.Do(ctx, func(error) Decision {
		return Decision{Retry: true, After: &after}
	}, func(context.Context) error {
		attempts++
		return errors.New("limited")
	})
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestRetryPermanentError(t *testing.T) {
	retry := NewRetry(Policy{Attempts: 3})
	retry.wait = func(context.Context, time.Duration) error {
		t.Fatal("permanent error retried")
		return nil
	}
	want := errors.New("invalid")
	err := retry.Do(t.Context(), func(error) Decision { return Decision{} }, func(context.Context) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestBucketRefillsAtConfiguredRate(t *testing.T) {
	now := time.Unix(0, 0)
	bucket := NewBucket(10, 3, func() time.Time { return now })
	for range 3 {
		if !bucket.Allow() {
			t.Fatal("burst rejected")
		}
	}
	for range 10 {
		if bucket.Allow() {
			t.Fatal("allowed without a token")
		}
		now = now.Add(100 * time.Millisecond)
		if !bucket.Allow() {
			t.Fatal("refilled token rejected")
		}
	}
}

func TestBucketConcurrentBurst(t *testing.T) {
	now := time.Unix(0, 0)
	bucket := NewBucket(10, 7, func() time.Time { return now })
	var wg sync.WaitGroup
	var allowed atomic.Int32
	for range 100 {
		wg.Go(func() {
			if bucket.Allow() {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got != 7 {
		t.Fatalf("allowed=%d, want 7", got)
	}
}
