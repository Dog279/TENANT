package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginsDoc_ReferencesStillExist(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "PLUGINS.md")
	docBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("docs/PLUGINS.md missing or unreadable: %v — this doc is part of the public plugin contract and must exist", err)
	}
	doc := string(docBytes)

	muxSrc := filepath.Join("..", "..", "internal", "toolmux", "mux.go")
	cases := []struct {
		identifier string
		searchDir  string
		hint       string
	}{
		{"Plugin", muxSrc, "the core plugin interface"},
		{"ToolDispatcher", filepath.Join("..", "..", "internal", "agent", "tools.go"), "the dispatcher interface"},
		{"ToolSpec", filepath.Join("..", "..", "internal", "model", "llm.go"), "the tool-spec struct"},
		{"RegisterActivator", muxSrc, "the activator registration entry point"},
		{"Stub", muxSrc, "the unconfigured-plugin stub"},
		{"maybeActivate", muxSrc, "the lazy-activation core"},
		{"SetEnabled", muxSrc, "runtime enable/disable"},
		{"SetOnChange", muxSrc, "the persistence + MCP notification hook"},
		{"NotifyToolsChanged", filepath.Join("..", "..", "internal", "mcpserver", "server.go"), "MCP-side notification"},
	}

	for _, c := range cases {
		t.Run(c.identifier, func(t *testing.T) {
			if !strings.Contains(doc, c.identifier) {
				t.Fatalf("doc does not mention %q (%s) — remove from drift guard or restore in doc",
					c.identifier, c.hint)
			}
			body, err := os.ReadFile(c.searchDir)
			if err != nil {
				t.Fatalf("cannot read %s: %v", c.searchDir, err)
			}
			if !strings.Contains(string(body), c.identifier) {
				t.Errorf("doc cites %q (%s) but it's missing from %s — RENAMED OR DELETED, update docs/PLUGINS.md",
					c.identifier, c.hint, c.searchDir)
			}
		})
	}
}

func TestPluginsDoc_PluginTableMatchesRepo(t *testing.T) {
	docBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "PLUGINS.md"))
	if err != nil {
		t.Fatalf("docs/PLUGINS.md unreadable: %v", err)
	}
	doc := string(docBytes)

	pluginsRoot := filepath.Join("..", "..", "internal", "plugins")
	entries, err := os.ReadDir(pluginsRoot)
	if err != nil {
		t.Fatalf("cannot read %s: %v", pluginsRoot, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		needle := "`" + name + "`"
		if !strings.Contains(doc, needle) {
			t.Errorf("internal/plugins/%s exists but %q is not in docs/PLUGINS.md plugin table — add it", name, needle)
		}
	}
}
