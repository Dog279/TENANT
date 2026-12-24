package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func sessionFiles(t *testing.T, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(archive.ArchiveDir(dir), "*", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func archivedEvents(t *testing.T, dir, session string) []archive.Event {
	t.Helper()
	var out []archive.Event
	for ev, err := range archive.NewReader(dir).Stream(archive.Filter{SessionID: session}) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func ask(t *testing.T, a *agent.Agent, query string) {
	t.Helper()
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: query}); err != nil {
		t.Fatal(err)
	}
}

func checkSessionFile(t *testing.T, dir, session, own, other string) {
	t.Helper()
	events := archivedEvents(t, dir, session)
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), own) || strings.Contains(string(raw), other) {
		t.Errorf("the file of %s must hold %q and not %q:\n%s", session, own, other, raw)
	}
	for _, ev := range events {
		if ev.SessionID != session {
			t.Errorf("a %s event in the file of %s carries session %q", ev.Role, session, ev.SessionID)
		}
	}
}

func TestClear_StartsANewSessionEverywhere(t *testing.T) {
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	var dispatched []string
	note := agent.DispatcherFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		dispatched = append(dispatched, agent.Conversation(ctx))
		return "noted", false, nil
	})
	dir := t.TempDir()
	tools := []model.ToolSpec{{Name: "note", Parameters: json.RawMessage(`{}`)}}
	a, fake, _, episodes := buildAgentFull(t, model.Profile{}, tools, note, nil, runs, func(c *agent.Config) { c.Archive = archive.NewWriter(dir) })
	calls := 0
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		if calls%2 == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: fmt.Sprintf("c%d", calls), Name: "note", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}

	first := a.SessionID()
	ask(t, a, "tell me about apples")
	if _, cleared := a.ClearContext(); !cleared {
		t.Fatal("not cleared")
	}
	second := a.SessionID()
	ask(t, a, "tell me about bridges")

	if first != "test-sess" || second == first || !strings.HasPrefix(second, "sess_") || a.SessionID() != second {
		t.Fatalf("sessions = %q, then %q, now %q", first, second, a.SessionID())
	}
	var names []string
	for _, p := range sessionFiles(t, dir) {
		names = append(names, filepath.Base(p))
	}
	want := []string{archive.SessionFileName(first), archive.SessionFileName(second)}
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("archive files = %v, want %v", names, want)
	}
	checkSessionFile(t, dir, first, "apples", "bridges")
	checkSessionFile(t, dir, second, "bridges", "apples")

	order := []string{first, second}
	if !slices.Equal(dispatched, order) {
		t.Errorf("the tool saw sessions %v, want %v", dispatched, order)
	}
	eps, err := episodes.List(context.Background(), episodic.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 || eps[0].SessionID != first || eps[1].SessionID != second {
		t.Fatalf("episodes = %+v, want one of %s, then one of %s", eps, first, second)
	}
	for i, ep := range eps {
		run, err := runs.Get(context.Background(), ep.SourceRunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.SessionID != order[i] {
			t.Errorf("run %d carries session %q, want %q", i, run.SessionID, order[i])
		}
	}

	box, added := &agent.Inbox{}, false
	fake.GenerateFn = func(ctx context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		if !added {
			added = box.Add("also mention rivers")
			if err := awaitCancel(ctx); err != nil {
				return nil, err
			}
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "more on bridges", Inbox: box}); err != nil {
		t.Fatal(err)
	}
	checkSessionFile(t, dir, first, "apples", "rivers")
	checkSessionFile(t, dir, second, "also mention rivers", "apples")
}

func TestClear_CompactionReadsOnlyTheNewSession(t *testing.T) {
	const secret = "ALPHA-7731"
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, func(c *agent.Config) {
		c.Episodic = nil
		c.Compactor = &compress.Compressor{Router: c.Router, TailTokens: 1, MinMessages: 1}
	})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "noted", FinishReason: "stop"}, nil
	}
	ask(t, a, "the launch code is "+secret)
	if _, cleared := a.ClearContext(); !cleared {
		t.Fatal("not cleared")
	}
	fake.Reset()
	for i := range 5 {
		ask(t, a, fmt.Sprintf("short question %d", i))
	}
	before, after, _, busy, err := a.CompactNow(context.Background())
	if busy || err != nil || after >= before {
		t.Fatalf("compaction: %d to %d messages, busy %v, %v", before, after, busy, err)
	}
	for _, req := range fake.Generated {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, secret) {
				t.Errorf("a request after the clear carries the cleared conversation: %s", m.Content)
			}
		}
	}
	summaries := 0
	for _, m := range w.Messages() {
		if strings.Contains(m.Content, secret) {
			t.Errorf("a working message carries the cleared conversation: %s", m.Content)
		}
		if m.Kind != compress.KindCompactionSummary {
			continue
		}
		summaries++
		if m.Meta["source_session"] != a.SessionID() || m.Meta["source_origin"] != "archive" {
			t.Errorf("summary meta = %v, want session %s read from the archive", m.Meta, a.SessionID())
		}
	}
	if summaries != 1 {
		t.Errorf("%d summaries, want 1", summaries)
	}
}

