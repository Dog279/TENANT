package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/runtrace"
)

func TestAgent_TurnPersistsRunAndEpisodeLineage(t *testing.T) {
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	arcDir := t.TempDir()
	a, fake, _, episodes := buildAgentFull(t, model.Profile{}, nil, noop, nil, runs, func(c *agent.Config) { c.Archive = archive.NewWriter(arcDir) })
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "done", Usage: model.Usage{PromptTokens: 9, CompletionTokens: 3}}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "trace this", RouteSurface: agent.RouteSurfaceTUI, ParentTraceID: "spawner"})
	if err != nil {
		t.Fatal(err)
	}
	if res.TraceID == "" {
		t.Fatal("turn result missing trace id")
	}
	run, err := runs.Get(context.Background(), res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Outcome != "success" || run.Source != "tui" || run.PromptTokens != 9 || run.CompletionTokens != 3 {
		t.Fatalf("run = %+v", run)
	}
	if run.ParentTraceID != "spawner" {
		t.Fatalf("run parent = %q, want the spawning turn's trace", run.ParentTraceID)
	}
	archived := 0
	for ev, err := range archive.NewReader(arcDir).Stream(archive.Filter{}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.TraceID != res.TraceID {
			t.Fatalf("archive event %s trace = %q, want %q", ev.Role, ev.TraceID, res.TraceID)
		}
		archived++
	}
	if archived == 0 {
		t.Fatal("turn archived nothing")
	}
	if run.Model == "" || run.Provider == "" || run.CompletedAt == nil {
		t.Fatalf("run missing model/provider/completion: %+v", run)
	}
	eps, err := episodes.List(context.Background(), episodic.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 || eps[0].SourceRunID != res.TraceID {
		t.Fatalf("episode lineage = %+v, want run %s", eps, res.TraceID)
	}
}

func TestAgent_TurnEventsCarryTraceID(t *testing.T) {
	tools := []model.ToolSpec{{Name: "search", Parameters: json.RawMessage(`{}`)}}
	var mu sync.Mutex
	var events []agent.Event
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("hit"), nil, nil, func(c *agent.Config) {
		c.Observer = func(e agent.Event) { mu.Lock(); events = append(events, e); mu.Unlock() }
	})
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find it"})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	kinds := map[agent.EventKind]bool{}
	for _, e := range events {
		kinds[e.Kind] = true
		if e.TraceID != res.TraceID {
			t.Errorf("%s event trace = %q, want the turn's %q", e.Kind, e.TraceID, res.TraceID)
		}
	}
	for _, k := range []agent.EventKind{agent.EventTurnStart, agent.EventToolCall, agent.EventToolResult, agent.EventFinal} {
		if !kinds[k] {
			t.Errorf("no %s event observed (got %v)", k, kinds)
		}
	}
}

func TestAgent_Interject_FoldedAndResumes(t *testing.T) {
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	a, fake, ws, _ := buildAgent(t, model.Profile{}, nil, noop)

	started := make(chan struct{})
	var calls int32
	fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		sawInterjection := false
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "also say hello") {
				sawInterjection = true
			}
		}
		if !sawInterjection {
			t.Errorf("re-plan prompt missing the interjection: %+v", req.Messages)
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}

	type result struct {
		r   *agent.TurnResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the big task"})
		done <- result{r, err}
	}()

	select {
	case <-started:
		a.Interject("also say hello")
	case got := <-done:
		t.Fatalf("Turn returned before the planner ran: r=%+v err=%v", got.r, got.err)
	case <-time.After(5 * time.Second):
		t.Fatal("planner was never called")
	}

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("Turn errored after interjection: %v", got.err)
		}
		if got.r.Response != "done" {
			t.Fatalf("Response = %q, want done (turn should resume + finish)", got.r.Response)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Turn did not complete after interjection")
	}

	found := false
	for _, m := range ws.Messages() {
		if strings.Contains(m.Content, "also say hello") {
			found = true
		}
	}
	if !found {
		t.Fatal("interjection was not folded into the working set")
	}
	if atomic.LoadInt32(&calls) < 2 {
		t.Fatalf("planner called %d times, want ≥2 (cancel + re-plan)", calls)
	}
}

