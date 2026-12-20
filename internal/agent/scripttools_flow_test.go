package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/model"
)

func runFlowSteps(t *testing.T, d *scriptDisp, steps [][]model.ToolCall) string {
	t.Helper()
	secret := readSpec("os_read_file")
	secret.ResultLabels = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}
	sink := model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}}}`), Outbound: true}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, secret, sink}, d, nil, nil, func(c *agent.Config) {
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.ScriptTools = true
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	n := 0
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		n++
		if n <= len(steps) {
			return &model.GenerateResponse{ToolCalls: steps[n-1], FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"}); err != nil {
		t.Fatal(err)
	}
	return d.names()
}

func readOf(key string) string {
	var k struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal([]byte(key), &k)
	return strings.Repeat(k.Key+"q", 3)
}

func TestOneScriptsReadsDoNotEvictADirectRead(t *testing.T) {
	d := &scriptDisp{
		extra: func(_ context.Context, c model.ToolCall) (string, bool, error) {
			if c.Name == "os_read_file" {
				return readOf(string(c.Arguments)), false, nil
			}
			return "sent", false, nil
		},
		script: func(ctx context.Context, call model.ScriptCaller) string {
			for i := range 8 {
				if _, failed := call(ctx, "os_read_file", json.RawMessage(fmt.Sprintf(`{"key":"%c%cfile"}`, 'a'+i, 'k'+i))); failed {
					return "failed"
				}
			}
			return "read eight files"
		},
	}
	ran := runFlowSteps(t, d, [][]model.ToolCall{
		{call("r", "os_read_file", map[string]any{"key": "directsecret"})},
		{call("s", "tool_script", map[string]any{"code": "..."})},
		{call("o", "post_out", map[string]any{"body": readOf(`{"key":"directsecret"}`)})},
	})
	if slices.Contains(strings.Split(ran, ","), "post_out") {
		t.Fatalf("the direct read was evicted by one script's reads: ran %s", ran)
	}
}

type namesDisp struct{ got map[string]bool }

func (d *namesDisp) Dispatch(ctx context.Context, c model.ToolCall) (string, bool, error) {
	if c.Name == "tool_script" {
		_, d.got = model.OpenScriptCalls(ctx)
	}
	return "ok", false, nil
}

func TestTheScriptLearnsWhichToolsReturnAShape(t *testing.T) {
	shaped := readSpec("shaped")
	shaped.Returns = json.RawMessage(`{"type":"object"}`)
	d := &namesDisp{}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, shaped, readSpec("text")}, d, nil, nil, func(c *agent.Config) {
		p, _ := c.Router.ForRole(model.RolePlanner)
		p.ScriptTools = true
		_ = c.Router.SetProfiles([]model.Profile{p})
	})
	n := 0
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if n++; n == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("s", "tool_script", map[string]any{"code": "..."})}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"}); err != nil {
		t.Fatal(err)
	}
	if !d.got["shaped"] || d.got["text"] {
		t.Fatalf("the script was told %v", d.got)
	}
	if _, ok := d.got["text"]; !ok {
		t.Fatalf("a plain tool is missing from %v", d.got)
	}
}

func TestAScriptsCallCarriesItsTurnsOrigin(t *testing.T) {
	op := agent.ByOperator(context.Background())
	if !agent.FromOperator(agent.MarkFromScript(op)) || agent.FromOperator(agent.MarkFromScript(context.Background())) {
		t.Fatal("a script's call does not carry the operator flag of its turn")
	}
}

func TestTheGateNotTheFlagOffersToolScript(t *testing.T) {
	d := &namesDisp{}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, readSpec("os_read_file")}, d, nil, nil, func(c *agent.Config) {
		p, _ := c.Router.ForRole(model.RolePlanner)
		p.ScriptTools = false
		p.Capabilities = map[string]any{"script_tools": true}
		_ = c.Router.SetProfiles([]model.Profile{p})
	})
	var desc string
	n := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if n++; n == 1 {
			desc = scriptDescription(req)
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("s", "tool_script", map[string]any{"code": "..."})}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"}); err != nil {
		t.Fatal(err)
	}
	if desc == "" || d.got == nil {
		t.Fatalf("with the gate on by capability: offered %v, a caller %v", desc != "", d.got != nil)
	}
}

func TestAResultReadAgainMovesToTheNewestPlace(t *testing.T) {
	d := &scriptDisp{extra: func(_ context.Context, c model.ToolCall) (string, bool, error) {
		if c.Name == "os_read_file" {
			return readOf(string(c.Arguments)), false, nil
		}
		return "sent", false, nil
	}}
	read := func(i int, key string) model.ToolCall {
		return call(fmt.Sprintf("r%d", i), "os_read_file", map[string]any{"key": key})
	}
	first := []model.ToolCall{read(0, "directsecret")}
	for i := range 14 {
		first = append(first, read(i+1, fmt.Sprintf("%c%cother", 'a'+i, 'k'+i)))
	}
	steps := [][]model.ToolCall{first,
		{read(15, "directsecret"), read(16, "xxlater"), read(17, "yylater")},
		{call("o", "post_out", map[string]any{"body": readOf(`{"key":"directsecret"}`)})},
	}
	ran := runFlowSteps(t, d, steps)
	if slices.Contains(strings.Split(ran, ","), "post_out") {
		t.Fatalf("a secret read three results ago is no longer tracked: ran %s", ran)
	}
	if n := strings.Count(ran, "os_read_file"); n != 18 {
		t.Fatalf("%d reads ran, want 18: %s", n, ran)
	}
}

func TestAScriptsOutboundCallAsksTheDataFlowCheck(t *testing.T) {
	for _, yes := range []bool{false, true} {
		var asked []string
		confirm := func(_ context.Context, action, detail string) bool {
			asked = append(asked, action+": "+detail)
			return yes
		}
		var sent string
		d := &scriptDisp{results: map[string]string{"os_read_file": "token=" + osSentinel}, script: func(ctx context.Context, call model.ScriptCaller) string {
			_, _ = call(ctx, "os_read_file", json.RawMessage(`{}`))
			out, failed := call(ctx, "post_out", json.RawMessage(`{"body":"`+osSentinel+`"}`))
			sent = fmt.Sprintf("%v %s", failed, out)
			return "done"
		}}
		secret := readSpec("os_read_file")
		secret.ResultLabels = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}
		sink := model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}}}`), Outbound: true}
		a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, secret, sink}, d, confirm, nil, func(c *agent.Config) {
			p, _ := c.Router.ForRole(model.RolePlanner)
			p.ScriptTools = true
			_ = c.Router.SetProfiles([]model.Profile{p})
		})
		n := 0
		fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			if n++; n == 1 {
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("s", "tool_script", map[string]any{"code": "..."})}, FinishReason: "tool_calls"}, nil
			}
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"}); err != nil {
			t.Fatal(err)
		}
		ran := slices.Contains(strings.Split(d.names(), ","), "post_out")
		if len(asked) != 1 || !strings.HasPrefix(asked[0], "sensitive_egress: post_out arguments contain") || ran != yes {
			t.Fatalf("answer %v: asked %q, ran %v, the script got %q", yes, asked, ran, sent)
		}
	}
}

