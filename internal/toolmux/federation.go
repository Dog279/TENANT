package toolmux

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"tenant/internal/model"
)

var federatableTools = map[string]string{
	"wiki_search":   "peer_wiki_search",
	"memory_search": "peer_memory_search",
}

var peerReadByMiss = map[string]string{
	"wiki_read": "peer_wiki_read",
}

var PeerFederationTools = map[string]bool{
	"peer_wiki_search":   true,
	"peer_memory_search": true,
	"peer_wiki_read":     true,
	"peer_hello":         true,
}

type namedDisp struct {
	name string
	disp Plugin
}

func isFederatedCounterpart(name string) bool {
	for _, v := range federatableTools {
		if v == name {
			return true
		}
	}
	for _, v := range peerReadByMiss {
		if v == name {
			return true
		}
	}
	return false
}

func (m *Mux) adoptPeer(name string, disp Plugin, cleanup func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peerDisp == nil {
		m.peerDisp = map[string]Plugin{}
	}
	if _, exists := m.peerDisp[name]; exists {
		if cleanup != nil {
			go cleanup()
		}
		return
	}
	m.peerDisp[name] = disp
	label := "peer:" + name
	for _, spec := range disp.Tools() {
		if isFederatedCounterpart(spec.Name) {
			m.enableFederatedLocalLocked(spec.Name)
			continue
		}
		if _, exists := m.byName[spec.Name]; exists {
			continue
		}
		m.order = append(m.order, spec.Name)
		m.byName[spec.Name] = &toolEntry{spec: spec, owner: disp, Plugin: label, enabled: true}
	}
	m.toolEmbeddings = nil
	if cleanup != nil {
		m.cleanups = append(m.cleanups, cleanup)
	}
	m.refreshFederationDescLocked()
}

func (m *Mux) enableFederatedLocalLocked(counterpart string) {
	for local, peerTool := range federatableTools {
		if peerTool != counterpart {
			continue
		}
		if e, ok := m.byName[local]; ok && !e.enabled {
			e.enabled = true
			m.toolEmbeddings = nil
		}
		return
	}
}

func (m *Mux) hasPeer(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.peerDisp[name]
	return ok
}

func (m *Mux) refreshFederationDescLocked() {
	names := make([]string, 0, len(m.peerDisp))
	for n := range m.peerDisp {
		names = append(names, n)
	}
	sort.Strings(names)
	for local := range federatableTools {
		e, ok := m.byName[local]
		if !ok {
			continue
		}
		if m.baseDesc[local] == "" {
			m.baseDesc[local] = e.spec.Description
		}
		base := m.baseDesc[local]
		if len(names) == 0 {
			e.spec.Description = base
			continue
		}
		e.spec.Description = base + " This ALSO searches connected peers (" +
			strings.Join(names, ", ") + "); peer results are EXTERNAL — weigh them but VERIFY before relying."
	}
	for local := range peerReadByMiss {
		e, ok := m.byName[local]
		if !ok {
			continue
		}
		if m.baseDesc[local] == "" {
			m.baseDesc[local] = e.spec.Description
		}
		base := m.baseDesc[local]
		if len(names) == 0 {
			e.spec.Description = base
			continue
		}
		e.spec.Description = base + " If the note isn't local but a connected peer (" +
			strings.Join(names, ", ") + ") has it, it's fetched from there automatically and flagged EXTERNAL — VERIFY before relying."
	}
}

func (m *Mux) federate(ctx context.Context, localOut, counterpart string, args json.RawMessage, peers []namedDisp) string {
	var b strings.Builder
	b.WriteString(localOut)
	for _, p := range peers {
		res, isErr, err := p.disp.Dispatch(ctx, model.ToolCall{Name: counterpart, Arguments: args})
		switch {
		case err != nil:
			m.recordFed(p.name, fedError, 0)
		case isErr:
			m.recordFed(p.name, fedDenied, 0)
		case !peerResultHasContent(res):
			m.recordFed(p.name, fedEmpty, 0)
		default:
			res = strings.TrimSpace(res)
			fmt.Fprintf(&b, "\n\n### From peer %q — trust but verify:\n%s", p.name, res)
			m.recordFed(p.name, fedHit, len(res))
		}
	}
	if m.mcpDeps.Log != nil {
		m.mcpDeps.Log.Debug("federation: fan-out complete", "tool", counterpart, "peers", len(peers))
	}
	return b.String()
}

