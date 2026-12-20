package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

type scriptDisp struct {
	mu      sync.Mutex
	ran     []string
	script  func(ctx context.Context, call model.ScriptCaller) string
	results map[string]string
	extra   func(ctx context.Context, call model.ToolCall) (string, bool, error)
}

func (d *scriptDisp) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	d.mu.Lock()
	d.ran = append(d.ran, call.Name)
	d.mu.Unlock()
	if call.Name == "tool_script" {
		call, _ := model.OpenScriptCalls(ctx)
		return d.script(ctx, call), false, nil
	}
	if d.extra != nil {
		return d.extra(ctx, call)
	}
	if r, ok := d.results[call.Name]; ok {
		return r, false, nil
	}
	return "ok " + call.Name, false, nil
}

func (d *scriptDisp) names() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.ran, ",")
}

var scriptSpec = model.ToolSpec{Name: "tool_script", Description: "Run a script.", Parameters: json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`), Gate: "script_tools"}

func readSpec(name string) model.ToolSpec {
	return model.ToolSpec{Name: name, Description: "read " + name, Parameters: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}}}`)}
}

type scriptTurn struct {
	res  *agent.TurnResult
	reqs []model.GenerateRequest
	runs *runtrace.Store
}

func runScriptTurn(t *testing.T, on bool, tools []model.ToolSpec, d *scriptDisp) scriptTurn {
	t.Helper()
	return runScripts(t, on, tools, d, 1, nil)
}

func runScriptTurnObserved(t *testing.T, tools []model.ToolSpec, d *scriptDisp, observe func(agent.Event)) scriptTurn {
	t.Helper()
	return runScripts(t, true, tools, d, 1, observe)
}

func runScripts(t *testing.T, on bool, tools []model.ToolSpec, d *scriptDisp, scripts int, observe func(agent.Event)) scriptTurn {
	t.Helper()
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runs.Close() })
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, append([]model.ToolSpec{scriptSpec}, tools...), d, nil, runs, func(c *agent.Config) {
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.ScriptTools = on
		c.Observer = observe
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	var mu sync.Mutex
	var reqs []model.GenerateRequest
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		mu.Lock()
		reqs = append(reqs, req)
		n := len(reqs)
		mu.Unlock()
		if n == 1 {
			calls := []model.ToolCall{call("py", "tool_script", map[string]any{"code": "..."})}
			for i := 2; i <= scripts; i++ {
				calls = append(calls, call(fmt.Sprintf("py%d", i), "tool_script", map[string]any{"code": fmt.Sprint(i)}))
			}
			return &model.GenerateResponse{ToolCalls: calls, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "use a script"})
	if err != nil {
		t.Fatal(err)
	}
	return scriptTurn{res: res, reqs: reqs, runs: runs}
}

func scriptDescription(req model.GenerateRequest) string {
	for _, t := range req.Tools {
		if t.Name == "tool_script" {
			return t.Description
		}
	}
	return ""
}

func toolMessage(req model.GenerateRequest, id string) string {
	for _, m := range req.Messages {
		if m.Role == "tool" && m.ToolCallID == id {
			return m.Content
		}
	}
	return ""
}

