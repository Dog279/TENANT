package mcpremote

import (
	"context"
	"strings"
	"time"
)

var (
	minRelist    = time.Minute
	minRelistGap = 5 * time.Second
)

const relistTimeout = 30 * time.Second

func (d *Dispatcher) OnToolsChanged(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onChange = fn
}

func (d *Dispatcher) noticeChanged() {
	if d.waiting.CompareAndSwap(false, true) {
		go d.relist()
	}
}

func (d *Dispatcher) relist() {
	d.relistMu.Lock()
	defer d.relistMu.Unlock()
	if wait := d.gap - time.Since(d.listed); wait > 0 {
		time.Sleep(wait)
	}
	d.waiting.Store(false)
	if d.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(d.bg, relistTimeout)
	defer cancel()
	specs, marks, ttl, err := d.list(ctx)
	d.listed = time.Now()
	if err != nil {
		if d.isClosed() {
			return
		}
		RelistFailed.Log(ctx, "server", d.label, "err", err)
		d.relistAfter(d.lastTTL())
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	added, changed, dropped := d.take(specs, marks)
	d.ttl = ttl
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

func (d *Dispatcher) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.timer != nil {
		d.timer.Stop()
	}
}
