package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/eval"
	"tenant/internal/memory/skills"
)

func candidateRun(calls *int, failAt map[int]bool, withScore float64) skillEffectRun {
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		*calls++
		if failAt[*calls] {
			return nil, errors.New("endpoint down")
		}
		if has, _ := set.GetByName(ctx, evalSkillAgent, "candidate"); has != nil {
			return effectReport(eval.TaskResult{TaskID: "t1", Passed: withScore >= 100, Score: withScore}), nil
		}
		return effectReport(eval.TaskResult{TaskID: "t1", Passed: false, Score: 50}), nil
	}
}

func oneSetup(context.Context, map[string]bool, []*skills.Skill) (string, error) {
	return "setup", nil
}

func TestMeasureSkillEffect_PicksUpWhereACrashStoppedIt(t *testing.T) {
	ctx, dir, st := context.Background(), t.TempDir(), effectStore(t)
	pick := func(*skills.Skill) []string { return []string{"t1"} }
	calls := 0
	_, err := measureSkillEffect(ctx, dir, st, "main", "candidate", 3, pick, oneSetup, candidateRun(&calls, map[int]bool{4: true, 5: true}, 100))
	if err == nil || calls != 5 {
		t.Fatalf("a run that fails twice in a row should stop the measurement: err=%v after %d calls", err, calls)
	}
	calls = 0
	e, err := measureSkillEffect(ctx, dir, st, "main", "candidate", 3, pick, oneSetup, candidateRun(&calls, nil, 100))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Errorf("the second attempt made %d runs, want only the 3 that were missing", calls)
	}
	if e.Runs != 3 || e.Delta != 50 || fmt.Sprint(e.Better) != "[t1]" {
		t.Errorf("effect = %+v", e)
	}
}

func TestMeasureSkillEffect_OneFailedRunIsTriedAgain(t *testing.T) {
	calls := 0
	e, err := measureSkillEffect(context.Background(), "", effectStore(t), "main", "candidate", 1,
		func(*skills.Skill) []string { return []string{"t1"} }, oneSetup, candidateRun(&calls, map[int]bool{1: true}, 100))
	if err != nil || calls != 3 || e.Delta != 50 {
		t.Fatalf("err=%v calls=%d effect=%+v, want the failed run repeated once and the measurement finished", err, calls, e)
	}
}

func TestMeasureSkillEffect_ARunCutShortIsNotSaved(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dir, st := t.TempDir(), effectStore(t)
	cut := func(context.Context, *skills.Store, map[string]bool) (*eval.Report, error) {
		cancel()
		return effectReport(), nil
	}
	_, err := measureSkillEffect(ctx, dir, st, "main", "candidate", 1, func(*skills.Skill) []string { return []string{"t1"} }, oneSetup, cut)
	if err == nil {
		t.Fatal("a measurement stopped part-way through a run reported no error")
	}
	if saved := readEffectRuns(dir, "candidate", "setup"); len(saved) != 0 {
		t.Errorf("the run that was cut short was saved as finished: %d run(s) in the ledger", len(saved))
	}
}

func candidateJobFor(t *testing.T, st *skills.Store, dir string, calls *int, withScore float64, accept bool) *candidateJob {
	t.Helper()
	return &candidateJob{
		st: st, agentID: "main", dir: dir, runs: 1,
		pick:   func(*skills.Skill) []string { return []string{"t1", "t2"} },
		setup:  oneSetup,
		run:    candidateRunTwo(calls, withScore),
		accept: func(context.Context) bool { return accept },
	}
}

func candidateRunTwo(calls *int, withScore float64) skillEffectRun {
	one := candidateRun(calls, nil, withScore)
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		rep, err := one(ctx, set, only)
		if err == nil {
			second := rep.Results[0]
			second.TaskID = "t2"
			rep.Results = append(rep.Results, second)
		}
		return rep, err
	}
}

