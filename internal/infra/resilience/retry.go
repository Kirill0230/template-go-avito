package resilience

import (
	"context"
	"math/rand/v2"
	"time"
)

type Policy struct {
	Attempts   int
	Initial    time.Duration
	Max        time.Duration
	Multiplier float64
	Jitter     float64
}

type Decision struct {
	Retry bool
	After *time.Duration
}

type Retry struct {
	policy Policy
	random func() float64
	wait   func(context.Context, time.Duration) error
}

func NewRetry(policy Policy) Retry {
	return Retry{policy: policy, random: rand.Float64, wait: wait}
}

func (r Retry) delay(attempt int) time.Duration {
	delay := float64(r.policy.Initial)
	limit := float64(r.policy.Max)
	for range attempt {
		delay *= r.policy.Multiplier
		if delay >= limit {
			delay = limit
			break
		}
	}
	delay *= 1 + r.policy.Jitter*(2*r.random()-1)
	if delay >= limit {
		return r.policy.Max
	}
	return time.Duration(delay)
}

func (r Retry) Do(ctx context.Context, classify func(error) Decision, call func(context.Context) error) error {
	var attemptBudget time.Duration
	if deadline, ok := ctx.Deadline(); ok && r.policy.Attempts > 1 {
		attemptBudget = time.Until(deadline) / time.Duration(r.policy.Attempts)
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		attemptCtx := ctx
		cancel := func() {}
		if attemptBudget > 0 && attempt+1 < r.policy.Attempts {
			attemptCtx, cancel = context.WithTimeout(ctx, attemptBudget)
		}
		err := call(attemptCtx)
		cancel()
		if err == nil || attempt+1 >= r.policy.Attempts {
			return err
		}
		decision := classify(err)
		if !decision.Retry {
			return err
		}
		var delay time.Duration
		if decision.After != nil {
			delay = *decision.After
		} else {
			delay = r.delay(attempt)
		}
		if err := r.wait(ctx, delay); err != nil {
			return err
		}
	}
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
