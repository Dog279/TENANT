package toolmux

import (
	"context"
	"testing"

	"tenant/internal/model"
)

type fakeActivatedPlugin struct{ specs []model.ToolSpec }

func (f fakeActivatedPlugin) Tools() []model.ToolSpec { return f.specs }
func (f fakeActivatedPlugin) Dispatch(_ context.Context, call model.ToolCall) (string, bool, error) {
	return "called:" + call.Name, false, nil
}

func TestMaybeActivate_ZeroSpecStubBecomesReachable(t *testing.T) {
	m := New()

	m.Add("local", fakeActivatedPlugin{specs: []model.ToolSpec{{Name: "shared_tool"}}})

	m.Add("mcp:test", Stub{Hint: "enable to connect"})
	m.SetEnabled("mcp:test", false)
	m.RegisterActivator("mcp:test", func() (Plugin, func(), error) {
		return fakeActivatedPlugin{specs: []model.ToolSpec{
			{Name: "remote_read"},
			{Name: "remote_write", Gated: true},
			{Name: "shared_tool"},
		}}, nil, nil
	})

	n, scope, err := m.SetEnabled("mcp:test", true)
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	if scope != "plugin" || n < 2 {
		t.Fatalf("expected to enable the remote plugin's tools, got n=%d scope=%q", n, scope)
	}

	for _, name := range []string{"remote_read", "remote_write"} {
		e, ok := m.byName[name]
		if !ok {
			t.Fatalf("%q not merged into the mux after activation", name)
		}
		if !e.enabled {
			t.Errorf("%q should be enabled after /enable", name)
		}
		if e.Plugin != "mcp:test" {
			t.Errorf("%q owned by %q, want mcp:test", name, e.Plugin)
		}
	}

	if e := m.byName["shared_tool"]; e.Plugin != "local" {
		t.Errorf("remote shadowed a local tool: shared_tool owned by %q, want local", e.Plugin)
	}

	out, _, err := m.Dispatch(context.Background(), model.ToolCall{Name: "remote_read"})
	if err != nil || out != "called:remote_read" {
		t.Errorf("Dispatch(remote_read) = %q, %v", out, err)
	}
}
