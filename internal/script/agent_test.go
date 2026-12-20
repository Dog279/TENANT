package script

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestWhatAScriptReadLabelsTheToolScriptResult(t *testing.T) {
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
	code, _ := json.Marshal(map[string]string{"code": "print(len(os_read_file(path='/x')))"})
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "s", Name: ToolName, Arguments: code}}, FinishReason: "tool_calls"}, nil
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
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: working.New(), Tools: tools, Dispatcher: disp})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "read it"})
	if err != nil {
		t.Fatal(err)
	}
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
