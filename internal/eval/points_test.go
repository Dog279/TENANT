package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/model"
)

func pointsYAML(id, extra string) string {
	return "id: " + id + "\ncategory: own\nsubset: own\nmode: live\nsource: run-1\nprompt: Find the leak.\n" + extra
}

func TestLoadTask_Points(t *testing.T) {
	good := "expected:\n  points: [names the valve, gives the cost]\n"
	many := "expected:\n  points: [" + strings.TrimSuffix(strings.Repeat("a,", 21), ",") + "]\n"
	for _, tc := range []struct{ name, extra, wantErr string }{
		{"points only", good, ""},
		{"one rollout", "rollouts: 1\n" + good, ""},
		{"both", good + "  rubric: {criterion: good}\n  rubric_min_score: 3\n", "cannot both be set"},
		{"a blank point", "expected:\n  points: [names the valve, \"  \"]\n", "points[1] is blank"},
		{"too many", many, "at most 20"},
		{"rollouts", "rollouts: 3\n" + good, "runs once"},
	} {
		task, err := LoadTask([]byte(pointsYAML("own-x", tc.extra)), "x.yaml")
		if tc.wantErr == "" {
			if err != nil || len(task.Expected.Points) != 2 || task.Source != "run-1" {
				t.Errorf("%s: %+v, %v", tc.name, task, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
	fixture := "id: x\ncategory: c\nsubset: smoke\nprompt: p\nfixture: {response: ok}\n" + good
	if _, err := LoadTask([]byte(fixture), "x.yaml"); err == nil || !strings.Contains(err.Error(), "requires live mode") {
		t.Errorf("points on a fixture task: %v", err)
	}
}

func TestLoadOwnTasks_SkipsWhatItCannotUse(t *testing.T) {
	dir := t.TempDir()
	good := "expected:\n  points: [names the valve]\n"
	for name, body := range map[string]string{
		"a.yaml":     pointsYAML("own-a", good),
		"b.yaml":     "id: [",
		"c.yaml":     pointsYAML("own-a", good),
		"d.yaml":     pointsYAML("fitness-9", good),
		"e.yaml":     pointsYAML("own-../../e", good),
		"f.yaml":     strings.Replace(pointsYAML("own-f", good), "subset: own", "subset: fitness", 1),
		"notes.txt":  "not a check",
		"g.yaml.tmp": "half written",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tasks, bad := LoadOwnTasks(dir)
	if len(tasks) != 1 || tasks[0].ID != "own-a" || filepath.Base(tasks[0].FilePath) != "a.yaml" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if len(bad) != 5 || !strings.Contains(fmt.Sprint(bad), "already used by a.yaml") {
		t.Fatalf("%d files were reported: %v", len(bad), bad)
	}
	if tasks, bad := LoadOwnTasks(filepath.Join(dir, "missing")); tasks != nil || bad != nil {
		t.Fatalf("a missing folder: %v, %v", tasks, bad)
	}
}

func TestFilterSubset_OwnChecksRunOnlyWhenAskedFor(t *testing.T) {
	h := &Harness{Tasks: []*Task{{ID: "f", Subset: SubsetFitness}, {ID: "own-a", Subset: SubsetOwn}}}
	ids := func(sub Subset) string {
		var out []string
		for _, task := range h.FilterSubset(sub) {
			out = append(out, task.ID)
		}
		return strings.Join(out, " ")
	}
	if full, all, own := ids(SubsetFull), ids(""), ids(SubsetOwn); full != "f" || all != "f" || own != "own-a" {
		t.Fatalf("full %q, unset %q, own %q", full, all, own)
	}
	h.Only = map[string]bool{"f": true, "own-a": true}
	if got := ids(SubsetFitness); got != "f own-a" {
		t.Fatalf("a chosen list crosses subsets: %q", got)
	}
}

func pointsTask(n int) *Task {
	task := &Task{ID: "own-a", Category: "own", Subset: SubsetOwn, Mode: ModeLive, Prompt: "Find the leak."}
	for i := range n {
		task.Expected.Points = append(task.Expected.Points, fmt.Sprintf("fact %d is named", i+1))
	}
	return task
}

func TestGradePoints_ReadsOneVerdictForEachPoint(t *testing.T) {
	good := `{"points":[{"n":2,"passed":false,"why":"no cost is given"},{"n":1,"passed":true,"why":"it names the valve"}]}`
	for _, tc := range []struct{ name, reply, wantErr string }{
		{"in any order", good, ""},
		{"a point nobody asked about", strings.Replace(good, "]}", `,{"n":3,"passed":true,"why":"extra"}]}`, 1), ""},
		{"one point twice, the same way", strings.Replace(good, "]}", `,{"n":2,"passed":false,"why":"again"}]}`, 1), ""},
		{"one point twice, differently", strings.Replace(good, "]}", `,{"n":1,"passed":false}]}`, 1), "point 1 twice, differently"},
		{"a point short", `{"points":[{"n":1,"passed":true}]}`, "no verdict on point 2 of 2"},
		{"a point short, one twice", `{"points":[{"n":1,"passed":true},{"n":1,"passed":true}]}`, "no verdict on point 2 of 2"},
		{"a point short, one out of range", `{"points":[{"n":1,"passed":true},{"n":3,"passed":true}]}`, "no verdict on point 2 of 2"},
		{"no verdict", `{"points":[{"n":1,"passed":true},{"n":2}]}`, "no verdict on point 2"},
		{"unfinished", `{"points":[{"n":1,"passed":true},{"n":2,"pas`, "not the JSON asked for"},
		{"prose", "Both are fine.", "no JSON"},
	} {
		llm := &scriptedLLM{outputs: []string{tc.reply, tc.reply}}
		got, err := (&LLMJudge{LLM: llm}).GradePoints(context.Background(), pointsTask(2), "resp", nil)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil || llm.calls != 2 {
				t.Errorf("%s: %v, %v after %d calls, want %q after one retry", tc.name, got, err, llm.calls, tc.wantErr)
			}
			continue
		}
		if err != nil || len(got) != 2 || !got[0].Passed || got[1].Passed || got[1].Point != "fact 2 is named" || got[1].Why != "no cost is given" || llm.calls != 1 {
			t.Errorf("%s: %+v, %v after %d calls", tc.name, got, err, llm.calls)
		}
	}
}

type cutOffLLM struct{ scriptedLLM }

func (c *cutOffLLM) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	resp, err := c.scriptedLLM.Generate(ctx, req)
	resp.FinishReason = "length"
	return resp, err
}

func TestGradePoints_AReplyThatWasCutOffIsNoVerdict(t *testing.T) {
	reply := `{"points":[{"n":1,"passed":true}]}`
	llm := &cutOffLLM{scriptedLLM{outputs: []string{reply, reply}}}
	if _, err := (&LLMJudge{LLM: llm}).GradePoints(context.Background(), pointsTask(1), "resp", nil); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("err = %v", err)
	}
}

func TestRenderPointsPrompt_DoesNotExpandWhatTheAgentWrote(t *testing.T) {
	got := renderPointsPrompt(pointsTask(2), "see {{POINTS}}", []FixtureToolCall{{Tool: "os_exec", Args: "ls"}})
	for _, want := range []string{"see {{POINTS}}", "- os_exec ls", "1. fact 1 is named\n2. fact 2 is named\n", "Find the leak."} {
		if !strings.Contains(got, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, got)
		}
	}
}

type fakePointGrader struct {
	errJudge
	passed int
	err    error
}

func (f fakePointGrader) GradePoints(_ context.Context, t *Task, _ string, _ []FixtureToolCall) ([]PointResult, error) {
	var out []PointResult
	for i, p := range t.Expected.Points {
		out = append(out, PointResult{Point: p, Passed: i < f.passed, Why: "looked"})
	}
	return out, f.err
}

func pointsHarness(g Grader) *Harness {
	return &Harness{Grader: g, AgentFactory: func(context.Context, string) (AgentRunner, func() error, error) {
		return ten197Runner{}, nil, nil
	}}
}

func TestRunLive_ScoresThePointsThatPassed(t *testing.T) {
	ctx := context.Background()
	res := pointsHarness(fakePointGrader{passed: 5}).runOne(ctx, pointsTask(8))
	if res.Passed || res.Ungraded || res.Score != 62.5 || len(res.Points) != 8 || len(res.Failures) != 3 {
		t.Fatalf("5 of 8 = %+v", res)
	}
	var out strings.Builder
	WriteTerminal(&out, &Report{Subset: SubsetOwn, Results: []TaskResult{res}})
	for _, want := range []string{"points 5/8", "point 6: fact 6 is named (looked)", "point 8:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	if res := pointsHarness(fakePointGrader{passed: 8}).runOne(ctx, pointsTask(8)); !res.Passed || res.Score != 100 || len(res.Failures) != 0 {
		t.Fatalf("8 of 8 = %+v", res)
	}
	for name, g := range map[string]Grader{"a grader error": fakePointGrader{err: errors.New("down")}, "a grader without points": errJudge{}} {
		if res := pointsHarness(g).runOne(ctx, pointsTask(8)); !res.Ungraded || res.Passed || res.Points != nil {
			t.Errorf("%s = %+v", name, res)
		}
	}
}

func TestRunLive_ARunThatFailsBeforeGradingFailsEveryPoint(t *testing.T) {
	task := pointsTask(3)
	task.Expected.MustCall = []ExpectedToolCall{{Tool: "os_exec"}}
	res := pointsHarness(fakePointGrader{passed: 3}).runOne(context.Background(), task)
	if res.Passed || res.Ungraded || res.Score != 0 || len(res.Points) != 3 || passedPoints(res.Points) != 0 {
		t.Fatalf("a missed gate = %+v", res)
	}
}

func TestLoadTask_Hidden(t *testing.T) {
	good := "expected:\n  points: [a, b, c]\n"
	for _, tc := range []struct{ name, extra, wantErr string }{
		{"two of three", good + "  hidden: [3, 1]\n", ""},
		{"an empty list", good + "  hidden: []\n", ""},
		{"no points", "expected:\n  rubric: {criterion: good}\n  rubric_min_score: 3\n  hidden: [1]\n", "requires expected.points"},
		{"zero", good + "  hidden: [0]\n", "holds 0, but the points are 1 to 3"},
		{"past the end", good + "  hidden: [4]\n", "holds 4, but the points are 1 to 3"},
		{"twice", good + "  hidden: [2, 2]\n", "holds 2 twice"},
		{"all of them", good + "  hidden: [1, 2, 3]\n", "at least one must stay shown"},
	} {
		_, err := LoadTask([]byte(pointsYAML("own-x", tc.extra)), "x.yaml")
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

func hiddenOf(task *Task) string {
	var out []int
	for n := range len(task.Expected.Points) + 2 {
		if task.PointHidden(n) {
			out = append(out, n)
		}
	}
	return fmt.Sprint(out)
}

func TestPointHidden(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		points   int
		hidden   []int
		want     string
	}{
		{"a list", "own-b", 4, []int{4, 2}, "[2 4]"},
		{"a list beats the id", "own-a", 4, []int{1}, "[1]"},
		{"an empty list beats the id", "own-a", 4, []int{}, "[]"},
		{"an id with an odd hash", "own-a", 3, nil, "[1 2 3]"},
		{"an id with an even hash", "own-b", 3, nil, "[]"},
		{"no points", "own-a", 0, nil, "[]"},
	} {
		task := pointsTask(tc.points)
		task.ID, task.Expected.Hidden = tc.id, tc.hidden
		if got := hiddenOf(task); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func hiddenResults(points []PointResult) string {
	var out []int
	for i, p := range points {
		if p.Hidden {
			out = append(out, i+1)
		}
	}
	return fmt.Sprint(out)
}

func TestHiddenPoints_AreMarkedAndStillCount(t *testing.T) {
	ctx := context.Background()
	task := pointsTask(8)
	task.Expected.Hidden = []int{4, 6, 8}
	res := pointsHarness(fakePointGrader{passed: 5}).runOne(ctx, task)
	if hiddenResults(res.Points) != "[4 6 8]" || res.Score != 62.5 {
		t.Fatalf("graded = %+v", res)
	}
	var out strings.Builder
	WriteTerminal(&out, &Report{Subset: SubsetOwn, Results: []TaskResult{res}})
	if want := "points 5/8 (shown 4/5, held back 1/3)\n"; !strings.Contains(out.String(), want) {
		t.Errorf("the report lacks %q:\n%s", want, out.String())
	}
	if got := PointsSummary([]PointResult{{Passed: true}, {}}); got != "points 1/2" {
		t.Errorf("with nothing held back: %q", got)
	}
	task.Expected.MustCall = []ExpectedToolCall{{Tool: "os_exec"}}
	if res := pointsHarness(fakePointGrader{passed: 8}).runOne(ctx, task); len(res.Points) != 8 || hiddenResults(res.Points) != "[4 6 8]" {
		t.Errorf("a missed gate = %+v", res)
	}

	work := workTask(4)
	work.Expected.Hidden = []int{2}
	for name, delivered := range map[string]WorkOutcome{"files": oneFile, "no files": {Response: "done"}} {
		res := (&Harness{Grader: fakeWorkGrader{}, WorkRunner: delivering(delivered, nil)}).runOne(ctx, work)
		if len(res.Points) != 4 || hiddenResults(res.Points) != "[2]" {
			t.Errorf("work, %s = %+v", name, res)
		}
	}
}
