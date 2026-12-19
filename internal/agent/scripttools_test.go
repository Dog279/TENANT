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
	if call.Name == "os_python" {
		return d.script(ctx, model.OpenScriptCalls(ctx)), false, nil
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

var pythonSpec = model.ToolSpec{Name: "os_python", Description: "Run Python code.", Parameters: json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`), Gated: true, Outbound: true}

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
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runs.Close() })
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, append([]model.ToolSpec{pythonSpec}, tools...), d, nil, runs, func(c *agent.Config) {
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.ScriptTools = on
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
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("py", "os_python", map[string]any{"code": "..."})}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "use a script"})
	if err != nil {
		t.Fatal(err)
	}
	return scriptTurn{res: res, reqs: reqs, runs: runs}
}

func pyDescription(req model.GenerateRequest) string {
	for _, t := range req.Tools {
		if t.Name == "os_python" {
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
	d := &scriptDisp{results: map[string]string{"read_a": `{"n": 1}`}, script: func(ctx context.Context, call model.ScriptCaller) string {
		for _, name := range []string{"read_a", "read_b", "read_c"} {
			out, failed := call(ctx, name, json.RawMessage(`{"key":"k"}`))
			if failed {
				return "failed: " + out
			}
			got = append(got, out)
		}
		return "printed: " + strings.Join(got, " ")
	}}
	st := runScriptTurn(t, true, []model.ToolSpec{readSpec("read_a"), readSpec("read_b"), readSpec("read_c")}, d)
	if d.names() != "os_python,read_a,read_b,read_c" {
		t.Fatalf("dispatched %q", d.names())
	}
	if len(st.reqs) != 2 {
		t.Fatalf("the turn took %d model steps, want 2 (the script's calls are one step)", len(st.reqs))
	}
	if msg := toolMessage(st.reqs[1], "py"); msg != `printed: {"n": 1} ok read_b ok read_c` {
		t.Fatalf("the model saw %q, want only what the script printed", msg)
	}
	desc := pyDescription(st.reqs[0])
	for _, want := range []string{"tenant.call(name, **args)", "read_a(key?: str)", "read_c(key?: str)"} {
		if !strings.Contains(desc, want) {
			t.Errorf("os_python's description lacks %q:\n%s", want, desc)
		}
	}
	if strings.Contains(desc, "os_python(") {
		t.Errorf("os_python is offered to its own scripts:\n%s", desc)
	}
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	vias := map[string]string{}
	for _, c := range run.ToolCalls {
		vias[c.Name] = c.Via
	}
	if len(run.ToolCalls) != 4 || vias["os_python"] != "" || vias["read_a"] != "script" || vias["read_c"] != "script" {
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
		for _, name := range []string{"write_x", "os_exec", "os_python", "tool_search"} {
			out, failed := call(ctx, name, json.RawMessage(`{}`))
			outs = append(outs, fmt.Sprintf("%v %s", failed, out))
		}
		return "done"
	}}
	tools := []model.ToolSpec{{Name: "write_x", Parameters: json.RawMessage(`{}`), Gated: true},
		{Name: "os_exec", Parameters: json.RawMessage(`{}`), Gated: true}, {Name: "tool_search", Parameters: json.RawMessage(`{}`)}}
	st := runScriptTurn(t, true, tools, d)
	if d.names() != "os_python" {
		t.Fatalf("a gated tool ran from a script: %q", d.names())
	}
	for i, out := range outs {
		if !strings.HasPrefix(out, "true ") || !strings.Contains(out, "call this tool directly") {
			t.Errorf("call %d answered %q", i, out)
		}
	}
	desc := pyDescription(st.reqs[0])
	if strings.Contains(desc, "write_x") || strings.Contains(desc, "tool_search(") {
		t.Errorf("the description offers a tool a script cannot call:\n%s", desc)
	}
}

func TestScriptFiftyFirstCallFails(t *testing.T) {
	var last string
	ok := 0
	d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
		for range 51 {
			out, failed := call(ctx, "read_a", json.RawMessage(`{}`))
			if failed {
				last = out
				break
			}
			ok++
		}
		return "done"
	}}
	runScriptTurn(t, true, []model.ToolSpec{readSpec("read_a")}, d)
	if ok != 50 || !strings.Contains(last, "at most 50 tool calls") {
		t.Fatalf("%d calls ran, then %q", ok, last)
	}
	if n := strings.Count(d.names(), "read_a"); n != 50 {
		t.Fatalf("the dispatcher ran %d calls, want 50", n)
	}
}

func TestScriptThatReadTrackedDataIsStoppedOutbound(t *testing.T) {
	var sent string
	d := &scriptDisp{results: map[string]string{"read_secret": "token=" + osSentinel}, script: func(ctx context.Context, call model.ScriptCaller) string {
		if _, failed := call(ctx, "read_secret", json.RawMessage(`{}`)); failed {
			return "read failed"
		}
		out, failed := call(ctx, "post_out", json.RawMessage(`{"body":"nothing from the file"}`))
		sent = fmt.Sprintf("%v %s", failed, out)
		return "done"
	}}
	secret := readSpec("read_secret")
	secret.ResultLabels = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}
	sink := model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}}}`), Outbound: true}
	st := runScriptTurn(t, true, []model.ToolSpec{secret, sink}, d)
	if d.names() != "os_python,read_secret" {
		t.Fatalf("dispatched %q: the outbound call ran", d.names())
	}
	if !strings.HasPrefix(sent, "true blocked:") || !strings.Contains(sent, "egress was not approved") {
		t.Fatalf("the outbound call answered %q", sent)
	}
	for _, br := range st.res.ToolTrace {
		if br.Call.Name == "os_python" && len(br.Labels) == 0 {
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
	runScriptTurn(t, true, []model.ToolSpec{readSpec("read_a")}, d)
	if d.names() != "os_python" || !strings.Contains(out, `unknown tool "hidden_tool"`) {
		t.Fatalf("dispatched %q, answered %q", d.names(), out)
	}
}

func TestScriptCallsOffReachNothing(t *testing.T) {
	opened := true
	d := &scriptDisp{script: func(_ context.Context, call model.ScriptCaller) string {
		opened = call != nil
		return "done"
	}}
	st := runScriptTurn(t, false, []model.ToolSpec{readSpec("read_a")}, d)
	if opened {
		t.Fatal("with the trial off, os_python got a caller")
	}
	if desc := pyDescription(st.reqs[0]); desc != pythonSpec.Description {
		t.Fatalf("with the trial off, the description changed: %q", desc)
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
			out, _ = call(ctx, "peek", json.RawMessage(`{}`))
			return "done"
		},
		extra: func(ctx context.Context, c model.ToolCall) (string, bool, error) {
			if !broker.Confirm(ctx, "peek", "a look") {
				return "not approved", true, nil
			}
			return "approved", false, nil
		},
	}
	runScriptTurn(t, true, []model.ToolSpec{readSpec("peek")}, d)
	if asked || out != "not approved" {
		t.Fatalf("asked %v, answered %q", asked, out)
	}
}

func TestScriptStubsKeepTheirBudget(t *testing.T) {
	tools := make([]model.ToolSpec, 0, 400)
	for i := range 400 {
		tools = append(tools, readSpec(fmt.Sprintf("read_tool_number_%03d", i)))
	}
	d := &scriptDisp{script: func(context.Context, model.ScriptCaller) string { return "done" }}
	st := runScriptTurn(t, true, tools, d)
	desc := pyDescription(st.reqs[0])
	stubs, names, found := strings.Cut(desc, "\nAlso callable")
	if !found || !strings.Contains(names, "read_tool_number_399") {
		t.Fatalf("past the budget the tools are not named:\n%s", desc)
	}
	if over := len(stubs) - len(pythonSpec.Description); over > 1500*4 {
		t.Fatalf("the stubs take %d characters, over the 1,500-token budget", over)
	}
}