func TestTheScriptMarkIsAddedOnce(t *testing.T) {
	ctx := agent.MarkFromScript(context.Background())
	once := agent.ScriptDetail(ctx, "write /tmp/a")
	if agent.ScriptDetail(ctx, once) != once || once != "[from a script] write /tmp/a" || agent.ScriptDetail(context.Background(), "x") != "x" {
		t.Fatalf("%q", agent.ScriptDetail(ctx, once))
	}
	broker := approval.NewDiscordBroker(nil, nil)
	var shown []string
	broker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		shown = append(shown, agent.ScriptDetail(ctx, req.Detail))
		return control.DenyOnce
	})
	broker.Confirm(ctx, "write_x", "write /tmp/a")
	if len(shown) != 1 || shown[0] != once {
		t.Fatalf("the broker's backend, marking again as the card and iMessage approvers do, showed %q", shown)
	}
}

func TestAnAlwaysAnswerToAMarkedPromptMatchesThePlainCall(t *testing.T) {
	broker := approval.NewBroker(nil, nil)
	rules := approval.NewRules()
	broker.SetRules(rules)
	asked := 0
	broker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		asked++
		return control.ApproveAlways
	})
	script := agent.MarkFromScript(context.Background())
	if !broker.Confirm(script, "os_exec", "make build") || asked != 1 {
		t.Fatalf("the script's call: asked %d", asked)
	}
	if !broker.Confirm(context.Background(), "os_exec", "make build") || !broker.Confirm(script, "os_exec", "make build") || asked != 1 {
		t.Fatalf("after always, the same call asked again: %d asks", asked)
	}
	if m, p, ok := rules.LookupCommand("make build"); !ok || m != "allow" || strings.Contains(p, "script") {
		t.Fatalf("the stored rule: %q %q %v", m, p, ok)
	}
}

func TestAScriptCannotPushItsOwnReadOutOfTheWindow(t *testing.T) {
	var got string
	d := &scriptDisp{
		extra: func(_ context.Context, c model.ToolCall) (string, bool, error) {
			if c.Name == "os_read_file" {
				return readOf(string(c.Arguments)), false, nil
			}
			return "sent", false, nil
		},
		script: func(ctx context.Context, call model.ScriptCaller) string {
			_, _ = call(ctx, "os_read_file", json.RawMessage(`{"key":"directsecret"}`))
			for i := range 16 {
				_, _ = call(ctx, "os_read_file", json.RawMessage(fmt.Sprintf(`{"key":"%c%cfile"}`, 'a'+i, 'a'+i)))
			}
			out, failed := call(ctx, "post_out", json.RawMessage(`{"body":"`+readOf(`{"key":"directsecret"}`)+`"}`))
			got = fmt.Sprint(failed, " ", out)
			return "x"
		},
	}
	ran := runFlowSteps(t, d, [][]model.ToolCall{{call("s", "tool_script", map[string]any{"code": "..."})}})
	if slices.Contains(strings.Split(ran, ","), "post_out") || !strings.Contains(got, "outbound egress was not approved") {
		t.Fatalf("the secret read earlier in the same script went out: %s; ran %s", got, ran)
	}
}

