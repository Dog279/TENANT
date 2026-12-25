package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/orchestra"
	"tenant/internal/runtrace"
	"tenant/internal/toolmux"
)

func helperCtx(starter context.Context, id string) context.Context {
	base := agent.WithConversation(inheritExecSurface(context.Background(), starter), id)
	return runtrace.WithSpan(base, runtrace.NewSpan(runtrace.NewID()))
}

func TestAHelperKeepsItsStartersFleetOrigin(t *testing.T) {
	l := wiredLab(t)
	ch := l.machine("web1", false)
	fleetRelayBroker(surfaceDiscord, newDiscordApprovalBroker(fleetQuiet))
	base := context.Background()
	for _, c := range []struct {
		name    string
		starter context.Context
		open    bool
		ids     []string
	}{
		{"local", base, true, nil},
		{"discord", withExecSurface(base, surfaceDiscord), false, nil},
		{"a job with machines", withFleetMachines(withExecSurface(base, surfaceCronExec), []string{ch.id}), true, []string{ch.id}},
		{"a turn closed to the fleet", withFleetMachines(base, nil), false, []string{}},
	} {
		want, got := fleetOrigin(c.starter), fleetOrigin(helperCtx(c.starter, "helper"))
		if want.Open != c.open || !slices.Equal(want.Machines, c.ids) {
			t.Fatalf("%s: the starter's own origin is %+v", c.name, want)
		}
		if got.Name != want.Name || got.Open != want.Open || got.Asker != want.Asker ||
			!slices.Equal(got.Machines, want.Machines) || (got.Machines == nil) != (want.Machines == nil) {
			t.Errorf("%s: starter %+v, helper %+v", c.name, want, got)
		}
	}
}

func fleetSessionCount() int {
	n := 0
	fleetSessions.Range(func(any, any) bool { n++; return true })
	return n
}

func TestAHelperSharesItsStartersFleetTurn(t *testing.T) {
	newFleetToolRig(t)
	starter := fleetTurnCtx()
	one, two := helperCtx(starter, "team-helper-1"), helperCtx(starter, "team-helper-2")
	nested := helperCtx(one, "team-helper-3")
	for _, helper := range []context.Context{one, two, nested} {
		if fleetTurnOf(helper) != fleetTurnOf(starter) {
			t.Fatal("a helper has a fleet turn of its own")
		}
	}
	fleetTurnOf(starter).touch(fleet.Machine{ID: "m1", Name: "alpha"})
	fleetTurnOf(one).touch(fleet.Machine{ID: "m2", Name: "beta"})
	for _, ctx := range []context.Context{starter, one, two} {
		if got := fleetTurnOf(ctx).others(""); !slices.Equal(got, []string{"alpha", "beta"}) {
			t.Errorf("the turn has touched %v", got)
		}
	}
	if fleetTurnOf(helperCtx(fleetTurnCtx(), "team-helper-4")) == fleetTurnOf(starter) {
		t.Error("the helper of another turn shares this turn's state")
	}

	before := fleetSessionCount()
	s := fleetSessionOf(one)
	if s == nil || s != fleetSessionOf(one) || s == fleetSessionOf(two) || s == fleetSessionOf(nested) {
		t.Error("a helper does not have one session state of its own")
	}
	if after := fleetSessionCount(); after != before {
		t.Errorf("helpers left %d entries in the session map", after-before)
	}

	fleetDeps = nil
	if v := fleetInherit(context.Background(), starter).Value(fleetTeamKey{}); v != nil {
		t.Errorf("with no fleet wired a helper carries %v", v)
	}
}

