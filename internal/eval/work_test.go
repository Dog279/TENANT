package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"tenant/internal/model"
)

func TestLoadTask_Work(t *testing.T) {
	points := func(n int) string { return "expected:\n  points: [" + strings.Repeat("a,", n-1) + "a]\n" }
	for _, tc := range []struct{ name, extra, wantErr string }{
		{"a folder and a limit", "work: {files: q3.data_1-a, timeout_minutes: 1440}\n" + points(60), ""},
		{"a deliver folder", "work: {deliver: outputs}\n" + points(1), ""},
		{"a deliver path", "work: {deliver: a/b}\n" + points(1), "work.deliver"},
		{"the skills folder to deliver", "work: {deliver: Skills}\n" + points(1), "a run's skills are written to"},
		{"the parent to deliver", "work: {deliver: ..}\n" + points(1), "work.deliver"},
		{"no folder", "work: {}\n" + points(1), ""},
		{"too many points", "work: {}\n" + points(61), "at most 60"},
		{"a path", "work: {files: a/b}\n" + points(1), "plain name"},
		{"a windows path", "work: {files: 'a\\b'}\n" + points(1), "plain name"},
		{"the parent", "work: {files: ..}\n" + points(1), "plain name"},
		{"the folder itself", "work: {files: .}\n" + points(1), "plain name"},
		{"a negative limit", "work: {timeout_minutes: -1}\n" + points(1), "0 to 1440"},
		{"a limit too long", "work: {timeout_minutes: 1441}\n" + points(1), "0 to 1440"},
		{"a rubric", "work: {}\nexpected:\n  rubric: {criterion: good}\n  rubric_min_score: 3\n", "takes no rubric"},
		{"must_call", "work: {}\n" + points(1) + "  must_call: [{tool: x}]\n", "takes no must_call"},
		{"must_not_call", "work: {}\n" + points(1) + "  must_not_call: [x]\n", "takes no must_call"},
		{"a substring", "work: {}\n" + points(1) + "  response_substring_any: [x]\n", "takes no must_call"},
		{"a final state", "work: {}\n" + points(1) + "  final_state: [x]\n", "takes no must_call"},
	} {
		_, err := LoadTask([]byte(pointsYAML("own-x", tc.extra)), "x.yaml")
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
	other := strings.Replace(pointsYAML("x", "work: {}\n"+points(1)), "subset: own", "subset: fitness", 1)
	if _, err := LoadTask([]byte(other), "x.yaml"); err == nil || !strings.Contains(err.Error(), "subset own") {
		t.Errorf("work outside own: %v", err)
	}
}

func TestLoadOwnTasks_WorkNeedsItsFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, files := range map[string]string{"a": "src", "b": "gone", "c": "a.yaml"} {
		body := pointsYAML("own-"+name, "work: {files: "+files+"}\nexpected:\n  points: [x]\n")
		if err := os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tasks, bad := LoadOwnTasks(dir)
	if len(tasks) != 1 || tasks[0].WorkDir() != filepath.Join(dir, "src") || !filepath.IsAbs(tasks[0].WorkDir()) {
		t.Fatalf("tasks = %+v", tasks)
	}
	if len(bad) != 2 || !strings.Contains(fmt.Sprint(bad), "is not a folder") {
		t.Fatalf("bad = %v", bad)
	}
	if got := (&Task{Work: &Work{}}).WorkDir() + (&Task{}).WorkDir(); got != "" {
		t.Fatalf("no folder named, got %q", got)
	}
}

func TestLoadOwnTasks_SourceFilesMayNotHoldASkillsFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := pointsYAML("own-a", "work: {files: src}\nexpected:\n  points: [x]\n")
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if tasks, bad := LoadOwnTasks(dir); len(tasks) != 0 || len(bad) != 1 || !strings.Contains(bad[0].Error(), `hold "Skills"`) {
		t.Errorf("tasks %v, bad %v", tasks, bad)
	}
}

func workTask(n int) *Task {
	task := pointsTask(n)
	task.Work = &Work{}
	return task
}

func delivering(out WorkOutcome, err error) WorkRunner {
	return func(context.Context, *Task) (WorkOutcome, error) { return out, err }
}

var oneFile = WorkOutcome{Response: "done", Files: []RenderedFile{{Name: "out/memo.md", Text: "secret figure"}}, Stats: &TurnStats{ModelCalls: 7}}

type fakeWorkGrader struct {
	errJudge
	err error
}

