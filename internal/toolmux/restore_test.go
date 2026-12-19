package toolmux

import (
	"context"
	"encoding/json"
	"testing"

	"tenant/internal/model"
)

func TestToolMux_PersistAndRestore(t *testing.T) {
	var hit string
	build := func() *Mux {
		m := New()
		m.Add("wiki", fakePlugin{name: "wiki", lastHit: &hit})
		m.Add("os", fakePlugin{name: "os", lastHit: &hit})
		return m
	}

	m1 := build()
	var saved map[string]bool
	m1.SetOnChange(func(snap map[string]bool) { saved = snap })
	if _, _, err := m1.SetEnabled("os_do", false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if saved == nil || saved["os_do"] || !saved["wiki_do"] {
		t.Fatalf("snapshot wrong: %+v", saved)
	}

	m2 := build()
	if _, ok := m2.Get("os_do"); !ok {
		t.Fatal("os_do should start enabled by default")
	}
	notes := m2.Restore(saved)
	if _, ok := m2.Get("os_do"); ok {
		t.Fatalf("os_do should be disabled after restore; notes=%v", notes)
	}
	if _, ok := m2.Get("wiki_do"); !ok {
		t.Fatal("wiki_do should remain enabled after restore")
	}
}

func TestToolMux_RestoreActivatesStub(t *testing.T) {
	m := New()
	m.Add("web", Stub{Specs: []model.ToolSpec{{Name: "web_do", Parameters: json.RawMessage(`{}`)}}, Hint: "stub"})
	m.SetEnabled("web", false)
	var hit string
	m.RegisterActivator("web", func() (Plugin, func(), error) {
		return fakePlugin{name: "web", lastHit: &hit}, nil, nil
	})

	m.Restore(map[string]bool{"web_do": true})

	if _, ok := m.Get("web_do"); !ok {
		t.Fatal("web_do should be enabled after restore")
	}
	if out, isErr, _ := m.Dispatch(context.Background(), model.ToolCall{Name: "web_do"}); isErr || out != "ok:web" || hit != "web" {
		t.Fatalf("restore should have activated the real plugin: out=%q isErr=%v", out, isErr)
	}
}

func TestToolMux_RestoreIsSilentAndIgnoresUnknown(t *testing.T) {
	var hit string
	m := New()
	m.Add("os", fakePlugin{name: "os", lastHit: &hit})
	saveCount := 0
	m.SetOnChange(func(map[string]bool) { saveCount++ })

	notes := m.Restore(map[string]bool{"os_do": false, "ghost_do": true})
	if _, ok := m.Get("os_do"); ok {
		t.Fatal("os_do should be disabled")
	}
	if saveCount != 1 {
		t.Fatalf("only the known tool should toggle: saves=%d notes=%v", saveCount, notes)
	}
}

func TestToolMux_RestoreSurvivesLateRegistration(t *testing.T) {
	var hit string
	m := New()

	notes := m.Restore(map[string]bool{"remote_do": false})
	if _, ok := m.Get("remote_do"); ok {
		t.Fatalf("remote_do should not be registered yet; notes=%v", notes)
	}

	m.Add("mcp:remote", fakePlugin{name: "remote", lastHit: &hit})

	if _, ok := m.Get("remote_do"); ok {
		t.Fatal("late-registered tool must honor the restored disable, not add()'s enabled default")
	}
}

func TestToolMux_AdoptLiveMCPHonorsRestoredCuration(t *testing.T) {
	var hit string
	m := New()

	m.Restore(map[string]bool{"remote_do": false})

	m.adoptLiveMCP("mcp:remote", fakePlugin{name: "remote", lastHit: &hit}, nil)

	if _, ok := m.Get("remote_do"); ok {
		t.Fatal("adoptLiveMCP must not re-enable a tool the operator disabled")
	}
}

func TestToolMux_SnapshotKeepsUnregisteredCuration(t *testing.T) {
	var hit string
	m := New()
	m.Add("os", fakePlugin{name: "os", lastHit: &hit})
	m.Restore(map[string]bool{"os_do": true, "remote_do": false})

	var saved map[string]bool
	m.SetOnChange(func(snap map[string]bool) { saved = snap })
	if _, _, err := m.SetEnabled("os_do", false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if saved == nil {
		t.Fatal("expected a snapshot")
	}
	if v, ok := saved["remote_do"]; !ok || v {
		t.Fatalf("unregistered remote_do curation must survive the snapshot: %+v", saved)
	}
	if saved["os_do"] {
		t.Fatalf("live state must override the seeded curation: %+v", saved)
	}
}