func TestAgent_ContextOverflow_CompactsAndRetries(t *testing.T) {
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	fake := testllm.New()
	var calls int32
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return nil, fmt.Errorf("model: %w", model.ErrContextOverflow)
		}
		return &model.GenerateResponse{Text: "recovered", FinishReason: "stop"}, nil
	}

	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	router := model.NewRouter(reg, slog.New(slog.NewTextHandler(testWriter{t: t}, nil)))
	router.RegisterBackend("vllm", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) {
		return fake, nil
	})

	comp := &fakeCompactor{}
	estore, err := episodic.Open(filepath.Join(t.TempDir(), "ep.db"))
	if err != nil {
		t.Fatalf("episodic.Open: %v", err)
	}
	t.Cleanup(func() { _ = estore.Close() })

	a, err := agent.New(agent.Config{
		AgentID:    "test-agent",
		SessionID:  "test-sess",
		Router:     router,
		Working:    working.New(),
		Archive:    archive.NewWriter(t.TempDir()),
		Episodic:   estore,
		Tools:      agent.NewStaticRegistry(),
		Dispatcher: noop,
		Compactor:  comp,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	r, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"})
	if err != nil {
		t.Fatalf("Turn errored instead of recovering from overflow: %v", err)
	}
	if r.Response != "recovered" {
		t.Fatalf("Response = %q, want recovered (turn should compact-and-retry)", r.Response)
	}
	if got := atomic.LoadInt32(&calls); got < 2 {
		t.Fatalf("planner called %d times, want >=2 (overflow + retry)", got)
	}
	if got := atomic.LoadInt32(&comp.calls); got < 1 {
		t.Fatal("compactor was not invoked on overflow")
	}
}

type fakeCompactor struct{ calls int32 }

func (c *fakeCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	atomic.AddInt32(&c.calls, 1)
	if len(msgs) <= 1 {
		return msgs, false, nil
	}
	return msgs[len(msgs)-1:], true, nil
}

func buildAgent(t *testing.T, profile model.Profile, tools []model.ToolSpec, dispatcher agent.ToolDispatcher) (*agent.Agent, *testllm.Fake, *working.Set, *episodic.Store) {
	return buildAgentFull(t, profile, tools, dispatcher, nil, nil)
}

func buildAgentWithEgress(t *testing.T, profile model.Profile, tools []model.ToolSpec, dispatcher agent.ToolDispatcher, confirm func(context.Context, string, string) bool) (*agent.Agent, *testllm.Fake, *working.Set, *episodic.Store) {
	return buildAgentFull(t, profile, tools, dispatcher, confirm, nil)
}

func buildAgentFull(t *testing.T, profile model.Profile, tools []model.ToolSpec, dispatcher agent.ToolDispatcher, confirm func(context.Context, string, string) bool, runs *runtrace.Store, mutate ...func(*agent.Config)) (*agent.Agent, *testllm.Fake, *working.Set, *episodic.Store) {
	t.Helper()
	fake := testllm.New()

	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	router := model.NewRouter(reg, slog.New(slog.NewTextHandler(testWriter{t: t}, nil)))
	router.RegisterBackend("vllm", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) {
		return fake, nil
	})
	_ = profile

	working := working.New()

	estore, err := episodic.Open(filepath.Join(t.TempDir(), "ep.db"))
	if err != nil {
		t.Fatalf("episodic.Open: %v", err)
	}
	t.Cleanup(func() { _ = estore.Close() })

	arch := archive.NewWriter(t.TempDir())

	registry := agent.NewStaticRegistry()
	for _, tool := range tools {
		registry.Register(tool)
	}

	cfg := agent.Config{
		AgentID:                "test-agent",
		SessionID:              "test-sess",
		Router:                 router,
		Working:                working,
		Archive:                arch,
		Episodic:               estore,
		Runs:                   runs,
		Tools:                  registry,
		Dispatcher:             dispatcher,
		ConfirmSensitiveEgress: confirm,
	}
	for _, m := range mutate {
		m(&cfg)
	}
	a, err := agent.New(cfg)
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	return a, fake, working, estore
}

type noopCompactor struct{}

func (noopCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return msgs, false, nil
}

