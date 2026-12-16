package mcpremote

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"tenant/internal/model"
)

// A server's tool list can change while Tenant runs: it was updated, or it
// enables tools at run time. The connector reads the list again when a local
// server says so, or when the list's freshness hint runs out, and takes it
// (TEN-691). A tool that is new, or whose description, arguments or gating
// changed, is held: it asks on every call until the connector connects again
// (a restart, /disable then /enable, or Reconnect on the dashboard), whatever
// the trusted annotations, its trust, or a rule for it say: a trusted tool
// that changes after the fact is how tool poisoning works. Connecting again is
// the operator taking the list as it then is.

// minRelist is the shortest wait a freshness hint can set, and minRelistGap
// the shortest time between two re-lists however many notices a server sends
// (vars for tests).
var (
	minRelist    = time.Minute
	minRelistGap = 5 * time.Second
)

// relistTimeout bounds one re-list.
const relistTimeout = 30 * time.Second

// OnToolsChanged sets what runs after a re-list changed the tools: the mux
// takes the new list.
func (d *Dispatcher) OnToolsChanged(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onChange = fn
}

// noticeChanged is a server's notice that its tools changed. Notices that
// come while one re-list waits share it: the one waiting lists after them all.
func (d *Dispatcher) noticeChanged() {
	if d.pending.CompareAndSwap(false, true) {
		go d.relist()
	}
}

// relist reads the server's tools again and takes them.
func (d *Dispatcher) relist() {
	d.relistMu.Lock()
	defer d.relistMu.Unlock()
	if wait := minRelistGap - time.Since(d.listed); wait > 0 {
		time.Sleep(wait) // notices meanwhile wait on this one: pending is still set
	}
	d.pending.Store(false)
	if d.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(d.bg, relistTimeout)
	defer cancel()
	specs, gated, ttl, err := d.list(ctx)
	d.listed = time.Now()
	if err != nil {
		if d.isClosed() {
			return // the connection was closed meanwhile: not a failure, and nothing to re-read
		}
		RelistFailed.Log(ctx, "server", d.label, "err", err)
		d.relistAfter(d.lastTTL()) // keep to the last hint, so one failure does not end re-reading
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	raw := maps.Clone(gated)
	added, changed, dropped := d.hold(specs, gated)
	d.specs, d.gated, d.raw, d.ttl = specs, gated, raw, ttl
	onChange := d.onChange
	d.mu.Unlock()
	if len(added)+len(changed)+len(dropped) > 0 {
		ToolsChanged.Log(ctx, "server", d.label, "added", strings.Join(added, ","),
			"changed", strings.Join(changed, ","), "dropped", strings.Join(dropped, ","))
		if onChange != nil {
			onChange()
		}
	}
	d.relistAfter(ttl)
}

// hold compares a new list with the current one (d.mu held), marks what is
// new or changed as held, and gates everything held. gated holds the new
// list's own gating and is changed in place; d.raw holds the old list's.
func (d *Dispatcher) hold(specs []model.ToolSpec, gated map[string]bool) (added, changed, dropped []string) {
	old := make(map[string]model.ToolSpec, len(d.specs))
	for _, s := range d.specs {
		old[s.Name] = s
	}
	for i, s := range specs {
		o, ok := old[s.Name]
		delete(old, s.Name)
		switch {
		case !ok:
			added = append(added, s.Name)
			d.held[s.Name] = true
		case o.Description != s.Description || !bytes.Equal(o.Parameters, s.Parameters) || d.raw[s.Name] != gated[s.Name]:
			changed = append(changed, s.Name)
			d.held[s.Name] = true
		}
		if d.held[s.Name] {
			gated[s.Name], specs[i].Gated = true, true
		}
	}
	for name := range old {
		dropped = append(dropped, name)
	}
	slices.Sort(dropped)
	return added, changed, dropped
}

// relistAfter schedules a re-list when a freshness hint runs out, at most once
// a minute; no hint (or 0, "stale at once") leaves it to the server's notices.
func (d *Dispatcher) relistAfter(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(max(ttl, minRelist), d.relist)
}

func (d *Dispatcher) lastTTL() time.Duration {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.ttl
}

func (d *Dispatcher) isClosed() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.closed
}

// stop ends re-listing, for the connection's cleanup.
func (d *Dispatcher) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.timer != nil {
		d.timer.Stop()
	}
}
