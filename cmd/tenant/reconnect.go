package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
)

type reconnectMonitor struct {
	cfgDir               string
	feed                 chan<- string
	ctx                  context.Context
	log                  *slog.Logger
	fastEvery, slowEvery time.Duration
	running              atomic.Bool
}

const (
	reconnectFastTries = 5
	reconnectFastEvery = time.Minute
	reconnectSlowEvery = 5 * time.Minute
)

func (rm *reconnectMonitor) OnGenerationDown() {
	if rm == nil || rm.feed == nil {
		return
	}
	if ep, ok := rm.activeEndpoint(); ok && !strings.HasPrefix(ep, "http") {
		return
	}
	if !rm.running.CompareAndSwap(false, true) {
		return
	}
	go rm.loop()
}

func (rm *reconnectMonitor) loop() {
	defer rm.running.Store(false)
	rm.emit("⟳ generation unreachable — auto-reconnecting (5× every 1m, then every 5m)")
	fast, slow := reconnectFastEvery, reconnectSlowEvery
	if rm.fastEvery > 0 {
		fast = rm.fastEvery
	}
	if rm.slowEvery > 0 {
		slow = rm.slowEvery
	}
	for attempt := 1; ; attempt++ {
		interval := fast
		if attempt > reconnectFastTries {
			interval = slow
		}
		select {
		case <-rm.ctx.Done():
			return
		case <-time.After(interval):
		}

		ep, ok := rm.activeEndpoint()
		if !ok {
			rm.emit("⟳ reconnect stopped: no active model configured")
			return
		}
		pctx, cancel := context.WithTimeout(rm.ctx, 4*time.Second)
		up := reachable(pctx, ep+"/v1/models")
		cancel()
		if up {
			rm.emit(fmt.Sprintf("✓ generation reconnected: %s — resend your message", ep))
			return
		}
		next := "1m"
		if attempt+1 > reconnectFastTries {
			next = "5m"
		}
		rm.emit(fmt.Sprintf("⟳ reconnect attempt %d failed (%s unreachable) — retrying in %s", attempt, ep, next))
	}
}

func (rm *reconnectMonitor) activeEndpoint() (string, bool) {
	lc, err := loadLaunchConfig(rm.cfgDir)
	if err != nil {
		return "", false
	}
	p := lc.Active()
	if p == nil {
		return "", false
	}
	ep := firstNonEmpty(p.Endpoint, providerKinds[p.Kind].DefaultEndpoint)
	if ep == "" {
		return "", false
	}
	return ep, true
}

func (rm *reconnectMonitor) emit(s string) {
	if rm.log != nil {
		rm.log.Info("reconnect: " + s)
	}
	select {
	case rm.feed <- s:
	case <-rm.ctx.Done():
	}
}
