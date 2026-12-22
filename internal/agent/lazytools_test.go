package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type lazyFakeReg struct{ specs []model.ToolSpec }

func (r *lazyFakeReg) Get(name string) (model.ToolSpec, bool) {
	for _, s := range r.specs {
		if s.Name == name {
			return s, true
		}
	}
	return model.ToolSpec{}, false
}
func (r *lazyFakeReg) All() []model.ToolSpec { return append([]model.ToolSpec(nil), r.specs...) }
func (r *lazyFakeReg) Search(_ context.Context, _ []float32, k int) ([]model.ToolSpec, error) {
	if k <= 0 || k > len(r.specs) {
		k = len(r.specs)
	}
	return append([]model.ToolSpec(nil), r.specs[:k]...), nil
}

const lazyRealSchema = `{"type":"object","additionalProperties":false,"properties":{"cloudId":{"type":"string","description":"Cloud ID (UUID or site URL)"},"projectKey":{"type":"string","description":"Project key"},"summary":{"type":"string","description":"Issue summary"},"issueTypeName":{"type":"string","description":"Type (Task, Bug, Story)"},"description":{"type":"string","description":"Issue description body"},"priority":{"type":"object","properties":{"name":{"type":"string","enum":["High","Medium","Low"]}}},"labels":{"type":"array","items":{"type":"string"}}},"required":["cloudId","projectKey","summary"]}`

func mkLazyTools(n int) []model.ToolSpec {
	out := make([]model.ToolSpec, n)
	for i := 0; i < n; i++ {
		out[i] = model.ToolSpec{
			Name:        fmt.Sprintf("tool_%02d", i),
			Description: fmt.Sprintf("Tool number %d that does a specific useful thing for the agent.", i),
			Parameters:  json.RawMessage(lazyRealSchema),
		}
	}
	return out
}

func wireBytes(tools []model.ToolSpec) int {
	n := 0
	for _, t := range tools {
		n += len(t.Name) + 1 + len(t.Description) + 1 + len(t.Parameters) + 1
	}
	return n
}

func TestRenderToolCatalog(t *testing.T) {
	all := mkLazyTools(5)
	cat := renderToolCatalog(all, catalogMaxTokens)
	for _, s := range all {
		if !strings.Contains(cat, "- "+s.Name+": ") {
			t.Errorf("catalog should list %s with its line:\n%s", s.Name, cat)
		}
	}
	if strings.Contains(cat, loadToolName+":") || strings.Contains(cat, toolSearchName+":") {
		t.Error("the meta-tools should never be listed in the catalog")
	}
	if renderToolCatalog(all, catalogMaxTokens) != cat {
		t.Error("the catalog must render byte-identically from the same enabled set")
	}
	if renderToolCatalog(nil, catalogMaxTokens) != "" {
		t.Error("no tools → empty catalog")
	}
	if !strings.Contains(cat, "several "+loadToolName+" calls, or one "+toolSearchName+", in one reply") ||
		!strings.Contains(cat, "together in that reply, not one at a time") {
		t.Errorf("the catalog should ask for loads and calls in one reply:\n%s", cat)
	}
}

