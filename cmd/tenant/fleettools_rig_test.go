package main

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/attach"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/runtrace"
)

var fleetQuiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type fleetToolRig struct {
	t       *testing.T
	dir     string
	store   *fleet.Store
	mgr     *fleet.Manager
	master  fleet.Identity
	schemes *approval.Fleet
	asker   *approvalBroker
	plugin  *fleetToolPlugin
	addr    string

	mu     sync.Mutex
	origin approval.Origin
	holds  bool
	answer control.ApprovalDecision
	shown  []control.ApprovalRequest
}

func newFleetToolRig(t *testing.T) *fleetToolRig {
	t.Helper()
	r := &fleetToolRig{t: t, dir: t.TempDir(), holds: true, answer: control.DenyOnce, schemes: approval.NewFleet(categorize)}
	var err error
	if r.master, err = fleet.MintIdentity(fleet.MasterIdentityPath(r.dir)); err != nil {
		t.Fatal(err)
	}
	r.store = fleet.Open(r.dir)
	if r.mgr, err = fleet.StartManager(fleet.ManagerConfig{Store: r.store, Identity: r.master, Addr: "127.0.0.1:0", Role: "test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.mgr.Close() })
	r.dial(r.mgr.Addr().String())

	r.asker = newDiscordApprovalBroker(fleetQuiet)
	r.asker.SetRules(newToolRules())
	r.asker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.shown = append(r.shown, req)
		return r.answer
	})
	r.origin = approval.Origin{Name: "local", Open: true, Asker: r.asker}
	r.plugin = &fleetToolPlugin{}

	old := fleetDeps
	fleetDeps = &fleetToolDeps{
		manager: func() *fleet.Manager {
			r.mu.Lock()
			defer r.mu.Unlock()
			if !r.holds {
				return nil
			}
			return r.mgr
		},
		store: func() *fleet.Store { return r.store },
		origin: func(context.Context) approval.Origin {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.origin
		},
		schemes: r.schemes,
	}
	t.Cleanup(func() { fleetDeps = old })
	return r
}

func (r *fleetToolRig) dial(addr string) {
	r.t.Helper()
	r.addr = addr
	if err := r.store.SetAddresses([]string{addr}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *fleetToolRig) from(o approval.Origin) {
	r.mu.Lock()
	r.origin = o
	r.mu.Unlock()
}

func (r *fleetToolRig) answers(d control.ApprovalDecision) {
	r.mu.Lock()
	r.answer = d
	r.mu.Unlock()
}

func (r *fleetToolRig) prompts() (int, control.ApprovalRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.shown) == 0 {
		return 0, control.ApprovalRequest{}
	}
	return len(r.shown), r.shown[len(r.shown)-1]
}

type fleetKid struct {
	id, name, dir string
	stop          func()
}

func (r *fleetToolRig) enroll(name string) *fleetKid {
	r.t.Helper()
	k := &fleetKid{name: name, dir: r.t.TempDir(), stop: func() {}}
	id, err := fleet.MintIdentity(fleet.ChildIdentityPath(k.dir))
	if err != nil {
		r.t.Fatal(err)
	}
	code, err := r.store.CreateEnrollment(r.master.Fingerprint, name, time.Minute, "")
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	child, _, err := fleet.Enroll(ctx, code, id, fleet.Reported{OS: "linux", User: "svc", Sandbox: "host", Ceiling: "full"})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := fleet.SaveChild(fleet.ChildPath(k.dir), child); err != nil {
		r.t.Fatal(err)
	}
	k.id = child.ID
	r.t.Cleanup(func() { k.stop() })
	return k
}

