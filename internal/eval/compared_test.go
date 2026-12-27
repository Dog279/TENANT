package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestLoadTask_WithoutPoints(t *testing.T) {
	fitness := func(s string) string { return strings.Replace(s, "subset: own", "subset: fitness", 1) }
	for _, tc := range []struct{ name, body, wantErr string }{
		{"work", pointsYAML("own-x", "work: {}\n"), ""},
		{"an answer", pointsYAML("own-x", ""), ""},
		{"held back", pointsYAML("own-x", "held_back: true\n"), ""},
		{"fitness", fitness(pointsYAML("x", "")), "requires expected.rubric (anchored) or expected.points"},
		{"held back with points", pointsYAML("own-x", "held_back: true\nexpected:\n  points: [a]\n"), "expected.hidden"},
		{"rollouts", pointsYAML("own-x", "rollouts: 3\n"), "runs once"},
	} {
		_, err := LoadTask([]byte(tc.body), "x.yaml")
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestWholeHeldBack(t *testing.T) {
	yes, no := true, false
	seen := map[bool]bool{}
	for i := range 20 {
		task := &Task{ID: fmt.Sprintf("own-%d", i), Subset: SubsetOwn, Mode: ModeLive}
		byID := task.WholeHeldBack()
		seen[byID] = true
		task.HeldBack = &yes
		on := task.WholeHeldBack()
		task.HeldBack = &no
		off := task.WholeHeldBack()
		task.HeldBack, task.Expected.Points = nil, []string{"p"}
		if !on || off || task.WholeHeldBack() || task.PointHidden(1) != byID {
			t.Errorf("%s: set %t, cleared %t, with points %t, its point %t, by id %t", task.ID, on, off, task.WholeHeldBack(), task.PointHidden(1), byID)
		}
	}
	if len(seen) != 2 {
		t.Error("the id should hold some checks back and show others")
	}
	if data, err := json.Marshal(&Task{ID: "own-a"}); err != nil || strings.Contains(string(data), "HeldBack") {
		t.Errorf("an unset held_back must leave the digest of an older check as it was: %s, %v", data, err)
	}
}

func TestRunOne_WithoutPoints(t *testing.T) {
	work, answer := workTask(0), pointsTask(0)
	kept := oneFile
	kept.Kept = "/kept/work"
	says := func(text string) AgentFactory {
		return func(context.Context, string) (AgentRunner, func() error, error) {
			return answering(text), nil, nil
		}
	}
	keep := func(_ context.Context, _ *Task, text string) string { return "/kept/" + text }
	for _, tc := range []struct {
		name     string
		task     *Task
		h        *Harness
		passed   bool
		compared bool
		kept     string
	}{
		{"work", work, &Harness{WorkRunner: delivering(kept, nil)}, true, true, "/kept/work"},
		{"no files", work, &Harness{WorkRunner: delivering(WorkOutcome{Response: "done"}, nil)}, false, true, ""},
		{"a broken run", work, &Harness{WorkRunner: delivering(oneFile, errors.New("boom"))}, false, false, ""},
		{"switched off", work, &Harness{}, false, false, ""},
		{"an answer", answer, &Harness{AgentFactory: says("fixed"), KeepAnswer: keep}, true, true, "/kept/fixed"},
		{"no answer", answer, &Harness{AgentFactory: says(" "), KeepAnswer: keep}, false, true, ""},
	} {
		tc.h.Grader = fakePointGrader{passed: 9}
		res := tc.h.runOne(context.Background(), tc.task)
		score := 0.0
		if tc.passed {
			score = 100
		}
		if res.Passed != tc.passed || res.Compared != tc.compared || res.Score != score || res.Points != nil || res.Kept != tc.kept {
			t.Errorf("%s = %+v", tc.name, res)
		}
		var out strings.Builder
		WriteTerminal(&out, &Report{Subset: SubsetOwn, Results: []TaskResult{res}})
		if strings.Contains(out.String(), "judged by comparison") != tc.compared {
			t.Errorf("%s: report:\n%s", tc.name, out.String())
		}
	}
}

type answering string

func (a answering) Run(context.Context, string) (string, []FixtureToolCall, error) {
	return string(a), nil, nil
}
