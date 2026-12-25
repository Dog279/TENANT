package main

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/logs"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/runtrace"
)

func init() { fleetListenGuard = loopbackOnly }

func loopbackOnly(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("a test binds the fleet port on a loopback address only, not %q: set fleet.listen first (tenant fleet init --listen 127.0.0.1:0)", addr)
	}
	return nil
}

func TestNoTestBindsTheFleetPortBeyondLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:0": true, "127.0.0.1:9777": true, "[::1]:0": true,
		defaultFleetListen: false, ":9777": false, "[::]:0": false, "192.168.1.5:0": false, "localhost:0": false, "": false,
	} {
		if err := loopbackOnly(addr); (err == nil) != ok {
			t.Errorf("loopbackOnly(%q) = %v, want allowed=%v", addr, err, ok)
		}
	}
	l := newFleetLab(t)
	l.must("init")
	l.broker = newApprovalBroker(slog.Default())
	l.stop = startFleetHub(context.Background(), l.c, "serve", l.broker, l.tell, slog.Default())
	if mgr := fleetManager(); mgr != nil {
		t.Fatalf("a test process listens on %s", mgr.Addr())
	}
	if told := strings.Join(l.told(), "\n"); !strings.Contains(told, "listener not started") || !strings.Contains(told, "loopback address only") {
		t.Fatalf("the hub did not say why it does not listen: %q", told)
	}
}

func wiredLab(t *testing.T) *fleetLab {
	t.Helper()
	l := newFleetLab(t)
	l.master()
	old := fleetDeps
	wireFleetTools()
	t.Cleanup(func() { fleetDeps = old })
	return l
}

func (l *fleetLab) machine(name string, run bool) labChild {
	l.t.Helper()
	ch := l.enroll(name, fleet.Reported{OS: runtime.GOOS, User: "svc", Version: "test", Sandbox: "host", Ceiling: "full"})
	l.confirm(name, ch)
	l.sync()
	if run {
		if home, err := os.UserHomeDir(); err != nil {
			l.t.Fatal(err)
		} else if err := os.MkdirAll(home, 0o700); err != nil {
			l.t.Fatal(err)
		}
		startChild(l.t, ch.dir)
		eventually(l.t, name+" links to the master", func() bool { return online(fleetManager(), ch.id) })
	}
	return ch
}

func (l *fleetLab) cards(d control.ApprovalDecision) func() []control.ApprovalRequest {
	var mu sync.Mutex
	var shown []control.ApprovalRequest
	l.broker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		mu.Lock()
		defer mu.Unlock()
		shown = append(shown, req)
		return d
	})
	return func() []control.ApprovalRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]control.ApprovalRequest{}, shown...)
	}
}

func fleetTool(t *testing.T, ctx context.Context, tool string, args map[string]any) (string, bool) {
	t.Helper()
	out, isErr, err := (&fleetToolPlugin{}).Dispatch(ctx, fleetCall("c1", tool, args))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return out, isErr
}

func memoryLogs(t *testing.T) *logs.Hub {
	t.Helper()
	hub, prev := logs.NewMemory(0), logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	return hub
}

func TestTheFleetToolsWorkOnThisProcessesFleet(t *testing.T) {
	l := newFleetLab(t)
	l.master()
	old := fleetDeps
	fleetDeps = nil
	t.Cleanup(func() { fleetDeps = old })
	l.machine("web1", true)
	shown := l.cards(control.ApproveOnce)

	local := newToolMux()
	sync := fleetToolSync(local, nil)
	if sync(); local.HasPlugin(fleetLabel) || fleetRoster() != "" {
		t.Fatal("a process that has not wired its fleet has fleet tools or a roster")
	}
	wireFleetTools()
	if sync(); !local.HasPlugin(fleetLabel) {
		t.Fatal("wired, and with a confirmed machine, the fleet tools are not registered")
	}
	if want, got := "- web1 ("+fleetOS(runtime.GOOS)+"): online\n", fleetRoster(); !strings.Contains(got, want) {
		t.Fatalf("the roster is %q, want a line %q", got, want)
	}
	out, isErr := fleetTool(t, fleetTurnCtx(), "fleet_exec", map[string]any{"host": "web1", "command": say("wired-through")})
	if isErr || !strings.Contains(out, "wired-through") {
		t.Fatalf("fleet_exec through the hub: %q (error %v)", out, isErr)
	}
	if cards := shown(); len(cards) != 1 || cards[0].HostName != "web1" || !strings.Contains(cards[0].Detail, "wired-through") {
		t.Fatalf("the command's card: %+v", cards)
	}
}

