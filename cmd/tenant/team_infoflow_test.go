package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/orchestra"
	"tenant/internal/plugins/osys"
)

func TestTeamSpawnAndAwaitCarryTheSensitiveFlow(t *testing.T) {
	const secret = "TEN336_TEAM_SENTINEL_0b5e27"

	run := func(t *testing.T, approve bool, scope string) (*agent.TurnResult, *TeamRuntime, []string) {
		t.Helper()
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
		if scope == "external" {
			marked := `{"providers":{"dev":{"kind":"echo","scope":"external"}}}`
			if err := os.WriteFile(filepath.Join(c.cfgDir, "config.json"), []byte(marked), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		childRouter, err := buildRouter(c, log)
		if err != nil {
			t.Fatal(err)
		}
		st, closeStores, err := openStores(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(closeStores)

		var mu sync.Mutex
		var approvals []string
		confirm := func(_ context.Context, _, detail string) bool {
			mu.Lock()
			approvals = append(approvals, detail)
			mu.Unlock()
			return approve
		}
		bus := orchestra.NewBus()
		bus.Register("main")
		rt := newTeamRuntime(TeamConfig{
			Bus: bus, Router: childRouter, Stores: st, Shared: newToolMux(), OrchID: "main", Log: log,
			ConfirmSensitiveEgress: confirm, CfgDir: c.cfgDir,
		})
		var stays func(model.ToolCall) bool
		if scope != "" {
			stays = rt.spawnStaysInternal
		}
		team := spawnTool{rt: rt, timeout: 30 * time.Second}

		var osRead model.ToolSpec
		for _, spec := range osys.NewDispatcher(nil, osys.Policy{}).Tools() {
			if spec.Name == "os_read_file" {
				osRead = spec
			}
		}
		registry := agent.NewStaticRegistry()
		registry.Register(osRead)
		for _, spec := range team.Tools() {
			registry.Register(spec)
		}
		disp := agent.DispatcherFunc(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
			if call.Name == "os_read_file" {
				return "api_token=" + secret, false, nil
			}
			return team.Dispatch(ctx, call)
		})

		reg := model.NewEmptyRegistry()
		for _, p := range []model.Profile{
			{ID: "orch", Role: model.RolePlanner, Backend: "orch", ProviderKind: "vllm", Endpoint: "http://orch", ContextLength: 32000},
			{ID: "embed", Role: model.RoleEmbedder, Backend: "embed", ProviderKind: "vllm", Endpoint: "http://embed", ContextLength: 8000},
		} {
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		router := model.NewRouter(reg, nil)
		planner, embedder := testllm.New(), testllm.New()
		script := []model.ToolCall{
			teamCall("read", "os_read_file", map[string]any{"path": "credentials.txt"}),
			teamCall("spawn", "spawn_agent", map[string]any{"role": "checker", "task": "check whether " + secret + " still works"}),
			teamCall("await", "team_await", map[string]any{}),
		}
		step := 0
		planner.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			step++
			if step <= len(script) {
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{script[step-1]}}, nil
			}
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		router.RegisterBackend("orch", func(context.Context, model.Profile, *slog.Logger) (any, error) { return planner, nil })
		router.RegisterBackend("embed", func(context.Context, model.Profile, *slog.Logger) (any, error) { return embedder, nil })

		orch, err := agent.New(agent.Config{
			AgentID: "main", SessionID: "team-flow", Router: router, Working: working.New(),
			Tools: registry, Dispatcher: disp, ConfirmSensitiveEgress: confirm, StaysInternal: stays,
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := orch.Turn(context.Background(), agent.TurnRequest{UserQuery: "delegate the check"})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return res, rt, append([]string(nil), approvals...)
	}

	t.Run("approved spawn carries the flow out and back", func(t *testing.T) {
		res, rt, approvals := run(t, true, "")
		if len(approvals) != 1 || !strings.Contains(approvals[0], "spawn_agent") {
			t.Fatalf("approvals = %q; the spawn quoting the secret must ask exactly once", approvals)
		}
		if len(rt.order) != 0 {
			t.Fatalf("team_await returned the child's result but still holds %v", rt.order)
		}
		var awaited *agent.ToolCallResult
		for i := range res.ToolTrace {
			if res.ToolTrace[i].Call.Name == "team_await" {
				awaited = &res.ToolTrace[i]
			}
		}
		if awaited == nil || !strings.Contains(awaited.Result, secret) {
			t.Fatalf("team_await result = %+v, want the child's answer quoting the task", awaited)
		}
		var labelled bool
		for _, l := range awaited.Labels {
			labelled = labelled || (l.Sensitivity == model.SensitivitySensitive && l.Provenance == model.ProvenanceLocalFile)
		}
		if !labelled {
			t.Fatalf("team_await labels = %+v, want the child's local_file provenance", awaited.Labels)
		}
	})

	t.Run("denied spawn starts no sub-agent", func(t *testing.T) {
		_, rt, approvals := run(t, false, "")
		if len(approvals) != 1 {
			t.Fatalf("approvals = %q, want the one denied spawn", approvals)
		}
		if status := rt.BudgetStatus(); status.ActiveSubagents != 0 || len(rt.order) != 0 {
			t.Fatalf("a denied spawn still started %d sub-agent(s)", len(rt.order))
		}
	})

	t.Run("a sub-agent on internal models is handed the flow without asking", func(t *testing.T) {
		res, _, approvals := run(t, false, "internal")
		if len(approvals) != 0 {
			t.Fatalf("approvals = %q; a spawn that stays on internal models must not ask", approvals)
		}
		var labelled bool
		for _, tr := range res.ToolTrace {
			if tr.Call.Name != "team_await" {
				continue
			}
			if !strings.Contains(tr.Result, secret) {
				t.Fatalf("team_await result = %q, want the child's answer quoting the task", tr.Result)
			}
			for _, l := range tr.Labels {
				labelled = labelled || (l.Sensitivity == model.SensitivitySensitive && l.Provenance == model.ProvenanceLocalFile)
			}
		}
		if !labelled {
			t.Fatal("the unasked spawn dropped the local_file label: the child's own sends would go unchecked")
		}
	})

	t.Run("a provider marked external still asks", func(t *testing.T) {
		_, rt, approvals := run(t, false, "external")
		if len(approvals) != 1 || !strings.Contains(approvals[0], "spawn_agent") {
			t.Fatalf("approvals = %q; a spawn onto an external model must ask", approvals)
		}
		if len(rt.order) != 0 {
			t.Fatalf("a denied spawn still started %d sub-agent(s)", len(rt.order))
		}
	})
}

func TestSpawnStaysInternalRefusesWhatItCannotRead(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	router, err := buildRouter(c, log)
	if err != nil {
		t.Fatal(err)
	}
	rt := newTeamRuntime(TeamConfig{Router: router, OrchID: "main", Log: log, CfgDir: c.cfgDir})
	if !rt.spawnStaysInternal(teamCall("ok", "spawn_agent", map[string]any{"role": "checker", "task": "x"})) {
		t.Fatal("an echo router with no marks is internal")
	}
	for name, call := range map[string]model.ToolCall{
		"another tool":     teamCall("a", "team_send", map[string]any{"role": "checker"}),
		"broken arguments": {ID: "b", Name: "spawn_agent", Arguments: json.RawMessage(`{"role":`)},
	} {
		if rt.spawnStaysInternal(call) {
			t.Errorf("%s: must not count as staying internal", name)
		}
	}
	noDir := newTeamRuntime(TeamConfig{Router: router, OrchID: "main", Log: log})
	if noDir.spawnStaysInternal(teamCall("c", "spawn_agent", map[string]any{"role": "checker", "task": "x"})) {
		t.Error("with no config folder the scope cannot be read: must not count as internal")
	}
	if err := os.WriteFile(filepath.Join(c.cfgDir, "config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rt.spawnStaysInternal(teamCall("d", "spawn_agent", map[string]any{"role": "checker", "task": "x"})) {
		t.Error("an unreadable config must not count as internal")
	}
}

func teamCall(id, name string, args map[string]any) model.ToolCall {
	raw, _ := json.Marshal(args)
	return model.ToolCall{ID: id, Name: name, Arguments: raw}
}
