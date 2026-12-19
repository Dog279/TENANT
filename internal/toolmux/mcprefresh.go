package toolmux

import (
	"reflect"
	"slices"

	"tenant/internal/model"
	"tenant/internal/plugins/mcpremote"
)

func (m *Mux) SetOnToolsChanged(fn func()) {
	m.mu.Lock()
	m.onToolsChanged = fn
	m.mu.Unlock()
}

func (m *Mux) watchToolsLocked(label string, p Plugin) {
	if w, ok := p.(interface{ OnToolsChanged(func()) }); ok {
		w.OnToolsChanged(func() { m.refreshMCP(label, p) })
	}
}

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

func (m *Mux) refreshMCP(label string, p Plugin) {
	var notify func()
	defer func() {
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
		return
	}
	enabled, seen := m.replaceToolsLocked(label, fresh)
	m.addToolsLocked(label, p, fresh, enabled || !seen)
	m.refreshFederationDescLocked()
	m.applyTrustLocked(label)
	m.toolEmbeddings = nil
	notify = m.onToolsChanged
}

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
			enabled = false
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
