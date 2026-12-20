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
	"tenant/internal/toolmux"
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
	h := &eval.Harness{}
	cleanup, err := wireLiveHarness(context.Background(), h, c, &pluginFlags{}, eval.SubsetToolLoop, qualityOpts{gateOnly: true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return h
}

func TestEvalOffersOSPythonOnlyWithScriptTools(t *testing.T) {
	_, sbErr := readyBackend(context.Background(), "restricted")
	_, pyErr := hostPython()
	ready := sbErr == nil && pyErr == nil
	if _, on := evalHarnessWith(t, `{"script_tools": true}`).AvailableTools["os_python"]; on != ready {
		t.Fatalf("with script_tools on, os_python offered = %v; the confined sandbox and python3 ready = %v", on, ready)
	}
	off := evalHarnessWith(t, `{}`).AvailableTools
	if _, on := off["os_python"]; on {
		t.Fatal("without script_tools, the eval offers os_python: the OFF runs changed")
	}
	if _, ok := off["fixture_warehouse_list"]; !ok {
		t.Fatal("the tool-loop fixtures are missing")
	}
}

func TestEvalScriptCallsReachFixturesAndAreCounted(t *testing.T) {
	ctx := context.Background()
	mux := newToolMux()
	mux.Add("os", toolmux.Stub{Specs: []model.ToolSpec{pythonStubSpec()}})
	surface, fixtures, closeTools, err := withToolLoopFixtures(ctx, eval.SubsetToolLoop, evalBaseSurface(mux, true), func() {})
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
	if p, err := router.ForRole(model.RolePlanner); err != nil || !p.ScriptTools {
		t.Fatal("the planner's script_tools is not seen")
	}
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "py", Name: "os_python", Arguments: json.RawMessage(`{"code":"..."}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	var got []string
	disp := agent.DispatcherFunc(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name != "os_python" {
			return tr.disp.Dispatch(ctx, call)
		}
		run := model.OpenScriptCalls(ctx)
		if _, failed := run(ctx, "os_exec", json.RawMessage(`{"command":"true"}`)); !failed {
			return "os_exec ran from a script", true, nil
		}
		for range 2 {
			out, failed := run(ctx, "fixture_warehouse_list", json.RawMessage(`{}`))
			if failed {
				return out, true, nil
			}
			got = append(got, out)
		}
		return "printed", false, nil
	})
	ag, err := agent.New(agent.Config{AgentID: "eval-st", SessionID: "s", Router: router, Working: working.New(), Archive: arc,
		Episodic: tr.es, Semantic: tr.ss, Tools: tr.tools, Dispatcher: disp, ScriptAlso: fixtures.names})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ag.Turn(ctx, agent.TurnRequest{UserQuery: "list the warehouses twice"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("the script's fixture calls: %q", got)
	}
	desc := ""
	for _, s := range fake.Generated[0].Tools {
		if s.Name == "os_python" {
			desc = s.Description
		}
	}
	if !strings.Contains(desc, "tenant.call(name, **args)") || !strings.Contains(desc, "fixture_warehouse_list(") {
		t.Fatalf("the offered os_python lacks the stubs:\n%s", desc)
	}
	st := turnStats(ctx, res, nil)
	if st.ScriptCalls != 2 || st.ScriptRefused != 1 || st.ToolCalls != 3 || st.ToolCallsByName["fixture_warehouse_list"] != 2 ||
		st.ToolCallsByName["os_python"] != 1 || st.ToolCallsByName["os_exec"] != 0 {
		t.Fatalf("stats = %+v", st)
	}
	for _, c := range ranCalls(res) {
		if c.Tool == "os_exec" {
			t.Fatal("the scorer is given a script call that did not run")
		}
	}
	if n := len(ranCalls(res)); n != 3 {
		t.Fatalf("the scorer is given %d calls, want 3", n)
	}
}

func pythonStubSpec() model.ToolSpec {
	return model.ToolSpec{Name: "os_python", Description: "Run Python.", Parameters: json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`), Gated: true, Outbound: true}
}
