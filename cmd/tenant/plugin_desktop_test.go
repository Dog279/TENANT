package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/dashboard"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
)

// Every look and every action files under computer, and under nothing else:
// allowing the categories they used to share (egress, destructive) approves
// none of them, and the category asks until the operator sets it. Then it
// works as any category does: deny refuses unasked, allow answers unasked,
// "always" on a card opens computer use alone, and a rule can name one tool.
func TestScreenActionsHaveTheirOwnCategory(t *testing.T) {
	ctx := context.Background()
	asked := 0
	fresh := func(answer control.ApprovalDecision) *approvalBroker {
		b := approval.NewBroker(nil, categorize)
		b.SetRules(approval.NewRules())
		b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
			asked++
			return answer
		})
		return b
	}
	tools := append(slices.Clone(desktop.Looks), desktop.Acts...)
	if specs := desktopPlugin().Tools(); len(specs) != len(tools) {
		t.Fatalf("%d tools and %d filed actions", len(specs), len(tools))
	}

	b := fresh(control.ApproveOnce)
	b.SetPermission(catEgress, "allow")
	b.SetPermission(catDestructive, "allow")
	for _, tool := range tools {
		if got := categorize(tool); got != catComputer {
			t.Errorf("%s files under %q, want %q", tool, got, catComputer)
		}
		for range 2 { // approved once is asked again
			before := asked
			if !b.Confirm(ctx, tool, "x") || asked != before+1 {
				t.Errorf("%s was answered without asking the operator, by another category's allow", tool)
			}
		}
	}
	// A rule that names one tool answers for it and for no other.
	if err := b.SetRule(desktop.ToolLook, "allow"); err != nil {
		t.Fatal(err)
	}
	before := asked
	if !b.Confirm(ctx, desktop.ToolLook, "x") || asked != before {
		t.Error("a rule naming desktop_look did not answer for it")
	}
	if b.Confirm(ctx, desktop.ToolClick, "x"); asked != before+1 {
		t.Error("a rule naming desktop_look answered for a click")
	}

	// Deny refuses every one unasked; allow answers every one unasked.
	b.SetPermission(catComputer, "deny")
	before = asked
	for _, tool := range desktop.Acts {
		if b.Confirm(ctx, tool, "x") || asked != before {
			t.Errorf("%s with computer on deny: allowed, or the operator was asked", tool)
		}
	}
	b.SetPermission(catComputer, "allow")
	for _, tool := range tools {
		if !b.Confirm(ctx, tool, "x") || asked != before {
			t.Errorf("%s with computer on allow: refused, or the operator was asked", tool)
		}
	}

	// "Always" on one card opens computer use, and only computer use.
	b = fresh(control.ApproveAlways)
	before = asked
	if !b.Confirm(ctx, desktop.ToolClick, "x") || !b.Confirm(ctx, desktop.ToolType, "x") || asked != before+1 {
		t.Errorf("always on a click's card: the next screen action asked again (%d asks)", asked-before)
	}
	if b.Confirm(ctx, "os_delete", "x"); asked != before+2 {
		t.Error("always on a click's card answered for an action that is not computer use")
	}
}

// The screen is worked for a person who can be asked: at the terminal app, or
// signed in to the dashboard, on this computer or another. A turn from a
// relay, a scheduled job or a script with the API key has nobody behind it,
// and the surface that runs with nobody watching does not have the tools at
// all. Since TEN-634 neither has a turn nobody stamped: an eval, an MCP
// client driving Tenant. The checks below on a stamped turn hold of the
// stamp and anything that says a relay, a job or a script is behind it.
func TestScreenToolsNeedAnOperatorBehindTheTurn(t *testing.T) {
	if operatorTurn(context.Background()) {
		t.Error("a turn nobody stamped counts as an operator's")
	}
	ctx := agent.ByOperator(context.Background())
	if !operatorTurn(ctx) {
		t.Error("a turn from the terminal app or a signed-in dashboard has no operator")
	}
	yes := func(context.Context, string, string) bool { return true }
	if operatorTurn(withOffsiteConfirm(ctx, yes)) {
		t.Error("a turn with a relay's own approver counts as an operator's")
	}
	for _, s := range []string{surfaceDiscord, surfaceIMessage, surfaceCronExec, surfaceCronShell} {
		if operatorTurn(withExecSurface(ctx, s)) {
			t.Errorf("a turn from %s counts as an operator's", s)
		}
	}
	if operatorTurn(dashboard.ScriptTurn(ctx)) {
		t.Error("a turn sent to the dashboard with the API key, by nobody signed in, counts as an operator's")
	}
	for _, sp := range desktopPlugin().Tools() {
		if readCommsSafe(sp) {
			t.Errorf("%s is on the surface that runs with nobody watching", sp.Name)
		}
	}
}

