package route

import (
	"sync"
	"time"
)

const (
	DefaultBreakerFailures = 3
	DefaultBreakerOpenFor  = 60 * time.Second
)

type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerOpen     BreakerState = "open"
	BreakerHalfOpen BreakerState = "half-open"
)

type Breaker struct {
	mu sync.Mutex

	failureThreshold int
	openFor          time.Duration
	state            BreakerState
	consecutive      int
	openedAt         time.Time
	probeInFlight    bool
	trips            uint64
	generation       uint64
}

type BreakerPermit struct {
	generation uint64
	probe      bool
	admitted   bool
}

func NewBreaker(failureThreshold int, openFor time.Duration) *Breaker {
	if failureThreshold <= 0 {
		failureThreshold = DefaultBreakerFailures
	}
	if openFor <= 0 {
		openFor = DefaultBreakerOpenFor
	}
	return &Breaker{
		failureThreshold: failureThreshold,
		openFor:          openFor,
		state:            BreakerClosed,
	}
}

func (b *Breaker) Acquire(now time.Time) (BreakerPermit, bool) {
	if b == nil {
		return BreakerPermit{admitted: true}, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case BreakerClosed:
		return BreakerPermit{generation: b.generation, admitted: true}, true
	case BreakerOpen:
		if now.Sub(b.openedAt) < b.openFor {
			return BreakerPermit{}, false
		}
		b.state = BreakerHalfOpen
		b.probeInFlight = true
		return BreakerPermit{generation: b.generation, probe: true, admitted: true}, true
	case BreakerHalfOpen:
		return BreakerPermit{}, false
	default:
		b.state = BreakerClosed
		b.consecutive = 0
		b.generation++
		return BreakerPermit{generation: b.generation, admitted: true}, true
	}
}

func (b *Breaker) RecordSuccess(permit BreakerPermit) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !permit.admitted || permit.generation != b.generation {
		return
	}
	if b.state == BreakerHalfOpen && !permit.probe {
		return
	}
	if b.state == BreakerOpen {
		return
	}
	b.state = BreakerClosed
	b.consecutive = 0
	b.openedAt = time.Time{}
	b.probeInFlight = false
	if permit.probe {
		b.generation++
	}
}

func (b *Breaker) RecordFailure(permit BreakerPermit, now time.Time) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !permit.admitted || permit.generation != b.generation {
		return false
	}
	if b.state == BreakerHalfOpen {
		if !permit.probe {
			return false
		}
		b.state = BreakerOpen
		b.openedAt = now
		b.probeInFlight = false
		b.consecutive = b.failureThreshold
		b.trips++
		b.generation++
		return true
	}
	if b.state == BreakerOpen {
		return false
	}
	b.consecutive++
	if b.consecutive < b.failureThreshold {
		return false
	}
	b.state = BreakerOpen
	b.openedAt = now
	b.probeInFlight = false
	b.trips++
	b.generation++
	return true
}

func (b *Breaker) State(now time.Time) BreakerState {
	if b == nil {
		return BreakerClosed
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == BreakerOpen && now.Sub(b.openedAt) >= b.openFor {
		return BreakerHalfOpen
	}
	return b.state
}

func (b *Breaker) Trips() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.trips
}
