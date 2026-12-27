package improve

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/episodic"
	"tenant/internal/runtrace"
)

func evidenceStores(t *testing.T) (*episodic.Store, *runtrace.Store) {
	t.Helper()
	es, err := episodic.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = es.Close() })
	rs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rs.Close() })
	return es, rs
}

func addTurn(t *testing.T, es *episodic.Store, prompt, runID, feedback string) {
	t.Helper()
	ctx := context.Background()
	id, err := es.Insert(ctx, &episodic.Episode{
		AgentID: "main", Prompt: prompt, Response: "answer to " + prompt, SourceRunID: runID,
		EmbedderID: "x", Embedding: []float32{1, 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if feedback != "" {
		if err := es.SetUserFeedback(ctx, id, feedback); err != nil {
			t.Fatal(err)
		}
	}
}

func addRun(t *testing.T, rs *runtrace.Store, r runtrace.Run) {
	t.Helper()
	ctx := context.Background()
	if err := rs.Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := rs.Finish(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func troubledRun(t *testing.T, rs *runtrace.Store) {
	t.Helper()
	addRun(t, rs, runtrace.Run{
		TraceID: "r-clean", AgentID: "main", Source: "cron", Outcome: "error", ErrorClass: "loop_ceiling",
		LatencyMS: 61000, PromptTokens: 900, CompletionTokens: 100,
		ToolCalls: []runtrace.ToolCall{
			{Name: "os_list_dir", Arguments: `{"path":"/tmp/work"}`, Result: "a.log b.log", Outcome: "success"},
			{Name: "os_exec", Arguments: `{"cmd":"rm -rf /tmp/work"}`, Result: "blocked: needs approval", Outcome: "denied"},
			{Name: "os_exec", Arguments: `{"cmd":"rmdir /tmp/work"}`, Result: "exit status 1: directory not empty", Outcome: "error"},
		},
	})
	addRun(t, rs, runtrace.Run{
		TraceID: "r-clean-kid1", ParentTraceID: "r-clean", AgentID: "main-helper-1", Outcome: "error", ErrorClass: "runtime_error",
		ToolCalls: []runtrace.ToolCall{
			{Name: "os_list_dir", Outcome: "success"},
			{Name: "skill_read", Arguments: `{"name":"cleanup"}`, Result: `There is no skill named "cleanup".`, Outcome: "error"},
		},
	})
	addRun(t, rs, runtrace.Run{TraceID: "r-clean-kid2", ParentTraceID: "r-clean", AgentID: "main-helper-2", Outcome: "success"})
}

func TestEvidence_PutsTroubleFirstAndJoinsTheRunRecord(t *testing.T) {
	es, rs := evidenceStores(t)
	addTurn(t, es, "say hi", "", "")
	addTurn(t, es, "clean the work folder", "r-clean", "")
	addTurn(t, es, "summarise the report", "", episodic.FeedbackAck)
	addTurn(t, es, "email the summary", "", episodic.FeedbackUndo)
	troubledRun(t, rs)

	cases, err := Evidence{Episodic: es, Runs: rs, AgentID: "main", Bodies: true}.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, c := range cases {
		order = append(order, c.Prompt)
	}
	want := []string{"clean the work folder", "email the summary", "summarise the report", "say hi"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	out := RenderCases(cases, 1<<20)
	for _, s := range []string{
		"cron · 61s, 1000 tokens", "the run failed (loop_ceiling)", "tool calls failed: 1 of 3", "tool calls denied: 1",
		"sub-agents failed: 1 of 2", "2. os_exec {\"cmd\":\"rm -rf /tmp/work\"} → denied: blocked: needs approval",
		"3. os_exec {\"cmd\":\"rmdir /tmp/work\"} → error: exit status 1: directory not empty",
		"in sub-agent main-helper-1, tool calls failed or denied: 1 of 2",
		"main-helper-1 2. skill_read {\"name\":\"cleanup\"} → error: There is no skill named \"cleanup\".",
		"the operator marked this turn bad", "the operator marked this turn good", "signals: none",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("the evidence lacks %q:\n%s", s, out)
		}
	}
}

func TestEvidence_NamesEveryToolAndTellsTroubleFromAGoodMark(t *testing.T) {
	es, rs := evidenceStores(t)
	addTurn(t, es, "clean the work folder", "r-clean", "")
	addTurn(t, es, "summarise the report", "", episodic.FeedbackAck)
	troubledRun(t, rs)
	e := Evidence{Episodic: es, Runs: rs, AgentID: "main", Since: time.Now().Add(-time.Hour)}
	cases, err := e.Collect(context.Background())
	if err != nil || len(cases) != 2 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	if c := cases[0]; !c.Trouble || fmt.Sprint(c.Tools) != "[os_list_dir os_exec]" {
		t.Errorf("the failed turn: trouble %v, tools %v", c.Trouble, c.Tools)
	}
	if cases[1].Trouble {
		t.Error("a turn marked good is not in trouble")
	}
	e.Since = time.Now().Add(time.Hour)
	if cases, err := e.Collect(context.Background()); err != nil || len(cases) != 0 {
		t.Errorf("turns before Since were collected: %d, %v", len(cases), err)
	}
}

func TestEvidence_PointsAtSlowStepsButNotAtWaitingOnHelpers(t *testing.T) {
	es, rs := evidenceStores(t)
	addTurn(t, es, "render the memo", "r-slow", "")
	quick := runtrace.ToolCall{Name: "os_list_dir", Outcome: "success", TookMS: 5}
	calls := make([]runtrace.ToolCall, 14, 23)
	for i := range calls {
		calls[i] = quick
	}
	calls = append(calls,
		runtrace.ToolCall{Name: "os_exec", Arguments: `{"cmd":"apt download libreoffice"}`, Outcome: "success", TookMS: 252_000},
		runtrace.ToolCall{Name: "team_await", Outcome: "success", TookMS: 1_800_000},
		runtrace.ToolCall{Name: "os_exec", Arguments: `{"cmd":"soffice --convert-to pdf"}`, Outcome: "success", TookMS: 31_000},
	)
	for range 6 {
		calls = append(calls, quick)
	}
	addRun(t, rs, runtrace.Run{TraceID: "r-slow", AgentID: "main", Outcome: "success", ToolCalls: calls})

	cases, err := Evidence{Episodic: es, Runs: rs, AgentID: "main", Bodies: true}.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := RenderCases(cases, 1<<20)
	for _, s := range []string{
		"slow tool calls: 2 took over 30s (the longest: os_exec, 4m12s)",
		`15. os_exec {"cmd":"apt download libreoffice"} → success after 4m12s`,
		`17. os_exec {"cmd":"soffice --convert-to pdf"} → success after 31s`,
	} {
		if !strings.Contains(out, s) {
			t.Errorf("the evidence lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "team_await") || strings.Contains(out, "os_list_dir → success after") {
		t.Errorf("waiting on a helper, or a quick step, is shown as slow:\n%s", out)
	}
}

func TestEvidence_WithoutBodiesShowsNoToolInputOrOutput(t *testing.T) {
	es, rs := evidenceStores(t)
	addTurn(t, es, "clean the work folder", "r-clean", "")
	troubledRun(t, rs)

	cases, err := Evidence{Episodic: es, Runs: rs, AgentID: "main"}.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := RenderCases(cases, 1<<20)
	for _, s := range []string{"rm -rf", "/tmp/work", "blocked: needs approval", "a.log", "directory not empty", "There is no skill", "cleanup"} {
		if strings.Contains(out, s) {
			t.Errorf("the evidence shows %q though bodies are withheld:\n%s", s, out)
		}
	}
	for _, s := range []string{"2. os_exec → denied\n", "3. os_exec → error\n", "tool calls denied: 1", "main-helper-1 2. skill_read → error\n"} {
		if !strings.Contains(out, s) {
			t.Errorf("the evidence lacks %q:\n%s", s, out)
		}
	}
}

func TestEvidence_ReadsTheNewestTurns(t *testing.T) {
	es, _ := evidenceStores(t)
	for i := 1; i <= 5; i++ {
		addTurn(t, es, fmt.Sprintf("turn %d", i), "", "")
	}
	cases, err := Evidence{Episodic: es, AgentID: "main", Scan: 2}.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 || cases[0].Prompt != "turn 5" || cases[1].Prompt != "turn 4" {
		t.Fatalf("cases = %+v, want turn 5 then turn 4", cases)
	}
}

func TestPickSteps_KeepsTheEndsAndTheFailures(t *testing.T) {
	calls := make([]runtrace.ToolCall, 40)
	for i := range calls {
		calls[i] = runtrace.ToolCall{Name: fmt.Sprintf("t%d", i+1), Outcome: "success"}
	}
	calls[19].Outcome, calls[29].Outcome = "error", "denied"
	var got []int
	for _, s := range pickSteps(calls, false) {
		got = append(got, s.N)
	}
	want := []int{1, 2, 3, 4, 5, 6, 7, 8, 20, 30, 39, 40}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("steps kept = %v, want %v", got, want)
	}
}

func TestRenderCases_StopsAtTheBudget(t *testing.T) {
	cases := []Case{{Prompt: "one"}, {Prompt: "two"}, {Prompt: "three"}}
	one := len(cases[0].render(1))
	out := RenderCases(cases, one+10)
	if !strings.Contains(out, "request: one") || strings.Contains(out, "request: two") || !strings.Contains(out, "(2 more cases not shown)") {
		t.Fatalf("out = %q", out)
	}
	tight := RenderCases(cases, 20)
	if !strings.HasPrefix(tight, "CASE 1") || strings.Contains(tight, "request: one") || !strings.Contains(tight, "(2 more cases not shown)") {
		t.Fatalf("a first case over the budget should be cut, not dropped: %q", tight)
	}
}

func TestClipStr_NeverCutsACharacterInHalf(t *testing.T) {
	if got := clipStr("ab→cd", 3); got != "ab…" {
		t.Fatalf("clipStr = %q, want %q", got, "ab…")
	}
}