func TestScriptMakesThreeReadOnlyCallsInOneStep(t *testing.T) {
	rec := eventtest.Capture(t)
	var got []string
	d := &scriptDisp{results: map[string]string{"os_read_file": `{"n": 1}`}, script: func(ctx context.Context, call model.ScriptCaller) string {
		for _, name := range []string{"os_read_file", "wiki_list", "recall"} {
			out, failed := call(ctx, name, json.RawMessage(`{"key":"k"}`))
			if failed {
				return "failed: " + out
			}
			got = append(got, out)
		}
		return "printed: " + strings.Join(got, " ")
	}}
	st := runScriptTurn(t, true, []model.ToolSpec{readSpec("os_read_file"), readSpec("wiki_list"), readSpec("recall")}, d)
	if d.names() != "tool_script,os_read_file,wiki_list,recall" {
		t.Fatalf("dispatched %q", d.names())
	}
	if len(st.reqs) != 2 {
		t.Fatalf("the turn took %d model steps, want 2 (the script's calls are one step)", len(st.reqs))
	}
	if msg := toolMessage(st.reqs[1], "py"); msg != `printed: {"n": 1} ok wiki_list ok recall` {
		t.Fatalf("the model saw %q, want only what the script printed", msg)
	}
	desc := scriptDescription(st.reqs[0])
	for _, want := range []string{"Tools a script can call", "os_read_file(key?: str) -> text", "recall(key?: str) -> text"} {
		if !strings.Contains(desc, want) {
			t.Errorf("tool_script's description lacks %q:\n%s", want, desc)
		}
	}
	if strings.Contains(desc, "tool_script(") {
		t.Errorf("tool_script is offered to its own scripts:\n%s", desc)
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	vias := map[string]string{}
	for _, c := range run.ToolCalls {
		vias[c.Name] = c.Via
	}
	if len(run.ToolCalls) != 4 || vias["tool_script"] != "" || vias["os_read_file"] != "script" || vias["recall"] != "script" {
		t.Fatalf("the run record: %+v", run.ToolCalls)
	}
	if len(st.res.ToolTrace) != 4 {
		t.Fatalf("the tool trace has %d calls, want 4", len(st.res.ToolTrace))
	}
	scripted := 0
	for _, e := range rec.Events() {
		if e.ID != agent.ToolDone.Spec().ID || e.Provider != agent.ToolDone.Spec().Provider {
			continue
		}
		for _, f := range e.Data {
			if f.Key == "via" && fmt.Sprint(f.Value) == "script" {
				scripted++
			}
		}
	}
	if scripted != 3 {
		t.Fatalf("the turns log marks %d calls as from a script, want 3", scripted)
	}
}

func TestScriptGatedAndNeverToolsAreNotRun(t *testing.T) {
	var outs []string
	d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
		for _, name := range []string{"write_x", "os_exec", "tool_script", "tool_search", "spawn_agent", "web_search", "wiki_links"} {
			out, failed := call(ctx, name, json.RawMessage(`{}`))
			outs = append(outs, fmt.Sprintf("%v %s", failed, out))
		}
		return "done"
	}}
	tools := []model.ToolSpec{{Name: "write_x", Parameters: json.RawMessage(`{}`), Gated: true},
		{Name: "os_exec", Parameters: json.RawMessage(`{}`), Gated: true}, {Name: "tool_search", Parameters: json.RawMessage(`{}`)},
		{Name: "spawn_agent", Parameters: json.RawMessage(`{}`)}, {Name: "web_search", Parameters: json.RawMessage(`{}`)},
		{Name: "wiki_links", Parameters: json.RawMessage(`{}`), Outbound: true}}
	st := runScriptTurn(t, true, tools, d)
	if d.names() != "tool_script" {
		t.Fatalf("a gated tool ran from a script: %q", d.names())
	}
	for i, out := range outs {
		if !strings.HasPrefix(out, "true ") || !strings.Contains(out, "call this tool directly") {
			t.Errorf("call %d answered %q", i, out)
		}
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	denied := 0
	for _, c := range run.ToolCalls {
		if c.Via == "script" && c.Outcome == "denied" {
			denied++
		}
	}
	if denied != len(outs) || len(st.res.ToolTrace) != len(outs)+1 {
		t.Fatalf("%d refusals in the run record, %d in the trace, want %d: %+v", denied, len(st.res.ToolTrace)-1, len(outs), run.ToolCalls)
	}
	desc := scriptDescription(st.reqs[0])
	if strings.Contains(desc, "write_x") || strings.Contains(desc, "tool_search(") || strings.Contains(desc, "spawn_agent") || strings.Contains(desc, "wiki_links") {
		t.Errorf("the description offers a tool a script cannot call:\n%s", desc)
	}
}

func TestScriptBudgetIsPerModelStep(t *testing.T) {
	var mu sync.Mutex
	var refusals []string
	ok := 0
	d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
		for range 30 {
			out, failed := call(ctx, "os_read_file", json.RawMessage(`{}`))
			mu.Lock()
			if failed {
				refusals = append(refusals, out)
			} else {
				ok++
			}
			mu.Unlock()
		}
		return "done"
	}}
	st := runScripts(t, true, []model.ToolSpec{readSpec("os_read_file")}, d, 2, nil)
	if ok != 50 || len(refusals) != 10 || !strings.Contains(refusals[0], "at most 50 tool calls") {
		t.Fatalf("%d calls ran, %d refused (%q)", ok, len(refusals), refusals)
	}
	if n := strings.Count(d.names(), "os_read_file"); n != 50 {
		t.Fatalf("the dispatcher ran %d calls, want 50", n)
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	notRun := 0
	for _, c := range run.ToolCalls {
		if c.Via == "script" && c.Outcome == "not_run" {
			notRun++
		}
	}
	if notRun != 1 {
		t.Fatalf("the run record has %d not_run script calls, want 1: only the first over the budget is recorded", notRun)
	}
}