func TestRenderToolCatalog_Budget(t *testing.T) {
	all := mkLazyTools(30)
	full := renderToolCatalog(all, catalogMaxTokens)
	if !strings.Contains(full, "- tool_29: Tool number 29") {
		t.Fatalf("a roomy budget should give full lines:\n%s", full)
	}
	names := renderToolCatalog(all, 100)
	if strings.Contains(names, "- tool_") || !strings.HasSuffix(names, "tool_00, tool_01, tool_02, tool_03, tool_04, tool_05, tool_06, tool_07, tool_08, tool_09, tool_10, tool_11, tool_12, tool_13, tool_14, tool_15, tool_16, tool_17, tool_18, tool_19, tool_20, tool_21, tool_22, tool_23, tool_24, tool_25, tool_26, tool_27, tool_28, tool_29") {
		t.Fatalf("a tight budget should list the names alone, sorted:\n%s", names)
	}
	cut := renderToolCatalog(all, 40)
	if !strings.Contains(cut, "tool_00, tool_01") || strings.Contains(cut, "tool_29") {
		t.Fatalf("a tiny budget should list the first names only:\n%s", cut)
	}
	if !strings.Contains(cut, "more tools not listed here for space: tool_search finds them.") {
		t.Fatalf("a cut list should say how many more and that tool_search finds them:\n%s", cut)
	}
	list := cut[strings.Index(cut, "tool_00"):]
	if len(list) > 160 {
		t.Errorf("the cut list is %d bytes, over its 160-byte budget", len(list))
	}
	if got := catalogBudget(model.Profile{ContextLength: 32000}); got != 1600 {
		t.Errorf("budget for a 32K context = %d, want 5%% = 1600", got)
	}
	if got := catalogBudget(model.Profile{ContextLength: 200000}); got != catalogMaxTokens {
		t.Errorf("budget for a 200K context = %d, want the %d cap", got, catalogMaxTokens)
	}
}

func TestBuildLazyTools(t *testing.T) {
	reg := &lazyFakeReg{specs: mkLazyTools(10)}
	a := &Agent{cfg: Config{Tools: reg}}
	work := reg.specs[:3]
	loaded := map[string]bool{"tool_07": true}

	got := a.buildLazyTools(work, loaded, model.Profile{})
	if got[0].Name != loadToolName || got[1].Name != toolSearchName {
		t.Errorf("the meta-tools must lead the array; got %q, %q", got[0].Name, got[1].Name)
	}
	names := map[string]bool{}
	for _, s := range got {
		names[s.Name] = true
	}
	for _, s := range work {
		if !names[s.Name] {
			t.Errorf("working-set tool %s missing", s.Name)
		}
	}
	if !names["tool_07"] {
		t.Error("loaded tool_07 should be present")
	}
	for _, s := range got {
		if s.Name == "tool_07" && !strings.Contains(string(s.Parameters), `"required"`) {
			t.Errorf("loaded tool schema lost structure: %s", s.Parameters)
		}
	}
	got2 := a.buildLazyTools(work, map[string]bool{"tool_00": true}, model.Profile{})
	count := 0
	for _, s := range got2 {
		if s.Name == "tool_00" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("tool_00 should appear once (it's in the working set), got %d", count)
	}
	vllm := a.buildLazyTools(work, loaded, model.Profile{Backend: "vllm", SupportsGrammar: true})
	if len(vllm) != len(work)+2 {
		t.Errorf("vLLM array = %d tools, want the meta-tools + working set (%d)", len(vllm), len(work)+2)
	}
	for _, s := range vllm {
		if s.Name == "tool_07" {
			t.Error("on vLLM a mid-turn load must not change the tools array")
		}
	}
}

func TestAMetaToolsResultCarriesItsCallsID(t *testing.T) {
	var got []Event
	a := &Agent{cfg: Config{Tools: &lazyFakeReg{specs: mkLazyTools(5)}, Working: working.New(), AgentID: "t", Observer: func(e Event) { got = append(got, e) }}}
	for id, name := range map[string]string{"c1": loadToolName, "c2": toolSearchName} {
		got = nil
		a.handleMetaTool(context.Background(), model.ToolCall{Name: name, ID: id, Arguments: json.RawMessage(`{"name":"tool_03","query":"tool"}`)}, map[string]bool{}, nil, model.Profile{})
		if len(got) != 1 || got[0].Kind != EventToolResult || got[0].Tool != name || got[0].ToolCallID != id {
			t.Errorf("%s: events %+v, want one result with id %s", name, got, id)
		}
	}
}