// "Would you refuse this?" reaches the screen tools through what each kind of
// agent is handed, so a call they refuse outright is refused before the
// operator is asked about the private data in it (TEN-653). A helper is
// handed the tools themselves; the main agent of the terminal app and of
// serve a retry decorator around them, which did not pass the question on
// until a review found it; the Discord agent and the scheduled runs their
// own wrappers. The tools here have no screen behind them, which they refuse
// every call for.
func TestTheScreenToolsAreAskedWhatTheyRefuse(t *testing.T) {
	mux := newToolMux()
	mux.Add("desktop", desktop.NewDispatcher(nil, desktop.Policy{}))
	tools := composite{local: mux}
	_, discordRest := restrictForDiscord(tools, tools)
	_, scheduled := restrictExec(tools, tools, "scheduled cron jobs (exec)", nil)
	_, readOnly := restrictReadComms(tools, tools, "scheduled cron jobs", nil)
	typing := model.ToolCall{Name: desktop.ToolType, Arguments: []byte(`{"text":"x","why":"y"}`)}
	for _, c := range []struct {
		agent  string
		handed agent.ToolDispatcher
	}{
		{"a helper", tools},
		{"the terminal app and serve", &agent.RetryDecorator{Inner: tools, Eligible: agent.DefaultEligibleTransient, Backoff: time.Second, MaxRetries: 1}},
		{"Discord", &discordRoutingDispatcher{discord: noopDispatcher{}, rest: discordRest}},
		{"a scheduled run that may act", scheduled},
	} {
		if words, refused := agent.Refusal(context.Background(), c.handed, typing); !refused || words != desktop.ErrUnsupported.Error() {
			t.Errorf("%s: the screen tools with no screen answered %q, %v; want their own refusal", c.agent, words, refused)
		}
		if words, refused := agent.Refusal(context.Background(), c.handed, model.ToolCall{Name: "no_such_tool"}); refused {
			t.Errorf("%s: a tool nobody has was refused here: %q", c.agent, words)
		}
	}
	// A run that only reads has no screen tool that acts: Dispatch refuses it
	// there in its own words, and the question is not passed on.
	if words, refused := agent.Refusal(context.Background(), readOnly, typing); refused {
		t.Errorf("a read-only scheduled run passed the question on for a tool it does not have: %q", words)
	}
}

// A helper is started on the team run's context, not on its parent turn's
// (TeamRuntime.Spawn), and takes from the parent what says who is behind the
// turn. Whatever keeps a turn off the screen tools keeps its helpers off them:
// a helper has every tool its parent has.
func TestAHelperHasNoMoreOfAnOperatorThanItsParent(t *testing.T) {
	yes := func(context.Context, string, string) bool { return true }
	parents := map[string]context.Context{
		"a relay's own approver":     withOffsiteConfirm(context.Background(), yes),
		"the API key and no sign-in": dashboard.ScriptTurn(context.Background()),
	}
	for _, s := range []string{surfaceDiscord, surfaceIMessage, surfaceCronExec, surfaceCronShell} {
		parents["the surface "+s] = withExecSurface(context.Background(), s)
	}
	for name, parent := range parents {
		if operatorTurn(parent) {
			t.Fatalf("%s: the parent turn counts as an operator's", name)
		}
		if operatorTurn(inheritExecSurface(context.Background(), parent)) {
			t.Errorf("%s: the turn has no operator behind it, and its helper counts as an operator's turn", name)
		}
	}
	if !operatorTurn(inheritExecSurface(context.Background(), agent.ByOperator(context.Background()))) {
		t.Error("the helper of a turn from the terminal app has no operator")
	}
	if operatorTurn(inheritExecSurface(context.Background(), context.Background())) {
		t.Error("the helper of a turn nobody stamped counts as an operator's")
	}
}