func TestScriptThatReadTrackedDataLabelsItsResultAndCannotSend(t *testing.T) {
	var sent string
	d := &scriptDisp{results: map[string]string{"os_read_file": "token=" + osSentinel}, script: func(ctx context.Context, call model.ScriptCaller) string {
		if _, failed := call(ctx, "os_read_file", json.RawMessage(`{}`)); failed {
			return "read failed"
		}
		out, failed := call(ctx, "post_out", json.RawMessage(`{"body":"nothing from the file"}`))
		sent = fmt.Sprintf("%v %s", failed, out)
		return "done"
	}}
	secret := readSpec("os_read_file")
	secret.ResultLabels = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}
	sink := model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}}}`), Outbound: true}
	st := runScriptTurn(t, true, []model.ToolSpec{secret, sink}, d)
	if d.names() != "tool_script,os_read_file" {
		t.Fatalf("dispatched %q: the outbound call ran", d.names())
	}
	if !strings.HasPrefix(sent, "true ") || !strings.Contains(sent, "call this tool directly") {
		t.Fatalf("the outbound call answered %q", sent)
	}
	for _, br := range st.res.ToolTrace {
		if br.Call.Name == "tool_script" && len(br.Labels) == 0 {
			t.Fatalf("the script's own result does not carry what it read: %+v", br)
		}
	}
}

func TestScriptCannotReachBeyondTheTurnsRegistry(t *testing.T) {
	var out string
	d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
		o, _ := call(ctx, "hidden_tool", json.RawMessage(`{}`))
		out = o
		return "done"
	}}
	st := runScriptTurn(t, true, []model.ToolSpec{readSpec("os_read_file")}, d)
	if d.names() != "tool_script" || !strings.Contains(out, `unknown tool "hidden_tool"`) {
		t.Fatalf("dispatched %q, answered %q", d.names(), out)
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.ToolCalls) != 2 || run.ToolCalls[0].Outcome != "validation_error" || run.ToolCalls[0].Via != "script" {
		t.Fatalf("the run record: %+v", run.ToolCalls)
	}
}

func TestScriptToolOffIsNotOfferedAndRefused(t *testing.T) {
	ran := false
	d := &scriptDisp{script: func(context.Context, model.ScriptCaller) string {
		ran = true
		return "done"
	}}
	st := runScriptTurn(t, false, []model.ToolSpec{readSpec("os_read_file")}, d)
	if ran {
		t.Fatal("with script_tools off, tool_script ran")
	}
	for _, tool := range st.reqs[0].Tools {
		if tool.Name == "tool_script" {
			t.Fatal("with script_tools off, tool_script is offered")
		}
	}
	if msg := toolMessage(st.reqs[1], "py"); !strings.Contains(msg, "not available for the current model") {
		t.Fatalf("with script_tools off, a call to tool_script answered %q", msg)
	}
}

func TestScriptCallCannotAskForApproval(t *testing.T) {
	broker := approval.NewBroker(nil, nil)
	asked := false
	broker.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
		asked = true
		return control.ApproveOnce
	})
	var out string
	d := &scriptDisp{
		script: func(ctx context.Context, call model.ScriptCaller) string {
			out, _ = call(ctx, "os_sysinfo", json.RawMessage(`{}`))
			return "done"
		},
		extra: func(ctx context.Context, c model.ToolCall) (string, bool, error) {
			if !broker.Confirm(ctx, "peek", "a look") {
				return "not approved", true, nil
			}
			return "approved", false, nil
		},
	}
	runScriptTurn(t, true, []model.ToolSpec{readSpec("os_sysinfo")}, d)
	if asked || out != "not approved" {
		t.Fatalf("asked %v, answered %q", asked, out)
	}
}

func TestScriptRefusalsStayWithinTheStepsBudget(t *testing.T) {
	rec := eventtest.Capture(t)
	var events []agent.Event
	var mu sync.Mutex
	last := ""
	d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
		for range 3000 {
			last, _ = call(ctx, "spawn_agent", json.RawMessage(`{}`))
		}
		return "done"
	}}
	st := runScriptTurnObserved(t, []model.ToolSpec{{Name: "spawn_agent", Parameters: json.RawMessage(`{}`)}}, d, func(e agent.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})
	if !strings.Contains(last, "this was call 3000") {
		t.Fatalf("the last call answered %q", last)
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[string]int{}
	for _, c := range run.ToolCalls {
		if c.Via == "script" {
			outcomes[c.Outcome]++
		}
	}
	if outcomes["denied"] != 50 || outcomes["not_run"] != 1 || len(st.res.ToolTrace) != 52 {
		t.Fatalf("run record %v, trace %d; want 50 denied, 1 not_run, 52 in the trace", outcomes, len(st.res.ToolTrace))
	}
	failed := 0
	for _, e := range rec.Events() {
		if e.ID != agent.ToolFailed.Spec().ID || e.Provider != agent.ToolFailed.Spec().Provider {
			continue
		}
		for _, f := range e.Data {
			if f.Key == "via" && fmt.Sprint(f.Value) == "script" {
				failed++
			}
		}
	}
	results := 0
	mu.Lock()
	for _, e := range events {
		if e.Kind == agent.EventToolResult && e.Tool == "spawn_agent" && e.IsErr {
			results++
		}
	}
	mu.Unlock()
	if failed != 51 || results != 51 {
		t.Fatalf("%d ToolFailed lines and %d result events for refusals, want 51 of each", failed, results)
	}
}