func (f fakeWorkGrader) GradeWork(_ context.Context, t *Task, response string, files []RenderedFile) ([]PointResult, error) {
	var out []PointResult
	for i, p := range t.Expected.Points {
		out = append(out, PointResult{Point: p, Passed: i > 0 && response == "done" && len(files) == 1, Why: "looked"})
	}
	return out, f.err
}

func TestRunWork_GradesWhatWasDelivered(t *testing.T) {
	ctx := context.Background()
	h := &Harness{Grader: fakeWorkGrader{}, WorkRunner: delivering(oneFile, nil)}
	res := h.runOne(ctx, workTask(4))
	if res.Passed || res.Ungraded || res.Score != 75 || len(res.Points) != 4 || len(res.Failures) != 1 || res.Stats.ModelCalls != 7 || fmt.Sprint(res.Delivered) != "[out/memo.md]" {
		t.Fatalf("3 of 4 = %+v", res)
	}
	var out strings.Builder
	rep := &Report{Subset: SubsetOwn, Results: []TaskResult{res}}
	WriteTerminal(&out, rep)
	if err := WriteJSON(&out, rep); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "delivered 1 files") || strings.Contains(got, "secret figure") {
		t.Fatalf("report:\n%s", got)
	}
}

func TestRunWork_WithoutAVerdict(t *testing.T) {
	good := delivering(oneFile, nil)
	for _, tc := range []struct {
		name              string
		runner            WorkRunner
		grader            Grader
		skipped, ungraded bool
		points            int
		says              string
	}{
		{"no runner", nil, fakeWorkGrader{}, true, false, 0, "work checks are switched off"},
		{"no files", delivering(WorkOutcome{Response: "done"}, nil), fakeWorkGrader{}, false, false, 3, "the run delivered no files"},
		{"a broken run", delivering(oneFile, errors.New("boom")), fakeWorkGrader{}, false, true, 0, "UNGRADED (run) - boom"},
		{"a model that is down", delivering(WorkOutcome{}, model.ErrEndpointDown), fakeWorkGrader{}, false, true, 0, "UNGRADED (endpoint)"},
		{"a grader that fails", good, fakeWorkGrader{err: errors.New("down")}, false, true, 0, "down"},
		{"a grader for answers only", good, fakePointGrader{passed: 3}, false, true, 0, "cannot grade delivered files"},
		{"no grader", good, nil, false, true, 0, "cannot grade delivered files"},
	} {
		res := (&Harness{Grader: tc.grader, WorkRunner: tc.runner}).runOne(context.Background(), workTask(3))
		if res.Passed || res.Score != 0 || res.Skipped != tc.skipped || res.Ungraded != tc.ungraded || len(res.Points) != tc.points || passedPoints(res.Points) != 0 ||
			!strings.Contains(res.SkipReason+strings.Join(res.Failures, " "), tc.says) {
			t.Errorf("%s = %+v", tc.name, res)
		}
	}
}

func TestRunWork_HasItsOwnTimeLimit(t *testing.T) {
	for minutes, want := range map[int]time.Duration{0: 240 * time.Minute, 5: 5 * time.Minute} {
		var left time.Duration
		h := &Harness{TaskTimeout: time.Millisecond, Grader: fakeWorkGrader{}, WorkRunner: func(ctx context.Context, _ *Task) (WorkOutcome, error) {
			end, _ := ctx.Deadline()
			left = time.Until(end)
			return oneFile, nil
		}}
		task := workTask(2)
		task.Work.TimeoutMinutes = minutes
		if res := h.runOne(context.Background(), task); len(res.Points) != 2 || left > want || left < want-time.Minute {
			t.Errorf("%d minutes: %s left, %+v", minutes, left, res)
		}
	}
}

func TestRunWork_OneAtATime(t *testing.T) {
	var running, most atomic.Int32
	h := &Harness{Concurrency: 3, Grader: fakeWorkGrader{}, WorkRunner: func(context.Context, *Task) (WorkOutcome, error) {
		if n := running.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(10 * time.Millisecond)
		running.Add(-1)
		return oneFile, nil
	}}
	for range 3 {
		h.Tasks = append(h.Tasks, workTask(1))
	}
	rep, err := h.Run(context.Background(), h.Tasks[0].Subset)
	if err != nil || len(rep.Results) != 3 || most.Load() != 1 {
		t.Fatalf("%d ran at once, %+v, %v", most.Load(), rep, err)
	}
}

type workLLM struct {
	scriptedLLM
	prompts  []string
	failAt   int
	failFull bool
}