func TestScreenPluginIsOffUntilAskedFor(t *testing.T) {
	d := desktopPlugin()
	if d.On(&pluginFlags{}) {
		t.Error("the screen plugin is on before anyone switched computer use on")
	}
	built, _, err := d.Launch(context.Background(), &pluginEnv{pf: &pluginFlags{}})
	if err != nil || (len(built) == 1) != desktop.Built {
		t.Errorf("launch built %d plugins (%v) where a driver is built: %v", len(built), err, desktop.Built)
	}
}

// The launch path registers the plugin switched off, and switching it on puts
// its tools in front of the model at once, with no restart. Where no driver
// is built, switching the stub on answers with why.
func TestScreenPluginTurnsOnLive(t *testing.T) {
	ctx := context.Background()
	mux := newToolMux()
	e := &pluginEnv{pf: &pluginFlags{}}
	// What launchPlugins does with one descriptor, then the stubs for the rest.
	d := desktopPlugin()
	built, _, err := d.Launch(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range built {
		mux.Add(d.ID, p)
	}
	if len(built) > 0 && !d.On(e.pf) {
		mux.SetEnabled(d.ID, false)
	}
	registerPluginStubs(ctx, mux, e)
	count := func() (n int) {
		for _, sp := range mux.All() {
			if strings.HasPrefix(sp.Name, "desktop_") {
				n++
			}
		}
		return n
	}
	if !mux.HasPlugin("desktop") || count() != 0 {
		t.Fatalf("at launch: registered %v, with %d tools in front of the model, want registered and none", mux.HasPlugin("desktop"), count())
	}
	all := len(desktop.Looks) + len(desktop.Acts)
	if n, scope, err := mux.SetEnabled("desktop", true); err != nil || n != all || scope != "plugin" || count() != all {
		t.Fatalf("switching it on changed %d tools (%s, %v), %d in front of the model", n, scope, err, count())
	}
	out, isErr, err := mux.Dispatch(ctx, model.ToolCall{Name: "desktop_look", Arguments: []byte(`{}`)})
	if err != nil || !isErr {
		t.Fatalf("a look with computer use off answered %q (%v), want a refusal", out, err)
	}
	if !desktop.Built && !strings.Contains(out, "macOS and Windows only") {
		t.Errorf("the stub answers %q", out)
	}
	if desktop.Built && (!strings.Contains(out, "switched off") || !strings.Contains(out, "/computer enable")) {
		t.Errorf("enabled in the registry with the switch off, a look answered %q", out)
	}
}

// The switch for computer use is the operator's and it is above everything:
// turning it offers the tools or withdraws them at once, it is saved for the
// next start, and with it off no other way of enabling the tools makes one
// run.
func TestComputerUseSwitch(t *testing.T) {
	if !desktop.Built {
		t.Skip("the screen tools are not built for this operating system")
	}
	t.Cleanup(func() { screenSwitch.Store(false) })
	ctx := context.Background()
	cfgDir := t.TempDir()
	lc := &launchConfig{}
	asked := 0
	e := &pluginEnv{c: &commonFlags{cfgDir: cfgDir, lc: lc}, pf: &pluginFlags{},
		confirm: func(context.Context, string, string) bool { asked++; return false }}
	mux := newToolMux()
	d := desktopPlugin()
	built, _, err := d.Launch(ctx, e)
	if err != nil || len(built) != 1 {
		t.Fatalf("launch: %d plugins, %v", len(built), err)
	}
	mux.Add(d.ID, built[0])
	if !d.On(e.pf) {
		mux.SetEnabled(d.ID, false)
	}
	offered := func() (n int) {
		for _, sp := range mux.All() {
			if strings.HasPrefix(sp.Name, "desktop_") {
				n++
			}
		}
		return n
	}
	look := func() string {
		out, _, _ := mux.Dispatch(agent.ByOperator(ctx), model.ToolCall{Name: "desktop_look", Arguments: []byte(`{}`)})
		return out
	}
	saved := func() bool {
		raw, _ := os.ReadFile(filepath.Join(cfgDir, "config.json"))
		return strings.Contains(string(raw), `"desktop": true`)
	}
	ctl := desktopCtl{mux: mux, cfgDir: cfgDir, lc: lc}
	if ctl.Enabled() || offered() != 0 {
		t.Fatalf("a fresh install: switch %v, %d tools offered, want off and none", ctl.Enabled(), offered())
	}

	// Enabled some other way, as the Tools page or /enable would: listed, and refused.
	mux.SetEnabled("desktop", true)
	if out := look(); !strings.Contains(out, "switched off") || asked != 0 {
		t.Errorf("with the switch off and the tools enabled in the registry, a look answered %q and asked %d times", out, asked)
	}
	mux.SetEnabled("desktop", false)

	if err := ctl.Set(true, "a test"); err != nil {
		t.Fatal(err)
	}
	if !ctl.Enabled() || offered() != len(desktop.Looks)+len(desktop.Acts) || !lc.Desktop || !saved() {
		t.Fatalf("switched on: enabled %v, %d tools offered, in memory %v, saved %v", ctl.Enabled(), offered(), lc.Desktop, saved())
	}
	// On, a look reaches the operator, who here says no: nothing touches the screen.
	if out := look(); !strings.Contains(out, "wasn't approved") || asked != 1 {
		t.Errorf("with the switch on, a look answered %q and asked %d times, want one question", out, asked)
	}

	if err := ctl.Set(false, "a test"); err != nil {
		t.Fatal(err)
	}
	if ctl.Enabled() || offered() != 0 || lc.Desktop || saved() {
		t.Fatalf("switched off: enabled %v, %d tools offered, in memory %v, saved %v", ctl.Enabled(), offered(), lc.Desktop, saved())
	}
	// A new process reads the saved switch.
	lc.Desktop = true
	if _, _, err := d.Launch(ctx, e); err != nil || !d.On(e.pf) {
		t.Errorf("a launch with the switch saved on leaves the plugin off (%v)", err)
	}
}

// A fleet machine's screen is behind that machine's own switch, read for
// every call: off, nothing runs and the master is not even asked; on, each
// call is asked of the master. Under a no-exec ceiling the pointer and the
// keyboard count as running commands.
func TestAFleetMachinesScreenIsBehindItsOwnSwitch(t *testing.T) {
	for _, act := range desktop.Acts {
		if !childRunsCommand(act) {
			t.Errorf("%s does not count as running a command on a fleet machine", act)
		}
	}
	if childRunsCommand(desktop.ToolLook) {
		t.Error("a look counts as running a command")
	}
	if !desktop.Built {
		t.Skip("the screen tools are not built for this operating system")
	}
	ctx := context.Background()
	on := false
	var asked []string
	confirm := func(_ context.Context, action, _ string) bool { asked = append(asked, action); return false }
	current := func() (fleet.Child, error) {
		return fleet.Child{Sandbox: "host", Ceiling: fleet.CeilingFull, Desktop: on}, nil
	}
	mux, _ := buildChildMux(ctx, filepath.Join(realTemp(t), "child"), confirm, current, quietLog)
	defer mux.Close()
	look := model.ToolCall{Name: "desktop_look", Arguments: []byte(`{}`)}
	listed := func() (n int) {
		for _, sp := range mux.All() {
			if strings.HasPrefix(sp.Name, "desktop_") {
				n++
			}
		}
		return n
	}
	// Off: the machine does not list the tools, and a call to one is refused unasked.
	out, isErr, err := mux.Dispatch(ctx, look)
	if err != nil || !isErr || listed() != 0 || len(asked) != 0 {
		t.Fatalf("with the machine's switch off: %d screen tools listed, a look answered %q (%v) and asked %v", listed(), out, err, asked)
	}
	// Listed some other way while the switch is off, a call still says whose switch it is.
	mux.SetEnabled("desktop", true)
	if out, isErr, _ = mux.Dispatch(ctx, look); !isErr || !strings.Contains(out, "switched off") || !strings.Contains(out, "tenant child desktop enable") || len(asked) != 0 {
		t.Fatalf("listed with the switch off, a look answered %q and asked %v", out, asked)
	}
	on = true // as the switch leaves child.json; the running child lists the tools when it sees it (desktopWatch)
	out, isErr, _ = mux.Dispatch(ctx, look)
	if !isErr || !strings.Contains(out, "wasn't approved") || len(asked) != 1 || asked[0] != desktop.ToolLook || listed() != len(desktop.Looks)+len(desktop.Acts) {
		t.Fatalf("with the switch on a look answered %q and asked %v with %d tools listed, want the master asked once", out, asked, listed())
	}
}

// `enable` and `disable` reach the switch through the command line. The check
// for stray arguments once let only `updates` keep its word, so the command
// the runbook names answered "unexpected argument" (TEN-656).
func TestChildDesktopWordsReachTheCommand(t *testing.T) {
	m := newFleetMaster(t)
	dir, _, _ := enrollChild(t, m, "box", childInstallOpts{})
	for _, word := range []string{"enable", "disable"} {
		err := cmdChild(context.Background(), []string{"desktop", "--dir", dir, word})
		if word == "enable" && !desktop.Built {
			if exitCode(err) != 2 || !strings.Contains(err.Error(), "not built") {
				t.Fatalf("desktop enable where nothing is built: %v", err)
			}
			continue
		}
		c, lerr := fleet.LoadChild(fleet.ChildPath(dir))
		if err != nil || lerr != nil || c.Desktop != (word == "enable") {
			t.Fatalf("tenant child desktop %s: %v; child.json has desktop=%v (%v)", word, err, c.Desktop, lerr)
		}
	}
	if err := cmdChild(context.Background(), []string{"desktop", "--dir", dir, "enable", "again"}); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Errorf("a second word: %v, want it refused", err)
	}
}

