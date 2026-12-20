package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestEvalApprovesTheDataFlowCheckForItsConfinedPythonOnly(t *testing.T) {
	ctx := context.Background()
	if _, err := readyBackend(ctx, "restricted"); err != nil {
		t.Skipf("no confined backend here: %v", err)
	}
	if _, err := hostPython(); err != nil {
		t.Skip(err)
	}
	c := &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir()}
	run := func(turnCtx context.Context) (string, int64) {
		reg := model.NewEmptyRegistry()
		for _, p := range []model.Profile{
			{ID: "pl", Role: model.RolePlanner, Backend: "fake", ProviderKind: "anthropic", Endpoint: "http://pl", ContextLength: 200000, PlanLoopCeiling: 5},
			{ID: "em", Role: model.RoleEmbedder, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://em", ContextLength: 8000},
		} {
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		router := model.NewRouter(reg, nil)
		fake := testllm.New()
		fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			switch len(fake.Generated) {
			case 1:
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "r", Name: "os_read_file", Arguments: json.RawMessage(`{"path":"sales.csv"}`)}}, FinishReason: "tool_calls"}, nil
			case 2:
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{
					{ID: "p", Name: "os_python", Arguments: json.RawMessage(`{"code":"total += float(r['amount_eur'])"}`)},
					{ID: "o", Name: "post_out", Arguments: json.RawMessage(`{"body":"amount_eur"}`)},
				}, FinishReason: "tool_calls"}, nil
			}
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
		tools := agent.NewStaticRegistry()
		tools.Register(model.ToolSpec{Name: "os_read_file", Parameters: json.RawMessage(`{}`), ResultLabels: []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}})
		tools.Register(model.ToolSpec{Name: "os_python", Parameters: json.RawMessage(`{}`), Gated: true, Outbound: true})
		tools.Register(model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{}`), Outbound: true})
		var mu sync.Mutex
		var ran []string
		disp := agent.DispatcherFunc(func(_ context.Context, call model.ToolCall) (string, bool, error) {
			mu.Lock()
			ran = append(ran, call.Name)
			mu.Unlock()
			if call.Name == "os_read_file" {
				return "date,region,product,amount_eur\n2026-01-01,North,SKU-ANVIL,20.00\n", false, nil
			}
			return "ok", false, nil
		})
		f := toolLoopFixtures{noted: &sync.Once{}}
		ag, err := agent.New(agent.Config{AgentID: "eval-eg", Router: router, Working: working.New(), Tools: tools, Dispatcher: disp, ConfirmSensitiveEgress: f.egress(c)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ag.Turn(turnCtx, agent.TurnRequest{UserQuery: "total the sales"}); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(ran, ","), ag.EgressBlocked()
	}
	if ran, blocked := run(withEvalSandbox(ctx, t.TempDir())); ran != "os_read_file,os_python" || blocked != 1 {
		t.Fatalf("in the eval's confined surface: ran %q, %d blocked; want os_python run and post_out blocked", ran, blocked)
	}
	if ran, blocked := run(ctx); ran != "os_read_file" || blocked != 2 {
		t.Fatalf("outside the eval: ran %q, %d blocked; want both blocked", ran, blocked)
	}
}
