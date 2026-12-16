package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
)

// providers.<name>.request_timeout reaches every generation profile the
// provider builds, and a value that isn't a positive duration is refused.
func TestRequestTimeout_ProviderToProfiles(t *testing.T) {
	for _, p := range vllmGenProfiles(genProfileOpts{endpoint: "https://x", model: "m", requestTimeout: 90 * time.Second}) {
		if p.RequestTimeout != 90*time.Second {
			t.Errorf("%s: request timeout %s, want 90s", p.ID, p.RequestTimeout)
		}
	}
	for _, c := range []struct {
		in   string
		want time.Duration
		err  string
	}{
		{"", 0, ""}, {"90s", 90 * time.Second, ""}, {" 2m ", 2 * time.Minute, ""},
		{"soon", 0, "not a duration"}, {"-1s", 0, "not a duration"}, {"0", 0, "not a duration"},
	} {
		got, err := requestTimeoutOf(&providerConfig{RequestTimeout: c.in})
		switch {
		case c.err == "" && (err != nil || got != c.want):
			t.Errorf("%q: got %s, %v; want %s", c.in, got, err, c.want)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%q: err %v, want %q", c.in, err, c.err)
		}
	}
}

// providers.<name>.max_tool_result_tokens in config.json reaches every
// generation profile, both on a live swap (genProfiles) and at launch
// (applyProviderLimits in finishModelRouter) (TEN-686).
func TestMaxToolResultTokens_ProviderToProfiles(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"provider":"a","providers":{"a":{"kind":"anthropic","model":"claude-test","max_tool_result_tokens":2048,"lazy_tools_above":60,"skills_inline":true}}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &commonFlags{cfgDir: dir, dataDir: t.TempDir()}
	if err := c.applyLaunchConfig(); err != nil {
		t.Fatal(err)
	}
	if c.maxToolResult != 2048 || c.lazyAbove != 60 || !c.skillsInline {
		t.Fatalf("maxToolResult = %d, lazyAbove = %d, skillsInline = %v, want 2048, 60 and true", c.maxToolResult, c.lazyAbove, c.skillsInline)
	}
	c.genAPIKey = "test"
	gen, _, err := genProfiles(c)
	if err != nil || len(gen) == 0 {
		t.Fatalf("genProfiles: %d profiles, %v", len(gen), err)
	}
	for _, p := range gen {
		if p.ToolResultCap() != 2048 || p.LazyToolsThreshold() != 60 || !p.SkillsInline {
			t.Errorf("%s: cap %d, lazy threshold %d, skills inline %v, want 2048, 60 and true (TEN-687, TEN-688)", p.ID, p.ToolResultCap(), p.LazyToolsThreshold(), p.SkillsInline)
		}
	}
	reg := model.NewEmptyRegistry()
	for _, p := range anthropicGenProfiles("", "claude-test", "test", "anthropic", 0) {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := applyProviderLimits(reg, -1, -1, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range reg.IDs() {
		if p, _ := reg.ByID(id); p.ToolResultCap() != -1 || p.LazyToolsThreshold() != -1 || !p.SkillsInline {
			t.Errorf("%s: cap %d, lazy threshold %d, skills inline %v after a launch-time -1, -1, true", id, p.ToolResultCap(), p.LazyToolsThreshold(), p.SkillsInline)
		}
	}
}
