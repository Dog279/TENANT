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
	enabled, seen := m.replaceToolsLocked(label, fresh)
	m.addToolsLocked(label, p, fresh, enabled || !seen)
	m.refreshFederationDescLocked()
	m.applyTrustLocked(label)
	m.toolEmbeddings = nil
	notify = m.onToolsChanged
}

// replaceToolsLocked gives label's tools their new specs and drops the ones
// that are gone, taking each kept name out of fresh: what is left there is new.
// It reports whether any of label's tools was enabled, and whether it had any.
func (m *Mux) replaceToolsLocked(label string, fresh map[string]model.ToolSpec) (enabled, seen bool) {
	kept := m.order[:0]
	for _, n := range m.order {
		e := m.byName[n]
		if e == nil || e.Plugin != label {
			kept = append(kept, n)
			continue
		}
		enabled, seen = enabled || e.enabled, true
		delete(m.baseDesc, n)
		s, ok := fresh[n]
		if !ok {
			delete(m.byName, n)
			continue
		}
		e.spec = s
		delete(fresh, n)
		kept = append(kept, n)
	}
	m.order = kept
	return enabled, seen
}

// addToolsLocked brings label's new tools in, in name order: on as the
// connector's others are, unless the operator saved a state for the name or
// the connector is denied. A name another plugin owns is left to it. A name
// new to the mux is new to the model, so the connector holds it as new even
// when it is not new to the connector (another connector served the name
// until it dropped it or was removed): the model sees a placeholder until the
// owner confirms this connector's definition.
func (m *Mux) addToolsLocked(label string, p Plugin, fresh map[string]model.ToolSpec, on bool) {
	h, _ := p.(interface {
		HoldNew(name string) (model.ToolSpec, bool)
	})
	names := make([]string, 0, len(fresh))
	for n := range fresh {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if _, exists := m.byName[n]; exists {
			continue
		}
		enabled := on
		if v, ok := m.savedStates[n]; ok {
			enabled = v
		}
		if m.mcpTrust[label] == mcpremote.TrustDeny {
			enabled = false // a denied connector's tools stay hidden, as at adoption
		}
		s := fresh[n]
		if h != nil {
			if held, ok := h.HoldNew(n); ok {
				s = held
			}
		}
		m.order = append(m.order, n)
		m.byName[n] = &toolEntry{spec: s, owner: p, Plugin: label, enabled: enabled}
	}
}