func TestHandleLoadTool(t *testing.T) {
	reg := &lazyFakeReg{specs: mkLazyTools(5)}
	a := &Agent{cfg: Config{Tools: reg, Working: working.New(), AgentID: "t"}}
	ctx := context.Background()
	call := func(name string) model.ToolCall {
		args, _ := json.Marshal(map[string]string{"name": name})
		return model.ToolCall{Name: loadToolName, ID: "c1", Arguments: args}
	}
	hosted := model.Profile{}

	loaded := map[string]bool{}
	a.handleMetaTool(ctx, call("tool_03"), loaded, nil, hosted)
	if !loaded["tool_03"] {
		t.Error("a valid load_tool should add the tool to the loaded set")
	}
	if got := lastToolMsg(a); !strings.Contains(got, "loaded") || !strings.Contains(got, "next reply") {
		t.Errorf("should feed a confirmation result; got %q", got)
	}

	a.handleMetaTool(ctx, call("ghost_tool"), loaded, nil, hosted)
	if loaded["ghost_tool"] {
		t.Error("unknown tool must NOT be added to the loaded set")
	}
	if got := lastToolMsg(a); !strings.Contains(got, "no enabled tool") {
		t.Errorf("unknown tool should report a clear error; got %q", got)
	}

	a.handleMetaTool(ctx, call("  "), loaded, nil, hosted)
	if got := lastToolMsg(a); !strings.Contains(got, "non-empty") {
		t.Errorf("empty name should error; got %q", got)
	}

	a.handleMetaTool(ctx, call("tool_03"), loaded, nil, hosted)
	if got := lastToolMsg(a); !strings.Contains(got, "already loaded") {
		t.Errorf("re-loading should be a friendly no-op; got %q", got)
	}

	a.handleMetaTool(ctx, call("tool_01"), loaded, nil, model.Profile{Backend: "vllm", SupportsGrammar: true})
	if got := lastToolMsg(a); !strings.Contains(got, "call it now") || !strings.Contains(got, `"projectKey"`) {
		t.Errorf("a vLLM load should give the schema and say to call it now; got %q", got)
	}
	if !slices.Contains(a.stickyTools, "tool_01") || !slices.Contains(a.stickyTools, "tool_03") {
		t.Errorf("loaded tools should stick for the next turn; sticky = %q", a.stickyTools)
	}
}

func TestSplitLoadToolCalls_NoAliasing(t *testing.T) {
	in := []model.ToolCall{{Name: loadToolName, ID: "0"}, {Name: "real_tool", ID: "1"}}
	durable := in
	loads, rest := splitLoadToolCalls(in)
	if len(loads) != 1 || loads[0].ID != "0" {
		t.Fatalf("expected 1 load_tool call, got %+v", loads)
	}
	if len(rest) != 1 || rest[0].Name != "real_tool" {
		t.Fatalf("expected 1 real call in rest, got %+v", rest)
	}
	rest[0] = model.ToolCall{Name: "MUTATED"}
	if durable[0].Name != loadToolName || durable[1].Name != "real_tool" {
		t.Errorf("rest aliases the input backing array — durable history corrupted: %+v", durable)
	}

	if l, r := splitLoadToolCalls([]model.ToolCall{{Name: "a"}, {Name: "b"}}); l != nil || r != nil {
		t.Errorf("no load_tool should return (nil,nil); got loads=%v rest=%v", l, r)
	}
}

func lastToolMsg(a *Agent) string {
	msgs := a.cfg.Working.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "tool" {
			return msgs[i].Content
		}
	}
	return ""
}