// `tenant child desktop` turns a fleet machine's switch on that machine, a
// running child takes it up at once, and the child writes the change in its
// audit log.
func TestChildDesktopCommand(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	var out bytes.Buffer
	if err := childDesktop(&out, dir, ""); err != nil || !strings.Contains(out.String(), "Computer use:") {
		t.Fatalf("status: %q, %v", out.String(), err)
	}
	if err := childDesktop(&out, dir, "sideways"); exitCode(err) != 2 {
		t.Errorf("an unknown word: %v, want a usage error", err)
	}
	if !desktop.Built {
		if err := childDesktop(&out, dir, "enable"); exitCode(err) != 2 || !strings.Contains(err.Error(), "not built") {
			t.Fatalf("enable where nothing is built: %v", err)
		}
		return
	}
	if !strings.Contains(out.String(), "Computer use: off") {
		t.Fatalf("a new child's switch: %q", out.String())
	}
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	m.awaitOnline(mach.ID, true)

	record := func(to string) fleet.AuditRecord {
		t.Helper()
		var r fleet.AuditRecord
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			// The log may be empty still, or mid-write: only a whole last line counts.
			raw, _ := os.ReadFile(filepath.Join(fleet.AuditDir(dir), "audit.jsonl"))
			raw = bytes.TrimSpace(raw)
			if json.Unmarshal(raw[bytes.LastIndexByte(raw, '\n')+1:], &r) == nil && r.Event == fleet.AuditDesktop && r.To == to {
				return r
			}
		}
		t.Fatalf("the running child did not write the switch going %s in its audit log; the last record is %+v", to, r)
		return r
	}
	out.Reset()
	if err := childDesktop(&out, dir, "enable"); err != nil || !strings.Contains(out.String(), "Computer use: on") {
		t.Fatalf("enable: %q, %v", out.String(), err)
	}
	if c, _ := fleet.LoadChild(fleet.ChildPath(dir)); !c.Desktop {
		t.Fatalf("child.json after enable: %+v", c)
	}
	if r := record("on"); r.From != "off" || r.By == "" {
		t.Errorf("the record of switching on: %+v", r)
	}
	if st, _ := status(dir); !strings.Contains(st, "Computer use: on") {
		t.Errorf("status with it on:\n%s", st)
	}
	out.Reset()
	if err := childDesktop(&out, dir, "disable"); err != nil || !strings.Contains(out.String(), "Computer use: off") {
		t.Fatalf("disable: %q, %v", out.String(), err)
	}
	if r := record("off"); r.From != "on" {
		t.Errorf("the record of switching off: %+v", r)
	}
	if c, _ := fleet.LoadChild(fleet.ChildPath(dir)); c.Desktop {
		t.Fatalf("child.json after disable: %+v", c)
	}
	stop()
	if sum, err := fleet.VerifyAudit(dir); err != nil {
		t.Errorf("the audit log with the switch's records in it does not verify: %+v, %v", sum, err)
	}
}