func TestAHelpersWriteAsksAfterItsStarterReadAnotherMachine(t *testing.T) {
	for _, c := range []struct {
		name         string
		starterReads bool
	}{{"the starter reads", true}, {"the helper reads", false}} {
		t.Run(c.name, func(t *testing.T) {
			r := newFleetToolRig(t)
			r.child("alpha", &kidTools{})
			beta := r.child("beta", &kidTools{})
			if err := r.schemes.Put(beta.id, approval.Scheme{Permissions: map[string]string{"exec": "allow"}}); err != nil {
				t.Fatal(err)
			}
			r.answers(control.ApproveOnce)
			reader := fleetTurnCtx()
			writer := helperCtx(reader, "helper")
			if !c.starterReads {
				reader, writer = writer, reader
			}
			write := func() {
				t.Helper()
				if out, isErr := r.call(writer, "fleet_exec", map[string]any{"host": "beta", "command": "id"}); isErr {
					t.Fatal(out)
				}
			}
			write()
			if n, _ := r.prompts(); n != 0 {
				t.Fatalf("%d prompts before anything was read", n)
			}
			if out, isErr := r.call(reader, "fleet_read", map[string]any{"host": "alpha", "path": "/etc/hostname"}); isErr {
				t.Fatal(out)
			}
			write()
			if n, card := r.prompts(); n != 1 || !strings.Contains(card.Detail, "this turn has read from alpha") {
				t.Fatalf("%d prompts, %q", n, card.Detail)
			}
		})
	}
}

func fleetTeamRig(t *testing.T, calls ...model.ToolCall) (*TeamRuntime, *testllm.Fake) {
	t.Helper()
	st, closeStores, err := openStores(&commonFlags{agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeStores)
	planner := testllm.New()
	var mu sync.Mutex
	planner.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(calls) == 0 {
			return &model.GenerateResponse{Text: "finished", FinishReason: "stop"}, nil
		}
		next := calls[0]
		calls = calls[1:]
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{next}}, nil
	}
	bus := orchestra.NewBus()
	bus.Register("main")
	return newTeamRuntime(TeamConfig{Bus: bus, Router: fleetTestRouter(t, planner), Stores: st, Shared: newToolMux(),
		OrchID: "main", Log: fleetQuiet}), planner
}

