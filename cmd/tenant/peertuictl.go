package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"tenant/internal/peering"
	"tenant/internal/tui"
)

type peerTUIControl struct {
	cfgDir    string
	serve     func(addr string) (string, error)
	reconnect func()
	stats     func() []tui.PeerFedStat
	health    func() []tui.PeerHealth
}

func (p peerTUIControl) Stats() []tui.PeerFedStat {
	if p.stats == nil {
		return nil
	}
	return p.stats()
}

func (p peerTUIControl) Health() []tui.PeerHealth {
	if p.health == nil {
		return nil
	}
	return p.health()
}

func peerFedStatsView(mux *toolMux) func() []tui.PeerFedStat {
	return func() []tui.PeerFedStat {
		src := mux.FederationStats()
		out := make([]tui.PeerFedStat, len(src))
		for i, s := range src {
			out[i] = tui.PeerFedStat{
				Peer: s.Peer, Queries: s.Queries, Hits: s.Hits,
				Denied: s.Denied, Errors: s.Errors, Empty: s.Empty, Bytes: s.Bytes,
			}
		}
		return out
	}
}

func (p peerTUIControl) Serve(addr string) (string, error) {
	if p.serve == nil {
		return "", fmt.Errorf("peer serve isn't available in this session")
	}
	return p.serve(addr)
}

func (p peerTUIControl) Reconnect() (int, error) {
	if p.reconnect == nil {
		return 0, fmt.Errorf("peer reconnect isn't available in this session")
	}
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, pr := range s.List() {
		if pr.Dial && pr.URL != "" && pr.Token != "" {
			n++
		}
	}
	p.reconnect()
	return n, nil
}

func (p peerTUIControl) List() []tui.PeerInfo {
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return nil
	}
	out := make([]tui.PeerInfo, 0)
	for _, pr := range s.List() {
		out = append(out, peerInfoView(pr))
	}
	return out
}

func (p peerTUIControl) Show(name string) (tui.PeerInfo, bool) {
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return tui.PeerInfo{}, false
	}
	pr, ok := s.Get(name)
	if !ok {
		return tui.PeerInfo{}, false
	}
	return peerInfoView(pr), true
}

func (p peerTUIControl) Remove(name string) (bool, error) {
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return false, err
	}
	if _, ok := s.Get(name); !ok {
		return false, nil
	}
	return true, s.Remove(name)
}

func (p peerTUIControl) Rename(old, newName string) error {
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return err
	}
	return s.Rename(old, newName)
}

func (p peerTUIControl) SetShare(name, capability string, allow bool) (tui.PeerInfo, error) {
	s, err := peering.LoadStore(p.cfgDir)
	if err != nil {
		return tui.PeerInfo{}, err
	}
	if err := s.SetShare(name, capability, allow); err != nil {
		return tui.PeerInfo{}, err
	}
	pr, _ := s.Get(name)
	return peerInfoView(pr), nil
}

func (p peerTUIControl) Invite(label, url string) (string, func(context.Context) (string, error), error) {
	pin, err := peering.GeneratePIN()
	if err != nil {
		return "", nil, err
	}
	lc, err := loadLaunchConfig(p.cfgDir)
	if err != nil {
		return "", nil, err
	}
	id := strings.TrimSpace(lc.InstanceID)
	if id == "" {
		if id, err = peering.NewInstanceID(); err != nil {
			return "", nil, err
		}
		lc.InstanceID = id
		if err := lc.Save(p.cfgDir); err != nil {
			return "", nil, fmt.Errorf("save instance id: %w", err)
		}
	}
	overlay := lc.Peer.Transport == "overlay"
	selfName, _ := os.Hostname()
	if selfName == "" {
		selfName = "tenant"
	}
	run := func(ctx context.Context) (string, error) {
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		pr, err := peering.RequestPair(reqCtx, url, peering.PairRequest{Name: selfName, InstanceID: id, PIN: pin}, overlay)
		if err != nil {
			return "", err
		}
		s, err := peering.LoadStore(p.cfgDir)
		if err != nil {
			return "", err
		}
		if err := s.Put(&peering.Peer{
			Name:        label,
			InstanceID:  pr.InstanceID,
			URL:         url,
			Dial:        true,
			Token:       pr.Token,
			Fingerprint: pr.Fingerprint,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			return "", err
		}
		if p.reconnect != nil {
			p.reconnect()
		}
		return fmt.Sprintf("paired with %s (%s) — folding its shared knowledge into your search (wiki_search now also covers it; peer hits flagged trust-but-verify)", label, pr.Name), nil
	}
	return peering.FormatPIN(pin), run, nil
}

func peerInfoView(pr *peering.Peer) tui.PeerInfo {
	ts := "set"
	switch {
	case pr.Token == "" && pr.PendingToken == "":
		ts = "revoked"
	case pr.PendingToken != "":
		ts = "rotating"
	}
	return tui.PeerInfo{
		Name:       pr.Name,
		InstanceID: pr.InstanceID,
		URL:        pr.URL,
		Dial:       pr.Dial,
		TokenState: ts,
		Share: map[string]bool{
			"wiki":   pr.Share.Wiki,
			"memory": pr.Share.Memory,
			"skills": pr.Share.Skills,
			"exec":   pr.Share.Exec,
			"llm":    pr.Share.LLM,
		},
	}
}