func TestSessionIDs_NeverRepeat(t *testing.T) {
	dir := t.TempDir()
	fresh := func(c *agent.Config) { c.SessionID, c.Archive = "", archive.NewWriter(dir) }
	a, _, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, fresh)
	b, _, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, fresh)
	shape := regexp.MustCompile(`^sess_[a-z2-7]{16}$`)
	seen := map[string]bool{a.SessionID(): true, b.SessionID(): true}
	for range 2000 {
		if _, cleared := a.ClearContext(); !cleared {
			t.Fatal("not cleared")
		}
		seen[a.SessionID()] = true
	}
	if len(seen) != 2002 {
		t.Errorf("%d distinct ids, want 2002", len(seen))
	}
	for id := range seen {
		if !shape.MatchString(id) {
			t.Fatalf("id %q does not match %s", id, shape)
		}
	}
	if files := sessionFiles(t, dir); len(files) != 0 {
		t.Errorf("clearing with nothing said wrote %v", files)
	}
}

func TestArchive_EveryEventCarriesTheAgentsOrigin(t *testing.T) {
	for _, origin := range []string{archive.OriginRelay, ""} {
		t.Run("origin "+origin, func(t *testing.T) {
			dir := t.TempDir()
			tools := []model.ToolSpec{{Name: "note", Parameters: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)}}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("noted"), nil, nil, func(c *agent.Config) {
				c.Archive, c.Origin = archive.NewWriter(dir), origin
			})
			calls := 0
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				calls++
				switch calls {
				case 1:
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "good", Name: "note", Arguments: json.RawMessage(`{"text":"x"}`)}}, FinishReason: "tool_calls"}, nil
				case 2:
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "bad", Name: "note", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
				case 3:
					a.Interject("also say hello")
				}
				return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
			}
			ask(t, a, "take a note")

			events := archivedEvents(t, dir, a.SessionID())
			saw := map[string]bool{}
			for _, ev := range events {
				if ev.Origin != origin {
					t.Errorf("a %s event carries origin %q, want %q", ev.Role, ev.Origin, origin)
				}
				saw[ev.Role+":"+ev.Content] = true
				if ev.ToolResult != nil {
					saw[fmt.Sprintf("%s error=%v", ev.ToolResult.CallID, ev.ToolResult.IsError)] = true
				}
			}
			for _, want := range []string{"user:take a note", "user:also say hello", "good error=false", "bad error=true", "assistant:done"} {
				if !saw[want] {
					t.Errorf("no %q event among %d; the test does not cover it", want, len(events))
				}
			}
		})
	}
}

func TestSessionID_IsReadThroughTheAccessor(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	accessor := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			if fn != nil && fn.Recv == nil && fn.Name.Name == "New" {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "SessionID" || !isConfig(sel.X) {
					return true
				}
				if fn != nil && fn.Recv != nil && fn.Name.Name == "SessionID" {
					accessor++
					return true
				}
				t.Errorf("%s: reads cfg.SessionID, which a clear leaves behind; call SessionID()", fset.Position(sel.Pos()))
				return true
			})
		}
	}
	if accessor != 1 {
		t.Fatalf("found %d reads in the accessor, want 1; the scan is looking in the wrong place", accessor)
	}
}

func isConfig(expr ast.Expr) bool {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name == "cfg"
	case *ast.SelectorExpr:
		return x.Sel.Name == "cfg"
	}
	return false
}