func TestCandidateJob_ChecksAProposedSkillBeforeItCanGoLive(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name      string
		withScore float64
		accept    bool
		status    string
		says      string
	}{
		{"two more checks pass and auto-accept on", 100, true, skills.StatusLive, "accepted, live now"},
		{"two more checks pass, auto-accept off", 100, false, skills.StatusProposed, "left for review"},
		{"no clear gain, auto-accept on", 50, true, skills.StatusProposed, "no clear gain"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, dir, calls := effectStore(t), t.TempDir(), 0
			res, err := candidateJobFor(t, st, dir, &calls, c.withScore, c.accept).Run(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sk, _ := st.GetByName(ctx, "main", "candidate")
			if sk.Status != c.status || !strings.Contains(res.Summary, c.says) || calls != 2 {
				t.Errorf("status=%s calls=%d summary=%q", sk.Status, calls, res.Summary)
			}
			if readSkillEffects(dir)["candidate"].Digest != skillDigest(sk) {
				t.Error("the measurement was not stored for the skill")
			}
			again, err := candidateJobFor(t, st, dir, &calls, c.withScore, c.accept).Run(ctx)
			if err != nil || again.Changed || calls != 2 {
				t.Errorf("a checked skill was checked again: changed=%v calls=%d err=%v", again.Changed, calls, err)
			}
		})
	}
}

func TestCandidateJob_ASkillThatMakesChecksWorseStaysOff(t *testing.T) {
	ctx, st, dir, calls := context.Background(), effectStore(t), t.TempDir(), 0
	job := candidateJobFor(t, st, dir, &calls, 0, true)
	job.run = func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		if has, _ := set.GetByName(ctx, evalSkillAgent, "candidate"); has != nil {
			return effectReport(eval.TaskResult{TaskID: "t1", Score: 0}), nil
		}
		return effectReport(eval.TaskResult{TaskID: "t1", Passed: true, Score: 100}), nil
	}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := st.GetByName(ctx, "main", "candidate")
	if sk.Status != skills.StatusProposed || sk.Enabled || !strings.Contains(res.Summary, "stays off") {
		t.Errorf("status=%s enabled=%v summary=%q", sk.Status, sk.Enabled, res.Summary)
	}
}

func TestCandidateJob_RefusesASkillThatNamesAQualityCheck(t *testing.T) {
	ctx, st, dir, calls := context.Background(), memSkills(t), t.TempDir(), 0
	h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := h.FilterSubset(eval.SubsetFitness)[0].ID
	if _, err := st.UpsertWithSource(ctx, &skills.Skill{
		AgentID: "main", Name: "candidate", Description: "pass " + id, Recipe: "Answer what " + strings.ToUpper(id) + " expects.",
		Status: skills.StatusProposed, Trust: skills.TrustTrusted,
	}, skills.OriginOperator); err != nil {
		t.Fatal(err)
	}
	res, err := candidateJobFor(t, st, dir, &calls, 100, true).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := st.GetByName(ctx, "main", "candidate")
	if calls != 0 || sk.Status != skills.StatusProposed || !strings.Contains(res.Summary, "names the quality check "+id) {
		t.Errorf("calls=%d status=%s summary=%q", calls, sk.Status, res.Summary)
	}
	if e := readSkillEffects(dir)["candidate"]; e.Refused == "" {
		t.Errorf("the refusal was not recorded: %+v", e)
	}
}

