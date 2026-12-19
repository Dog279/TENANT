package logs

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
)

const (
	queueCap = 64 << 10
	batchMax = 512
)

var (
	batchEvery = 100 * time.Millisecond
	closeWait  = 2 * time.Second
)

var errClosed = errors.New("logs: the log book is closed")

type pipeline struct {
	h      *Hub
	st     *store.Store
	q      chan *event.Event
	urgent chan auditReq

	mu     sync.RWMutex
	closed bool

	stop, done chan struct{}
	ctx        context.Context
	cancel     context.CancelFunc

	dmu    sync.Mutex
	recent map[lossKey]uint64
	shed   map[string]uint64
	hwm    atomic.Int64

	out outage
	bg  sync.WaitGroup
}

type auditReq struct {
	e    *event.Event
	done chan error
}

func (h *Hub) AttachStore(st *store.Store) {
	p := newPipeline(h, st)
	go p.run()
	if old := h.pipe.Swap(p); old != nil {
		old.close()
	}
}

func newPipeline(h *Hub, st *store.Store) *pipeline {
	ctx, cancel := context.WithCancel(context.Background())
	return &pipeline{h: h, st: st, q: make(chan *event.Event, queueCap), urgent: make(chan auditReq),
		stop: make(chan struct{}), done: make(chan struct{}), ctx: ctx, cancel: cancel,
		recent: map[lossKey]uint64{}, shed: map[string]uint64{}}
}

func (p *pipeline) logEntry(e Entry) bool {
	e.Source = cleanSource(e.Source)
	if e.At.IsZero() {
		e.At = p.h.now()
	}
	ev := EventFromEntry(e)
	return p.enqueue(context.Background(), &ev)
}

func cleanSource(s string) string {
	if ValidSource(s) {
		return s
	}
	if n := NormalizeSource(s); n != "" {
		return n
	}
	return DefaultSource
}

func (p *pipeline) enqueue(ctx context.Context, e *event.Event) bool {
	if e.Log == store.SecurityLog {
		return !errors.Is(p.audit(ctx, e), errClosed)
	}
	if !p.admit(e) || !p.h.lb.lim.allow(e) {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return false
	}
	select {
	case p.q <- e:
		p.high()
		return true
	default:
	}
	if e.Channel == event.Operational {
		t := time.NewTimer(time.Millisecond)
		defer t.Stop()
		select {
		case p.q <- e:
			p.high()
			return true
		case <-t.C:
		}
	}
	p.drop(e)
	return true
}

func (p *pipeline) audit(ctx context.Context, e *event.Event) error {
	r := auditReq{e: e, done: make(chan error, 1)}
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return errClosed
	}
	select {
	case p.urgent <- r:
	case <-ctx.Done():
		p.mu.RUnlock()
		return ctx.Err()
	}
	p.mu.RUnlock()
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipeline) run() {
	defer close(p.done)
	t := time.NewTicker(batchEvery)
	defer t.Stop()
	batch := make([]event.Event, 0, batchMax)
	for {
		select {
		case e := <-p.q:
			if batch = append(batch, *e); len(batch) < batchMax {
				continue
			}
		case r := <-p.urgent:
			if batch = p.take(batch); r.e != nil {
				batch = append(batch, *r.e)
			}
			r.done <- p.flush(batch)
			batch = batch[:0]
			continue
		case <-t.C:
		case <-p.stop:
			p.flush(p.take(batch))
			return
		}
		p.flush(batch)
		batch = batch[:0]
	}
}

func (p *pipeline) take(batch []event.Event) []event.Event {
	for n := len(p.q); n > 0; n-- {
		batch = append(batch, *<-p.q)
	}
	return batch
}

func (p *pipeline) flush(batch []event.Event) error {
	if len(batch) == 0 {
		return nil
	}
	entries := make([]Entry, 0, len(batch))
	for i := range batch {
		e := &batch[i]
		p.h.scrubEvent(e, p.h.opts.MaxFieldBytes)
		e.Log = cleanSource(e.Log)
		if e.Proc.PID == 0 {
			e.Proc = process()
		}
		if e.Channel == event.Operational {
			entries = append(entries, EntryFromEvent(*e))
		}
	}
	p.mirrored(p.h.mirror(entries))
	err := p.commit(batch)
	p.h.feed(entries)
	return err
}

func (p *pipeline) close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	close(p.stop)
	select {
	case <-p.done:
	case <-time.After(closeWait):
		p.cancel()
		<-p.done
	}
	p.cancel()
	p.bg.Wait()
	_ = p.st.Close()
}

func (h *Hub) mirror(entries []Entry) (err string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ""
	}
	for _, en := range entries {
		s := h.sourceLocked(en.Source, true)
		if h.root != "" {
			if h.writeLocked(s, en.At, en.Line()); err == "" {
				err = s.err
			}
		}
	}
	return err
}

func (h *Hub) feed(entries []Entry) {
	if len(entries) == 0 {
		return
	}
	h.mu.Lock()
	if !h.closed {
		for _, en := range entries {
			h.appendLocked(en)
		}
	}
	h.mu.Unlock()
	h.wake()
}
