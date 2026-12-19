package model

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1_000_000, 0)} }

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type slowLink struct {
	inner   *scriptLLM
	clk     *fakeClock
	latency func() time.Duration
}

func (s *slowLink) Generate(ctx context.Context, req GenerateRequest) (*GenerateResponse, error) {
	resp, err := s.inner.Generate(ctx, req)
	s.clk.advance(s.latency())
	return resp, err
}

func (s *slowLink) GenerateStream(ctx context.Context, req GenerateRequest) (<-chan StreamChunk, error) {
	ch, err := s.inner.GenerateStream(ctx, req)
	if err != nil {
		s.clk.advance(s.latency())
		return ch, err
	}
	out := make(chan StreamChunk, cap(ch)+1)
	go func() {
		defer close(out)
		for c := range ch {
			out <- c
		}
		s.clk.advance(s.latency())
	}()
	return out, nil
}

func (s *slowLink) TokenCount(ctx context.Context, text string) (int, error) {
	return s.inner.TokenCount(ctx, text)
}

func newHealthFB(t *testing.T, cfg HealthConfig, links ...*slowLink) (*FallbackLLM, *[]FailoverEvent) {
	t.Helper()
	var (
		mu     sync.Mutex
		events []FailoverEvent
	)
	fl := make([]fbLink, len(links))
	for i, l := range links {
		fl[i] = fbLink{llm: l, label: l.inner.name}
	}
	fb := NewFallbackLLM(fl, func(ev FailoverEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	if len(links) > 0 {
		fb.now = links[0].clk.now
	}
	fb.SetHealthGating(cfg)
	return fb, &events
}

func TestHealth_SlowLinkDemotedChainPrefersNext(t *testing.T) {
	clk := newClock()
	primary := &slowLink{
		inner:   &scriptLLM{name: "slow", genText: "slow-ok"},
		clk:     clk,
		latency: func() time.Duration { return 2 * time.Second },
	}
	backup := &slowLink{
		inner:   &scriptLLM{name: "fast", genText: "fast-ok"},
		clk:     clk,
		latency: func() time.Duration { return 50 * time.Millisecond },
	}
	cfg := HealthConfig{
		SlowThreshold: time.Second,
		MinSamples:    3,
		Alpha:         1.0,
		Cooldown:      30 * time.Second,
	}
	fb, events := newHealthFB(t, cfg, primary, backup)

	for i := 0; i < cfg.MinSamples; i++ {
		resp, err := fb.Generate(context.Background(), GenerateRequest{})
		if err != nil || resp.Text != "slow-ok" {
			t.Fatalf("call %d: expected slow primary to serve; resp=%+v err=%v", i, resp, err)
		}
	}
	if primary.inner.calls != cfg.MinSamples {
		t.Fatalf("primary should have served all %d warmup calls; got %d", cfg.MinSamples, primary.inner.calls)
	}
	resp, err := fb.Generate(context.Background(), GenerateRequest{})
	if err != nil || resp.Text != "fast-ok" {
		t.Fatalf("after demotion the chain should prefer the fast backup; resp=%+v err=%v", resp, err)
	}
	if primary.inner.calls != cfg.MinSamples {
		t.Errorf("cooled slow primary must be SKIPPED, not retried; primary.calls=%d (want %d)", primary.inner.calls, cfg.MinSamples)
	}
	if backup.inner.calls != 1 {
		t.Errorf("fast backup should have served exactly the post-demotion call; backup.calls=%d", backup.inner.calls)
	}
	var sawSlow bool
	for _, ev := range *events {
		if ev.From == "slow" && ev.Err == nil {
			sawSlow = true
		}
	}
	if !sawSlow {
		t.Errorf("expected a slow-demotion event for the primary; got %+v", *events)
	}
}

func TestHealth_RecoveredLinkRestoredAfterCooldown(t *testing.T) {
	clk := newClock()
	slow := time.Duration(2 * time.Second)
	primaryLatency := slow
	primary := &slowLink{
		inner:   &scriptLLM{name: "p", genText: "p-ok"},
		clk:     clk,
		latency: func() time.Duration { return primaryLatency },
	}
	backup := &slowLink{
		inner:   &scriptLLM{name: "b", genText: "b-ok"},
		clk:     clk,
		latency: func() time.Duration { return 10 * time.Millisecond },
	}
	cfg := HealthConfig{SlowThreshold: time.Second, MinSamples: 3, Alpha: 1.0, Cooldown: 30 * time.Second}
	fb, _ := newHealthFB(t, cfg, primary, backup)

	for i := 0; i < cfg.MinSamples; i++ {
		fb.Generate(context.Background(), GenerateRequest{})
	}
	if resp, _ := fb.Generate(context.Background(), GenerateRequest{}); resp.Text != "b-ok" {
		t.Fatalf("while cooling, backup should serve; got %q", resp.Text)
	}
	pCallsAtDemotion := primary.inner.calls
	primaryLatency = 10 * time.Millisecond
	clk.advance(31 * time.Second)
	resp, err := fb.Generate(context.Background(), GenerateRequest{})
	if err != nil || resp.Text != "p-ok" {
		t.Fatalf("after cooldown the recovered primary should be re-probed first; resp=%+v err=%v", resp, err)
	}
	if primary.inner.calls != pCallsAtDemotion+1 {
		t.Errorf("primary should have been retried exactly once after recovery; calls=%d want=%d", primary.inner.calls, pCallsAtDemotion+1)
	}
	if resp, _ := fb.Generate(context.Background(), GenerateRequest{}); resp.Text != "p-ok" {
		t.Errorf("recovered fast primary should stay preferred; got %q", resp.Text)
	}
}

func TestHealth_FastChainNeverDemoted(t *testing.T) {
	run := func(t *testing.T, cfg HealthConfig, enabled bool) {
		clk := newClock()
		primary := &slowLink{
			inner:   &scriptLLM{name: "fast1", genText: "p"},
			clk:     clk,
			latency: func() time.Duration { return 20 * time.Millisecond },
		}
		backup := &slowLink{
			inner:   &scriptLLM{name: "fast2", genText: "b"},
			clk:     clk,
			latency: func() time.Duration { return 20 * time.Millisecond },
		}
		fb, events := newHealthFB(t, cfg, primary, backup)
		for i := 0; i < 50; i++ {
			resp, err := fb.Generate(context.Background(), GenerateRequest{})
			if err != nil || resp.Text != "p" {
				t.Fatalf("call %d: fast primary must always serve; resp=%+v err=%v", i, resp, err)
			}
		}
		if backup.inner.calls != 0 {
			t.Errorf("a healthy fast primary must never be demoted to the backup; backup.calls=%d", backup.inner.calls)
		}
		if len(*events) != 0 {
			t.Errorf("no failover/demotion events expected for a fast chain; got %+v", *events)
		}
		_ = enabled
	}
	t.Run("gating-enabled-but-fast", func(t *testing.T) {
		run(t, HealthConfig{SlowThreshold: time.Second, MinSamples: 3, Alpha: 0.5, Cooldown: 30 * time.Second}, true)
	})
	t.Run("gating-off-zero-config", func(t *testing.T) {
		run(t, HealthConfig{}, false)
	})
}

func TestHealth_PreservesFailClosed(t *testing.T) {
	clk := newClock()
	primary := &slowLink{
		inner:   &scriptLLM{name: "p", genErr: ErrInvalidRequest},
		clk:     clk,
		latency: func() time.Duration { return 10 * time.Millisecond },
	}
	backup := &slowLink{
		inner:   &scriptLLM{name: "b", genText: "should-not-appear"},
		clk:     clk,
		latency: func() time.Duration { return 10 * time.Millisecond },
	}
	fb, events := newHealthFB(t, HealthConfig{SlowThreshold: time.Second, MinSamples: 1, Alpha: 1, Cooldown: time.Second}, primary, backup)
	if _, err := fb.Generate(context.Background(), GenerateRequest{}); err == nil {
		t.Fatal("invalid-request must surface, not fail over (fail-closed) even with health-gating on")
	}
	if backup.inner.calls != 0 {
		t.Errorf("backup must NOT be called on a fail-closed error; calls=%d", backup.inner.calls)
	}
	if len(*events) != 0 {
		t.Errorf("no events expected on a fail-closed error; got %+v", *events)
	}
}

func TestHealth_PreservesStreamingInvariant(t *testing.T) {
	clk := newClock()
	primary := &slowLink{
		inner:   &scriptLLM{name: "p", chunks: []StreamChunk{{Delta: "partial "}, {Error: ErrInternal}}},
		clk:     clk,
		latency: func() time.Duration { return 2 * time.Second },
	}
	backup := &slowLink{
		inner:   &scriptLLM{name: "b", chunks: []StreamChunk{{Delta: "SHOULD NOT APPEAR"}}},
		clk:     clk,
		latency: func() time.Duration { return 10 * time.Millisecond },
	}
	fb, events := newHealthFB(t, HealthConfig{SlowThreshold: time.Second, MinSamples: 1, Alpha: 1, Cooldown: time.Second}, primary, backup)

	ch, _ := fb.GenerateStream(context.Background(), GenerateRequest{})
	var text string
	var sawErr bool
	for c := range ch {
		text += c.Delta
		if c.Error != nil {
			sawErr = true
		}
	}
	if text != "partial " || !sawErr {
		t.Errorf("post-token error must propagate as-is; text=%q sawErr=%v", text, sawErr)
	}
	if backup.inner.calls != 0 {
		t.Errorf("must NOT fail over after a token was emitted even when slow; backup.calls=%d", backup.inner.calls)
	}
	if len(*events) != 0 {
		t.Errorf("no failover event after first token; got %+v", *events)
	}
}

func TestHealth_SlowStreamDemotesNextCall(t *testing.T) {
	clk := newClock()
	primary := &slowLink{
		inner:   &scriptLLM{name: "p", chunks: []StreamChunk{{Delta: "ok"}}},
		clk:     clk,
		latency: func() time.Duration { return 2 * time.Second },
	}
	backup := &slowLink{
		inner:   &scriptLLM{name: "b", chunks: []StreamChunk{{Delta: "fast"}}},
		clk:     clk,
		latency: func() time.Duration { return 10 * time.Millisecond },
	}
	cfg := HealthConfig{SlowThreshold: time.Second, MinSamples: 2, Alpha: 1.0, Cooldown: 30 * time.Second}
	fb, _ := newHealthFB(t, cfg, primary, backup)

	for i := 0; i < cfg.MinSamples; i++ {
		got := drain(t, fb)
		if got != "ok" {
			t.Fatalf("warmup stream %d should come from the slow primary; got %q", i, got)
		}
	}
	if got := drain(t, fb); got != "fast" {
		t.Errorf("after a slow-stream demotion the next stream should prefer the fast backup; got %q", got)
	}
}
