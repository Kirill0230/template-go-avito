package resilience

import (
	"sync"
	"time"
)

type Bucket struct {
	mu     sync.Mutex
	now    func() time.Time
	last   time.Time
	tokens float64
	burst  float64
	rps    float64
}

func NewBucket(rps float64, burst int, now func() time.Time) *Bucket {
	return &Bucket{now: now, last: now(), tokens: float64(burst), burst: float64(burst), rps: rps}
}

func (b *Bucket) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if now.After(b.last) {
		b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rps)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
