package script

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func runAgentScripts(t *testing.T, lazy *bool, codes ...string) (*agent.TurnResult, []model.ToolSpec) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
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
	var calls []model.ToolCall
	for i, code := range codes {
		args, _ := json.Marshal(map[string]string{"code": code})
		calls = append(calls, model.ToolCall{ID: fmt.Sprintf("s%d", i), Name: ToolName, Arguments: args})
	}
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: calls, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	tools := agent.NewStaticRegistry()
	tools.Register(Spec())
	tools.Register(model.ToolSpec{Name: "os_read_file", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		ResultLabels: []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}})
	run := Dispatcher{Exe: exe}
	disp := agent.DispatcherFunc(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name == ToolName {
			return run.Dispatch(ctx, call)
		}
		return "token=abcdef", false, nil
	})
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: working.New(), Tools: tools, Dispatcher: disp, LazyTools: lazy})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "read it"})
	if err != nil {
		t.Fatal(err)
	}
	return res, fake.Generated[0].Tools
}

func TestWhatAScriptReadLabelsTheToolScriptResult(t *testing.T) {
	res, _ := runAgentScripts(t, nil, "print(len(os_read_file(path='/x')))")
	for _, br := range res.ToolTrace {
		if br.Call.Name != ToolName {
			continue
		}
		if br.IsError || strings.TrimSpace(br.Result) != "12" || len(br.Labels) == 0 || br.Labels[0].Provenance != model.ProvenanceLocalFile {
			t.Fatalf("the script's result: %q, labels %+v", br.Result, br.Labels)
		}
		return
	}
	t.Fatalf("no tool_script call in the trace: %+v", res.ToolTrace)
}

func TestTheFourToolsAScriptMayNotCallAnswerAlikeOfferedOrNot(t *testing.T) {
	never := []string{"tool_script", "tool_search", "load_tool", "ui_render"}
	var codes []string
	for _, name := range never {
		codes = append(codes, "call('"+name+"', x=1)", name+"(x=1)")
	}
	for _, lazy := range []bool{false, true} {
		res, offered := runAgentScripts(t, &lazy, codes...)
		for _, name := range []string{"tool_search", "load_tool"} {
			if got := slices.ContainsFunc(offered, func(s model.ToolSpec) bool { return s.Name == name }); got != lazy {
				t.Fatalf("loading on demand %v: %s offered %v", lazy, name, got)
			}
		}
		answers := map[string]string{}
		for _, br := range res.ToolTrace {
			answers[br.Call.ID] = br.Result
		}
		for i, code := range codes {
			want := "not run: " + never[i/2] + " cannot be called from a script; call this tool directly"
			if got := answers[fmt.Sprintf("s%d", i)]; !strings.Contains(got, want) {
				t.Errorf("loading on demand %v: %s answered %q", lazy, code, got)
			}
		}
	}
}
