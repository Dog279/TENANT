package eventtest

import (
	"context"
	"slices"
	"sync"
	"testing"

	"tenant/internal/logs/event"
)

type Recorder struct {
	mu     sync.Mutex
	events []*event.Event
	fill   []func(context.Context, *event.Event)
}

func Capture(t testing.TB, fill ...func(context.Context, *event.Event)) *Recorder {
	r := &Recorder{fill: fill}
	event.Install(r)
	t.Cleanup(func() { event.Install(nil) })
	return r
}

func (r *Recorder) Emit(ctx context.Context, e *event.Event) {
	for _, f := range r.fill {
		f(ctx, e)
	}
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *Recorder) Audit(ctx context.Context, e *event.Event) error { r.Emit(ctx, e); return nil }

func (r *Recorder) Events() []*event.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}