// A fleet machine's screen is worked for an operator of the master. A turn
// from a relay, a scheduled job or a script with the API key gets no call
// through to the machine at all; one from the master's terminal app or a
// signed-in dashboard goes to the machine, whose own switch and the master's
// approval then decide.
func TestAFleetMachinesScreenNeedsAnOperatorOfTheMaster(t *testing.T) {
	r := newFleetToolRig(t)
	kid := &kidTools{on: func(context.Context, model.ToolCall) (string, bool, error) { return "looked", false, nil }}
	r.child("beta", kid)
	args := map[string]any{"host": "beta", "tool": "desktop_look"}
	for name, ctx := range map[string]context.Context{
		"Discord":         withExecSurface(fleetTurnCtx(), surfaceDiscord),
		"a scheduled job": withExecSurface(fleetTurnCtx(), surfaceCronExec),
		"a relay's turn":  withOffsiteConfirm(fleetTurnCtx(), func(context.Context, string, string) bool { return true }),
		"the API key":     dashboard.ScriptTurn(fleetTurnCtx()),
	} {
		out, isErr := r.call(ctx, "fleet_call", args)
		if calls, _ := kid.seen(); !isErr || calls != 0 || !strings.Contains(out, "master's terminal app") {
			t.Errorf("a look at a fleet machine's screen from %s: %d calls reached the machine, answer %q", name, calls, out)
		}
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_call", args); !isErr || !strings.Contains(out, "master's terminal app") {
		t.Errorf("from a turn nobody stamped, as an eval's or an MCP client's: %q", out)
	}
	if out, isErr := r.call(agent.ByOperator(fleetTurnCtx()), "fleet_call", args); isErr || out == "" {
		t.Errorf("from the master's own terminal app: %q", out)
	}
	if calls, _ := kid.seen(); calls != 1 || kid.last().Name != "desktop_look" {
		t.Errorf("%d calls reached the machine, the last %q, want one desktop_look", calls, kid.last().Name)
	}
}

