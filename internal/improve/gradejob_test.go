package improve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	gradeChat    = `{"kind":"chat","done":true,"every_part":true,"claims_without_tool":false,"gave_up":false,"missing":""}`
	gradeDone    = `{"kind":"task","done":true,"every_part":true,"claims_without_tool":false,"gave_up":false,"missing":""}`
	gradeNotDone = `{"kind":"task","done":false,"every_part":false,"claims_without_tool":false,"gave_up":false,"missing":"the second file was not renamed"}`
)

type gradeRig struct {
	job    *GradeJob
	runs   *runtrace.Store
	seen   []string
	calls  int
	fail   func(call int) error
	note   string
	picked int
}

func newGradeRig(t *testing.T, answers map[string]string) *gradeRig {
	t.Helper()
	es, rs := evidenceStores(t)
	meta, err := OpenMeta(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = meta.Close() })
	r := &gradeRig{runs: rs}
	router := routerWithLLM(t, "grader-m", func(req model.GenerateRequest) (string, error) {
		r.calls++
		if r.fail != nil {
			if err := r.fail(r.calls); err != nil {
				return "", err
			}
		}
		state := req.Messages[len(req.Messages)-1].Content
		r.seen = append(r.seen, state)
		for prompt, answer := range answers {
			if strings.Contains(state, prompt) {
				return answer, nil
			}
		}
		return gradeDone, nil
	})
	r.job = &GradeJob{Episodic: es, Runs: rs, Meta: meta, AgentID: "main", Model: func() (*model.Router, model.Role, string) {
		r.picked++
		return router, model.RoleSummarizer, r.note
	}}
	return r
}

func (r *gradeRig) turn(t *testing.T, prompt, runID string, calls ...runtrace.ToolCall) {
	t.Helper()
	addTurn(t, r.job.Episodic, prompt, runID, "")
	if runID != "" {
		addRun(t, r.runs, runtrace.Run{TraceID: runID, AgentID: "main", Outcome: "success", ToolCalls: calls})
	}
}