func (r *fleetToolRig) confirm(k *fleetKid) {
	r.t.Helper()
	m, err := r.store.Machine(k.id)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.store.Confirm(r.master.Fingerprint, k.id, fleet.ConfirmCode(r.master.Fingerprint, m.Fingerprint)); err != nil {
		r.t.Fatal(err)
	}
	if err := r.schemes.Put(k.id, approval.Scheme{}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *fleetToolRig) run(k *fleetKid, tools fleet.Tools) {
	r.t.Helper()
	c, err := fleet.NewClient(fleet.ClientConfig{Dir: k.dir, Tools: tools, Version: "test", User: "svc", Log: fleetQuiet})
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.Run(ctx)
	}()
	var once sync.Once
	k.stop = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	r.online(k, true)
}

func (r *fleetToolRig) child(name string, tools fleet.Tools) *fleetKid {
	r.t.Helper()
	k := r.enroll(name)
	r.confirm(k)
	r.run(k, tools)
	return k
}

func (r *fleetToolRig) online(k *fleetKid, want bool) {
	r.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		list, err := r.mgr.Machines()
		for _, m := range list {
			if m.ID == k.id && m.Online == want {
				return
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("machine %s did not become online=%v (%v)", k.name, want, err)
		}
	}
}

func fleetTurnCtx() context.Context {
	return runtrace.WithSpan(context.Background(), runtrace.NewSpan(runtrace.NewID()))
}

func (r *fleetToolRig) call(ctx context.Context, tool string, args map[string]any) (string, bool) {
	r.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		r.t.Fatal(err)
	}
	out, isErr, err := r.plugin.Dispatch(ctx, model.ToolCall{ID: "t", Name: tool, Arguments: raw})
	if err != nil {
		r.t.Fatalf("%s: a fleet tool returns its failures as results, got the error %v", tool, err)
	}
	return out, isErr
}

type kidTools struct {
	mu    sync.Mutex
	specs []model.ToolSpec
	on    func(ctx context.Context, call model.ToolCall) (string, bool, error)
	calls []model.ToolCall
	lists int
}

func (k *kidTools) All() []model.ToolSpec {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.lists++
	return k.specs
}

func (k *kidTools) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	k.mu.Lock()
	k.calls = append(k.calls, call)
	on := k.on
	k.mu.Unlock()
	if on != nil {
		return on(ctx, call)
	}
	return honestKid(ctx, call)
}

func (k *kidTools) seen() (calls, lists int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.calls), k.lists
}

func (k *kidTools) last() model.ToolCall {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.calls) == 0 {
		return model.ToolCall{}
	}
	return k.calls[len(k.calls)-1]
}

func honestKid(ctx context.Context, call model.ToolCall) (string, bool, error) {
	var a struct{ Command, Path, Action, ID, Content string }
	_ = json.Unmarshal(call.Arguments, &a)
	ask := func(action, detail string) (string, bool, error) {
		if !fleet.Confirm(ctx, action, detail) {
			return "blocked: this wasn't approved", true, nil
		}
		return call.Name + " done: " + detail, false, nil
	}
	switch call.Name {
	case "os_exec":
		return ask("os_exec", a.Command)
	case "os_write_file", "os_edit_file":
		return ask("os_write", "write "+a.Path)
	case "os_make_dir":
		return ask("os_mkdir", "create directory "+a.Path)
	case "os_process":
		if a.Action == "kill" || a.Action == "write" {
			return ask("os_exec", "os_process "+a.Action+" "+a.ID)
		}
	case "web_click":
		return ask("web_interact", "click")
	}
	return call.Name + " answered " + string(call.Arguments), false, nil
}

type cutProxy struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	conns  []net.Conn
}

func newCutProxy(t *testing.T, target string) *cutProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &cutProxy{ln: ln, target: target}
	t.Cleanup(func() {
		_ = ln.Close()
		p.cut()
	})
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", p.target)
			if err != nil {
				_ = in.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, in, out)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
		}
	}()
	return p
}

