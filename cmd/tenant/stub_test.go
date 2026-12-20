package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"tenant/internal/model"
)

func TestBuildToolMux_StubsUnconfiguredPlugins(t *testing.T) {
	c := &commonFlags{agent: "main", dataDir: t.TempDir()}
	mux, _, cleanup, err := buildToolMux(context.Background(), c, nil, &pluginFlags{}, nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("buildToolMux: %v", err)
	}
	defer cleanup()

	seen := map[string]bool{}
	for _, ti := range mux.ToolList() {
		seen[ti.Plugin] = true
		if ti.Name == "memory_search" || ti.Name == "memory_history" || ti.Name == "ui_render" || ti.Name == "tool_script" {
			if !ti.Enabled {
				t.Errorf("%s should be enabled by default", ti.Name)
			}
			continue
		}
		if ti.Enabled {
			t.Errorf("unconfigured tool %s should start disabled", ti.Name)
		}
	}
	for _, p := range []string{"os", "sql", "wiki", "gsuite", "x", "imessage"} {
		if !seen[p] {
			t.Errorf("plugin %q not visible in /tools", p)
		}
	}
	if seen["web"] {
		t.Error("web should NOT appear in shared mux — it's per-agent now")
	}

	if _, _, err := mux.SetEnabled("sql", true); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("enable unconfigured sql: err = %v", err)
	}
	out, isErr, _ := mux.Dispatch(context.Background(),
		model.ToolCall{Name: "sql_query", Arguments: []byte(`{"sql":"SELECT 1"}`)})
	if !isErr || out == "" {
		t.Fatalf("a refused enable should leave the tool off, got: isErr=%v %q", isErr, out)
	}
}