func TestServeAndTheTerminalAppWireTheFleetTools(t *testing.T) {
	for file, fn := range map[string]string{"serve.go": "serveOnce", "commands.go": "cmdTUI"} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		var wired, synced token.Pos
		handed := false
		for _, decl := range f.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok || d.Name.Name != fn || d.Body == nil {
				continue
			}
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.CompositeLit); ok {
					handed = handed || handsItsOwnTools(lit)
				}
				if call, ok := n.(*ast.CallExpr); ok {
					switch id, _ := call.Fun.(*ast.Ident); {
					case id == nil:
					case id.Name == "wireFleetTools" && wired == 0:
						wired = call.Pos()
					case id.Name == "fleetToolSync" && synced == 0:
						synced = call.Pos()
					}
				}
				return true
			})
		}
		if wired == 0 || synced == 0 || wired > synced {
			t.Errorf("%s: %s must call wireFleetTools before it builds the main agent's tools (fleetToolSync): wired at %v, tools at %v",
				file, fn, fset.Position(wired), fset.Position(synced))
		}
		if !handed {
			t.Errorf("%s: %s must give spawn_agent the main agent's own tools (spawnTool{own: mainLocal}), or a helper has no fleet tools", file, fn)
		}
	}
}

func handsItsOwnTools(lit *ast.CompositeLit) bool {
	if id, ok := lit.Type.(*ast.Ident); !ok || id.Name != "spawnTool" {
		return false
	}
	return slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		key, _ := kv.Key.(*ast.Ident)
		val, _ := kv.Value.(*ast.Ident)
		return key != nil && val != nil && key.Name == "own" && val.Name == "mainLocal"
	})
}

func TestAFleetToolNamesTheProcessThatHoldsTheFleet(t *testing.T) {
	l := wiredLab(t)
	l.machine("web1", false)
	l.stop()
	id, err := fleetIdentity(l.cfg)
	if err != nil {
		t.Fatal(err)
	}
	other, err := fleet.StartManager(fleet.ManagerConfig{Store: fleet.Open(l.cfg), Identity: id, Addr: "127.0.0.1:0", Role: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	l.stop = startFleetHub(context.Background(), l.c, "tui", l.broker, l.tell, slog.Default())
	if fleetManager() != nil {
		t.Fatal("two holders of one fleet")
	}
	out, isErr := fleetTool(t, fleetTurnCtx(), "fleet_read", map[string]any{"host": "web1", "path": "/etc/hostname"})
	want := fmt.Sprintf("tenant serve (process %d) holds the fleet, on %s", os.Getpid(), other.Addr())
	if !isErr || !strings.Contains(out, want) || !strings.Contains(out, "No call was made") {
		t.Fatalf("a fleet call from a process that does not hold the fleet said %q, want it to name the holder: %q", out, want)
	}
}

func TestTheMastersRecordOfACallKeepsTheChildsAuditHash(t *testing.T) {
	l := wiredLab(t)
	ch := l.machine("web1", true)
	l.cards(control.ApproveOnce)
	hub := memoryLogs(t)

	local := newToolMux()
	tools := composite{local: local, refresh: fleetToolSync(local, nil)}
	s := newScriptedFleetAgent(t, tools, tools, fleetRoster)
	res := s.turn(t, fleetCall("c1", "fleet_exec", map[string]any{"host": "web1", "command": say("audited")}))

	if len(res.ToolTrace) != 1 {
		t.Fatalf("the turn made %d calls", len(res.ToolTrace))
	}
	call := res.ToolTrace[0]
	if !strings.Contains(string(call.Call.Arguments), `"host":"web1"`) || !strings.HasPrefix(call.Result, "[fleet web1 ("+ch.id+", ") || !strings.Contains(call.Result, "audited") {
		t.Fatalf("the call as the run trace and the rail keep it: %s -> %q", call.Call.Arguments, call.Result)
	}

	sum, err := fleet.VerifyAudit(ch.dir)
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sum.LastHash) {
		t.Fatalf("the child's audit log: %+v %v", sum, err)
	}
	var found bool
	entries, _ := hub.Snapshot()
	for _, e := range entries {
		if e.Source != "fleet" || e.Field("event") != "fleet/1201" {
			continue
		}
		found = true
		if e.Field("host") != ch.id || e.Field("name") != "web1" || e.Field("tool") != "os_exec" || e.Field("trace") != res.TraceID {
			t.Errorf("the master's record of the call does not name its machine and its turn: %s", e.Line())
		}
		if e.Field("audit") != sum.LastHash {
			t.Errorf("the master's record carries audit %q; the child's audit log ends with %s", e.Field("audit"), sum.LastHash)
		}
	}
	if !found {
		t.Fatal("the master wrote no record of the call")
	}
}

func lastFleetEvent(t *testing.T, hub *logs.Hub, event string) logs.Entry {
	t.Helper()
	entries, _ := hub.Snapshot()
	for _, e := range slices.Backward(entries) {
		if e.Source == "fleet" && e.Field("event") == event {
			return e
		}
	}
	t.Fatalf("the fleet log has no %s", event)
	return logs.Entry{}
}

func lastCallBy(t *testing.T, dir string) (string, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fleet.AuditDir(dir), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		t.Fatalf("the machine's audit log has %d records", len(lines))
	}
	var call, done fleet.AuditRecord
	for i, rec := range []*fleet.AuditRecord{&call, &done} {
		if err := json.Unmarshal([]byte(lines[len(lines)-2+i]), rec); err != nil {
			t.Fatal(err)
		}
	}
	if call.Event != fleet.AuditCall || done.Event != fleet.AuditDone || call.Call != done.Call {
		t.Fatalf("the audit log does not end with one call: %+v, %+v", call, done)
	}
	return call.By, done.By
}

