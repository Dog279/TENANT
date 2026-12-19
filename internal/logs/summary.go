package logs

import (
	"context"
	"errors"
	"time"

	"tenant/internal/logs/store"
)

func (h *Hub) Summary(ctx context.Context, now time.Time) (store.Summary, error) {
	st := h.store()
	if st == nil {
		return store.Summary{}, errors.New("logs: the log book has no store")
	}
	var b store.Budget
	if g := h.hk.gate.Load(); g != nil {
		b = g.budget
	} else {
		b = h.Budget()
	}
	sum, err := st.Summary(ctx, b, now)
	pending := h.unreportedDrops()
	for i := range sum.Logs {
		sum.Logs[i].Dropped += int64(pending[sum.Logs[i].Log])
	}
	return sum, err
}

func (h *Hub) unreportedDrops() map[string]uint64 {
	p := h.pipe.Load()
	if p == nil {
		return nil
	}
	p.dmu.Lock()
	defer p.dmu.Unlock()
	out := map[string]uint64{}
	for k, n := range p.recent {
		out[k.log] += n
	}
	for log, n := range p.shed {
		out[log] += n
	}
	return out
}
