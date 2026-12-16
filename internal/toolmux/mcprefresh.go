package toolmux

import (
	"reflect"
	"slices"

	"tenant/internal/model"
	"tenant/internal/plugins/mcpremote"
)

// SetOnToolsChanged sets what hears that a connector's tools came into the mux
// or changed, after the change and without the mux's lock: the `mcp serve`
// bridge tells its clients their tool list changed (TEN-691). Unlike
// SetOnChange it saves nothing, so a server's own changes cannot make Tenant
// write the operator's settings.
func (m *Mux) SetOnToolsChanged(fn func()) {
	m.mu.Lock()
	m.onToolsChanged = fn
	m.mu.Unlock()
}

// watchToolsLocked makes a connector's re-read tool list come into the mux
// (TEN-691). m.mu is held; the hook runs later, without it.
func (m *Mux) watchToolsLocked(label string, p Plugin) {
	if w, ok := p.(interface{ OnToolsChanged(func()) }); ok {
		w.OnToolsChanged(func() { m.refreshMCP(label, p) })
	}
}

// replaced reports whether label's tools now belong to another dispatcher than
// p (m.mu held). Dispatchers are compared only when their type allows it.
func (m *Mux) replaced(label string, p Plugin) bool {
	for _, e := range m.byName {
		if e.Plugin != label {
			continue
		}
		t := reflect.TypeOf(e.owner)
		return t != reflect.TypeOf(p) || !t.Comparable() || any(e.owner) != any(p)
	}
	return false
}

// refreshMCP takes a connector's new tool list: a changed spec replaces the
// old, a gone tool leaves, and a new one comes in as the connector's others
// are (enabled or not), unless the operator turned it off by name or the
// connector is denied. First-registrant-wins as at adoption: a new name another
// plugin owns is left to it. The agent sees the change at its next turn.
func (m *Mux) refreshMCP(label string, p Plugin) {
	var notify func()
	defer func() { // after the unlock below
		if notify != nil {
			notify()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.activated[label] {
		return
	}
	fresh := map[string]model.ToolSpec{}
	for _, s := range p.Tools() {
		fresh[s.Name] = s
	}
	if m.replaced(label, p) {
		return // a hook from a connection that has since been replaced
	}
	enabled, seen := false, false
	kept := m.order[:0]
	for _, n := range m.order {
		e := m.byName[n]
		if e == nil || e.Plugin != label {
			kept = append(kept, n)
			continue
		}
		enabled, seen = enabled || e.enabled, true
		s, ok := fresh[n]
		if !ok {
			delete(m.byName, n)
			delete(m.baseDesc, n)
			continue
		}
		e.spec = s
		delete(m.baseDesc, n)
		delete(fresh, n)
		kept = append(kept, n)
	}
	m.order = kept
	names := make([]string, 0, len(fresh))
	for n := range fresh {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if _, exists := m.byName[n]; exists {
			continue
		}
		on := enabled || !seen
		if v, ok := m.savedStates[n]; ok {
			on = v
		}
		if m.mcpTrust[label] == mcpremote.TrustDeny {
			on = false // a denied connector's tools stay hidden, as at adoption
		}
		m.order = append(m.order, n)
		m.byName[n] = &toolEntry{spec: fresh[n], owner: p, Plugin: label, enabled: on}
	}
	m.refreshFederationDescLocked()
	m.applyTrustLocked(label)
	m.toolEmbeddings = nil
	notify = m.onToolsChanged
}