func TestTheFleetLogAndTheMachinesAuditNameTheAgent(t *testing.T) {
	prevEmb := fleetEmbedder.Load()
	setFleetEmbedder(testllm.New())
	t.Cleanup(func() { fleetEmbedder.Store(prevEmb) })
	l := wiredLab(t)
	ch := l.machine("web1", true)
	l.cards(control.ApproveOnce)
	hub := memoryLogs(t)

	local := newToolMux()
	tools := composite{local: local, refresh: fleetToolSync(local, nil)}
	s := newScriptedFleetAgent(t, tools, tools, fleetRoster)
	s.turn(t, fleetCall("c1", "fleet_exec", map[string]any{"host": "web1", "command": say("named")}))
	made := lastFleetEvent(t, hub, "fleet/1201")
	if made.Field("agent") != "main" {
		t.Errorf("the fleet log names the agent %q: %s", made.Field("agent"), made.Line())
	}
	if call, done := lastCallBy(t, ch.dir); call != "main" || done != "main" {
		t.Errorf("the machine's records are by %q and %q, want main", call, done)
	}
	s.turn(t, fleetCall("c2", "fleet_process", map[string]any{"host": "web1", "action": "result", "id": made.Field("call")}))
	if e := lastFleetEvent(t, hub, "fleet/1202"); e.Field("agent") != "main" {
		t.Errorf("the reading of a result does not name the agent: %s", e.Line())
	}
	s.turn(t, fleetCall("c3", "fleet_exec", map[string]any{"host": "nas", "command": say("nowhere")}))
	if e := lastFleetEvent(t, hub, "fleet/2202"); e.Field("agent") != "main" {
		t.Errorf("the call that was not made does not name the agent: %s", e.Line())
	}

	helper := agent.WithCaller(fleetTurnCtx(), "main-"+strings.Repeat("r", 200)+"-7")
	if out, isErr := fleetTool(t, helper, "fleet_exec", map[string]any{"host": "web1", "command": say("helped")}); isErr {
		t.Fatalf("fleet_exec: %s", out)
	}
	by := lastFleetEvent(t, hub, "fleet/1201").Field("agent")
	if call, done := lastCallBy(t, ch.dir); len(by) != 64 || !strings.HasSuffix(by, "r-7") || call != by || done != by {
		t.Errorf("the fleet log says %q, the machine %q and %q", by, call, done)
	}

	eventually(t, "the machines' memory is open", func() bool { _, err := fleetMem(); return err == nil })
	if out, isErr := fleetTool(t, helper, "fleet_note", map[string]any{"host": "web1", "fact": "web1 is the test machine"}); isErr {
		t.Fatalf("fleet_note: %s", out)
	}
	if e := lastFleetEvent(t, hub, "fleet/1204"); e.Field("agent") != by {
		t.Errorf("the note does not name the agent %q: %s", by, e.Line())
	}
}

func TestACeilingRefusalReachesTheModelAsTheChildWroteIt(t *testing.T) {
	l := wiredLab(t)
	ch := l.machine("web1", true)
	shown := l.cards(control.ApproveOnce)
	hub := memoryLogs(t)
	if err := fleet.UpdateChild(fleet.ChildPath(ch.dir), func(c *fleet.Child) error { c.Ceiling = fleet.CeilingReadOnly; return nil }); err != nil {
		t.Fatal(err)
	}

	out, isErr := fleetTool(t, fleetTurnCtx(), "fleet_exec", map[string]any{"host": "web1", "command": say("under-a-ceiling")})
	lines := strings.Split(out, "\n")
	const theirs = "[fleet: this machine refused, without asking its master: os_exec (ceiling read-only)]"
	if !isErr || len(lines) < 3 || !strings.HasPrefix(lines[0], "[fleet web1 ("+ch.id+", ") || !strings.Contains(lines[0], "the tool reported a failure") ||
		lines[len(lines)-2] != theirs || !regexp.MustCompile(`^\[/fleet [0-9a-f]{12}\]$`).MatchString(lines[len(lines)-1]) {
		t.Fatalf("the refusal as the model is shown it:\n%s", out)
	}
	if cards := shown(); len(cards) != 0 {
		t.Fatalf("the operator was asked about a call the machine refused by itself: %+v", cards)
	}
	entries, _ := hub.Snapshot()
	for _, e := range entries {
		switch {
		case e.Source == "fleet" && e.Field("event") == "fleet/1201":
			if e.Field("outcome") != "the tool failed: "+strconv.Quote(theirs) || e.Field("what") != say("under-a-ceiling") {
				t.Errorf("the master's record of the call: %s", e.Line())
			}
		case e.Field("host") == ch.id:
			t.Errorf("the master recorded a decision of its own about a call it was never asked about: %s", e.Line())
		}
	}
}

