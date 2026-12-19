package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs/event"
	"tenant/internal/logs/logapi"
	"tenant/internal/logs/query"
	"tenant/internal/logs/store"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/testllm"
	"tenant/internal/runtrace"
)

func TestLoggingEndToEnd(t *testing.T) {
	keepLogDefaults(t)
	resetExecProfiles(t)
	data, cfg := t.TempDir(), t.TempDir()
	c := &commonFlags{backend: "echo", agent: "main", dataDir: data, cfgDir: cfg}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	hub, log, err := openLogHub(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	command := "printf ok"
	if runtime.GOOS == "windows" {
		command = "cmd /c echo ok"
	}

	planner := testllm.New()
	calls := 0
	planner.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls++; calls == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{teamCall("call-1", "os_exec", map[string]any{"command": command})}}, nil
		}
		return &model.GenerateResponse{Text: "it printed ok", FinishReason: "stop"}, nil
	}
	reg := model.NewEmptyRegistry()
	for _, p := range echoProfiles() {
		if p.Role == model.RolePlanner {
			p.Backend = "script"
		}
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	router := model.NewRouter(reg, log.With("source", "model"))
	router.RegisterBackend("echo", echo.New)
	router.RegisterBackend("script", func(context.Context, model.Profile, *slog.Logger) (any, error) { return planner, nil })

	broker := newApprovalBroker(log.With("source", "approvals"))
	emit := func(ev agent.Event) {
		if e, ok := agent.EntryFor(ev); ok {
			hub.Log(e)
		}
		if ev.Kind == agent.EventApprovalPending && ev.Approval != nil {
			if err := broker.Decide(ev.Approval.ID, "approve"); err != nil {
				t.Error(err)
			}
		}
	}
	broker.SetEvents(emit)

	mux, _, cleanup, err := buildToolMux(ctx, c, nil, testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).on = true }),
		originConfirm(broker.Confirm), log)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	runs, err := runtrace.Open(filepath.Join(data, "runs.db"), effectiveRunTraceConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	tools := composite{shared: mux, local: newToolMux(), agentID: c.agent}
	ag, err := agent.New(agent.Config{
		AgentID: c.agent, Router: router, Working: working.New(), Runs: runs, Tools: tools,
		Dispatcher: &agent.RetryDecorator{Inner: tools, Eligible: agent.DefaultEligibleTransient, Backoff: time.Second, MaxRetries: 1, Observer: emit},
		Logger:     log.With("source", "turns"), Observer: emit,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := newTurnGateConfigured(ag, turnSchedulerConfig{}).Turn(ctx, agent.TurnRequest{UserQuery: "run echo ok", RouteSurface: agent.RouteSurfaceDashboard})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolTrace) != 1 || res.ToolTrace[0].IsError || !strings.Contains(res.ToolTrace[0].Result, "ok") {
		t.Fatalf("the os_exec call: %+v", res.ToolTrace)
	}
	trace := res.TraceID
	if err := hub.Flush(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runLogs(ctx, []string{"trace", trace, "--format", "json", "--data", data, "--config", cfg}, &out); err != nil {
		t.Fatal(err)
	}
	var tl logapi.Timeline
	if err := json.Unmarshal(out.Bytes(), &tl); err != nil {
		t.Fatalf("%v:\n%s", err, out.String())
	}
	var ids []string
	for _, e := range tl.Events {
		ids = append(ids, e2eName(e))
	}
	t.Logf("timeline of %s: %s", trace, strings.Join(ids, ", "))
	out.Reset()
	if err := runLogs(ctx, []string{"trace", trace, "--data", data, "--config", cfg}, &out); err != nil ||
		!strings.HasPrefix(out.String(), "Run "+trace+": success · dashboard") || strings.Count(out.String(), "\n") != len(tl.Events)+1 {
		t.Errorf("the text timeline (%v):\n%s", err, out.String())
	}

	at, last := map[string]event.Event{}, -1
	for _, name := range []string{"turns/1 start", "turns/9001", "security/4101", "security/4102", "sandbox/1 start",
		"sandbox/1001", "security/4201", "sandbox/1 stop", "turns/9002", "turns/1101", "turns/1 stop"} {
		i := slices.IndexFunc(tl.Events[last+1:], func(e event.Event) bool { return e2eName(e) == name })
		if i < 0 {
			t.Fatalf("no %s after the timeline's event %d", name, last)
		}
		last += 1 + i
		at[name] = tl.Events[last]
	}
	approvalID := at["security/4101"].Corr.ApprovalID
	if !strings.HasPrefix(approvalID, "ap-") {
		t.Fatalf("the approval request has no approval ID: %+v", at["security/4101"])
	}
	for name, e := range at {
		if e.Corr.TraceID != trace {
			t.Errorf("%s: trace %q, want the turn's", name, e.Corr.TraceID)
		}
		if strings.HasPrefix(name, "security/") || strings.HasPrefix(name, "sandbox/") {
			if e.Corr.ApprovalID != approvalID {
				t.Errorf("%s: approval %q, want %s", name, e.Corr.ApprovalID, approvalID)
			}
		}
		if name != "turns/1 start" && name != "turns/1101" && name != "turns/1 stop" && e.Corr.ToolCallID != "call-1" {
			t.Errorf("%s: tool call %q, want call-1", name, e.Corr.ToolCallID)
		}
	}
	run := at["sandbox/1 start"]
	if run.Corr.RelatedID != trace || run.Corr.ActivityID == "" || at["security/4201"].Corr.ActivityID != run.Corr.ActivityID {
		t.Errorf("the sandbox run is not the turn's child, or the exec record not the run's: %+v / %+v", run.Corr, at["security/4201"].Corr)
	}
	if r := tl.Run; r == nil || r.TraceID != trace || len(r.ToolCalls) != 1 || r.ToolCalls[0].Name != "os_exec" ||
		!slices.ContainsFunc(r.Approvals, func(a runtrace.Approval) bool { return a.ID == approvalID && a.Outcome == "approved" }) {
		t.Errorf("the run record beside the timeline: %+v (%s)", tl.Run, tl.RunNote)
	}

	exec, grant := at["security/4201"], at["security/4102"]
	if got, want := fmt.Sprintf("%s@%s ran %q on %s under %s, granted %s by %s@%s", exec.Actor, exec.Surface, eventField(&exec, "command").Text(),
		eventField(&exec, "backend").Text(), exec.Corr.ApprovalID, eventField(&grant, "grant").Text(), grant.Actor, grant.Surface),
		fmt.Sprintf(`agent@local ran %q on host under %s, granted once by operator@dashboard`, command, approvalID); got != want {
		t.Errorf("question 6:\n got %s\nwant %s", got, want)
	}

	inTimeline := map[uint64]bool{}
	for _, e := range tl.Events {
		inTimeline[e.Seq] = true
	}
	all, _, _, err := hub.Store().Query(ctx, query.Filter{}, store.Cursor{}, 1000, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if slices.Contains([]string{"turns", "approvals", "sandbox", "security"}, e.Log) && !inTimeline[e.Seq] {
			t.Errorf("%s %q (trace %q) is not in the turn's timeline", e2eName(e), e.Msg, e.Corr.TraceID)
		}
	}

	v, err := hub.Store().Verify(ctx, store.VerifyOptions{})
	if err != nil || v.Break != nil || v.Records < 3 {
		t.Errorf("verify: %+v, %v", v, err)
	}
}

func e2eName(e event.Event) string {
	return strings.TrimSpace(fmt.Sprintf("%s/%d %s", e.Provider, e.ID, e.Opcode))
}
