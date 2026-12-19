package logs

import (
	"context"
	"strings"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
)

func (h *Hub) Store() *store.Store { return h.store() }

func (h *Hub) Budget() store.Budget {
	if h.opts.Budget != nil {
		return h.opts.Budget()
	}
	return store.DefaultBudget()
}

func (h *Hub) Reload(ctx context.Context) {
	if st := h.store(); st != nil {
		h.refresh(ctx, st)
	}
}

func External(e *event.Event) {
	log := ExtLog(e.Log)
	*e = event.Event{Log: log, Provider: log, Time: e.Time, Level: e.Level, Msg: e.Msg, Data: e.Data,
		Keywords: []string{KeywordExternal}, Corr: event.Correlation{TraceID: e.Corr.TraceID, ActivityID: e.Corr.ActivityID}}
}

func ExtLog(name string) string {
	if strings.HasPrefix(name, "ext.") {
		return name
	}
	return NormalizeSource("ext." + name)
}

func (h *Hub) LogExternal(e Entry) {
	p := h.pipe.Load()
	if p == nil || e.Level < h.opts.MinLevel && !h.debugging(e.Source) {
		h.Log(e)
		return
	}
	e.Source = cleanSource(e.Source)
	if e.At.IsZero() {
		e.At = h.now()
	}
	ev := EventFromEntry(e)
	External(&ev)
	if !p.enqueue(context.Background(), &ev) {
		h.Log(e)
	}
}

func (h *Hub) debugging(log string) bool {
	g := h.hk.gate.Load()
	return g != nil && g.debugging(log)
}

func (h *Hub) debugAny() bool {
	g := h.hk.gate.Load()
	return g != nil && len(g.debug) > 0
}

func (g *gate) debugging(log string) bool {
	until, ok := g.debug[log]
	return ok && time.Now().Before(until)
}
