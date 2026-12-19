package logs

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

var (
	leaseEvery = 30 * time.Second
	leaseTTL   = 60 * time.Second
)

const (
	leaseName   = "housekeeper"
	retainEvery = 5 * time.Minute
	walLimit    = 64 << 20

	lowDisk      = 1 << 30
	lowDiskShare = 0.05
	veryLowDisk  = 256 << 20
)

type housekeeper struct {
	mu     sync.Mutex
	chores []*chore

	gate atomic.Pointer[gate]

	until atomic.Int64

	diskSpace func(path string) (free, total uint64, err error)

	full map[string]bool
	over bool
	fill map[string]int
}

type chore struct {
	name  string
	every time.Duration
	fn    func(context.Context) error
	next  time.Time
}

type gate struct {
	budget store.Budget
	logs   map[string]store.Policy
	shed   int
	debug  map[string]time.Time
}

func (g *gate) policy(log string) store.Policy {
	if p, ok := g.logs[log]; ok {
		return p
	}
	return g.budget.For(log)
}

func (h *Hub) Housekeep(name string, every time.Duration, fn func(ctx context.Context) error) {
	h.hk.mu.Lock()
	defer h.hk.mu.Unlock()
	h.hk.chores = append(h.hk.chores, &chore{name: name, every: every, fn: fn})
}

func (h *Hub) store() *store.Store {
	if p := h.pipe.Load(); p != nil {
		return p.st
	}
	return nil
}

func (h *Hub) housekeep(ctx context.Context) {
	defer h.wg.Done()
	ctx, stop := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer func() {
		stop()
		running.Wait()
	}()
	t := time.NewTicker(leaseEvery)
	defer t.Stop()
	busy := make(chan struct{}, 1)
	held := false
	var term struct {
		ctx context.Context
		end context.CancelFunc
	}
	term.ctx, term.end = context.WithCancel(ctx)
	defer func() { term.end() }()
	for {
		if st := h.store(); st != nil {
			h.refresh(ctx, st)
			h.watch(ctx, st)
			asked := time.Now()
			ok, err := st.TryLease(ctx, leaseName, leaseTTL)
			if ok = ok && err == nil; ok != held {
				held = ok
				if held {
					h.emit(catalog.LeaseTaken, "boot", runtrace.BootID())
				} else {
					term.end()
					term.ctx, term.end = context.WithCancel(ctx)
					kv := []any{"boot", runtrace.BootID()}
					if err != nil {
						kv = append(kv, "err", err)
					}
					h.emit(catalog.LeaseLost, kv...)
				}
			}
			if held {
				h.hk.until.Store(asked.Add(leaseTTL).UnixNano())
				select {
				case busy <- struct{}{}:
					running.Add(1)
					go func(ctx context.Context) {
						defer running.Done()
						defer func() { <-busy }()
						h.runChores(ctx)
					}(term.ctx)
				default:
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-h.stop:
			return
		case <-t.C:
		}
	}
}

func (h *Hub) runChores(ctx context.Context) {
	h.hk.mu.Lock()
	chores := slices.Clone(h.hk.chores)
	h.hk.mu.Unlock()
	for _, c := range chores {
		now := time.Now()
		if ctx.Err() != nil || now.UnixNano() >= h.hk.until.Load() {
			return
		}
		if c.next.After(now.Add(leaseEvery / 2)) {
			continue
		}
		c.next = now.Add(c.every)
		if err := c.fn(ctx); err != nil && ctx.Err() == nil {
			h.emit(catalog.ChoreFailed, "task", c.name, "err", err)
		}
	}
}

func (h *Hub) refresh(ctx context.Context, st *store.Store) {
	g := &gate{budget: h.Budget()}
	if h.opts.RateLimit != nil {
		h.lb.lim.set(h.opts.RateLimit())
	}
	old := h.hk.gate.Load()
	var err error
	if g.logs, err = st.Policies(ctx, g.budget); err != nil && old != nil {
		g.logs = old.logs
	}
	if g.debug, err = st.Debugging(ctx); err != nil && old != nil {
		g.debug = old.debug
	}
	free, total, err := h.hk.space(h.root)
	switch {
	case err != nil:
	case free < veryLowDisk:
		g.shed = 2
	case free < lowDisk || float64(free) < lowDiskShare*float64(total):
		g.shed = 1
	}
	h.hk.gate.Store(g)
	if old == nil && g.shed == 0 || old != nil && old.shed == g.shed {
		return
	}
	h.emit([]*event.Def{catalog.DiskRecovered, catalog.LowDisk, catalog.VeryLowDisk}[g.shed], "free_mb", free>>20)
}

func (hk *housekeeper) space(path string) (free, total uint64, err error) {
	if hk.diskSpace != nil {
		return hk.diskSpace(path)
	}
	return diskSpace(path)
}

func (p *pipeline) admit(e *event.Event) bool {
	g := p.h.hk.gate.Load()
	if g == nil {
		return true
	}
	if pol := g.policy(e.Log); pol.Disabled || pol.MinLevel != 0 && e.Level > pol.MinLevel && !g.debugging(e.Log) {
		return false
	}
	if g.shed > 0 && (e.Channel == event.Diagnostic || g.shed > 1 && e.Level > event.Warning) {
		p.shedOne(e)
		return false
	}
	return true
}

func (h *Hub) retain(ctx context.Context) error {
	st, g := h.store(), h.hk.gate.Load()
	if st == nil || g == nil {
		return nil
	}
	rep, err := st.Retain(ctx, g.budget, time.Now())
	for _, f := range rep.Archived {
		h.emit(catalog.Archived, "file", f)
	}
	for log, n := range rep.Full {
		if n > 0 && g.policy(log).OnFull == store.Overwrite {
			h.emit(catalog.Overwritten, "log", log, "count", n)
		}
	}
	full := map[string]bool{}
	for _, name := range rep.Kept {
		full[name] = true
		if !h.hk.full[name] {
			h.emit(catalog.KeptFull, "log", name)
		}
	}
	h.hk.full = full
	if fill, ferr := st.Fill(ctx, g.budget); ferr == nil {
		levels := map[string]int{}
		for log, f := range fill {
			lvl := 0
			switch {
			case full[log]:
			case f >= 0.95:
				lvl = 95
			case f >= 0.80:
				lvl = 80
			}
			if lvl == 0 {
				continue
			}
			levels[log] = lvl
			if lvl > h.hk.fill[log] {
				h.emit(catalog.NearFull, "log", log, "percent", int(f*100), "limit_mb", g.policy(log).MaxBytes>>20)
			}
		}
		h.hk.fill = levels
	}
	if rep.Over && !h.hk.over {
		h.emit(catalog.OverBudget, "size_mb", rep.Size>>20, "budget_mb", g.budget.TotalBytes>>20)
	}
	h.hk.over = rep.Over
	return err
}

func (h *Hub) checkpointWAL(ctx context.Context) error {
	st := h.store()
	if st == nil {
		return nil
	}
	_, wal, err := st.Size(ctx)
	if err != nil || wal <= walLimit {
		return err
	}
	h.emit(catalog.WALCheckpoint, "wal_mb", wal>>20)
	_, err = st.Checkpoint(ctx)
	return err
}
