package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/script"
)

func evalHarnessWith(t *testing.T, config string) *eval.Harness {
	t.Helper()
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.Bool("web", false, "")
	if err := fs.Parse([]string{"-web=false"}); err != nil {
		t.Fatal(err)
	}
	cfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: cfg, fs: fs}
	h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Tasks = h.FilterSubset(eval.SubsetToolLoop)
	cleanup, err := wireLiveHarness(context.Background(), h, c, &pluginFlags{}, eval.SubsetToolLoop, qualityOpts{gateOnly: true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return h
}

func TestEvalOffersToolScriptOnlyWithScriptTools(t *testing.T) {
	if _, on := evalHarnessWith(t, `{"script_tools": true}`).AvailableTools[script.ToolName]; !on {
		t.Fatal("with script_tools on, the eval does not offer tool_script")
	}
	off := evalHarnessWith(t, `{}`).AvailableTools
	if _, on := off[script.ToolName]; on {
		t.Fatal("without script_tools, the eval offers tool_script: the OFF runs changed")
	}
	if _, ok := off["fixture_warehouse_list"]; !ok {
		t.Fatal("the tool-loop fixtures are missing")
	}
}

func TestEvalScriptCallsReachFixturesThroughTheRealRunner(t *testing.T) {
	bin := protectTestBinary(t)
	ctx := context.Background()
	mux := newToolMux()
	mux.Add("script", script.Dispatcher{Exe: bin})
	surface, _, closeTools, err := withToolLoopFixtures(ctx, eval.SubsetToolLoop, evalBaseSurface(mux, true), func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTools()
	arc := archive.NewWriter(t.TempDir())
	tr, err := openEvalTask(ctx, "eval-st", &eval.Task{}, surface, nil, "", arc.Reader())
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	reg := model.NewEmptyRegistry()
	for _, p := range []model.Profile{
		{ID: "pl", Role: model.RolePlanner, Backend: "fake", ProviderKind: "anthropic", Endpoint: "http://pl", ContextLength: 200000, PlanLoopCeiling: 5, ScriptTools: true},
		{ID: "em", Role: model.RoleEmbedder, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://em", ContextLength: 8000},
	} {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	router := model.NewRouter(reg, nil)
	code := func(c string) json.RawMessage {
		raw, _ := json.Marshal(map[string]string{"code": c})
		return raw
	}
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{
				{ID: "s1", Name: script.ToolName, Arguments: code("a = fixture_warehouse_list()\nb = fixture_warehouse_list()\nprint(len(a) == len(b), type(a))")},
				{ID: "s2", Name: script.ToolName, Arguments: code("for x in [1]\n    print(x)")},
				{ID: "s3", Name: script.ToolName, Arguments: code("print('printed before')\ntool_script(code='print(1)')")},
			}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	ag, err := agent.New(agent.Config{AgentID: "eval-st", SessionID: "s", Router: router, Working: working.New(), Archive: arc,
		Episodic: tr.es, Semantic: tr.ss, Tools: tr.tools, Dispatcher: tr.disp})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ag.Turn(ctx, agent.TurnRequest{UserQuery: "list the warehouses twice"})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, m := range fake.Generated[1].Messages {
		if m.Role == "tool" {
			results[m.ToolCallID] = m.Content
		}
	}
	if !strings.HasPrefix(results["s1"], "True ") || !strings.HasPrefix(results["s2"], script.LanguageError) || !strings.Contains(results["s3"], "call this tool directly") {
		t.Fatalf("the scripts answered %q", results)
	}
	desc := ""
	for _, s := range fake.Generated[0].Tools {
		if s.Name == script.ToolName {
			desc = s.Description
		}
	}
	if !strings.Contains(desc, `call("name", key=value)`) {
		t.Fatalf("the offered tool_script:\n%s", desc)
	}
	st := turnStats(ctx, res, nil)
	if st.ScriptCalls != 2 || st.ScriptSyntaxErrors != 1 || st.ToolCallsByName["fixture_warehouse_list"] != 2 || st.ToolCallsByName[script.ToolName] != 3 {
		t.Fatalf("stats = %+v", st)
	}
	if len(st.ScriptErrors) != 2 || !strings.HasPrefix(st.ScriptErrors[0], script.LanguageError) ||
		!strings.HasPrefix(st.ScriptErrors[1], script.ErrorMark) || strings.Contains(st.ScriptErrors[1], "printed before") ||
		!strings.Contains(st.ScriptErrors[1], "call this tool directly") {
		t.Fatalf("script_errors = %q", st.ScriptErrors)
	}
	if raw, _ := json.Marshal(st); !strings.Contains(string(raw), `"script_errors":["`) {
		t.Fatalf("the report's JSON: %s", raw)
	}
	if n := len(ranCalls(res)); n != 5 || st.ScriptRefused != 1 {
		t.Fatalf("the scorer is given %d calls, %d refused; want 5 and 1", n, st.ScriptRefused)
	}
}

func TestOnlyTheWriteTasksHaveTheRecordStore(t *testing.T) {
	h := evalHarnessWith(t, `{}`)
	for _, c := range []struct {
		task string
		want bool
	}{{"tl-01-single-mcp", false}, {"tl-14-skill-long-hold", false}, {"tl-15-write-fanout", true}, {"tl-17-write-retry", true}} {
		runner, cleanup, err := h.AgentFactory(context.Background(), c.task)
		if err != nil {
			t.Fatal(err)
		}
		if r := runner.(*evalAgentRunner); (r.records != nil) != c.want {
			t.Errorf("%s: record store %v, want %v", c.task, r.records != nil, c.want)
		}
		_ = cleanup()
	}
}