// The screen tools never act on Tenant's own dashboard, which they know by
// its window's title. The dashboard's layout decides that title.
func TestTheDashboardsOwnWindowIsKnown(t *testing.T) {
	layout, err := os.ReadFile("../../internal/dashboard/templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(layout), "<title>tenant{{if .Title}} · {{.Title}}{{end}}</title>") {
		t.Fatal("the dashboard's page title changed: ownDashboard must change with it")
	}
	for _, title := range []string{"tenant", "tenant · Approvals", "tenant · Chat - Google Chrome", "Tenant · Tools — Mozilla Firefox", " tenant · sign in"} {
		if !ownDashboard(title) {
			t.Errorf("%q is a dashboard window and is not known as one", title)
		}
	}
	for _, title := range []string{"", "Tenant docs", "tenants in common", "Dog279/TENANT: a Go-native agent", "Inbox · tenant", "tenant.go — TENANT"} {
		if ownDashboard(title) {
			t.Errorf("%q is taken for the dashboard", title)
		}
	}
}

// While any request is waiting for an answer, on any broker, the count the
// screen tools read is not zero; when it is answered, it is zero again.
func TestOpenRequestsAreCounted(t *testing.T) {
	b := approval.NewBroker(nil, categorize)
	b.SetRules(approval.NewRules())
	during := -1
	b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
		during = approval.Asking()
		return control.ApproveOnce
	})
	if !b.Confirm(context.Background(), desktop.ToolClick, "x") || during != 1 || approval.Asking() != 0 {
		t.Errorf("while the operator was asked the count was %d, and afterwards %d: want 1 and 0", during, approval.Asking())
	}
}

