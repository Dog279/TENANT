package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"tenant/internal/lifecycle"
	"tenant/internal/model"
	"tenant/internal/peering"
	"tenant/internal/plugins/mcpremote"
	"tenant/internal/tui"
)

const (
	peerProbeInterval = 30 * time.Second
	peerProbeTimeout  = 8 * time.Second
	peerInboundFresh  = 2 * time.Minute
)

type peerHealthState struct {
	outProbed   bool
	outAlive    bool
	outLatency  time.Duration
	outErr      string
	outLastSeen time.Time
	inLastSeen  time.Time
	theirCaps   []string
	capsKnown   bool
}

type peerHealthRegistry struct {
	mu sync.Mutex
	m  map[string]*peerHealthState
}

func newPeerHealthRegistry() *peerHealthRegistry {
	return &peerHealthRegistry{m: map[string]*peerHealthState{}}
}

func (r *peerHealthRegistry) entryLocked(name string) *peerHealthState {
	s := r.m[name]
	if s == nil {
		s = &peerHealthState{}
		r.m[name] = s
	}
	return s
}

func (r *peerHealthRegistry) markInbound(name string) {
	if name == "" {
		return
	}
	r.mu.Lock()
	r.entryLocked(name).inLastSeen = time.Now()
	r.mu.Unlock()
}

func (r *peerHealthRegistry) markInboundGrant(name string, grant []string) {
	if name == "" || grant == nil {
		return
	}
	if len(grant) > 16 {
		return
	}
	r.mu.Lock()
	s := r.entryLocked(name)
	s.theirCaps = grant
	s.capsKnown = true
	s.inLastSeen = time.Now()
	r.mu.Unlock()
}

func (r *peerHealthRegistry) recordProbe(name string, alive bool, latency time.Duration, caps []string, err error) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.entryLocked(name)
	changed = !s.outProbed || s.outAlive != alive
	s.outProbed = true
	s.outAlive = alive
	s.outLatency = latency
	if err != nil {
		s.outErr = err.Error()
	} else {
		s.outErr = ""
	}
	if alive {
		s.outLastSeen = time.Now()
		if caps != nil {
			s.theirCaps = caps
			s.capsKnown = true
		}
	}
	return changed
}

func (r *peerHealthRegistry) tuiHealth() []tui.PeerHealth {
	type namedState struct {
		name string
		s    peerHealthState
	}
	r.mu.Lock()
	snap := make([]namedState, 0, len(r.m))
	for name, s := range r.m {
		snap = append(snap, namedState{name: name, s: *s})
	}
	r.mu.Unlock()

	now := time.Now()
	out := make([]tui.PeerHealth, 0, len(snap))
	for i := range snap {
		out = append(out, derivePeerHealth(snap[i].name, &snap[i].s, now))
	}
	return out
}

func derivePeerHealth(name string, s *peerHealthState, now time.Time) tui.PeerHealth {
	h := tui.PeerHealth{Name: name, TheirShare: s.theirCaps, TheirShareKnown: s.capsKnown}
	switch {
	case s.outProbed && s.outAlive:
		h.State = "alive"
		h.LastSeenUnix = s.outLastSeen.Unix()
		h.Detail = fmt.Sprintf("seen %s ago (%dms)", humanAgo(s.outLastSeen, now), s.outLatency.Milliseconds())
	case s.outProbed && !s.outAlive:
		h.State = "dead"
		h.Detail = "unreachable"
		if s.outErr != "" {
			h.Detail += ": " + shortErr(s.outErr)
		}
		if !s.inLastSeen.IsZero() && now.Sub(s.inLastSeen) < peerInboundFresh {
			h.State = "alive"
			h.LastSeenUnix = s.inLastSeen.Unix()
			h.Detail = "inbound " + humanAgo(s.inLastSeen, now) + " ago (we can't dial it)"
		}
	case !s.inLastSeen.IsZero() && now.Sub(s.inLastSeen) < peerInboundFresh:
		h.State = "alive"
		h.LastSeenUnix = s.inLastSeen.Unix()
		h.Detail = "inbound " + humanAgo(s.inLastSeen, now) + " ago"
	case !s.inLastSeen.IsZero():
		h.State = "unknown"
		h.LastSeenUnix = s.inLastSeen.Unix()
		h.Detail = "last inbound " + humanAgo(s.inLastSeen, now) + " ago"
	default:
		h.State = "unknown"
		h.Detail = "no contact yet"
	}
	return h
}

func humanAgo(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}

func shortErr(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

type peerHealthMonitor struct {
	cfgDir  string
	reg     *peerHealthRegistry
	loadErr string
}

func (m *peerHealthMonitor) run(ctx context.Context) {
	comp := lifecycle.Track(ctx, "peer heartbeat", lifecycle.Subsystem, "peering", lifecycle.Running, nil)
	defer comp.Set(lifecycle.Stopped, nil)
	t := time.NewTicker(peerProbeInterval)
	defer t.Stop()
	m.probeAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.probeAll(ctx)
		}
	}
}

func (m *peerHealthMonitor) probeAll(ctx context.Context) {
	store, err := peering.LoadStore(m.cfgDir)
	if err != nil {
		if err.Error() != m.loadErr {
			peering.HeartbeatStopped.Log(ctx, "err", err)
			lifecycle.Track(ctx, "peer heartbeat", lifecycle.Subsystem, "peering", lifecycle.Degraded, err)
		}
		m.loadErr = err.Error()
		return
	}
	if m.loadErr != "" {
		lifecycle.Track(ctx, "peer heartbeat", lifecycle.Subsystem, "peering", lifecycle.Running, nil)
	}
	m.loadErr = ""
	var wg sync.WaitGroup
	for _, p := range store.List() {
		if !p.Dial || p.URL == "" || p.Token == "" {
			continue
		}
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			lat, caps, perr := probePeerHello(ctx, p)
			if m.reg.recordProbe(p.Name, perr == nil, lat, caps, perr) {
				if perr != nil {
					peering.PeerDown.Log(ctx, "peer", p.Name, "url", p.URL, "err", perr)
				} else {
					peering.PeerUp.Log(ctx, "peer", p.Name, "url", p.URL, "latency", lat)
				}
			}
		}()
	}
	wg.Wait()
}

func probePeerHello(ctx context.Context, p *peering.Peer) (time.Duration, []string, error) {
	pctx, cancel := context.WithTimeout(ctx, peerProbeTimeout)
	defer cancel()
	start := time.Now()
	d, cleanup, err := mcpremote.OpenStatic(pctx, mcpremote.StaticConfig{
		ServerURL:   p.URL,
		Token:       p.Token,
		Label:       "probe:" + p.Name,
		TLS:         peering.PinnedTLSClientConfig(p.Fingerprint),
		UngateTools: peerFederationTools,
	}, mcpremote.Policy{})
	if err != nil {
		return time.Since(start), nil, err
	}
	defer cleanup()
	arg, _ := json.Marshal(helloProbeArgs{Grant: p.Share.Capabilities()})
	raw, derr := d.CallRawJSON(pctx, model.ToolCall{Name: "peer_hello", Arguments: arg})
	lat := time.Since(start)
	if derr != nil {
		return lat, nil, derr
	}
	return lat, parseHelloCaps(string(raw)), nil
}

type helloProbeArgs struct {
	Grant []string `json:"grant,omitempty"`
}

func parseHelloCaps(s string) []string {
	if len(s) > 8192 {
		return nil
	}
	var h struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(s), &h); err != nil {
		return nil
	}
	if len(h.Capabilities) > 16 {
		return nil
	}
	return h.Capabilities
}