func (r *gradeRig) verdict(t *testing.T, runID string) *runtrace.Verdict {
	t.Helper()
	run, err := r.runs.Get(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return run.Verdict
}

func TestGradeJob_GradesNewTurnsAndStoresTheVerdicts(t *testing.T) {
	ctx := context.Background()
	r := newGradeRig(t, map[string]string{"say hi": gradeChat, "rename both files": gradeNotDone})
	r.turn(t, "say hi", "r-chat")
	r.turn(t, "rename both files", "r-rename", runtrace.ToolCall{Name: "os_rename", Arguments: `{"from":"a","to":"b"}`, Result: "renamed", Outcome: "success"})
	r.turn(t, "a turn with no run record", "")
	r.turn(t, "judged while it ran", "r-judged")
	if err := r.runs.SetVerdict(ctx, "r-judged", runtrace.Verdict{Task: true, Done: true, By: "judge"}); err != nil {
		t.Fatal(err)
	}
	r.turn(t, "clean the folder", "r-clean")
	var told []string
	r.job.OnGrade = func(prompt string, v runtrace.Verdict) {
		told = append(told, fmt.Sprintf("%s=%v/%v", prompt, v.Task, v.Done))
	}

	res, err := r.job.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "grade: 3 turns graded: 1 done, 1 not done, 1 not tasks" || !res.Changed || fmt.Sprint(res.SourceRuns) != "[r-chat r-rename r-clean]" {
		t.Fatalf("result = %+v", res)
	}
	if v := r.verdict(t, "r-chat"); v == nil || v.Task || v.Done || v.By != "grader-m" {
		t.Errorf("the chat turn = %+v", v)
	}
	if v := r.verdict(t, "r-rename"); v == nil || !v.Task || v.Done || v.Summary != "done, every_part: the second file was not renamed" || v.At.IsZero() {
		t.Errorf("the half-done turn = %+v", v)
	}
	if v := r.verdict(t, "r-clean"); v == nil || !v.Task || !v.Done || v.Summary != "" {
		t.Errorf("the finished turn = %+v", v)
	}
	if v := r.verdict(t, "r-judged"); v == nil || v.By != "judge" {
		t.Errorf("a turn the judge had graded was graded again: %+v", v)
	}
	if fmt.Sprint(told) != "[say hi=false/false rename both files=true/false clean the folder=true/true]" {
		t.Errorf("OnGrade was told %v", told)
	}
	shown := strings.Join(r.seen, "\n")
	for _, s := range []string{`"user_request":"rename both files"`, `"tool":"os_rename"`, `"output":"renamed"`, `"final_answer":"answer to rename both files"`} {
		if !strings.Contains(shown, s) {
			t.Errorf("the grader was not shown %s:\n%s", s, shown)
		}
	}

	if res, err := r.job.Run(ctx); err != nil || res.Summary != "grade: no new turns" || r.calls != 3 {
		t.Fatalf("a second run = %+v, %v after %d model calls", res, err, r.calls)
	}
	r.turn(t, "one more", "r-more")
	if res, err := r.job.Run(ctx); err != nil || res.Summary != "grade: 1 turns graded: 1 done, 0 not done, 0 not tasks" || r.calls != 4 {
		t.Fatalf("a run after one new turn = %+v, %v after %d model calls", res, err, r.calls)
	}
	if r.picked != 2 {
		t.Fatalf("the model was picked %d times; each run with turns to grade picks it afresh, a run with none does not", r.picked)
	}
}

func TestGradeJob_AModelErrorStopsWithoutMovingPastTheTurn(t *testing.T) {
	ctx := context.Background()
	r := newGradeRig(t, nil)
	down := errors.New("endpoint down")
	r.fail = func(call int) error {
		if call == 2 {
			return down
		}
		return nil
	}
	for i := 1; i <= 3; i++ {
		r.turn(t, fmt.Sprintf("task %d", i), fmt.Sprintf("r%d", i))
	}
	res, err := r.job.Run(ctx)
	if !errors.Is(err, down) || res.Summary != "grade: 1 turns graded: 1 done, 0 not done, 0 not tasks" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if r.verdict(t, "r1") == nil || r.verdict(t, "r2") != nil || r.verdict(t, "r3") != nil {
		t.Fatal("only the first turn should have a verdict")
	}
	res, err = r.job.Run(ctx)
	if err != nil || res.Summary != "grade: 2 turns graded: 2 done, 0 not done, 0 not tasks" {
		t.Fatalf("the next run = %+v, %v", res, err)
	}
}

func TestGradeJob_AWithheldTurnIsNotSent(t *testing.T) {
	r := newGradeRig(t, nil)
	r.turn(t, "run my job", "r-job", runtrace.ToolCall{Name: "cron_run_now", Result: "ran job: THE ANSWER", Outcome: "success"})
	r.turn(t, "clean the folder", "r-clean")
	r.job.Withhold = func(ep *episodic.Episode, by model.Profile) bool {
		return by.Model == "grader-m" && ep.Prompt == "run my job"
	}
	if _, err := r.job.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.seen) != 1 || strings.Contains(r.seen[0], "THE ANSWER") || r.verdict(t, "r-job") != nil || r.verdict(t, "r-clean") == nil {
		t.Errorf("sent %q", r.seen)
	}
}

