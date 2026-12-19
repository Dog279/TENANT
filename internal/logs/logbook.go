package logs

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

var (
	commitBatch   = (*store.Store).Commit
	recoverMirror = (*Hub).importMirror
	clockNow      = func() (time.Time, time.Duration) {
		now := time.Now()
		return now.Round(0), now.Sub(procStart)
	}
	procStart = time.Now()
)

const (
	failLimit  = 3
	clockSlack = 2 * time.Second
)

var (
	retryFirst  = 100 * time.Millisecond
	retryMax    = 30 * time.Second
	reportEvery = time.Minute
)

var errMirrorOnly = errors.New("logs: logbook.db is unavailable; the log book runs on its text files alone")

type logbook struct {
	mu       sync.Mutex
	degraded string
	alert    func(string)

	lim  limiter
	boot atomic.Pointer[bootRec]

	mark atomic.Pointer[datalock.Lock]

	wall       time.Time
	mono       time.Duration
	reportedAt time.Duration
}

type outage struct {
	fails     int
	down      bool
	since     time.Time
	wait      time.Duration
	retryAt   time.Time
	mirrorErr bool
}

type lossKey struct{ log, provider string }

func (h *Hub) emit(d *event.Def, kv ...any) {
	ctx := context.Background()
	h.Emit(ctx, d.Build(ctx, kv...))
}

func (h *Hub) OpenStore(chainKey []byte) (*store.Store, error) {
	if h.root == "" {
		return nil, errors.New("logs: a memory-only hub has no store")
	}
	path := filepath.Join(h.root, "logbook.db")
	opts := store.Options{BootID: runtrace.BootID(), ChainKey: chainKey}
	st, err := store.Open(path, opts)
	var moved string
	var damage error
	if errors.Is(err, store.ErrCorrupt) {
		damage = err
		var qerr error
		moved, qerr = store.Quarantine(path)
		switch {
		case qerr == nil || errors.Is(qerr, datalock.ErrBusy):
			st, err = store.Open(path, opts)
		default:
			err = errors.Join(err, qerr)
		}
		if errors.Is(err, store.ErrCorrupt) && errors.Is(qerr, datalock.ErrBusy) {
			h.emit(catalog.CorruptInUse, "err", err)
			h.degrade("logbook.db is corrupt and other Tenant processes have it open; stop them all, then start one")
			return nil, err
		}
	}
	if err != nil {
		h.emit(catalog.MirrorOnly, "err", err, "since", time.Now())
		h.degrade("logbook.db did not open (" + err.Error() + "); the log book runs on its text files alone")
		return nil, err
	}
	h.AttachStore(st)
	id := st.StoreID()
	if moved != "" {
		h.emit(catalog.Quarantined, "file", moved, "store", hex.EncodeToString(id[:]), "err", damage)
	}
	db, wal, _ := st.Size(context.Background())
	h.emit(catalog.LogbookOpened, "bytes", db+wal, "schema", store.SchemaVersion(), "store", hex.EncodeToString(id[:]))
	return st, nil
}

func (h *Hub) Flush() error {
	p := h.pipe.Load()
	if p == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	if err := p.audit(ctx, nil); !errors.Is(err, errClosed) {
		return err
	}
	return nil
}

func (h *Hub) Degraded() string {
	h.lb.mu.Lock()
	defer h.lb.mu.Unlock()
	return h.lb.degraded
}

func (h *Hub) OnAlert(fn func(string)) {
	h.lb.mu.Lock()
	h.lb.alert = fn
	why := h.lb.degraded
	h.lb.mu.Unlock()
	if why != "" && fn != nil {
		fn("⚠ log book: " + why)
	}
}

func (h *Hub) degrade(why string) {
	h.lb.mu.Lock()
	was, fn := h.lb.degraded, h.lb.alert
	h.lb.degraded = why
	h.lb.mu.Unlock()
	if (was == "") != (why == "") {
		h.markMirrorOnly(why)
	}
	switch {
	case fn == nil || (was == "") == (why == ""):
	case why != "":
		fn("⚠ log book: " + why)
	default:
		fn("✅ log book: logbook.db is written again")
	}
}

func (p *pipeline) commit(batch []event.Event) error {
	o := &p.out
	if o.down && time.Now().Before(o.retryAt) {
		return errMirrorOnly
	}
	for {
		err := commitBatch(p.st, p.ctx, batch)
		if err == nil || errors.Is(err, store.ErrNoChainKey) {
			if o.down {
				p.recovered(batch)
			}
			o.fails = 0
			return err
		}
		if o.fails == 0 {
			o.since = first(batch)
		}
		o.fails++
		if o.down {
			o.wait = min(2*o.wait, retryMax)
			o.retryAt = time.Now().Add(o.wait)
			return err
		}
		p.h.emit(catalog.CommitFailed, "count", len(batch), "attempt", o.fails, "err", err)
		if o.fails >= failLimit {
			o.down, o.wait = true, retryFirst<<failLimit
			o.retryAt = time.Now().Add(o.wait)
			p.h.emit(catalog.MirrorOnly, "err", err, "since", o.since)
			p.h.degrade("logbook.db can't be written (" + err.Error() + "); the log book runs on its text files alone")
			return err
		}
		select {
		case <-time.After(retryFirst << (o.fails - 1)):
		case <-p.stop:
			return err
		}
	}
}