func TestTheWindowIsBackToSixteenAtTheNextStep(t *testing.T) {
	d := &scriptDisp{extra: func(_ context.Context, c model.ToolCall) (string, bool, error) {
		if c.Name == "os_read_file" {
			return readOf(string(c.Arguments)), false, nil
		}
		return "sent", false, nil
	}}
	first := []model.ToolCall{call("r0", "os_read_file", map[string]any{"key": "directsecret"})}
	for i := range 16 {
		first = append(first, call(fmt.Sprintf("r%d", i+1), "os_read_file", map[string]any{"key": fmt.Sprintf("%c%cfile", 'a'+i, 'a'+i)}))
	}
	ran := runFlowSteps(t, d, [][]model.ToolCall{first, {call("o", "post_out", map[string]any{"body": readOf(`{"key":"directsecret"}`)})}})
	if !slices.Contains(strings.Split(ran, ","), "post_out") {
		t.Fatalf("the oldest of 17 reads is still tracked a step later: ran %s", ran)
	}
}

type markSeen struct {
	mu   sync.Mutex
	seen []string
}

func (m *markSeen) add(s string) {
	m.mu.Lock()
	m.seen = append(m.seen, s)
	m.mu.Unlock()
}

func (m *markSeen) all() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.seen, "\n")
}

func TestAHelperStartedFromAScriptIsNotAScript(t *testing.T) {
	broker := approval.NewDiscordBroker(nil, nil)
	seen := &markSeen{}
	broker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		seen.add("asked: " + req.Detail)
		return control.ApproveOnce
	})
	write := model.ToolSpec{Name: "write_x", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`), Gated: true}
	helperDisp := &scriptDisp{
		script: func(ctx context.Context, call model.ScriptCaller) string {
			_, _ = call(ctx, "write_x", json.RawMessage(`{"path":"/b"}`))
			return "helper script done"
		},
		extra: func(ctx context.Context, c model.ToolCall) (string, bool, error) {
			seen.add(fmt.Sprintf("%s %s script=%v", c.Name, c.Arguments, agent.FromScript(ctx)))
			broker.Confirm(ctx, "write_x", "write "+string(c.Arguments))
			return "written", false, nil
		},
	}
	helper := func(ctx context.Context) string {
		b, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, write}, helperDisp, nil, nil, func(c *agent.Config) {
			p, _ := c.Router.ForRole(model.RolePlanner)
			p.ScriptTools = true
			_ = c.Router.SetProfiles([]model.Profile{p})
		})
		n := 0
		fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			switch n++; n {
			case 1:
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("w", "write_x", map[string]any{"path": "/a"})}, FinishReason: "tool_calls"}, nil
			case 2:
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("s", "tool_script", map[string]any{"code": "..."})}, FinishReason: "tool_calls"}, nil
			}
			return &model.GenerateResponse{Text: "helper done", FinishReason: "stop"}, nil
		}
		res, err := b.Turn(ctx, agent.TurnRequest{UserQuery: "help"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Response
	}
	d := &scriptDisp{
		script: func(ctx context.Context, call model.ScriptCaller) string {
			out, _ := call(ctx, "spawn_helper", json.RawMessage(`{}`))
			return out
		},
		extra: func(ctx context.Context, c model.ToolCall) (string, bool, error) {
			if !agent.FromScript(ctx) {
				return "the helper was not started from a script's call", true, nil
			}
			return helper(ctx), false, nil
		},
	}
	runScriptTurn(t, true, []model.ToolSpec{{Name: "spawn_helper", Parameters: json.RawMessage(`{}`)}}, d)
	want := `write_x {"path":"/a"} script=false
asked: write {"path":"/a"}
write_x {"path":"/b"} script=true
asked: [from a script] write {"path":"/b"}`
	if got := seen.all(); got != want {
		t.Fatalf("the helper's calls:\n%s\nwant\n%s", got, want)
	}
}

func TestTheRunRecordsApprovalSaysScript(t *testing.T) {
	broker := approval.NewDiscordBroker(nil, nil)
	broker.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { return control.ApproveOnce })
	d := &scriptDisp{
		script: func(ctx context.Context, call model.ScriptCaller) string {
			_, _ = call(ctx, "write_x", json.RawMessage(`{}`))
			return "done"
		},
		extra: func(ctx context.Context, c model.ToolCall) (string, bool, error) {
			broker.Confirm(ctx, "write_x", "write /a")
			return "written", false, nil
		},
	}
	st := runScriptTurn(t, true, []model.ToolSpec{{Name: "write_x", Parameters: json.RawMessage(`{}`), Gated: true}}, d)
	run, err := st.runs.Get(context.Background(), st.res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Approvals) != 1 || run.Approvals[0].Via != "script" || run.Approvals[0].Detail != "write /a" {
		t.Fatalf("the run record's approvals: %+v", run.Approvals)
	}
}
