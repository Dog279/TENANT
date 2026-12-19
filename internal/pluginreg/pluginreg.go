package pluginreg

import (
	"fmt"
	"sort"
	"strings"
)

type Declared interface {
	PluginID() string
	ToolNames() []string
	ActionCategories() map[string]string
	PluginEvents() *Events
}

type Registry[D Declared] struct {
	list     []D
	byID     map[string]D
	byTool   map[string]string
	byAction map[string]string
}

type Rules struct {
	Categories []string
	Reserved   []string
}

func New[D Declared](rules Rules, ds ...D) (*Registry[D], error) {
	r := &Registry[D]{byID: map[string]D{}, byTool: map[string]string{}, byAction: map[string]string{}}
	cats := map[string]bool{}
	for _, c := range rules.Categories {
		cats[c] = true
	}
	for _, d := range ds {
		id := d.PluginID()
		switch {
		case strings.TrimSpace(id) == "" || id != strings.TrimSpace(id):
			return nil, fmt.Errorf("pluginreg: a plugin has an empty or padded id %q", id)
		case reserved(rules.Reserved, id):
			return nil, fmt.Errorf("pluginreg: plugin id %q is reserved by the host", id)
		}
		if _, dup := r.byID[id]; dup {
			return nil, fmt.Errorf("pluginreg: plugin %q is declared twice", id)
		}
		if err := checkEvents(id, d.PluginEvents()); err != nil {
			return nil, err
		}
		for _, tool := range d.ToolNames() {
			if owner, dup := r.byTool[tool]; dup {
				return nil, fmt.Errorf("pluginreg: tool %q is declared by both %q and %q", tool, owner, id)
			}
			r.byTool[tool] = id
		}
		actions := d.ActionCategories()
		names := make([]string, 0, len(actions))
		for a := range actions {
			names = append(names, a)
		}
		sort.Strings(names)
		for _, a := range names {
			if !cats[actions[a]] {
				return nil, fmt.Errorf("pluginreg: plugin %q files action %q under unknown category %q", id, a, actions[a])
			}
			if owner, dup := r.byAction[a]; dup {
				return nil, fmt.Errorf("pluginreg: action %q is declared by both %q and %q", a, owner, id)
			}
			r.byAction[a] = id
		}
		r.byID[id] = d
		r.list = append(r.list, d)
	}
	return r, nil
}

func MustNew[D Declared](rules Rules, ds ...D) *Registry[D] {
	r, err := New(rules, ds...)
	if err != nil {
		panic(err)
	}
	return r
}

func reserved(list []string, id string) bool {
	for _, r := range list {
		if p, ok := strings.CutSuffix(r, "*"); ok {
			if strings.HasPrefix(id, p) {
				return true
			}
		} else if r == id {
			return true
		}
	}
	return false
}

func (r *Registry[D]) All() []D { return append([]D(nil), r.list...) }

func (r *Registry[D]) Get(id string) (D, bool) {
	d, ok := r.byID[id]
	return d, ok
}

func (r *Registry[D]) OwnerOfTool(tool string) (string, bool) {
	id, ok := r.byTool[tool]
	return id, ok
}

func (r *Registry[D]) ActionCategory(action string) (string, bool) {
	id, ok := r.byAction[action]
	if !ok {
		return "", false
	}
	return r.byID[id].ActionCategories()[action], true
}

func (r *Registry[D]) Actions() map[string]string {
	out := make(map[string]string, len(r.byAction))
	for a := range r.byAction {
		cat, _ := r.ActionCategory(a)
		out[a] = cat
	}
	return out
}