func spawnFor(t *testing.T, tool spawnTool, ctx context.Context, role, task string) (string, bool) {
	t.Helper()
	args, err := json.Marshal(map[string]string{"role": role, "task": task})
	if err != nil {
		t.Fatal(err)
	}
	out, isErr, err := tool.Dispatch(ctx, model.ToolCall{Name: "spawn_agent", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return out, isErr
}

func hasTool(specs []model.ToolSpec, name string) bool {
	return slices.ContainsFunc(specs, func(s model.ToolSpec) bool { return s.Name == name })
}

func turnOff(t *testing.T, m *toolMux, name string) {
	t.Helper()
	if _, _, err := m.SetEnabled(name, false); err != nil {
		t.Fatal(err)
	}
}

func TestAHelperHasTheFleetToolsItsStarterHas(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	rt, _ := fleetTeamRig(t)
	own := newToolMux()
	own.Add("orchestrator", spawnTool{rt: rt, own: own})
	fleetToolSync(own, nil)()
	turnOff(t, own, "fleet_exec")

	helper, done := rt.agentTools("h", own)
	defer done()
	found, err := helper.Search(context.Background(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range fleetToolSpecs() {
		want := sp.Name != "fleet_exec"
		if hasTool(found, sp.Name) != want || hasTool(helper.CoreTools(), sp.Name) != want {
			t.Errorf("%s: found %v, core %v, want %v", sp.Name, hasTool(found, sp.Name), hasTool(helper.CoreTools(), sp.Name), want)
		}
	}
	if hasTool(helper.All(), "spawn_agent") {
		t.Error("a helper may spawn")
	}

	read := fleetCall("c1", "fleet_read", map[string]any{"host": "web1", "path": "/etc/hostname"})
	if out, isErr, err := helper.Dispatch(fleetTurnCtx(), read); err != nil || isErr {
		t.Fatalf("a tool that is on: %q %v", out, err)
	}
	turnOff(t, own, "fleet_read")
	if out, isErr, err := helper.Dispatch(fleetTurnCtx(), read); err != nil || !isErr || out != "tool fleet_read is disabled (/enable fleet_read)" {
		t.Errorf("a tool turned off after the helper started: %q %v", out, err)
	}

	var hit string
	own.Add("look", fakePlugin{name: "look", lastHit: &hit})
	view := fleetView{of: own}
	for _, name := range []string{"spawn_agent", "look_do"} {
		out, isErr, err := view.Dispatch(fleetTurnCtx(), fleetCall("c2", name, map[string]any{"role": "worker", "task": "work"}))
		if err != nil || !isErr || out != "unknown tool: "+name {
			t.Errorf("the view passed on %s: %q %v", name, out, err)
		}
	}
	if hit != "" || len(held(rt)) != 0 {
		t.Errorf("the starter's own tools were reached: %q, %v", hit, held(rt))
	}

	bare, doneBare := rt.agentTools("h")
	defer doneBare()
	for _, sp := range fleetToolSpecs() {
		if hasTool(bare.All(), sp.Name) || hasTool(rt.cfg.Shared.All(), sp.Name) {
			t.Errorf("%s is on a helper no tool set was given to, or on the shared set", sp.Name)
		}
	}
}

func TestAHelperIsToldTheMachinesItsOriginReaches(t *testing.T) {
	l := wiredLab(t)
	web := l.machine("web1", false)
	l.machine("nas", false)
	fleetRelayBroker(surfaceDiscord, newDiscordApprovalBroker(fleetQuiet))
	rt, _ := fleetTeamRig(t)
	own := newToolMux()
	fleetToolSync(own, nil)()
	helper, done := rt.agentTools("h", own)
	defer done()
	bare, doneBare := rt.agentTools("h")
	defer doneBare()

	base := context.Background()
	for _, c := range []struct {
		name     string
		starter  context.Context
		tools    composite
		web, nas bool
	}{
		{"the operator", base, helper, true, true},
		{"a job with one machine", withFleetMachines(withExecSurface(base, surfaceCronExec), []string{web.id}), helper, true, false},
		{"a turn closed to the fleet", withFleetMachines(base, nil), helper, false, false},
		{"a relay not opened to the fleet", withExecSurface(base, surfaceDiscord), helper, false, false},
		{"no fleet tools", base, bare, false, false},
	} {
		got := fleetHandover(helperCtx(c.starter, "h"), c.tools)
		if strings.Contains(got, "- web1 (") != c.web || strings.Contains(got, "- nas (") != c.nas || (got != "") != c.web {
			t.Errorf("%s: %q", c.name, got)
		}
		if strings.Contains(got, "Do the rest on this computer") != c.web {
			t.Errorf("%s: a helper is told when to use a machine only when it is told of one: %q", c.name, got)
		}
	}
}

func TestAHelperWorksOnAFleetMachineUnderItsOwnName(t *testing.T) {
	l := wiredLab(t)
	ch := l.machine("web1", true)
	shown := l.cards(control.ApproveOnce)
	hub := memoryLogs(t)
	rt, planner := fleetTeamRig(t, fleetCall("c1", "fleet_exec", map[string]any{"host": "web1", "command": say("from-a-helper")}))
	own := newToolMux()
	fleetToolSync(own, nil)()

	turn := agent.ByOperator(fleetTurnCtx())
	out, isErr := spawnFor(t, spawnTool{rt: rt, own: own, timeout: 30 * time.Second}, turn, "programmer", "run a command on web1")
	if isErr || !strings.Contains(out, "main-programmer-1") {
		t.Fatalf("spawn_agent: %q", out)
	}
	if report := teamAwait(t, rt, turn); !strings.Contains(report, "finished") {
		t.Fatalf("the helper did not finish: %s", report)
	}
	if cards := shown(); len(cards) != 1 || cards[0].HostName != "web1" || !strings.Contains(cards[0].Detail, "from-a-helper") {
		t.Fatalf("cards: %+v", cards)
	}

	first := planner.Generated[0]
	told := false
	for _, m := range first.Messages {
		told = told || m.Role == "user" && strings.Contains(m.Content, "\n- web1 (")
	}
	if !told {
		t.Error("the helper was not told the machine's name")
	}
	for _, sp := range fleetToolSpecs() {
		if !hasTool(first.Tools, sp.Name) {
			t.Errorf("the helper was not offered %s", sp.Name)
		}
	}

	sum, err := fleet.VerifyAudit(ch.dir)
	if err != nil {
		t.Fatal(err)
	}
	made := lastFleetEvent(t, hub, "fleet/1201")
	if made.Field("agent") != "main-programmer-1" || made.Field("origin") != "local" || made.Field("name") != "web1" || made.Field("audit") != sum.LastHash {
		t.Errorf("the fleet log: %s", made.Line())
	}
	if call, done := lastCallBy(t, ch.dir); call != "main-programmer-1" || done != "main-programmer-1" {
		t.Errorf("the machine's records are by %q and %q", call, done)
	}
}

func TestWhoMaySpawnHasTheFleetTools(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	rt, _ := fleetTeamRig(t)
	own := newToolMux()
	own.Add("orchestrator", spawnTool{rt: rt, own: own})
	fleetToolSync(own, nil)()
	full := composite{local: own}
	safe, _ := restrictReadComms(full, full, "t", notCron)
	hook, _ := restrictSurface(full, full, "t", payloadSafe, notForPayload)
	job, _ := restrictExec(full, full, "t", notCron)
	relay, _ := restrictForDiscord(full, full)
	var spawners []string
	for _, v := range []struct {
		name string
		reg  agent.ToolRegistry
	}{{"main", full}, {"relay", relay}, {"exec job", job}, {"job", safe}, {"webhook job", hook}} {
		if _, ok := v.reg.Get("spawn_agent"); !ok {
			continue
		}
		spawners = append(spawners, v.name)
		for _, sp := range fleetToolSpecs() {
			if _, ok := v.reg.Get(sp.Name); !ok {
				t.Errorf("%s may spawn and has no %s, which its helper would have", v.name, sp.Name)
			}
		}
	}
	if want := []string{"main", "relay", "exec job"}; !slices.Equal(spawners, want) {
		t.Errorf("%v may spawn, want %v", spawners, want)
	}
}

func TestAHandoverThatNamesToolsTheHelperLacksIsRefused(t *testing.T) {
	newFleetToolRig(t)
	hub := memoryLogs(t)
	rt, _ := fleetTeamRig(t)
	hit := ""
	rt.cfg.Shared.Add("look", fakePlugin{name: "look", lastHit: &hit})
	mine, done := rt.agentTools(rt.cfg.OrchID)
	defer done()
	own := mine.local
	own.Add("orchestrator", spawnTool{rt: rt, own: own})
	own.Add("cron", toolmux.Stub{Specs: []model.ToolSpec{{Name: "cron_add"}, {Name: "cron_remove"}}})
	own.Add("connectors", toolmux.Stub{Specs: []model.ToolSpec{{Name: "mcp_add"}}})
	fleetToolSync(own, nil)()
	turnOff(t, own, "cron_remove")
	tool := spawnTool{rt: rt, own: own}
	refusals := func() []string {
		var out []string
		entries, _ := hub.Snapshot()
		for _, e := range entries {
			if e.Field("event") == "subagents/2003" {
				out = append(out, e.Field("role")+": "+e.Field("err"))
			}
		}
		return out
	}

	const why = "the task names tools a sub-agent does not have: cron_add, mcp_add"
	out, isErr := spawnFor(t, tool, fleetTurnCtx(), "worker", "Call `mcp_add`, then cron_add, then team_await, then cron_add again.")
	if want := "spawn refused: " + why + ". Nothing was started. Do the part that needs them yourself if you have them, or hand over a task that does not name them."; !isErr || out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if got := held(rt); len(got) != 0 {
		t.Errorf("a refused handover left %v", got)
	}
	if got := refusals(); !slices.Equal(got, []string{"worker: " + why}) {
		t.Errorf("the log has %q", got)
	}

	for _, c := range []struct {
		name string
		tool spawnTool
		task string
	}{
		{"an orchestration tool", tool, "do not call team_await or spawn_agent"},
		{"a shared tool", tool, "use look_do"},
		{"a tool every helper has", tool, "use memory_remember"},
		{"a fleet tool", tool, "use fleet_exec"},
		{"a tool the starter has off", tool, "use cron_remove"},
		{"a word that is no tool", tool, "use foo_bar"},
		{"no tool", tool, "write a poem"},
		{"no tool set was given", spawnTool{rt: rt}, "use cron_add"},
	} {
		turn := fleetTurnCtx()
		if out, isErr := spawnFor(t, c.tool, turn, "worker", c.task); isErr || len(held(rt)) != 1 {
			t.Errorf("%s: %q, helpers held %v", c.name, out, held(rt))
		}
		teamAwait(t, rt, turn)
	}
	if got := refusals(); len(got) != 1 {
		t.Errorf("the log has %q", got)
	}
}