func (p *cutProxy) cut() {
	p.mu.Lock()
	conns := p.conns
	p.conns = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

type scriptedFleetAgent struct {
	ag      *agent.Agent
	planner *testllm.Fake

	mu     sync.Mutex
	script []model.ToolCall
	egress []string
	allow  bool
}

func fleetTestRouter(t *testing.T, planner *testllm.Fake, vision ...string) *model.Router {
	t.Helper()
	reg := model.NewEmptyRegistry()
	for _, p := range []model.Profile{
		{ID: "plan", Role: model.RolePlanner, Backend: "plan", ProviderKind: "vllm", Endpoint: "http://plan", ContextLength: 64000, Vision: strings.Join(vision, "")},
		{ID: "embed", Role: model.RoleEmbedder, Backend: "embed", ProviderKind: "vllm", Endpoint: "http://embed", ContextLength: 8000},
	} {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	router := model.NewRouter(reg, nil)
	embedder := testllm.New()
	router.RegisterBackend("plan", func(context.Context, model.Profile, *slog.Logger) (any, error) { return planner, nil })
	router.RegisterBackend("embed", func(context.Context, model.Profile, *slog.Logger) (any, error) { return embedder, nil })
	return router
}

func newScriptedFleetAgent(t *testing.T, tools agent.ToolRegistry, disp agent.ToolDispatcher, render func() string, vision ...string) *scriptedFleetAgent {
	t.Helper()
	s := &scriptedFleetAgent{planner: testllm.New()}
	s.planner.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.script) == 0 {
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		next := s.script[0]
		s.script = s.script[1:]
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{next}}, nil
	}
	router := fleetTestRouter(t, s.planner, vision...)
	var err error
	s.ag, err = agent.New(agent.Config{
		AgentID: "main", SessionID: "fleet", Router: router, Working: working.New(),
		Attachments: attach.NewStore(t.TempDir()), Tools: tools, Dispatcher: disp, SystemPrompt: "You are the test agent.", RenderAgents: render,
		ConfirmSensitiveEgress: func(_ context.Context, _, detail string) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.egress = append(s.egress, detail)
			return s.allow
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *scriptedFleetAgent) turn(t *testing.T, calls ...model.ToolCall) *agent.TurnResult {
	t.Helper()
	s.mu.Lock()
	s.script = calls
	s.mu.Unlock()
	res, err := s.ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "work on the fleet", LoopCeiling: 32})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (s *scriptedFleetAgent) prompt(t *testing.T) (system string, tools []string) {
	t.Helper()
	gen := s.planner.Generated
	if len(gen) == 0 {
		t.Fatal("the model was never asked")
	}
	req := gen[len(gen)-1]
	for _, m := range req.Messages {
		if m.Role == "system" {
			system += m.Content + "\n"
		}
	}
	for _, sp := range req.Tools {
		tools = append(tools, sp.Name)
	}
	return system, tools
}

func fleetToolNames(tools []string) []string {
	var out []string
	for _, n := range tools {
		if strings.HasPrefix(n, "fleet_") {
			out = append(out, n)
		}
	}
	return out
}

func fleetCall(id, name string, args map[string]any) model.ToolCall {
	raw, _ := json.Marshal(args)
	return model.ToolCall{ID: id, Name: name, Arguments: raw}
}

func (r *fleetToolRig) plant(n int) {
	r.t.Helper()
	path := fleet.StorePath(r.dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		r.t.Fatal(err)
	}
	machines, _ := file["machines"].(map[string]any)
	if machines == nil {
		machines = map[string]any{}
		file["machines"] = machines
	}
	for i := range n {
		sum := sha512.Sum384(fmt.Append(nil, "planted ", i))
		machines[fmt.Sprintf("m%016x", 0xabc000+i)] = map[string]any{
			"name": fmt.Sprintf("node%02d", i), "fingerprint": hex.EncodeToString(sum[:]), "state": "confirmed",
			"reported": map[string]any{"os": "linux", "ceiling": "full"}, "enrolled_at": time.Now().UTC().Format(time.RFC3339),
		}
	}
	out, err := json.Marshal(file)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.store.Machines(); err != nil {
		r.t.Fatalf("the planted fleet.json does not load: %v", err)
	}
}