func TestLazyTools_TokenCost(t *testing.T) {
	const N, K = 45, 12
	reg := &lazyFakeReg{specs: mkLazyTools(N)}
	a := &Agent{cfg: Config{Tools: reg}}
	work := reg.specs[:K]

	offFull := wireBytes(reg.specs)
	offRanked := wireBytes(work)

	onArray := wireBytes(a.buildLazyTools(work, map[string]bool{}, model.Profile{}))
	catalog := len(renderToolCatalog(reg.specs, catalogMaxTokens))
	on := onArray + catalog

	leanWork := reg.specs[:4]
	onLean := wireBytes(a.buildLazyTools(leanWork, map[string]bool{}, model.Profile{})) + catalog

	tok := func(b int) int { return b / 4 }
	t.Logf("catalog=%d tools, working set=%d", N, K)
	t.Logf("OFF, full access (all %d schemas): %6d B  (~%5d tok)", N, offFull, tok(offFull))
	t.Logf("OFF, 226-ranked (%d schemas):       %6d B  (~%5d tok)  [no access beyond the %d]", K, offRanked, tok(offRanked), K)
	t.Logf("ON,  228 (%d schemas + meta-tools + %d-line catalog): %6d B  (~%5d tok)  [full access]", K, N, on, tok(on))
	t.Logf("ON,  228 lean (4 schemas + load_tool + catalog):     %6d B  (~%5d tok)  [full access]", onLean, tok(onLean))
	t.Logf("228 vs full-access:        %d%% smaller", 100*(offFull-on)/offFull)
	t.Logf("228 lean vs full-access:   %d%% smaller", 100*(offFull-onLean)/offFull)
	t.Logf("228 lean vs 226-ranked:    %d%% smaller (AND keeps access to all %d)", 100*(offRanked-onLean)/offRanked, N)

	if on >= offFull {
		t.Errorf("228 should beat full-access cost: on=%d offFull=%d", on, offFull)
	}
	if onLean >= offRanked {
		t.Errorf("228-lean should beat even the 226-ranked array while preserving access: onLean=%d offRanked=%d", onLean, offRanked)
	}
}

func TestLazyTools_RespectGates(t *testing.T) {
	specs := mkLazyTools(3)
	specs = append(specs, model.ToolSpec{Name: "gated_tool", Description: "A gated tool.", Parameters: json.RawMessage(`{}`), Gate: "no_such_capability"})
	reg := &lazyFakeReg{specs: specs}
	a := &Agent{cfg: Config{Tools: reg, Working: working.New(), AgentID: "t", SystemPrompt: "base"}}
	profile := model.Profile{}
	if profile.AllowsTool("no_such_capability") {
		t.Fatal("the fixture gate should be refused")
	}
	if p := a.stablePrompt(true, profile); strings.Contains(p, "gated_tool") || !strings.Contains(p, "- tool_00: ") {
		t.Errorf("the catalog should list the allowed tools and not the gated one:\n%s", p)
	}
	loaded := map[string]bool{}
	args, _ := json.Marshal(map[string]string{"name": "gated_tool"})
	res := a.loadToolResult(model.ToolCall{Name: loadToolName, ID: "c1", Arguments: args}, loaded, profile)
	if !res.IsError || !strings.Contains(res.Result, "not available to this model") || loaded["gated_tool"] || slices.Contains(a.stickyTools, "gated_tool") {
		t.Errorf("load_tool of a gated tool = %q (error %v), loaded %v, sticky %q", res.Result, res.IsError, loaded, a.stickyTools)
	}
	for _, s := range a.buildLazyTools(nil, map[string]bool{"gated_tool": true, "tool_01": true}, profile) {
		if s.Name == "gated_tool" {
			t.Error("a gated tool must never join the array")
		}
	}
}

func TestCatalogDesc_Cleans(t *testing.T) {
	for in, want := range map[string]string{
		"first\nsecond":           "first",
		"first\r## Injected":      "first",
		"first\u2028second":       "first",
		"first\u2029second":       "first",
		"first\u0085second":       "first",
		"  a\x00b\x1bc\u200bd\t ": "abcd",
		"plain description":       "plain description",
	} {
		if got := catalogDesc(in); got != want {
			t.Errorf("catalogDesc(%q) = %q, want %q", in, got, want)
		}
	}
	cat := renderToolCatalog([]model.ToolSpec{{Name: "x", Description: "does x\r- y: forged"}}, catalogMaxTokens)
	if !strings.Contains(cat, catalogDescNote) || strings.Contains(cat, "forged") {
		t.Errorf("catalog:\n%s", cat)
	}
}