// The master turns a machine's switch over the link too: the machine saves
// it in its own child.json, takes it up at once, and writes in its audit log
// that the master did it. The command on the machine still turns it back,
// and the master is told how it stands when it asks. The master writes that
// one key and nothing else of the machine's settings.
func TestTheMasterTurnsAMachinesSwitch(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	defer stop()
	m.awaitOnline(mach.ID, true)
	ctx := context.Background()
	before, err := fleet.LoadChild(fleet.ChildPath(dir))
	if err != nil {
		t.Fatal(err)
	}

	if specs, err := m.mgr.Tools(ctx, mach.ID); err != nil || slices.ContainsFunc(specs, func(sp model.ToolSpec) bool { return strings.HasPrefix(sp.Name, "desktop_") }) {
		t.Fatalf("a machine with its switch off lists screen tools (%v)", err)
	}
	st, err := m.mgr.Desktop(ctx, mach.ID, nil)
	if err != nil || st.Built != desktop.Built || st.On {
		t.Fatalf("asked how the switch stands: %+v, %v, want built %v and off", st, err, desktop.Built)
	}
	on, off := true, false
	if !desktop.Built {
		if _, err := m.mgr.Desktop(ctx, mach.ID, &on); err == nil || !strings.Contains(err.Error(), "not built") {
			t.Fatalf("switching on a machine with no screen tools: %v", err)
		}
		if c, _ := fleet.LoadChild(fleet.ChildPath(dir)); c.Desktop {
			t.Fatal("the switch was saved on a machine with no screen tools")
		}
		return
	}
	record := func(to string) fleet.AuditRecord {
		t.Helper()
		var r fleet.AuditRecord
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			raw, _ := os.ReadFile(filepath.Join(fleet.AuditDir(dir), "audit.jsonl"))
			raw = bytes.TrimSpace(raw)
			if json.Unmarshal(raw[bytes.LastIndexByte(raw, '\n')+1:], &r) == nil && r.Event == fleet.AuditDesktop && r.To == to {
				return r
			}
		}
		t.Fatalf("the child did not write the switch going %s in its audit log; the last record is %+v", to, r)
		return r
	}

	if st, err = m.mgr.Desktop(ctx, mach.ID, &on); err != nil || !st.On {
		t.Fatalf("the master switching it on: %+v, %v", st, err)
	}
	now, _ := fleet.LoadChild(fleet.ChildPath(dir))
	if !now.Desktop {
		t.Fatalf("child.json after the master switched it on: %+v", now)
	}
	now.Desktop = before.Desktop
	was, _ := json.Marshal(before)
	is, _ := json.Marshal(now)
	if !bytes.Equal(was, is) {
		t.Errorf("the master's switch changed more of child.json than the switch:\n before %s\n after  %s", was, is)
	}
	if r := record("on"); r.By != desktopByMaster || r.From != "off" {
		t.Errorf("the record of the master switching it on: %+v, want it to name the master", r)
	}
	serves := func(want bool) {
		t.Helper()
		got := !want
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && got != want; time.Sleep(20 * time.Millisecond) {
			specs, err := m.mgr.Tools(ctx, mach.ID)
			if err != nil {
				t.Fatal(err)
			}
			got = slices.ContainsFunc(specs, func(sp model.ToolSpec) bool { return sp.Name == desktop.ToolLook })
		}
		if got != want {
			t.Errorf("the machine lists its screen tools: %v, want %v", got, want)
		}
	}
	serves(true)

	// The machine's own command turns it back, and its record says so.
	var out bytes.Buffer
	if err := childDesktop(&out, dir, "disable"); err != nil {
		t.Fatal(err)
	}
	if r := record("off"); r.By != desktopByMachine {
		t.Errorf("the record of the machine switching it off: %+v, want it to name the machine", r)
	}
	if st, err = m.mgr.Desktop(ctx, mach.ID, nil); err != nil || st.On {
		t.Errorf("the master asking after the machine switched it off: %+v, %v", st, err)
	}
	serves(false)
	// Switching to what it already is changes nothing and writes nothing.
	last := record("off")
	if st, err = m.mgr.Desktop(ctx, mach.ID, &off); err != nil || st.On {
		t.Errorf("switching off what is off: %+v, %v", st, err)
	}
	time.Sleep(4 * childPoll)
	if again := record("off"); again.Seq != last.Seq {
		t.Errorf("switching off what is off wrote a record: %+v", again)
	}

	// A machine that is not connected is not asked.
	stop()
	m.awaitOnline(mach.ID, false)
	if _, err := m.mgr.Desktop(ctx, mach.ID, &on); err == nil {
		t.Error("an offline machine's switch was turned")
	}
	if c, _ := fleet.LoadChild(fleet.ChildPath(dir)); c.Desktop {
		t.Error("an offline machine's child.json changed")
	}
}
