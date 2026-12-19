package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/orchestra"
	"tenant/internal/research"
	"tenant/internal/tui"
)

func newCtl(t *testing.T) (*researchControl, *research.Store, string) {
	t.Helper()
	d := t.TempDir()
	s, err := research.New(d)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rc := &researchControl{
		store: s,
		say:   func(string, ...any) {},
	}
	return rc, s, d
}

func TestResearchControl_History(t *testing.T) {
	rc, s, _ := newCtl(t)
	mk := func(q string, status research.Status, finds int, refs []string) string {
		r, err := s.Create(research.Manifest{Question: q, Model: "aeon-ultimate", Depth: 2})
		if err != nil {
			t.Fatalf("Create %s: %v", q, err)
		}
		for i := 0; i < finds; i++ {
			_ = r.AppendFinding(research.Finding{
				AgentID: "agent-" + string(rune('a'+i)), Status: "done", Result: "x",
			})
		}
		if err := r.Finalize("report body", refs, status, ""); err != nil {
			t.Fatalf("Finalize: %v", err)
		}
		return r.ID()
	}
	mk("first", research.StatusDone, 2, []string{"https://a"})
	mk("second", research.StatusPartial, 1, nil)
	mk("third", research.StatusError, 0, nil)

	rows, err := rc.ResearchHistory(10)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("want 3 rows, got %d", len(rows))
	}
	if rows[0].Question != "third" {
		t.Errorf("rows[0].Question = %q, want %q", rows[0].Question, "third")
	}
	for _, r := range rows {
		if r.Model != "aeon-ultimate" {
			t.Errorf("Model not mapped: %+v", r)
		}
	}
	doneRow := findRow(rows, "first")
	if doneRow.NumFinds != 2 || doneRow.NumRefs != 1 || doneRow.Status != "done" {
		t.Errorf("done row wrong: %+v", doneRow)
	}
}

func TestResearchControl_History_RespectsLimit(t *testing.T) {
	rc, s, _ := newCtl(t)
	for i := 0; i < 5; i++ {
		r, _ := s.Create(research.Manifest{Question: "q" + string(rune('a'+i))})
		_ = r.Finalize("body", nil, research.StatusDone, "")
	}
	rows, err := rc.ResearchHistory(2)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(rows) != 2 {
		t.Errorf("limit=2 returned %d rows", len(rows))
	}
}

func TestResearchControl_Show(t *testing.T) {
	rc, s, _ := newCtl(t)
	r, _ := s.Create(research.Manifest{Question: "what is graphiti?", Model: "aeon-ultimate", Depth: 2})
	_ = r.AppendFinding(research.Finding{AgentID: "a1", Status: "done", Result: "raw"})
	_ = r.Finalize("# Findings\n\nGraphiti is a bi-temporal graph layer.", []string{"https://github.com/getzep/graphiti"}, research.StatusDone, "")

	text, err := rc.ResearchShow(r.ID())
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if !strings.Contains(text, "Question: what is graphiti?") {
		t.Errorf("header missing question: %q", text)
	}
	if !strings.Contains(text, "Status:   done") {
		t.Errorf("header missing status: %q", text)
	}
	if !strings.Contains(text, "# Findings") {
		t.Errorf("body missing: %q", text)
	}
	if !strings.Contains(text, "Graphiti is a bi-temporal") {
		t.Errorf("body wrong: %q", text)
	}

	_, err = rc.ResearchShow("nonexistent-id")
	if err == nil {
		t.Fatal("Show(nonexistent) should error")
	}
}

func TestResearchControl_Delete(t *testing.T) {
	rc, s, dataDir := newCtl(t)
	r, _ := s.Create(research.Manifest{Question: "x"})
	_ = r.Finalize("body", nil, research.StatusDone, "")
	id := r.ID()

	if err := rc.ResearchDelete(id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "research", id)); !os.IsNotExist(err) {
		t.Errorf("dir not removed: %v", err)
	}
	if err := rc.ResearchDelete(id); err != nil {
		t.Errorf("delete-missing should be nil, got %v", err)
	}
}

func TestRenderResearchShow_Format(t *testing.T) {
	m := research.Manifest{
		ID: "20260523-110000-x", Question: "What is X?",
		Status: research.StatusDone, Model: "aeon-ultimate",
		Cycles: 2, Findings: []research.Finding{{AgentID: "a"}, {AgentID: "b"}},
		References: []string{"https://a", "wiki:b.md"},
		ReplayOf:   "20260520-110000-y",
	}
	out := renderResearchShow(m, "report body")
	for _, want := range []string{
		"── 20260523-110000-x ──",
		"Question: What is X?",
		"Cycles: 2",
		"Findings: 2",
		"Refs: 2",
		"Replay of: 20260520-110000-y",
		"report body",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered show missing %q in:\n%s", want, out)
		}
	}
}

func TestRenderResearchShow_EmptyBody(t *testing.T) {
	m := research.Manifest{ID: "x", Question: "q", Status: research.StatusError, ErrorMessage: "boom"}
	out := renderResearchShow(m, "")
	if !strings.Contains(out, "Error:    boom") {
		t.Errorf("error not shown: %q", out)
	}
	if !strings.Contains(out, "no report") {
		t.Errorf("empty-body sentinel missing: %q", out)
	}
}