func TestAgent_TurnErrorWithCompactorDoesNotPanic(t *testing.T) {
	genErr := errors.New("simulated planner generate failure")
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return nil, genErr
	}
	fake.GenerateStreamFn = func(context.Context, model.GenerateRequest) (<-chan model.StreamChunk, error) {
		return nil, genErr
	}

	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	router := model.NewRouter(reg, slog.New(slog.NewTextHandler(testWriter{t: t}, nil)))
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) {
		return fake, nil
	})

	estore, err := episodic.Open(filepath.Join(t.TempDir(), "ep.db"))
	if err != nil {
		t.Fatalf("episodic.Open: %v", err)
	}
	t.Cleanup(func() { _ = estore.Close() })

	a, err := agent.New(agent.Config{
		AgentID:    "test-agent",
		SessionID:  "test-sess",
		Router:     router,
		Working:    working.New(),
		Archive:    archive.NewWriter(t.TempDir()),
		Episodic:   estore,
		Tools:      agent.NewStaticRegistry(),
		Dispatcher: dispatchOK(""),
		Compactor:  noopCompactor{},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	res, turnErr := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do one thing"})
	if turnErr == nil {
		t.Fatal("expected the planner-generate error to surface as the turn error")
	}
	if res != nil {
		t.Fatalf("an error turn must return a nil result, got %+v", res)
	}
}

func buildStreamingAgent(t *testing.T, fake *testllm.Fake, obs func(agent.Event), tools []model.ToolSpec, dispatcher agent.ToolDispatcher) *agent.Agent {
	t.Helper()
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	router := model.NewRouter(reg, slog.New(slog.NewTextHandler(testWriter{t: t}, nil)))
	router.RegisterBackend("vllm", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) {
		return fake, nil
	})
	estore, err := episodic.Open(filepath.Join(t.TempDir(), "ep.db"))
	if err != nil {
		t.Fatalf("episodic.Open: %v", err)
	}
	t.Cleanup(func() { _ = estore.Close() })
	registry := agent.NewStaticRegistry()
	for _, tool := range tools {
		registry.Register(tool)
	}
	a, err := agent.New(agent.Config{
		AgentID: "test-agent", SessionID: "test-sess", Router: router,
		Working: working.New(), Archive: archive.NewWriter(t.TempDir()),
		Episodic: estore, Tools: registry, Dispatcher: dispatcher,
		Stream: true, Observer: obs,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	return a
}

func TestAgent_Turn_StreamingEmitsTokens(t *testing.T) {
	fake := testllm.New()
	fake.GenerateStreamFn = func(_ context.Context, _ model.GenerateRequest) (<-chan model.StreamChunk, error) {
		ch := make(chan model.StreamChunk, 4)
		ch <- model.StreamChunk{Delta: "Hello"}
		ch <- model.StreamChunk{Delta: " world"}
		ch <- model.StreamChunk{Delta: "!", FinishReason: "stop"}
		close(ch)
		return ch, nil
	}
	var mu sync.Mutex
	var tokens []string
	kinds := map[agent.EventKind]int{}
	obs := func(e agent.Event) {
		mu.Lock()
		defer mu.Unlock()
		kinds[e.Kind]++
		if e.Kind == agent.EventToken {
			tokens = append(tokens, e.Text)
		}
	}
	noTools := agent.DispatcherFunc(func(_ context.Context, _ model.ToolCall) (string, bool, error) { return "", false, nil })
	a := buildStreamingAgent(t, fake, obs, nil, noTools)
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Response != "Hello world!" {
		t.Fatalf("response = %q, want %q", res.Response, "Hello world!")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(tokens, "|") != "Hello| world|!" {
		t.Errorf("tokens = %v, want [Hello, ' world', !]", tokens)
	}
	for _, k := range []agent.EventKind{agent.EventTurnStart, agent.EventMemory, agent.EventToken, agent.EventFinal} {
		if kinds[k] == 0 {
			t.Errorf("missing event kind %q", k)
		}
	}
	if len(fake.Streamed) == 0 || len(fake.Generated) != 0 {
		t.Errorf("expected streaming path (Streamed=%d Generated=%d)", len(fake.Streamed), len(fake.Generated))
	}
}

func TestAgent_Turn_StreamingHandlesToolCall(t *testing.T) {
	addTool := model.ToolSpec{Name: "echo", Description: "echo", Parameters: json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]}`)}
	call := 0
	fake := testllm.New()
	fake.GenerateStreamFn = func(_ context.Context, _ model.GenerateRequest) (<-chan model.StreamChunk, error) {
		call++
		ch := make(chan model.StreamChunk, 2)
		if call == 1 {
			ch <- model.StreamChunk{ToolCallDelta: &model.ToolCall{Name: "echo", Arguments: json.RawMessage(`{"x":"hi"}`)}, FinishReason: "tool_calls"}
		} else {
			ch <- model.StreamChunk{Delta: "done", FinishReason: "stop"}
		}
		close(ch)
		return ch, nil
	}
	disp := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
		return "echoed:" + string(c.Arguments), false, nil
	})
	var mu sync.Mutex
	kinds := map[agent.EventKind]int{}
	var toolName, toolResult string
	obs := func(e agent.Event) {
		mu.Lock()
		defer mu.Unlock()
		kinds[e.Kind]++
		if e.Kind == agent.EventToolCall {
			toolName = e.Tool
		}
		if e.Kind == agent.EventToolResult {
			toolResult = e.Result
		}
	}
	a := buildStreamingAgent(t, fake, obs, []model.ToolSpec{addTool}, disp)
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "echo hi"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Response != "done" {
		t.Fatalf("response = %q, want done", res.Response)
	}
	mu.Lock()
	defer mu.Unlock()
	if toolName != "echo" || !strings.Contains(toolResult, "echoed:") {
		t.Errorf("tool events wrong: name=%q result=%q", toolName, toolResult)
	}
	if kinds[agent.EventToolCall] == 0 || kinds[agent.EventToolResult] == 0 {
		t.Errorf("missing tool events: %v", kinds)
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Logf("%s", strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func TestAgent_NewRequiresFields(t *testing.T) {
	cases := map[string]agent.Config{
		"missing AgentID":    {},
		"missing Router":     {AgentID: "a"},
		"missing Working":    {AgentID: "a", Router: &model.Router{}},
		"missing Tools":      {AgentID: "a", Router: &model.Router{}, Working: working.New()},
		"missing Dispatcher": {AgentID: "a", Router: &model.Router{}, Working: working.New(), Tools: agent.NewStaticRegistry()},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := agent.New(cfg); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestAgent_NewFillsDefaults(t *testing.T) {
	reg, _ := model.NewRegistry("")
	router := model.NewRouter(reg, nil)
	disp := agent.DispatcherFunc(func(_ context.Context, _ model.ToolCall) (string, bool, error) {
		return "", false, nil
	})
	a, err := agent.New(agent.Config{
		AgentID: "a", Router: router, Working: working.New(),
		Tools: agent.NewStaticRegistry(), Dispatcher: disp,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if a == nil {
		t.Fatal("nil agent")
	}
}

func TestAgent_TurnRequiresUserQuery(t *testing.T) {
	a, _, _, _ := buildAgent(t, model.Profile{}, nil, dispatchOK("ok"))
	_, err := a.Turn(context.Background(), agent.TurnRequest{})
	if err == nil {
		t.Fatal("expected error on empty UserQuery")
	}
}

func TestAgent_RouteHookIsAsyncAndLateTagsReachEpisode(t *testing.T) {
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "unchanged answer", FinishReason: "stop"}, nil
	}
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) {
		return fake, nil
	})
	estore, err := episodic.Open(filepath.Join(t.TempDir(), "ep.db"))
	if err != nil {
		t.Fatalf("episodic.Open: %v", err)
	}
	t.Cleanup(func() { _ = estore.Close() })

	started := make(chan agent.RouteRequest, 1)
	release := make(chan struct{})
	events := make(chan agent.Event, 8)
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		return "", false, nil
	})
	a, err := agent.New(agent.Config{
		AgentID: "route-agent", SessionID: "route-session", Router: router,
		Working: working.New(), Episodic: estore, Tools: agent.NewStaticRegistry(), Dispatcher: disp,
		Observer: func(e agent.Event) { events <- e },
		RouteHook: func(_ context.Context, req agent.RouteRequest) agent.RouteObservation {
			started <- req
			<-release
			return agent.RouteObservation{
				Text: "shadow · big · complexity 4",
				Tags: []string{"route:label=big", "route:complexity=4", "route:mode=shadow"},
			}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	type turnResult struct {
		res *agent.TurnResult
		err error
	}
	done := make(chan turnResult, 1)
	go func() {
		res, turnErr := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "typed prompt"})
		done <- turnResult{res: res, err: turnErr}
	}()

	var hookReq agent.RouteRequest
	select {
	case hookReq = <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("route hook was not launched")
	}
	if hookReq.AgentID != "route-agent" || hookReq.SessionID != "route-session" || hookReq.UserQuery != "typed prompt" {
		t.Fatalf("route request = %+v", hookReq)
	}
	var turnTrace string
	select {
	case got := <-done:
		if got.err != nil || got.res == nil || got.res.Response != "unchanged answer" {
			t.Fatalf("Turn while hook blocked: res=%+v err=%v", got.res, got.err)
		}
		turnTrace = got.res.TraceID
	case <-time.After(2 * time.Second):
		t.Fatal("Turn waited for the route hook")
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		eps, recentErr := estore.Recent(context.Background(), "route-agent", 1)
		if recentErr != nil {
			t.Fatalf("Recent: %v", recentErr)
		}
		if len(eps) == 1 && strings.Join(eps[0].Tags, ",") == "route:label=big,route:complexity=4,route:mode=shadow" {
			break
		}
		if time.Now().After(deadline) {
			if len(eps) == 1 {
				t.Fatalf("late route tags = %v", eps[0].Tags)
			}
			t.Fatal("episode was not persisted")
		}
		time.Sleep(10 * time.Millisecond)
	}

	foundRoute := false
	for !foundRoute {
		select {
		case e := <-events:
			if e.Kind == agent.EventRoute {
				foundRoute = e.Text == "shadow · big · complexity 4"
				if e.TraceID != turnTrace {
					t.Errorf("late EventRoute trace = %q, want %q", e.TraceID, turnTrace)
				}
			}
		case <-time.After(2 * time.Second):
			t.Fatal("EventRoute was not emitted")
		}
	}
}

func TestAgent_RouteHookPanicNeverFailsTurn(t *testing.T) {
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "ok", FinishReason: "stop"}, nil
	}
	reg, _ := model.NewRegistry("")
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) { return fake, nil })
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	a, err := agent.New(agent.Config{
		AgentID: "a", Router: router, Working: working.New(), Tools: agent.NewStaticRegistry(), Dispatcher: disp,
		RouteHook: func(context.Context, agent.RouteRequest) agent.RouteObservation { panic("boom") },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hello"})
	if err != nil || res.Response != "ok" {
		t.Fatalf("route panic changed turn: res=%+v err=%v", res, err)
	}
}

func TestAgent_Turn_SingleIterationNoTools(t *testing.T) {
	a, fake, ws, _ := buildAgent(t, model.Profile{}, nil, dispatchOK("unused"))
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "hello back", FinishReason: "stop"}, nil
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Response != "hello back" {
		t.Errorf("Response = %q, want %q", res.Response, "hello back")
	}
	if res.Iterations != 1 {
		t.Errorf("Iterations = %d, want 1", res.Iterations)
	}
	msgs := ws.Messages()
	if len(msgs) != 2 {
		t.Fatalf("working set len = %d, want 2", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Errorf("working set order wrong: %+v", msgs)
	}
}

func TestAgent_Turn_LoopsWithToolCall(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Description: "search the web", Parameters: json.RawMessage(`{}`)},
	}
	calls := 0
	disp := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
		calls++
		if c.Name != "search" {
			return "", true, errors.New("wrong tool")
		}
		return "result for: " + string(c.Arguments), false, nil
	})
	a, fake, ws, _ := buildAgent(t, model.Profile{}, tools, disp)

	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			return &model.GenerateResponse{
				ToolCalls: []model.ToolCall{{
					ID: "call_1", Name: "search",
					Arguments: json.RawMessage(`{"q":"go"}`),
				}},
				FinishReason: "tool_calls",
			}, nil
		case 2:
			return &model.GenerateResponse{Text: "Go is great.", FinishReason: "stop"}, nil
		default:
			return nil, errors.New("unexpected iteration")
		}
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "tell me about Go"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Iterations != 2 {
		t.Errorf("Iterations = %d, want 2", res.Iterations)
	}
	if calls != 1 {
		t.Errorf("dispatch called %d times, want 1", calls)
	}
	if res.Response != "Go is great." {
		t.Errorf("Response = %q", res.Response)
	}
	if len(res.ToolTrace) != 1 {
		t.Errorf("ToolTrace len = %d, want 1", len(res.ToolTrace))
	}
	msgs := ws.Messages()
	if len(msgs) != 4 {
		t.Fatalf("working set len = %d, want 4: %+v", len(msgs), msgs)
	}
	wantRoles := []string{"user", "assistant", "tool", "assistant"}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Errorf("msg[%d] role = %q, want %q", i, msgs[i].Role, want)
		}
	}
}

func TestAgent_Turn_LoopCeilingForcesSynthesis(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Parameters: json.RawMessage(`{}`)},
	}
	a, fake, _, _ := buildAgent(t, model.Profile{}, tools, dispatchOK("noop"))

	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{
			ToolCalls: []model.ToolCall{{
				ID:        "call",
				Name:      "search",
				Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, len(fake.Generated))),
			}},
			FinishReason: "tool_calls",
		}, nil
	}
	original := fake.GenerateFn
	fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if req.ToolChoice.Mode == "none" {
			return &model.GenerateResponse{Text: "best-effort final answer", FinishReason: "stop"}, nil
		}
		return original(ctx, req)
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "loop forever", LoopCeiling: 5})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if !res.Truncated {
		t.Error("Truncated should be true after ceiling hit")
	}
	if !errors.Is(res.Error, agent.ErrLoopCeilingReached) {
		t.Errorf("Error = %v, want ErrLoopCeilingReached", res.Error)
	}
	if res.Response != "best-effort final answer" {
		t.Errorf("Response = %q, want synthesis output", res.Response)
	}
}

func TestAgent_Turn_ValidationFailureRetriesOnce(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Parameters: json.RawMessage(`{"required":["q"]}`)},
	}
	a, fake, _, _ := buildAgent(t, model.Profile{}, tools, dispatchOK("found it"))

	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			return &model.GenerateResponse{
				ToolCalls: []model.ToolCall{{
					ID: "bad", Name: "search", Arguments: json.RawMessage(`{}`),
				}},
				FinishReason: "tool_calls",
			}, nil
		case 2:
			return &model.GenerateResponse{
				ToolCalls: []model.ToolCall{{
					ID: "good", Name: "search", Arguments: json.RawMessage(`{"q":"go"}`),
				}},
				FinishReason: "tool_calls",
			}, nil
		case 3:
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		return nil, errors.New("unexpected iteration")
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "search for go"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Response != "done" {
		t.Errorf("Response = %q", res.Response)
	}
	if res.Iterations != 3 {
		t.Errorf("Iterations = %d, want 3", res.Iterations)
	}
}

func TestAgent_Turn_BailsOnConsecutiveValidationFailures(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Parameters: json.RawMessage(`{"required":["q"]}`)},
	}
	a, fake, _, _ := buildAgent(t, model.Profile{}, tools, dispatchOK("never"))

	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{
			ToolCalls: []model.ToolCall{{
				ID: "bad", Name: "search", Arguments: json.RawMessage(`{}`),
			}},
			FinishReason: "tool_calls",
		}, nil
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "x"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if !errors.Is(res.Error, agent.ErrTooManyValidationFailures) {
		t.Errorf("Error = %v, want ErrTooManyValidationFailures", res.Error)
	}
}

func TestAgent_Turn_UnknownToolFailsValidation(t *testing.T) {
	tools := []model.ToolSpec{{Name: "search"}}
	a, fake, ws, _ := buildAgent(t, model.Profile{}, tools, dispatchOK("noop"))

	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			return &model.GenerateResponse{
				ToolCalls:    []model.ToolCall{{ID: "x", Name: "unknown", Arguments: json.RawMessage(`{}`)}},
				FinishReason: "tool_calls",
			}, nil
		case 2:
			return &model.GenerateResponse{Text: "ok, moving on", FinishReason: "stop"}, nil
		}
		return nil, errors.New("unexpected iter")
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response != "ok, moving on" {
		t.Errorf("Response = %q", res.Response)
	}
	msgs := ws.Messages()
	hasValidationError := false
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(m.Content, "unknown tool") {
			hasValidationError = true
		}
	}
	if !hasValidationError {
		t.Errorf("working set missing validation error tool message: %+v", msgs)
	}
}

func TestAgent_Turn_PersistsEpisode(t *testing.T) {
	a, fake, _, estore := buildAgent(t, model.Profile{}, nil, dispatchOK("noop"))
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "ok", FinishReason: "stop"}, nil
	}
	_, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "first turn"})
	if err != nil {
		t.Fatal(err)
	}
	n, _ := estore.Count(context.Background(), false)
	if n != 1 {
		t.Errorf("episode count = %d, want 1", n)
	}
}

func TestAgent_Turn_RespectsContextCancellation(t *testing.T) {
	a, fake, _, _ := buildAgent(t, model.Profile{}, []model.ToolSpec{{Name: "search"}}, dispatchOK("noop"))

	ctx, cancel := context.WithCancel(context.Background())
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		cancel()
		return &model.GenerateResponse{
			ToolCalls:    []model.ToolCall{{ID: "x", Name: "search", Arguments: json.RawMessage(`{}`)}},
			FinishReason: "tool_calls",
		}, nil
	}
	res, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "x"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if !errors.Is(res.Error, context.Canceled) {
		t.Errorf("Error = %v, want context.Canceled", res.Error)
	}
}

func TestAgent_Turn_ParallelToolDispatch(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Parameters: json.RawMessage(`{}`)},
	}
	var mu sync.Mutex
	concurrent := 0
	maxConcurrent := 0
	disp := agent.DispatcherFunc(func(_ context.Context, _ model.ToolCall) (string, bool, error) {
		mu.Lock()
		concurrent++
		if concurrent > maxConcurrent {
			maxConcurrent = concurrent
		}
		mu.Unlock()
		mu.Lock()
		concurrent--
		mu.Unlock()
		return "ok", false, nil
	})
	a, fake, _, _ := buildAgent(t, model.Profile{}, tools, disp)
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			calls := make([]model.ToolCall, 5)
			for i := range calls {
				calls[i] = model.ToolCall{ID: "x", Name: "search", Arguments: json.RawMessage(fmt.Sprintf(`{"q":%d}`, i))}
			}
			return &model.GenerateResponse{ToolCalls: calls, FinishReason: "tool_calls"}, nil
		case 2:
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		return nil, errors.New("unexpected iter")
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolTrace) != 5 {
		t.Errorf("ToolTrace len = %d, want 5", len(res.ToolTrace))
	}
}

func TestAgent_Turn_StoresHowAToolCallEnded(t *testing.T) {
	tools := []model.ToolSpec{{Name: "search", Parameters: json.RawMessage(`{"required":["q"]}`)}}
	dispatch := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
		switch c.ID {
		case "refused":
			return "blocked: this wasn't approved", true, nil
		case "broke":
			return "", false, errors.New("no such host")
		}
		return "found it", false, nil
	})
	a, fake, ws, _ := buildAgent(t, model.Profile{}, tools, dispatch)
	calls := []model.ToolCall{
		{ID: "refused", Name: "search", Arguments: json.RawMessage(`{"q":"one"}`)},
		{ID: "fine", Name: "search", Arguments: json.RawMessage(`{"q":"two"}`)},
		{ID: "broke", Name: "search", Arguments: json.RawMessage(`{"q":"three"}`)},
		{ID: "invalid", Name: "search", Arguments: json.RawMessage(`{}`)},
	}
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		if n := len(fake.Generated); n <= len(calls) {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{calls[n-1]}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "search four times"}); err != nil {
		t.Fatalf("Turn: %v", err)
	}
	got := map[string]bool{}
	for _, m := range ws.Messages() {
		if m.Role == "tool" {
			got[m.ToolCallID] = m.ToolError
		}
	}
	want := map[string]bool{"refused": true, "fine": false, "broke": true, "invalid": true}
	for id, failed := range want {
		if stored, ok := got[id]; !ok || stored != failed {
			t.Errorf("call %s: stored as failed = %v (stored at all: %v), want %v", id, stored, ok, failed)
		}
	}
}

func dispatchOK(s string) agent.ToolDispatcher {
	return agent.DispatcherFunc(func(_ context.Context, _ model.ToolCall) (string, bool, error) {
		return s, false, nil
	})
}

func TestStaticRegistry_RegisterAndGet(t *testing.T) {
	r := agent.NewStaticRegistry()
	r.Register(model.ToolSpec{Name: "a", Description: "tool a"})
	r.Register(model.ToolSpec{Name: "b", Description: "tool b"})

	a, ok := r.Get("a")
	if !ok || a.Name != "a" {
		t.Errorf("Get(a) = %+v ok=%v", a, ok)
	}
	if _, ok := r.Get("nope"); ok {
		t.Error("Get(nope) should miss")
	}
	if len(r.All()) != 2 {
		t.Errorf("All() len = %d, want 2", len(r.All()))
	}
}

func TestStaticRegistry_RegisterReplaces(t *testing.T) {
	r := agent.NewStaticRegistry()
	r.Register(model.ToolSpec{Name: "x", Description: "v1"})
	r.Register(model.ToolSpec{Name: "x", Description: "v2"})
	got, _ := r.Get("x")
	if got.Description != "v2" {
		t.Errorf("Description = %q, want v2", got.Description)
	}
	if len(r.All()) != 1 {
		t.Errorf("All() len = %d, want 1 (replace, not duplicate)", len(r.All()))
	}
}

func TestStaticRegistry_SearchReturnsK(t *testing.T) {
	r := agent.NewStaticRegistry()
	for _, name := range []string{"a", "b", "c", "d"} {
		r.Register(model.ToolSpec{Name: name})
	}
	got, err := r.Search(context.Background(), nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("Search(2) len = %d, want 2", len(got))
	}
}

func TestAgent_RetriesTransientStreamDrop(t *testing.T) {
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	fake := testllm.New()

	var calls atomic.Int32
	fake.GenerateStreamFn = func(_ context.Context, _ model.GenerateRequest) (<-chan model.StreamChunk, error) {
		n := calls.Add(1)
		ch := make(chan model.StreamChunk, 2)
		if n == 1 {
			ch <- model.StreamChunk{Error: fmt.Errorf("%w: stream read: http2: server sent GOAWAY and no streams", model.ErrInternal)}
			close(ch)
			return ch, nil
		}
		ch <- model.StreamChunk{Delta: "recovered answer", FinishReason: "stop"}
		close(ch)
		return ch, nil
	}
	a := buildStreamingAgent(t, fake, func(agent.Event) {}, nil, noop)

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"})
	if err != nil {
		t.Fatalf("Turn errored despite a retryable stream drop: %v", err)
	}
	if got := calls.Load(); got < 2 {
		t.Errorf("expected a retry (>=2 planner calls), got %d", got)
	}
	if !strings.Contains(res.Response, "recovered answer") {
		t.Errorf("expected the retried response, got %q", res.Response)
	}
}

func TestAgent_DoesNotRetryNonTransientError(t *testing.T) {
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	fake := testllm.New()

	var calls atomic.Int32
	fake.GenerateStreamFn = func(_ context.Context, _ model.GenerateRequest) (<-chan model.StreamChunk, error) {
		calls.Add(1)
		ch := make(chan model.StreamChunk, 1)
		ch <- model.StreamChunk{Error: fmt.Errorf("%w: bad tool schema", model.ErrInvalidRequest)}
		close(ch)
		return ch, nil
	}
	a := buildStreamingAgent(t, fake, func(agent.Event) {}, nil, noop)

	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err == nil {
		t.Fatal("expected the turn to fail on a non-transient error")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("non-transient error must not be retried; got %d planner calls", got)
	}
}

func TestAgent_StopsRetryOnCancel(t *testing.T) {
	noop := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	fake := testllm.New()

	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	fake.GenerateStreamFn = func(_ context.Context, _ model.GenerateRequest) (<-chan model.StreamChunk, error) {
		calls.Add(1)
		cancel()
		ch := make(chan model.StreamChunk, 1)
		ch <- model.StreamChunk{Error: fmt.Errorf("%w: stream read: http2: server sent GOAWAY", model.ErrInternal)}
		close(ch)
		return ch, nil
	}
	a := buildStreamingAgent(t, fake, func(agent.Event) {}, nil, noop)

	if _, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "hi"}); err != nil {
		_ = err
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("a cancelled context must not be retried; got %d planner calls", got)
	}
}

func TestAgent_LoopCeilingOverride(t *testing.T) {
	tool := model.ToolSpec{Name: "noop", Description: "no-op", Parameters: json.RawMessage(`{"type":"object"}`)}
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "ok", false, nil })

	run := func(ceiling int) int32 {
		fake := testllm.New()
		var planN atomic.Int32
		fake.GenerateStreamFn = func(_ context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
			ch := make(chan model.StreamChunk, 1)
			if len(req.Tools) > 0 {
				n := planN.Add(1)
				ch <- model.StreamChunk{ToolCallDelta: &model.ToolCall{ID: "1", Name: "noop", Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n))}, FinishReason: "tool_calls"}
			} else {
				ch <- model.StreamChunk{Delta: "final", FinishReason: "stop"}
			}
			close(ch)
			return ch, nil
		}
		var toolCalls atomic.Int32
		obs := func(e agent.Event) {
			if e.Kind == agent.EventToolCall {
				toolCalls.Add(1)
			}
		}
		a := buildStreamingAgent(t, fake, obs, []model.ToolSpec{tool}, disp)
		_, _ = a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: ceiling})
		return toolCalls.Load()
	}

	if got := run(2); got != 2 {
		t.Errorf("LoopCeiling=2 ran %d tool-call iterations, want 2", got)
	}
	if got := run(5); got != 5 {
		t.Errorf("LoopCeiling=5 ran %d tool-call iterations, want 5", got)
	}
}

func TestAgent_NoCeilingByDefault(t *testing.T) {
	tools := []model.ToolSpec{{Name: "search", Parameters: json.RawMessage(`{}`)}}
	a, fake, _, _ := buildAgent(t, model.Profile{}, tools, dispatchOK("noop"))
	const steps = 250
	calls := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls++; calls > steps {
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		return &model.GenerateResponse{
			ToolCalls:    []model.ToolCall{{ID: "call", Name: "search", Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, calls))}},
			FinishReason: "tool_calls",
		}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if got := len(res.ToolTrace); got != steps {
		t.Errorf("ran %d tool calls, want all %d", got, steps)
	}
	if res.Error != nil || res.Truncated || res.Response != "done" {
		t.Errorf("turn ended early: error=%v truncated=%v response=%q", res.Error, res.Truncated, res.Response)
	}
}

func TestAgent_Turn_OwnCallIDsForAdapterNumberedCalls(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "search", Description: "search the web", Parameters: json.RawMessage(`{}`)},
		{Name: "recall", Description: "read an archived result", Parameters: json.RawMessage(`{}`), Gate: "recall"},
	}
	big := strings.Repeat("r", 20_000)
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return big, false, nil })
	a, fake, ws, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) {
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.Capabilities = map[string]any{"recall": true}
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	ids := []string{"call_0", "call_0", "toolu_01AbC"}
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if n := len(fake.Generated); n <= len(ids) {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{
				ID: ids[n-1], Name: "search", Arguments: json.RawMessage(fmt.Sprintf(`{"q":%d}`, n)),
			}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"}); err != nil {
		t.Fatal(err)
	}
	var asked, answered []string
	notes := map[string]string{}
	for _, m := range ws.Messages() {
		for _, c := range m.ToolCalls {
			asked = append(asked, c.ID)
		}
		if m.Role == "tool" {
			answered = append(answered, m.ToolCallID)
			notes[m.ToolCallID] = m.Content[len(m.Content)-120:]
		}
	}
	if len(asked) != 3 || asked[0] == asked[1] || !strings.HasPrefix(asked[0], "call_") || asked[0] == "call_0" {
		t.Fatalf("assistant call ids = %q, want two distinct minted ids and the provider's", asked)
	}
	if asked[2] != "toolu_01AbC" {
		t.Fatalf("provider id rewritten to %q", asked[2])
	}
	if strings.Join(answered, ",") != strings.Join(asked, ",") {
		t.Fatalf("tool results answer %q, calls are %q", answered, asked)
	}
	if want := fmt.Sprintf(`recall(call_id=%q, offset=16384).]`, asked[1]); !strings.HasSuffix(notes[asked[1]], want) {
		t.Fatalf("cut note = %q, want it to end %q", notes[asked[1]], want)
	}
}

func TestAgent_Turn_ToolSearchThenCall(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		t.Run(fmt.Sprintf("hosted=%v", hosted), func(t *testing.T) {
			var tools []model.ToolSpec
			for i := range 7 {
				tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Description: "Does a filler thing.", Parameters: json.RawMessage(`{}`)})
			}
			tools = append(tools, model.ToolSpec{Name: "weather_now", Description: "Current weather for a city.",
				Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`)})
			var ran []string
			disp := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
				ran = append(ran, c.Name)
				return "sunny", false, nil
			})
			on := true
			a, fake, ws, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) {
				c.LazyTools = &on
				p, err := c.Router.ForRole(model.RolePlanner)
				if err != nil {
					t.Fatal(err)
				}
				p.SupportsGrammar = !hosted
				if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
					t.Fatal(err)
				}
			})
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				switch len(fake.Generated) {
				case 1:
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "s1", Name: "tool_search", Arguments: json.RawMessage(`{"query":"weather in a city"}`)}}, FinishReason: "tool_calls"}, nil
				case 2:
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "w1", Name: "weather_now", Arguments: json.RawMessage(`{"city":"Paris"}`)}}, FinishReason: "tool_calls"}, nil
				}
				return &model.GenerateResponse{Text: "sunny in Paris", FinishReason: "stop"}, nil
			}
			for range 2 {
				if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "weather in Paris?"}); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Join(ran, ",") != "weather_now" {
				t.Fatalf("dispatched %q, want the found tool once", ran)
			}
			if len(fake.Generated) != 4 {
				t.Fatalf("%d model calls, want 3 in the first turn and 1 in the second", len(fake.Generated))
			}
			names := func(i int) string {
				var out []string
				for _, s := range fake.Generated[i].Tools {
					out = append(out, s.Name)
				}
				return strings.Join(out, ",")
			}
			if first := names(0); !strings.Contains(first, "tool_search") || strings.Contains(first, "weather_now") {
				t.Fatalf("first step's tools = %s, want tool_search and not weather_now", first)
			}
			grew := strings.Contains(names(1), "weather_now")
			if grew != hosted {
				t.Fatalf("after the search the tools are %s; want weather_now there only on a hosted profile", names(1))
			}
			if !hosted && (names(1) != names(0) || names(2) != names(0)) {
				t.Fatalf("vLLM tools changed mid-turn: %s / %s / %s", names(0), names(1), names(2))
			}
			if !strings.Contains(names(3), "weather_now") {
				t.Fatalf("next turn's tools = %s, want the loaded tool to have joined", names(3))
			}
			catalog := func(i int) string {
				for _, m := range fake.Generated[i].Messages {
					if m.Role == "system" {
						c, _, _ := strings.Cut(m.Content, "## Available Tools")
						return c
					}
				}
				return ""
			}
			if !strings.Contains(catalog(0), "- weather_now: Current weather for a city.") || catalog(0) != catalog(2) || catalog(0) != catalog(3) {
				t.Fatalf("the catalog should list every tool and not change:\n---0\n%s\n---2\n%s", catalog(0), catalog(2))
			}
			var searched string
			for _, m := range ws.Messages() {
				if m.Role == "tool" && m.ToolCallID == "s1" {
					searched = m.Content
				}
			}
			if hasSchema := strings.Contains(searched, `"city"`); hasSchema == hosted {
				t.Fatalf("search result (schema expected: %v):\n%s", !hosted, searched)
			}
		})
	}
}

