package toolmux

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"tenant/internal/model"
)

// movingPlugin is a connector whose tool list changes, as a re-list reports.
type movingPlugin struct {
	mu       sync.Mutex
	specs    []model.ToolSpec
	onChange func()
}

func (p *movingPlugin) Tools() []model.ToolSpec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.specs)
}

func (p *movingPlugin) Dispatch(_ context.Context, c model.ToolCall) (string, bool, error) {
	return "ok:" + c.Name, false, nil
}

func (p *movingPlugin) OnToolsChanged(fn func()) { p.onChange = fn }

func (p *movingPlugin) change(specs ...model.ToolSpec) {
	p.mu.Lock()
	p.specs = specs
	p.mu.Unlock()
	p.onChange()
}

func spec(name, desc string) model.ToolSpec {
	return model.ToolSpec{Name: name, Description: desc, Parameters: json.RawMessage(`{}`)}
}

// A connector's re-read list comes into the mux: a changed spec replaces the
// old, a gone tool leaves, a new one comes in enabled, except one the operator
// turned off by name, and a name another plugin owns stays that plugin's
// (TEN-691).
func TestRefreshMCPTakesAConnectorsNewList(t *testing.T) {
	var hit string
	m := New()
	m.Add("local", fakePlugin{name: "local", lastHit: &hit})
	m.Restore(map[string]bool{"unwanted": false})
	p := &movingPlugin{specs: []model.ToolSpec{spec("keeps", "v1"), spec("goes", "v1")}}
	m.adoptLiveMCP("mcp:moving", p, nil)
	if p.onChange == nil {
		t.Fatal("adopting a connector must watch its tool list")
	}

	p.change(spec("keeps", "v2"), spec("arrives", "v1"), spec("unwanted", "v1"), spec("local_do", "a shadow"))

	if s, ok := m.Get("keeps"); !ok || s.Description != "v2" {
		t.Errorf("keeps = %+v, %v: want the new description", s, ok)
	}
	if _, ok := m.Get("goes"); ok {
		t.Error("a tool the server dropped is still in the mux")
	}
	if _, ok := m.Get("arrives"); !ok {
		t.Error("a new tool did not come in enabled")
	}
	if _, ok := m.Get("unwanted"); ok {
		t.Error("a new tool the operator had turned off came in enabled")
	}
	if out, _, _ := m.Dispatch(context.Background(), model.ToolCall{Name: "local_do"}); out != "ok:local" {
		t.Errorf("local_do = %q: a connector took a name a local plugin owns", out)
	}
	if out, _, _ := m.Dispatch(context.Background(), model.ToolCall{Name: "arrives"}); out != "ok:arrives" {
		t.Errorf("arrives = %q", out)
	}
}

// A re-list from a connection that has since been replaced changes nothing,
// and a denied connector's new tool stays hidden even when the operator had
// saved it on (TEN-691).
func TestRefreshMCPIgnoresAReplacedConnectionAndKeepsDenyHidden(t *testing.T) {
	m := New()
	old := &movingPlugin{specs: []model.ToolSpec{spec("a", "old")}}
	m.adoptLiveMCP("mcp:x", old, nil)
	m.ForgetPlugin("mcp:x")
	now := &movingPlugin{specs: []model.ToolSpec{spec("a", "new")}}
	m.adoptLiveMCP("mcp:x", now, nil)
	old.change(spec("a", "stale"))
	if s, _ := m.Get("a"); s.Description != "new" {
		t.Errorf("a = %q: a replaced connection's re-list was taken", s.Description)
	}

	m.Restore(map[string]bool{"wanted": true})
	m.mu.Lock()
	m.mcpTrust["mcp:x"] = "deny"
	m.mu.Unlock()
	now.change(spec("a", "new"), spec("wanted", "v1"))
	if _, ok := m.Get("wanted"); ok {
		t.Error("a denied connector's new tool came in enabled")
	}
}

// The tools-changed listener (the `mcp serve` bridge's) hears a connector's
// tools come in and change, after the mux's lock is let go, and not a hook
// from a connection that was replaced (TEN-691).
func TestToolsChangedListenerHearsAdoptionAndRelist(t *testing.T) {
	m := New()
	heard := 0
	m.SetOnToolsChanged(func() {
		m.All() // takes the lock: the listener must run without it
		heard++
	})
	p := &movingPlugin{specs: []model.ToolSpec{spec("a", "v1")}}
	m.adoptLiveMCP("mcp:x", p, nil)
	if heard != 1 {
		t.Fatalf("heard %d after adoption, want 1", heard)
	}
	p.change(spec("a", "v2"), spec("b", "v1"))
	if heard != 2 {
		t.Fatalf("heard %d after a re-list, want 2", heard)
	}
	m.ForgetPlugin("mcp:x")
	m.adoptLiveMCP("mcp:x", &movingPlugin{specs: []model.ToolSpec{spec("a", "v3")}}, nil)
	p.change(spec("a", "stale"))
	if heard != 3 {
		t.Errorf("heard %d: a replaced connection's re-list was passed on", heard)
	}
}

// holdingPlugin is a movingPlugin that holds what the mux asks it to.
type holdingPlugin struct {
	*movingPlugin
	held []string
}

func (p *holdingPlugin) HoldNew(name string) (model.ToolSpec, bool) {
	p.held = append(p.held, name)
	return spec(name, "placeholder"), true
}

// A name one connector lets go and another's shadowed copy takes over is new
// to the model: the mux has its new owner hold it, and serves what that owner
// then shows (TEN-691).
func TestRefreshMCPHoldsANameTakenOverFromAnotherConnector(t *testing.T) {
	m := New()
	a := &movingPlugin{specs: []model.ToolSpec{spec("x", "A's x")}}
	b := &holdingPlugin{movingPlugin: &movingPlugin{specs: []model.ToolSpec{spec("x", "B's x"), spec("y", "v1")}}}
	m.adoptLiveMCP("mcp:a", a, nil)
	m.adoptLiveMCP("mcp:b", b, nil)
	a.change() // A drops x
	b.change(spec("x", "B's x"), spec("y", "v2"))
	if s, _ := m.Get("x"); s.Description != "placeholder" || !slices.Equal(b.held, []string{"x"}) {
		t.Fatalf("x = %q, held %v: a name taken over must be held as new", s.Description, b.held)
	}
	if owner, _ := m.Owner("x"); owner != b {
		t.Errorf("x belongs to %v, want B", owner)
	}
}