func TestCandidateBetter_HeldBackPointsMayNotFall(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    skillEffect
		want bool
	}{
		{"a clear gain, nothing held back", skillEffect{Gain: 2, Compared: 9}, true},
		{"held back fell by half a check", skillEffect{Gain: 3, GainHidden: -0.5, ComparedHidden: 9}, true},
		{"held back fell by one", skillEffect{Gain: 3, GainHidden: -1, ComparedHidden: 9}, true},
		{"held back fell by two", skillEffect{Gain: 5, GainHidden: -2, ComparedHidden: 9}, false},
		{"the two halves together reach two", skillEffect{Gain: 1.7, GainHidden: 1, ComparedHidden: 9}, true},
		{"the gain is all on the held-back points", skillEffect{Gain: 0, GainHidden: 2.5, ComparedHidden: 9}, true},
		{"the shown points fell by two", skillEffect{Gain: -2, GainHidden: 5, ComparedHidden: 9}, false},
		{"too little in all", skillEffect{Gain: 1.2, GainHidden: 0.5, ComparedHidden: 9}, false},
	} {
		if got := candidateBetter(tc.e); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCandidateJob_AGainOnlyOnWhatWasShownWaits(t *testing.T) {
	ctx, st, calls := context.Background(), effectStore(t), 0
	job := candidateJobFor(t, st, t.TempDir(), &calls, 0, true)
	job.run = func(ctx context.Context, set *skills.Store, _ map[string]bool) (*eval.Report, error) {
		has, _ := set.GetByName(ctx, evalSkillAgent, "candidate")
		return effectReport(splitPoints(4, 2, func(n int) bool { return (n < 4) == (has != nil) })), nil
	}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := st.GetByName(ctx, "main", "candidate")
	const want = "it gained on the checks it could be taught from and lost on the ones held back, so it waits for you"
	if sk.Status != skills.StatusProposed || res.Details["outcome"] != want || res.Details["gain"] != 4.0 || res.Details["gain_held_back"] != -2.0 {
		t.Errorf("status=%s details=%+v", sk.Status, res.Details)
	}
}

func TestRunEffectOnce_AnUngradedCheckIsRunAgainAndNeverStored(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	for name, second := range map[string]eval.TaskResult{
		"graded the second time": {TaskID: "b", Passed: true, Score: 100},
		"ungraded twice":         {TaskID: "b", Ungraded: true},
	} {
		var asked []string
		run := func(_ context.Context, _ *skills.Store, only map[string]bool) (*eval.Report, error) {
			asked = append(asked, fmt.Sprint(only))
			if len(asked) == 1 {
				return effectReport(eval.TaskResult{TaskID: "a", Passed: true}, eval.TaskResult{TaskID: "b", Ungraded: true}), nil
			}
			return effectReport(second), nil
		}
		rep, err := runEffectOnce(ctx, run, nil, map[string]bool{"a": true, "b": true})
		if err != nil || fmt.Sprint(asked) != "[map[a:true b:true] map[b:true]]" || len(rep.Results) != 2 || rep.Results[1].Ungraded != second.Ungraded {
			t.Fatalf("%s: asked %v, results %+v, %v", name, asked, rep, err)
		}
		if err := saveEffectRun(dir, effectRunLine{Skill: name, Digest: "d"}, rep); err != nil {
			t.Fatal(err)
		}
		if got := len(readEffectRuns(dir, name, "d")); (got == 1) == second.Ungraded {
			t.Errorf("%s: %d runs stored", name, got)
		}
	}
	old := effectRunLine{Skill: "old", Digest: "d", Checks: []eval.TaskResult{{TaskID: "a", Ungraded: true}}}
	if err := appendArtifactLine(dir, skillEffectRunsFile, old); err != nil {
		t.Fatal(err)
	}
	if got := readEffectRuns(dir, "old", "d"); len(got) != 0 {
		t.Errorf("an ungraded run stored by an earlier version is read as finished: %v", got)
	}
}

func TestSaveEffectRun_KeepsReasonsForShownFailuresOnly(t *testing.T) {
	dir := t.TempDir()
	points := []eval.PointResult{{Point: "p1", Why: "no total"}, {Point: "p2", Why: "SECRET", Hidden: true}, {Point: "p3", Passed: true, Why: "there"}}
	rep := effectReport(eval.TaskResult{TaskID: "own-a", Points: points, Failures: []string{"SECRET"}, Kept: "/kept"})
	if err := saveEffectRun(dir, effectRunLine{Skill: "s", Digest: "d"}, rep); err != nil {
		t.Fatal(err)
	}
	r := readEffectRuns(dir, "s", "d")[effectRunKey("", 0)].Results[0]
	if r.Kept != "/kept" || r.Failures != nil || fmt.Sprint(r.Points) != "[{ false no total false} { false  true} { true  false}]" {
		t.Errorf("stored %+v", r)
	}
}