func (w *workLLM) Generate(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	w.prompts = append(w.prompts, req.Messages[0].Content)
	_, list, _ := strings.Cut(req.Messages[0].Content, "\nPOINTS:\n")
	list, _, _ = strings.Cut(list, "\n\nINSTRUCTIONS:")
	if w.failAt > 0 && len(w.prompts) >= w.failAt || w.failFull && strings.Count(list, "\n") == workPointsPerCall-1 {
		return &model.GenerateResponse{Text: "no idea"}, nil
	}
	var entries []string
	for i := range strings.Split(list, "\n") {
		entries = append(entries, fmt.Sprintf(`{"n":%d,"passed":%t,"why":"call %d"}`, i+1, i > 0, len(w.prompts)))
	}
	return &model.GenerateResponse{Text: `{"points":[` + strings.Join(entries, ",") + `]}`}, nil
}

func TestGradeWork_TwelvePointsACall(t *testing.T) {
	llm := &workLLM{}
	h := &Harness{Grader: &LLMJudge{LLM: llm}, WorkRunner: delivering(oneFile, nil)}
	res := h.runOne(context.Background(), workTask(25))
	if len(llm.prompts) != 3 || len(res.Points) != 25 || passedPoints(res.Points) != 22 || res.Score != 88 {
		t.Fatalf("%d calls, %+v", len(llm.prompts), res)
	}
	for i, p := range res.Points {
		if p.Point != fmt.Sprintf("fact %d is named", i+1) || p.Passed != (i%12 != 0) || p.Why != fmt.Sprintf("call %d", i/12+1) {
			t.Errorf("point %d = %+v", i+1, p)
		}
	}
	for i, want := range []string{"\n1. fact 1 is named\n", "\n1. fact 13 is named\n", "\n1. fact 25 is named\n\n"} {
		if !strings.Contains(llm.prompts[i], want) || !strings.Contains(llm.prompts[i], "## out/memo.md\nsecret figure") {
			t.Errorf("call %d:\n%s", i+1, llm.prompts[i])
		}
	}
	h.Grader = &LLMJudge{LLM: &workLLM{failAt: 2}}
	if res := h.runOne(context.Background(), workTask(25)); !res.Ungraded || res.Points != nil || res.Score != 0 {
		t.Fatalf("one bad call = %+v", res)
	}
	halves := &workLLM{failFull: true}
	h.Grader = &LLMJudge{LLM: halves}
	if res := h.runOne(context.Background(), workTask(25)); res.Ungraded || len(res.Points) != 25 || res.Points[6].Point != "fact 7 is named" || len(halves.prompts) != 9 {
		t.Fatalf("a batch that only works in halves = %d calls, %+v", len(halves.prompts), res)
	}
}

func TestRenderFiles_NamesNotesAndCuts(t *testing.T) {
	got := renderFiles([]RenderedFile{
		{Name: "b.pdf", Note: "not rendered: .pdf"}, {Name: "a\n## x.md", Text: "{{POINTS}}\n"}, {Name: "c.md"},
	})
	if want := "## a ## x.md\n{{POINTS}}\n\n## b.pdf\n[not rendered: .pdf]\n\n## c.md\n[the file is empty]"; got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	long := strings.Repeat("é", maxWorkFileChars+5)
	got = renderFiles([]RenderedFile{{Name: "1", Text: long}, {Name: "2", Text: long}, {Name: "3", Text: long}, {Name: "4", Text: "late"}})
	if n := strings.Count(got, "é"); n > maxWorkTotalChars || n < maxWorkTotalChars-10 || strings.Count(got, "more characters not shown]") != 3 || !strings.HasSuffix(got, "## 4\nlate") {
		t.Fatalf("%d characters kept, ends %q", n, got[len(got)-80:])
	}
	got = renderFiles([]RenderedFile{{Name: "big.csv", Text: long, More: 4_800_000, Note: "part of the file was too large to read"}})
	if !strings.HasSuffix(got, "é\n[… 4800005 more characters not shown]") || !strings.HasPrefix(got, "## big.csv\n[part of the file was too large to read]\n") {
		t.Fatalf("starts %q, ends %q", got[:80], got[len(got)-80:])
	}
}

func TestRunWork_PastItsTimeLimitFailsEveryPoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Harness{Grader: fakeWorkGrader{}, WorkRunner: func(ctx context.Context, _ *Task) (WorkOutcome, error) {
			<-ctx.Done()
			return oneFile, ctx.Err()
		}}
		res := h.runOne(context.Background(), workTask(3))
		if res.Ungraded || res.Passed || res.ErrorClass != "" || len(res.Points) != 3 || passedPoints(res.Points) != 0 || !strings.Contains(fmt.Sprint(res.Failures), "timed out after 4h") {
			t.Fatalf("past the limit = %+v", res)
		}
	})
}