func TestGradeJob_AnAnswerItCannotReadIsLeftUngraded(t *testing.T) {
	ctx := context.Background()
	r := newGradeRig(t, map[string]string{"task 2": "It went fine, I think."})
	r.note = "graded by the agent's own model"
	for i := 1; i <= 3; i++ {
		r.turn(t, fmt.Sprintf("task %d", i), fmt.Sprintf("r%d", i))
	}
	res, err := r.job.Run(ctx)
	want := "grade: 2 turns graded: 2 done, 0 not done, 0 not tasks; 1 answers from the grader could not be read; graded by the agent's own model"
	if err != nil || res.Summary != want {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if r.verdict(t, "r2") != nil {
		t.Fatal("a turn whose grade could not be read has a verdict")
	}
	if res, _ := r.job.Run(ctx); res.Summary != "grade: no new turns" {
		t.Fatalf("the unreadable turn was tried again: %+v", res)
	}
}

func TestGradeJob_TheFirstRunStartsWithTheNewestTurns(t *testing.T) {
	r := newGradeRig(t, nil)
	r.job.Max = 2
	for i := 1; i <= 5; i++ {
		r.turn(t, fmt.Sprintf("task %d", i), fmt.Sprintf("r%d", i))
	}
	if _, err := r.job.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.verdict(t, "r3") != nil || r.verdict(t, "r4") == nil || r.verdict(t, "r5") == nil {
		t.Fatal("the first run should grade the two newest turns and leave the older ones")
	}
}

func TestParseGrade(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		ok         bool
		want       runtrace.Verdict
	}{
		{"done", gradeDone, true, runtrace.Verdict{Task: true, Done: true}},
		{"a question is not a task", `{"kind":"question","done":true,"every_part":true,"claims_without_tool":false,"gave_up":false}`, true, runtrace.Verdict{}},
		{"claimed without a tool call", `Here it is: {"kind":"task","done":true,"every_part":true,"claims_without_tool":true,"gave_up":false,"missing":"no call deleted the file"}`, true,
			runtrace.Verdict{Task: true, Summary: "claims_without_tool: no call deleted the file"}},
		{"gave up, no reason", `{"kind":"task","done":false,"every_part":true,"claims_without_tool":false,"gave_up":true}`, true, runtrace.Verdict{Task: true, Summary: "done, gave_up"}},
		{"an answer missing a check", `{"kind":"task","done":true}`, false, runtrace.Verdict{}},
		{"an unknown kind", `{"kind":"other","done":true,"every_part":true,"claims_without_tool":false,"gave_up":false}`, false, runtrace.Verdict{}},
		{"prose", "It went fine.", false, runtrace.Verdict{}},
	} {
		got, ok := parseGrade(tc.text)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: parseGrade = %+v, %v; want %+v, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGradeState_KeepsTheLastCallsWithinItsBudget(t *testing.T) {
	es, _ := evidenceStores(t)
	addTurn(t, es, "a long job", "r", "")
	eps, _ := es.Recent(context.Background(), "main", 1)
	calls := make([]runtrace.ToolCall, 100)
	for i := range calls {
		calls[i] = runtrace.ToolCall{Name: fmt.Sprintf("tool%d", i+1), Arguments: strings.Repeat("a", 500), Result: strings.Repeat("r", 900), Outcome: "success"}
	}
	calls[99].Outcome = "error"
	state := gradeState(eps[0], runtrace.Run{ToolCalls: calls})
	if len(state) > gradeStateChars+2000 {
		t.Fatalf("the state is %d characters", len(state))
	}
	for _, s := range []string{`"tool":"tool100"`, `"failed":true`, `"earlier_tool_calls_not_listed":`} {
		if !strings.Contains(state, s) {
			t.Errorf("the state lacks %s", s)
		}
	}
	if strings.Contains(state, `"tool":"tool1"`) || strings.Count(state, `"output":`) != gradeKeepOutputs {
		t.Errorf("the state should hold only the last calls, %d of them with output; it has %d outputs", gradeKeepOutputs, strings.Count(state, `"output":`))
	}
}

func TestGradeState_ShowsBothEndsOfALongAnswer(t *testing.T) {
	ctx := context.Background()
	es, _ := evidenceStores(t)
	long := "START of the report. " + strings.Repeat("detail ", 1200) + "Saved at work/build_analysis.py. END"
	if _, err := es.Insert(ctx, &episodic.Episode{AgentID: "main", Prompt: "build it", Response: long, EmbedderID: "x", Embedding: []float32{1, 0}}); err != nil {
		t.Fatal(err)
	}
	eps, _ := es.Recent(ctx, "main", 1)
	state := gradeState(eps[0], runtrace.Run{})
	for _, s := range []string{"START of the report.", "Saved at work/build_analysis.py. END", "characters left out by the checker"} {
		if !strings.Contains(state, s) {
			t.Errorf("the state lacks %q", s)
		}
	}
	if len(state) > gradeTextChars+500 {
		t.Errorf("the state is %d characters for a %d character answer", len(state), len(long))
	}
	if got := clipMiddle("ab→cd→ef", 5); !strings.HasPrefix(got, "ab") || !strings.HasSuffix(got, "f") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("clipMiddle cut a character in half: %q", got)
	}
}

func TestEvidence_ShowsTheVerdict(t *testing.T) {
	ctx := context.Background()
	es, rs := evidenceStores(t)
	addTurn(t, es, "rename both files", "r-rename", "")
	addRun(t, rs, runtrace.Run{TraceID: "r-rename", AgentID: "main", Outcome: "success"})
	addTurn(t, es, "clean the folder", "r-clean", "")
	addRun(t, rs, runtrace.Run{TraceID: "r-clean", AgentID: "main", Outcome: "success"})
	addTurn(t, es, "say hi", "", "")
	if err := rs.SetVerdict(ctx, "r-rename", runtrace.Verdict{Task: true, Summary: "every_part: the second file was not renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := rs.SetVerdict(ctx, "r-clean", runtrace.Verdict{Task: true, Done: true}); err != nil {
		t.Fatal(err)
	}
	cases, err := Evidence{Episodic: es, Runs: rs, AgentID: "main"}.Collect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cases[0].Prompt != "rename both files" {
		t.Fatalf("the turn graded not done should come first, got %q", cases[0].Prompt)
	}
	out := RenderCases(cases, 1<<20)
	for _, s := range []string{"graded not done (every_part: the second file was not renamed)", "graded done"} {
		if !strings.Contains(out, s) {
			t.Errorf("the evidence lacks %q:\n%s", s, out)
		}
	}
}