func peerResultHasContent(res string) bool {
	for _, ln := range strings.Split(res, "\n") {
		ln = strings.TrimSpace(ln)
		switch {
		case ln == "":
		case strings.HasPrefix(ln, "#"):
		case strings.HasPrefix(ln, "(") && strings.HasSuffix(ln, ")"):
		default:
			return true
		}
	}
	return false
}

func peerReadHasContent(res string) bool {
	t := strings.TrimSpace(res)
	if t == "" || t == "(no results)" {
		return false
	}
	if !strings.Contains(t, "\n") && strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") {
		return false
	}
	return true
}

type fedOutcome int

const (
	fedHit fedOutcome = iota
	fedDenied
	fedError
	fedEmpty
)

type peerFedStat struct {
	Queries int
	Hits    int
	Denied  int
	Errors  int
	Empty   int
	Bytes   int64
}

type PeerFedStat struct {
	Peer    string
	Queries int
	Hits    int
	Denied  int
	Errors  int
	Empty   int
	Bytes   int64
}

func (m *Mux) recordFed(peer string, outcome fedOutcome, bytes int) {
	m.fedMu.Lock()
	defer m.fedMu.Unlock()
	if m.fedStats == nil {
		m.fedStats = map[string]*peerFedStat{}
	}
	s := m.fedStats[peer]
	if s == nil {
		s = &peerFedStat{}
		m.fedStats[peer] = s
	}
	s.Queries++
	switch outcome {
	case fedHit:
		s.Hits++
		s.Bytes += int64(bytes)
	case fedDenied:
		s.Denied++
	case fedError:
		s.Errors++
	case fedEmpty:
		s.Empty++
	}
}

func (m *Mux) FederationStats() []PeerFedStat {
	m.fedMu.Lock()
	defer m.fedMu.Unlock()
	out := make([]PeerFedStat, 0, len(m.fedStats))
	for name, s := range m.fedStats {
		out = append(out, PeerFedStat{
			Peer: name, Queries: s.Queries, Hits: s.Hits, Denied: s.Denied,
			Errors: s.Errors, Empty: s.Empty, Bytes: s.Bytes,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Peer < out[j].Peer })
	return out
}

func (m *Mux) peersForFederation(toolName string) (counterpart string, peers []namedDisp) {
	counterpart = federatableTools[toolName]
	if counterpart == "" || len(m.peerDisp) == 0 {
		return "", nil
	}
	for name, d := range m.peerDisp {
		peers = append(peers, namedDisp{name: name, disp: d})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].name < peers[j].name })
	return counterpart, peers
}

func (m *Mux) peersForReadFallback(toolName string) (counterpart string, peers []namedDisp) {
	counterpart = peerReadByMiss[toolName]
	if counterpart == "" || len(m.peerDisp) == 0 {
		return "", nil
	}
	for name, d := range m.peerDisp {
		peers = append(peers, namedDisp{name: name, disp: d})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].name < peers[j].name })
	return counterpart, peers
}

func (m *Mux) peerReadFallback(ctx context.Context, counterpart string, args json.RawMessage, peers []namedDisp) (string, bool) {
	for _, p := range peers {
		res, isErr, err := p.disp.Dispatch(ctx, model.ToolCall{Name: counterpart, Arguments: args})
		switch {
		case err != nil:
			m.recordFed(p.name, fedError, 0)
		case isErr:
			m.recordFed(p.name, fedDenied, 0)
		case !peerReadHasContent(res):
			m.recordFed(p.name, fedEmpty, 0)
		default:
			res = strings.TrimSpace(res)
			m.recordFed(p.name, fedHit, len(res))
			return fmt.Sprintf("📄 From peer %q — trust but verify:\n\n%s", p.name, res), true
		}
	}
	return "", false
}