func promptOf(t *testing.T, planner *testllm.Fake) (system, user string) {
	t.Helper()
	reqs := append(append([]model.GenerateRequest{}, planner.Generated...), planner.Streamed...)
	if len(reqs) == 0 {
		t.Fatal("the model was never asked")
	}
	for _, m := range reqs[len(reqs)-1].Messages {
		switch m.Role {
		case "system":
			system += m.Content + "\n"
		case "user":
			user = m.Content
		}
	}
	return system, user
}

func TestARelaysAgentIsToldTheFleetOnceTheRelayIsOpened(t *testing.T) {
	l := wiredLab(t)
	l.machine("web1", false)
	live := &soul.Live{}
	live.Store(soul.NewDefault("main"))
	mux := newToolMux()

	for _, relay := range []string{surfaceDiscord, surfaceIMessage} {
		planner := testllm.New()
		router := fleetTestRouter(t, planner)
		var ag interface {
			Turn(context.Context, agent.TurnRequest) (*agent.TurnResult, error)
		}
		var err error
		if relay == surfaceDiscord {
			var parts relayParts
			parts, err = buildDiscordAgent("not-a-token", discordAgentDeps{router: router, soulLive: live, fullTools: mux, fullDisp: mux, log: quietLog})
			ag = parts.runner
		} else {
			ag, err = buildIMessageAgent(imessageAgentDeps{router: router, soulLive: live, fullTools: mux, fullDisp: mux, log: quietLog})
		}
		if err != nil {
			t.Fatal(err)
		}
		told := func() string {
			t.Helper()
			if _, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err != nil {
				t.Fatal(err)
			}
			system, _ := promptOf(t, planner)
			return system
		}
		if system := told(); strings.Contains(system, "web1") || strings.Contains(system, "Fleet:") {
			t.Fatalf("%s is not opened for the fleet, and its agent is told:\n%s", relay, system)
		}
		l.must("relay", relay, "on")
		eventually(t, "the hub sees "+relay+" opened", func() bool { return fleetRelayRoster(relay) != "" })
		if system := told(); !strings.Contains(system, "- web1 ("+fleetOS(runtime.GOOS)+"): offline\n") {
			t.Fatalf("%s is opened for the fleet, and its agent is not told the machines:\n%s", relay, system)
		}
		l.must("relay", relay, "off")
		eventually(t, "the hub sees "+relay+" closed", func() bool { return fleetRelayRoster(relay) == "" })
	}
}

func TestACronJobIsToldItsOwnMachines(t *testing.T) {
	l := wiredLab(t)
	web, _ := l.machine("web1", false), l.machine("db1", false)
	live := &soul.Live{}
	live.Store(soul.NewDefault("main"))
	planner := testllm.New()
	mux := newToolMux()
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	runner, err := buildCronRunner(cronAgentDeps{router: fleetTestRouter(t, planner), soulLive: live, runs: runs,
		fullReg: mux, fullDisp: mux, log: quietLog, cfgDir: l.cfg, dataDir: l.data})
	if err != nil {
		t.Fatal(err)
	}
	said := func(ids ...string) string {
		t.Helper()
		if _, _, err := runner(context.Background(), croneng.Job{JobDef: croneng.JobDef{ID: "j1", Name: "nightly", Prompt: "check the disks", Fleet: ids}}); err != nil {
			t.Fatal(err)
		}
		_, user := promptOf(t, planner)
		return user
	}
	if user := said(); strings.Contains(user, "Fleet:") || strings.Contains(user, "web1") {
		t.Fatalf("a job with no machine list is told about the fleet:\n%s", user)
	}
	user := said(web.id)
	if !strings.Contains(user, "check the disks") || !strings.Contains(user, "- web1 ("+fleetOS(runtime.GOOS)+"): offline\n") || strings.Contains(user, "db1") {
		t.Fatalf("a job opened for web1 alone is told:\n%s", user)
	}
}