func (p *pipeline) recovered(batch []event.Event) {
	from, to := p.out.since, first(batch)
	p.out.down = false
	p.h.degrade("")
	p.h.emit(catalog.MirrorOnlyEnded, "outage", to.Sub(from).Round(time.Second), "from", from, "to", to)
	p.bg.Add(1)
	go func() {
		defer p.bg.Done()
		n, err := recoverMirror(p.h, p.ctx, from, to, "recovered")
		if err != nil {
			p.h.emit(catalog.RecoveryFailed, "err", err, "from", from, "to", to)
			return
		}
		p.h.emit(catalog.RecoveryImport, "count", n, "from", from, "to", to)
	}()
}

func first(batch []event.Event) time.Time {
	t := time.Now().UTC()
	for _, e := range batch {
		if !e.Time.IsZero() && e.Time.Before(t) {
			t = e.Time
		}
	}
	return t
}

func (p *pipeline) mirrored(err string) {
	if failed := err != ""; failed != p.out.mirrorErr {
		p.out.mirrorErr = failed
		if failed {
			p.h.emit(catalog.MirrorFailed, "err", err)
		}
	}
}

func (p *pipeline) shedOne(e *event.Event) {
	log := cleanSource(e.Log)
	p.dmu.Lock()
	p.shed[log]++
	p.dmu.Unlock()
}

func (p *pipeline) drop(e *event.Event) {
	log := cleanSource(e.Log)
	p.dmu.Lock()
	p.recent[lossKey{log, e.Provider}]++
	p.dmu.Unlock()
}

func (p *pipeline) high() {
	if n := int64(len(p.q)); n > p.hwm.Load() {
		p.hwm.Store(n)
	}
}

func (h *Hub) watch(ctx context.Context, st *store.Store) {
	wall, mono := clockNow()
	lb := &h.lb
	if !lb.wall.IsZero() {
		if d := wall.Sub(lb.wall) - (mono - lb.mono); d > clockSlack || d < -clockSlack {
			h.emit(catalog.ClockJump, "delta", d.Round(time.Millisecond))
		}
	} else {
		lb.reportedAt = mono
	}
	lb.wall, lb.mono = wall, mono
	if b := lb.boot.Load(); b != nil {
		_ = st.Heartbeat(ctx, b.id, wall)
	}
	if window := mono - lb.reportedAt; window >= reportEvery {
		lb.reportedAt = mono
		h.report(ctx, st, window.Round(time.Second))
	}
}

func (h *Hub) report(ctx context.Context, st *store.Store, window time.Duration) {
	p := h.pipe.Load()
	if p == nil {
		return
	}
	p.dmu.Lock()
	drops, shed := p.recent, p.shed
	p.recent, p.shed = map[lossKey]uint64{}, map[string]uint64{}
	p.dmu.Unlock()
	lost := map[string]store.Lost{}
	for log, n := range shed {
		l := lost[log]
		l.Dropped += int64(n)
		lost[log] = l
	}
	for k, n := range drops {
		l := lost[k.log]
		l.Dropped += int64(n)
		lost[k.log] = l
		h.emit(catalog.Dropped, "count", n, "provider", k.provider, "log", k.log, "window", window)
	}
	for k, s := range h.lb.lim.take() {
		log := cleanSource(s.log)
		l := lost[log]
		l.Suppressed += int64(s.n)
		lost[log] = l
		id := strconv.Quote(k.tmpl)
		if k.id != 0 {
			id = strconv.FormatUint(uint64(k.id), 10)
		}
		h.emit(catalog.Suppressed, "count", s.n, "provider", k.provider, "event", id, "log", log, "window", window)
	}
	if depth := p.hwm.Swap(0); depth >= queueCap/2 {
		h.emit(catalog.QueueHigh, "depth", depth, "cap", queueCap, "window", window)
	}
	_ = st.AddLost(ctx, lost)
}

const integrityEvery = 24 * time.Hour

func (h *Hub) checkIntegrity(ctx context.Context) error {
	st := h.store()
	if st == nil {
		return nil
	}
	start := time.Now()
	switch err := st.Check(ctx); {
	case errors.Is(err, store.ErrCorrupt):
		h.emit(catalog.IntegrityFailed, "err", err)
	case err != nil:
		return err
	default:
		h.emit(catalog.IntegrityOK, "took", time.Since(start).Round(time.Millisecond))
	}
	return nil
}
