package logs

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"tenant/internal/logs/event"
)

const (
	defaultRate  = 100
	defaultBurst = 500
	templateMax  = 256
)

type limitKey struct {
	provider string
	id       uint32
	tmpl     string
}

type bucket struct {
	tokens float64
	last   time.Time
}

type suppression struct {
	log string
	n   uint64
}

type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[limitKey]*bucket
	counts  map[limitKey]*suppression
}

func (l *limiter) set(perSecond float64, burst int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate, l.burst = perSecond, float64(burst)
}

func (l *limiter) limits() (rate, burst float64) {
	rate, burst = l.rate, l.burst
	if rate == 0 {
		rate = defaultRate
	}
	if burst <= 0 {
		burst = defaultBurst
	}
	return rate, burst
}

func (l *limiter) allow(e *event.Event) bool {
	now := time.Now()
	k := limitKey{provider: e.Provider, id: e.ID}
	if e.ID == 0 {
		k.tmpl = template(e.Msg)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rate, burst := l.limits()
	if rate < 0 {
		return true
	}
	b := l.buckets[k]
	if b == nil {
		if l.buckets == nil {
			l.buckets = map[limitKey]*bucket{}
		}
		b = &bucket{tokens: burst, last: now}
		l.buckets[k] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	s := l.counts[k]
	if s == nil {
		if l.counts == nil {
			l.counts = map[limitKey]*suppression{}
		}
		s = &suppression{log: e.Log}
		l.counts[k] = s
	}
	s.n++
	return false
}

func (l *limiter) take() map[limitKey]*suppression {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.counts
	l.counts = nil
	rate, burst := l.limits()
	now := time.Now()
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*rate >= burst {
			delete(l.buckets, k)
		}
	}
	return out
}

var quoted = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|`[^`]*`|(^|[\\s=:(\\[])'[^']*'")

func template(msg string) string {
	msg = quoted.ReplaceAllString(msg[:min(len(msg), templateMax)], "$1")
	words := strings.Fields(msg)
	kept := words[:0]
	for _, w := range words {
		if !strings.ContainsAny(w, "0123456789") {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}