func TestAgent_Turn_VLLMReloadKeepsSchema(t *testing.T) {
	var tools []model.ToolSpec
	for i := range 7 {
		tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Description: "Does a filler thing.", Parameters: json.RawMessage(`{}`)})
	}
	tools = append(tools, model.ToolSpec{Name: "weather_now", Description: "Current weather for a city.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`)})
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "sunny", false, nil })
	on := true
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) {
		c.LazyTools = &on
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.SupportsGrammar = true
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	steps := []model.ToolCall{
		{ID: "s1", Name: "tool_search", Arguments: json.RawMessage(`{"query":"weather in a city"}`)},
		{ID: "s2", Name: "tool_search", Arguments: json.RawMessage(`{"query":"weather in a city"}`)},
		{ID: "l1", Name: "load_tool", Arguments: json.RawMessage(`{"name":"weather_now"}`)},
	}
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if n := len(fake.Generated); n <= len(steps) {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{steps[n-1]}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "weather in Paris?"}); err != nil {
		t.Fatal(err)
	}
	last := fake.Generated[len(fake.Generated)-1].Messages
	for _, id := range []string{"s2", "l1"} {
		var got string
		for _, m := range last {
			if m.Role == "tool" && m.ToolCallID == id {
				got = m.Content
			}
		}
		if !strings.Contains(got, `"city"`) || strings.Contains(got, "weather_now: Current weather for a city. (already") || strings.Contains(got, "already loaded") {
			t.Errorf("result of %s should carry weather_now's schema again, got %q", id, got)
		}
	}
}