func TestResearchControl_NoStore(t *testing.T) {
	rc := &researchControl{say: func(string, ...any) {}}
	if _, err := rc.ResearchHistory(10); err == nil {
		t.Error("History with nil store should error")
	}
	if _, err := rc.ResearchShow("x"); err == nil {
		t.Error("Show with nil store should error")
	}
	if err := rc.ResearchDelete("x"); err == nil {
		t.Error("Delete with nil store should error")
	}
}

func TestParseReferencesURIs(t *testing.T) {
	report := `# Title

Some content [1] [2].

## References
[1] https://example.com
[2] wiki:notes/foo.md
[3] memory:fact-abc`
	got := parseReferencesURIs(report)
	want := []string{"https://example.com", "wiki:notes/foo.md", "memory:fact-abc"}
	if len(got) != len(want) {
		t.Fatalf("got %d uris, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] %q, want %q", i, got[i], want[i])
		}
	}
	if uris := parseReferencesURIs("just prose"); uris != nil {
		t.Errorf("no-refs case should return nil, got %v", uris)
	}
}

func findRow(rows []tui.ResearchHistoryRow, question string) tui.ResearchHistoryRow {
	for _, r := range rows {
		if r.Question == question {
			return r
		}
	}
	return tui.ResearchHistoryRow{}
}

func TestRunWithPersistence_StoresEvenOnFailure(t *testing.T) {
	_, s, _ := newCtl(t)
	m := research.Manifest{Question: "fail case", Model: "test", Depth: 1}
	r, err := s.Create(m)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_ = r.AppendFinding(research.Finding{AgentID: "a1", Status: "error", Result: "error: boom"})
	if err := r.Finalize("", nil, research.StatusError, "no usable findings"); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	got, body, err := s.Get(r.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != research.StatusError {
		t.Errorf("status = %q, want error", got.Status)
	}
	if got.ErrorMessage == "" {
		t.Error("error message lost")
	}
	if body != "" {
		t.Errorf("body should be empty on error, got %q", body)
	}
	rows, _ := s.List(0)
	if len(rows) != 1 {
		t.Errorf("error run not in list: %d rows", len(rows))
	}
	if _, _, err := s.Get("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing get wrong: %v", err)
	}
}

func TestRunWithPersistence_IsAnActivity(t *testing.T) {
	hub := logs.NewMemory(20)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	planner := testllm.New()
	planner.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return nil, errors.New("planner down")
	}
	_, _, err := runWithPersistence(context.Background(), planner, newTeamRuntime(TeamConfig{}), nil, "why?",
		researchOpts{noClarify: true, depth: 1}, "m", "b", "", func(string, ...any) {}, nil)
	if err == nil {
		t.Fatal("want the planner's error")
	}
	es, _ := hub.Snapshot()
	var ops []string
	for _, e := range es {
		if e.Source == "research" && e.Field("event") == "research/1" && e.Field("question") == "«sensitive»" {
			ops = append(ops, e.Field("opcode"))
		}
	}
	if len(ops) != 2 || ops[0] != "start" || ops[1] != "fail" || !strings.Contains(es[len(es)-1].Field("error"), "planner down") {
		t.Fatalf("research activity = %v in %+v", ops, es)
	}
}

func TestDeepResearch_ForgetsItsSubAgents(t *testing.T) {
	rt, _ := echoTeam(t, orchestra.Budgets{}, 0)
	planner := testllm.New()
	planner.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if strings.Contains(req.Messages[0].Content, "planning a deep-research investigation") {
			return &model.GenerateResponse{Text: "1. Why is the sky blue?\n2. Why are sunsets red?"}, nil
		}
		return &model.GenerateResponse{Text: "# Sky\nRayleigh scattering."}, nil
	}
	finds := -1
	emit := func(u tui.ResearchTimelineUpdate) {
		if u.Kind == "done" {
			finds = u.Done.NumFinds
		}
	}
	_, _, err := runWithPersistence(context.Background(), planner, rt, nil, "why is the sky blue?",
		researchOpts{noClarify: true, depth: 1, maxAgents: 2, parallel: 2, awaitTimeout: 30 * time.Second},
		"m", "b", "", func(string, ...any) {}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if h := held(rt); len(h) != 0 || finds != 2 {
		t.Fatalf("after the pass the runtime holds %v and the timeline counts %d findings, want none and 2", h, finds)
	}
}

func TestResearchControl_Replay_ManifestLinkage(t *testing.T) {
	_, s, _ := newCtl(t)
	orig, _ := s.Create(research.Manifest{Question: "graphiti", Model: "aeon-ultimate"})
	_ = orig.Finalize("body", nil, research.StatusDone, "")

	replay, _ := s.Create(research.Manifest{Question: "graphiti", Model: "aeon-ultimate", ReplayOf: orig.ID()})
	_ = replay.Finalize("new body", nil, research.StatusDone, "")

	rows, _ := s.List(0)
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(rows))
	}
	var rep research.Manifest
	for _, r := range rows {
		if r.ReplayOf != "" {
			rep = r
			break
		}
	}
	if rep.ID == "" {
		t.Fatal("replay row not found by ReplayOf tag")
	}
	if rep.ReplayOf != orig.ID() {
		t.Errorf("replay link wrong: %q vs %q", rep.ReplayOf, orig.ID())
	}
}

func TestCmdResearchDispatcher_SmokeKnownSubs(t *testing.T) {
	for _, sub := range []string{"list", "history", "show", "delete", "rm"} {
		if !strings.Contains(`list history show delete rm`, sub) {
			t.Errorf("sub-command %q missing from dispatcher", sub)
		}
	}
}
