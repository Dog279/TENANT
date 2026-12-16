package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"tenant/internal/memory/working"
	"tenant/internal/model"
)

// searchSpecs is a small catalog for the tool_search tests (TEN-687).
func searchSpecs() []model.ToolSpec {
	return []model.ToolSpec{
		{Name: "gmail_send", Description: "Send a message from the mailbox.", Parameters: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"subject":{"type":"string"}}}`)},
		{Name: "calendar_list", Description: "List events. Can also email a summary of the day.", Parameters: json.RawMessage(`{"type":"object","properties":{"day":{"type":"string"}}}`)},
		{Name: "createJiraIssue", Description: "Open a ticket in a project.", Parameters: json.RawMessage(`{"type":"object","properties":{"projectKey":{"type":"string"},"summary":{"type":"string"}}}`)},
		{Name: "weather_now", Description: "Current conditions for a place.", Parameters: json.RawMessage(`{"type":"object","properties":{"cityName":{"type":"string"}}}`)},
		{Name: "web_fetch", Description: "Read a page.", Parameters: json.RawMessage(`{}`)},
	}
}

func hitNames(specs []model.ToolSpec) []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Name
	}
	return out
}

func TestRankTools(t *testing.T) {
	specs := searchSpecs()
	// "gmail" is a word of gmail_send's name; "email" only of calendar_list's
	// description.
	got := hitNames(rankTools(specs, "gmail email", 5))
	if len(got) != 2 || got[0] != "gmail_send" || got[1] != "calendar_list" {
		t.Errorf("a name match should outrank a description-only match; got %q", got)
	}
	if got := hitNames(rankTools(specs, "city", 5)); len(got) != 1 || got[0] != "weather_now" {
		t.Errorf("an argument name (cityName) should be found; got %q", got)
	}
	if got := hitNames(rankTools(specs, "jira issue", 5)); len(got) != 1 || got[0] != "createJiraIssue" {
		t.Errorf("a camelCase name should split into words; got %q", got)
	}
	if got := rankTools(specs, "spreadsheet", 5); len(got) != 0 {
		t.Errorf("no shared word should give no result; got %q", hitNames(got))
	}
	if got := rankTools(specs, "  ", 5); len(got) != 0 {
		t.Errorf("an empty query should give no result; got %q", hitNames(got))
	}
	// Equal scores break by name, the same on every call.
	twins := []model.ToolSpec{{Name: "b_tool", Description: "x"}, {Name: "a_tool", Description: "x"}, {Name: "c_tool", Description: "x"}}
	first := strings.Join(hitNames(rankTools(twins, "tool", 5)), ",")
	if first != "a_tool,b_tool,c_tool" {
		t.Errorf("ties should break by name; got %s", first)
	}
	for range 5 {
		if again := strings.Join(hitNames(rankTools(twins, "tool", 5)), ","); again != first {
			t.Fatalf("order changed between calls: %s then %s", first, again)
		}
	}
	if got := rankTools(twins, "tool", 2); len(got) != 2 {
		t.Errorf("k should cap the hits; got %d", len(got))
	}
}

func TestToolSearch(t *testing.T) {
	reg := &lazyFakeReg{specs: searchSpecs()}
	a := &Agent{cfg: Config{Tools: reg, Working: working.New(), AgentID: "t"}}
	ctx := context.Background()
	call := func(q string) model.ToolCall {
		args, _ := json.Marshal(map[string]string{"query": q})
		return model.ToolCall{Name: toolSearchName, ID: "s1", Arguments: args}
	}
	hosted := model.Profile{}
	loaded := map[string]bool{}
	offered := []model.ToolSpec{reg.specs[1]} // calendar_list is already in the array

	a.handleMetaTool(ctx, call("gmail email"), loaded, offered, hosted)
	got := lastToolMsg(a)
	if !loaded["gmail_send"] || loaded["calendar_list"] {
		t.Errorf("tool_search should load its new hits only; loaded = %v", loaded)
	}
	if !slices.Contains(a.stickyTools, "gmail_send") {
		t.Errorf("a found tool should stick for the next turn; sticky = %q", a.stickyTools)
	}
	if !strings.Contains(got, "- gmail_send: Send a message from the mailbox.\n") ||
		!strings.Contains(got, "- calendar_list: List events. Can also email a summary of the day. (already available)") ||
		!strings.Contains(got, "Loaded: gmail_send. A loaded tool is in your tools from your next reply") {
		t.Errorf("unexpected hosted result:\n%s", got)
	}
	if strings.Contains(got, "arguments:") {
		t.Errorf("a hosted profile gets the tool in the array, not its schema in the text:\n%s", got)
	}

	// Searching again: everything is already available.
	a.handleMetaTool(ctx, call("gmail"), loaded, offered, hosted)
	if got := lastToolMsg(a); !strings.Contains(got, "(already available)") || !strings.Contains(got, "All of these are already in your tools") {
		t.Errorf("a repeat search should report the tool as available; got %q", got)
	}

	// vLLM: the schema rides in the text.
	a.handleMetaTool(ctx, call("city"), loaded, offered, model.Profile{Backend: "vllm", SupportsGrammar: true})
	if got := lastToolMsg(a); !strings.Contains(got, `  arguments: {"properties":{"cityName":{"type":"string"}},"type":"object"}`) ||
		!strings.Contains(got, "you can call them now") {
		t.Errorf("a vLLM search should carry each loaded tool's schema; got:\n%s", got)
	}

	a.handleMetaTool(ctx, call("spreadsheet"), loaded, offered, hosted)
	if got := lastToolMsg(a); !strings.HasPrefix(got, `No tool matched "spreadsheet".`) || !strings.Contains(got, "lists every tool by name") {
		t.Errorf("no match should say so and point at the catalog; got %q", got)
	}

	a.handleMetaTool(ctx, call(" "), loaded, offered, hosted)
	if got := lastToolMsg(a); !strings.Contains(got, `non-empty "query"`) {
		t.Errorf("an empty query should be refused; got %q", got)
	}
}

// The automatic switch (TEN-687): on above the profile's threshold of enabled
// tools (40 by default on a hosted provider, never by itself on a self-hosted
// vLLM, Ollama, llama.cpp or openai-compat server), unless config.json says true or false.
func TestLazyOn_Threshold(t *testing.T) {
	on, off := true, false
	hosted := model.Profile{Backend: "vllm", ProviderKind: "openai", EstimateTokensOnly: true}
	vllm := model.Profile{Backend: "vllm", ProviderKind: "vllm", SupportsGrammar: true}
	vllm40 := vllm
	vllm40.LazyToolsAbove = 40
	compat := model.Profile{Backend: "vllm", ProviderKind: "openai-compat", EstimateTokensOnly: true}
	compat40 := compat
	compat40.LazyToolsAbove = 40
	cases := []struct {
		name      string
		p         model.Profile
		tools     int
		set       *bool
		wantAbove int
		want      bool
	}{
		{"40 tools, default", model.Profile{}, 40, nil, 40, false},
		{"41 tools, default", model.Profile{}, 41, nil, 40, true},
		{"hosted, 41 tools, default", hosted, 41, nil, 40, true},
		{"claudecode, 41 tools, default", model.Profile{Backend: "claudecode", ProviderKind: "claudecode"}, 41, nil, 40, true},
		{"anthropic, 41 tools, default", model.Profile{Backend: "anthropic", ProviderKind: "anthropic"}, 41, nil, 40, true},
		{"false forces off", model.Profile{}, 100, &off, 40, false},
		{"true forces on", model.Profile{}, 3, &on, 40, true},
		{"profile override", model.Profile{LazyToolsAbove: 50}, 41, nil, 50, false},
		{"profile override exceeded", model.Profile{LazyToolsAbove: 50}, 51, nil, 50, true},
		{"negative override never", model.Profile{LazyToolsAbove: -1}, 500, nil, -1, false},
		{"vllm, default never", vllm, 500, nil, -1, false},
		{"vllm without a kind, default never", model.Profile{Backend: "vllm", SupportsGrammar: true}, 500, nil, -1, false},
		{"ollama, default never", model.Profile{Backend: "vllm", ProviderKind: "ollama", EstimateTokensOnly: true}, 500, nil, -1, false},
		{"llamacpp, default never", model.Profile{Backend: "vllm", ProviderKind: "llamacpp", EstimateTokensOnly: true}, 500, nil, -1, false},
		{"openai-compat, default never", compat, 500, nil, -1, false},
		{"openai-compat, explicit 40, 41 tools", compat40, 41, nil, 40, true},
		{"vllm, explicit 40, 40 tools", vllm40, 40, nil, 40, false},
		{"vllm, explicit 40, 41 tools", vllm40, 41, nil, 40, true},
		{"vllm, lazy_tools true forces on", vllm, 3, &on, -1, true},
	}
	for _, c := range cases {
		if got := c.p.LazyToolsThreshold(); got != c.wantAbove {
			t.Errorf("%s: LazyToolsThreshold = %d, want %d", c.name, got, c.wantAbove)
		}
		a := &Agent{cfg: Config{Tools: &lazyFakeReg{specs: mkLazyTools(c.tools)}, LazyTools: c.set}}
		if got := a.lazyOn(c.p); got != c.want {
			t.Errorf("%s: lazyOn = %v, want %v", c.name, got, c.want)
		}
	}
}

// coreReg is a registry whose Search ranks nothing (returns everything) and
// which can name its core tools.
type coreReg struct {
	lazyFakeReg
	core []model.ToolSpec
}

func (r *coreReg) CoreTools() []model.ToolSpec { return r.core }

func TestLazyWorkingSet_CoreToolsWhenNothingRanked(t *testing.T) {
	all := mkLazyTools(10)
	reg := &coreReg{lazyFakeReg: lazyFakeReg{specs: all}, core: all[:2]}
	a := &Agent{cfg: Config{Tools: reg}}
	got, whole := a.lazyWorkingSet(true, all, true)
	if whole || strings.Join(hitNames(got), ",") != "tool_00,tool_01" {
		t.Errorf("with nothing ranked the working set should be the core tools; got %q (whole=%v)", hitNames(got), whole)
	}
	if got, whole := a.lazyWorkingSet(false, all, true); len(got) != 10 || !whole {
		t.Errorf("with loading off the whole set stays; got %d (whole=%v)", len(got), whole)
	}
	plain := &Agent{cfg: Config{Tools: &lazyFakeReg{specs: all}}}
	if got, whole := plain.lazyWorkingSet(true, all, true); len(got) != 10 || !whole {
		t.Errorf("a registry without CoreTools keeps the whole set; got %d (whole=%v)", len(got), whole)
	}
}

// The per-turn line says when the core tools stood in for a ranking that
// could not run (TEN-687), and keeps the old wording otherwise.
func TestRankingOffNote(t *testing.T) {
	got := rankingOffNote(60, "no embedder installed", true, 9, "")
	if want := "tool ranking OFF — nothing could be ranked (no embedder installed), so the core tools stand in: 9 of 60 enabled tools surfaced, the rest load on demand"; got != want {
		t.Errorf("core note = %q, want %q", got, want)
	}
	if got := rankingOffNote(60, "no embedder installed", false, 60, ""); got != "tool ranking OFF — full catalog of 60 tools surfaced (no embedder installed)" {
		t.Errorf("full-catalog note = %q", got)
	}
}
