package model

import (
	"context"
	"errors"
	"sync"
	"time"

	"tenant/internal/runtrace"
)

type FailoverEvent struct {
	From   string
	To     string
	Err    error
	Reason string
}

type fbLink struct {
	llm   LLM
	label string
}

type HealthConfig struct {
	SlowThreshold time.Duration
	MinSamples    int
	Alpha         float64
	Cooldown      time.Duration
}

func (c HealthConfig) Normalized() HealthConfig {
	if c.SlowThreshold <= 0 {
		return c
	}
	if c.MinSamples < 1 {
		c.MinSamples = 5
	}
	if c.Alpha <= 0 || c.Alpha > 1 {
		c.Alpha = 0.3
	}
	if c.Cooldown <= 0 {
		c.Cooldown = 30 * time.Second
	}
	return c
}

type FallbackLLM struct {
	links    []fbLink
	observer func(FailoverEvent)
	now      func() time.Time

	mu            sync.Mutex
	cooldownUntil map[string]time.Time
	health        HealthConfig
	latEWMA       map[string]time.Duration
	latSamples    map[string]int
}

func NewFallbackLLM(links []fbLink, observer func(FailoverEvent)) *FallbackLLM {
	return &FallbackLLM{
		links:         links,
		observer:      observer,
		now:           time.Now,
		cooldownUntil: make(map[string]time.Time),
		latEWMA:       make(map[string]time.Duration),
		latSamples:    make(map[string]int),
	}
}

func (f *FallbackLLM) SetHealthGating(cfg HealthConfig) {
	cfg = cfg.Normalized()
	f.mu.Lock()
	f.health = cfg
	f.mu.Unlock()
}

func FailoverAction(err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, ErrRateLimited),
		errors.Is(err, ErrInsufficientBalance),
		errors.Is(err, ErrEndpointDown),
		errors.Is(err, ErrInternal):
		return true
	default:
		return false
	}
}

func cooldownFor(err error) time.Duration {
	if errors.Is(err, ErrInsufficientBalance) {
		return 5 * time.Minute
	}
	return 30 * time.Second
}

func failoverReason(err error) string {
	switch {
	case errors.Is(err, ErrInsufficientBalance):
		return "out of credits"
	case errors.Is(err, ErrRateLimited):
		return "rate limited"
	case errors.Is(err, ErrEndpointDown):
		return "unreachable"
	case errors.Is(err, ErrInternal):
		return "server error"
	default:
		return "error"
	}
}

func (f *FallbackLLM) attemptOrder() []fbLink {
	now := f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	ready := make([]fbLink, 0, len(f.links))
	cooling := make([]fbLink, 0, len(f.links))
	for _, lk := range f.links {
		if t, ok := f.cooldownUntil[lk.label]; ok && now.Before(t) {
			cooling = append(cooling, lk)
		} else {
			ready = append(ready, lk)
		}
	}
	return append(ready, cooling...)
}

func (f *FallbackLLM) markCooldown(label string, err error) {
	f.mu.Lock()
	f.cooldownUntil[label] = f.now().Add(cooldownFor(err))
	f.mu.Unlock()
}

func (f *FallbackLLM) recordLatency(label string, d time.Duration) (demotedFrom string, ewma time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cfg := f.health
	if cfg.SlowThreshold <= 0 {
		return "", 0
	}
	prev, seen := f.latEWMA[label]
	if !seen {
		f.latEWMA[label] = d
	} else {
		a := cfg.Alpha
		f.latEWMA[label] = time.Duration(a*float64(d) + (1-a)*float64(prev))
	}
	f.latSamples[label]++
	cur := f.latEWMA[label]
	if f.latSamples[label] < cfg.MinSamples || cur <= cfg.SlowThreshold {
		return "", 0
	}
	now := f.now()
	if until, ok := f.cooldownUntil[label]; ok && now.Before(until) {
		return "", 0
	}
	f.cooldownUntil[label] = now.Add(cfg.Cooldown)
	return label, cur
}

func (f *FallbackLLM) noteLatency(ctx context.Context, label string, d time.Duration) {
	from, ewma := f.recordLatency(label, d)
	if from == "" {
		return
	}
	avg := ewma.Round(time.Millisecond)
	f.mu.Lock()
	cooldown := f.health.Cooldown
	f.mu.Unlock()
	SlowSkipped.Log(ctx, "profile", from, "average", avg, "cooldown", cooldown)
	if f.observer == nil {
		return
	}
	f.observer(FailoverEvent{
		From:   from,
		To:     "",
		Err:    nil,
		Reason: "slow (" + avg.String() + " avg)",
	})
}

func (f *FallbackLLM) fire(ctx context.Context, from, to string, err error) {
	reason := failoverReason(err)
	FellBack.Log(ctx, "from", from, "to", to, "reason", reason, "err", err)
	if span := runtrace.SpanFromContext(ctx); span != nil {
		span.AddFallback(from, to, reason)
	}
	if f.observer != nil {
		f.observer(FailoverEvent{From: from, To: to, Err: err, Reason: reason})
	}
}

func (f *FallbackLLM) Generate(ctx context.Context, req GenerateRequest) (*GenerateResponse, error) {
	attempts := f.attemptOrder()
	var lastErr error
	for i, lk := range attempts {
		start := f.now()
		resp, err := lk.llm.Generate(ctx, req)
		if err == nil {
			f.noteLatency(ctx, lk.label, f.now().Sub(start))
			return resp, nil
		}
		lastErr = err
		if !FailoverAction(err) {
			return nil, err
		}
		f.markCooldown(lk.label, err)
		if i < len(attempts)-1 {
			f.fire(ctx, lk.label, attempts[i+1].label, err)
		}
	}
	return nil, lastErr
}

func (f *FallbackLLM) GenerateStream(ctx context.Context, req GenerateRequest) (<-chan StreamChunk, error) {
	attempts := f.attemptOrder()
	out := make(chan StreamChunk)
	go func() {
		defer close(out)
		var lastErr error
		for i, lk := range attempts {
			start := f.now()
			ch, err := lk.llm.GenerateStream(ctx, req)
			if err != nil {
				lastErr = err
				if FailoverAction(err) && i < len(attempts)-1 {
					f.markCooldown(lk.label, err)
					f.fire(ctx, lk.label, attempts[i+1].label, err)
					continue
				}
				out <- StreamChunk{Error: err}
				return
			}
			emitted := false
			failedPreToken := false
			postTokenErr := false
			for chunk := range ch {
				if chunk.Error != nil && !emitted {
					lastErr = chunk.Error
					if FailoverAction(chunk.Error) && i < len(attempts)-1 {
						f.markCooldown(lk.label, chunk.Error)
						f.fire(ctx, lk.label, attempts[i+1].label, chunk.Error)
						failedPreToken = true
						break
					}
					out <- chunk
					return
				}
				if chunk.Error != nil {
					postTokenErr = true
				}
				if chunk.Delta != "" || chunk.ToolCallDelta != nil {
					emitted = true
				}
				out <- chunk
			}
			if !failedPreToken {
				if emitted && !postTokenErr {
					f.noteLatency(ctx, lk.label, f.now().Sub(start))
				}
				return
			}
		}
		if lastErr != nil {
			out <- StreamChunk{Error: lastErr}
		}
	}()
	return out, nil
}

func (f *FallbackLLM) TokenCount(ctx context.Context, text string) (int, error) {
	var lastErr error
	for _, lk := range f.links {
		n, err := lk.llm.TokenCount(ctx, text)
		if err == nil {
			return n, nil
		}
		lastErr = err
	}
	return 0, lastErr
}