func TestAgent_Turn_TrimmedVLLMReachesUnrankedTool(t *testing.T) {
	var tools []model.ToolSpec
	for i := range 7 {
		tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Description: "Does a filler thing.", Parameters: json.RawMessage(`{}`)})
	}
	tools = append(tools, model.ToolSpec{Name: "weather_now", Description: "Current weather for a city.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`)})
	var ran []string
	disp := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
		ran = append(ran, c.Name)
		return "sunny", false, nil
	})
	var surface []string
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) {
		c.Observer = func(e agent.Event) {
			if e.Kind == agent.EventToolCatalog {
				surface = append(surface, e.Text)
			}
		}
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.Backend, p.ProviderKind, p.SupportsGrammar, p.MaxToolsPerCall, p.LazyToolsAbove = "vllm", "vllm", true, 3, 0
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		switch len(fake.Generated) {
		case 1:
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "l1", Name: "load_tool", Arguments: json.RawMessage(`{"name":"weather_now"}`)}}, FinishReason: "tool_calls"}, nil
		case 2:
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "w1", Name: "weather_now", Arguments: json.RawMessage(`{"city":"Paris"}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "sunny", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "weather in Paris?"}); err != nil {
		t.Fatal(err)
	}
	const want = "load_tool,tool_search,filler_0,filler_1,filler_2"
	for i, req := range fake.Generated {
		var names []string
		for _, s := range req.Tools {
			names = append(names, s.Name)
		}
		if got := strings.Join(names, ","); got != want {
			t.Fatalf("step %d tools = %s, want %s", i+1, got, want)
		}
	}
	var system string
	for _, m := range fake.Generated[0].Messages {
		if m.Role == "system" {
			system = m.Content
		}
	}
	if !strings.Contains(system, "## Tool catalog") || !strings.Contains(system, "- weather_now: Current weather for a city.") {
		t.Fatalf("system prompt has no catalog naming the unranked tool:\n%s", system)
	}
	if strings.Join(ran, ",") != "weather_now" {
		t.Fatalf("dispatched %q, want weather_now", ran)
	}
	if len(surface) != 1 || !strings.HasSuffix(surface[0], "; offered: "+strings.ReplaceAll(want, ",", ", ")) {
		t.Fatalf("tool surface events = %q, want one naming the offered tools", surface)
	}
}

func TestAgent_Turn_ExplicitNeverKeepsTrimmedList(t *testing.T) {
	off := false
	for _, c := range []struct {
		name      string
		lazyTools *bool
		above     int
		wantReach bool
	}{
		{"lazy_tools false", &off, 0, false},
		{"lazy_tools_above negative", nil, -1, false},
		{"nothing set", nil, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var tools []model.ToolSpec
			for i := range 8 {
				tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Parameters: json.RawMessage(`{}`)})
			}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				return "", false, nil
			}), nil, nil, func(cfg *agent.Config) {
				cfg.LazyTools = c.lazyTools
				p, err := cfg.Router.ForRole(model.RolePlanner)
				if err != nil {
					t.Fatal(err)
				}
				p.Backend, p.ProviderKind, p.SupportsGrammar, p.MaxToolsPerCall, p.LazyToolsAbove = "vllm", "vllm", true, 3, c.above
				if err := cfg.Router.SetProfiles([]model.Profile{p}); err != nil {
					t.Fatal(err)
				}
			})
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: "ok", FinishReason: "stop"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, s := range fake.Generated[0].Tools {
				names = append(names, s.Name)
			}
			want := "filler_0,filler_1,filler_2"
			if c.wantReach {
				want = "load_tool,tool_search," + want
			}
			if got := strings.Join(names, ","); got != want {
				t.Fatalf("tools = %s, want %s", got, want)
			}
		})
	}
}

func TestAgent_Turn_OfferedNamesMatchTheRequest(t *testing.T) {
	var tools []model.ToolSpec
	for i := range 7 {
		tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Parameters: json.RawMessage(`{}`)})
	}
	tools = append(tools, model.ToolSpec{Name: agent.SkillReadTool, Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)})
	var offered string
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		return "", false, nil
	}), nil, nil, func(cfg *agent.Config) {
		cfg.Skills = fakeSkills{{Name: "long-one", Description: "A long skill.", Recipe: strings.Repeat("step. ", 200)}}
		cfg.Observer = func(e agent.Event) {
			if e.Kind == agent.EventToolCatalog {
				_, offered, _ = strings.Cut(e.Text, "; offered: ")
			}
		}
	})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "ok", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range fake.Generated[0].Tools {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ", "); got != offered || !strings.Contains(got, agent.SkillReadTool) {
		t.Fatalf("logged offered = %q, request carried %q", offered, got)
	}
}

func TestAgent_Turn_SelfHostedSwitchesAbove40(t *testing.T) {
	for _, c := range []struct {
		name     string
		tools    int
		above    int
		wantLazy bool
	}{
		{"41 tools, nothing set", 41, 0, true},
		{"41 tools, lazy_tools_above -1", 41, -1, false},
		{"40 tools, nothing set", 40, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var tools []model.ToolSpec
			for i := range c.tools {
				tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("tool_%02d", i), Description: "Does a thing.", Parameters: json.RawMessage(`{}`)})
			}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				return "", false, nil
			}), nil, nil, func(cfg *agent.Config) {
				p, err := cfg.Router.ForRole(model.RolePlanner)
				if err != nil {
					t.Fatal(err)
				}
				p.Backend, p.ProviderKind, p.SupportsGrammar, p.MaxToolsPerCall, p.LazyToolsAbove = "vllm", "vllm", true, 0, c.above
				if err := cfg.Router.SetProfiles([]model.Profile{p}); err != nil {
					t.Fatal(err)
				}
			})
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: "ok", FinishReason: "stop"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err != nil {
				t.Fatal(err)
			}
			req := fake.Generated[0]
			meta := slices.ContainsFunc(req.Tools, func(s model.ToolSpec) bool { return s.Name == "tool_search" })
			catalog := slices.ContainsFunc(req.Messages, func(m model.Message) bool {
				return m.Role == "system" && strings.Contains(m.Content, "## Tool catalog")
			})
			if meta != c.wantLazy || catalog != c.wantLazy {
				t.Fatalf("tool_search offered %v, catalog %v; want both %v", meta, catalog, c.wantLazy)
			}
		})
	}
}
