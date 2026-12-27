package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
)

func effectReport(results ...eval.TaskResult) *eval.Report { return &eval.Report{Results: results} }

func putSkill(t *testing.T, st *skills.Store, agentID, name, status, trust string, enabled bool) {
	t.Helper()
	ctx := context.Background()
	id, err := st.UpsertWithSource(ctx, &skills.Skill{
		AgentID: agentID, Name: name, Description: "when " + name + " fits", Recipe: "1. Do " + name + ".",
		Status: status, Enabled: enabled, Trust: trust,
	}, skills.OriginOperator)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled && status == skills.StatusLive {
		if err := st.SetEnabled(ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}
}

func skillNames(t *testing.T, st *skills.Store) string {
	t.Helper()
	list, err := st.List(context.Background(), skills.ListFilter{AgentID: evalSkillAgent, IncludeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sk := range list {
		if ok, why := sk.Eligible(nil); !ok {
			t.Errorf("%s is in a measured set but could not be used: %s", sk.Name, why)
		}
		names = append(names, sk.Name)
	}
	return strings.Join(names, " ")
}

func effectStore(t *testing.T) *skills.Store {
	t.Helper()
	st := memSkills(t)
	putSkill(t, st, "main", "base", skills.StatusLive, skills.TrustTrusted, true)
	putSkill(t, st, "main", "unreviewed", skills.StatusLive, skills.TrustUntrusted, true)
	putSkill(t, st, "main", "switched-off", skills.StatusLive, skills.TrustTrusted, false)
	putSkill(t, st, "main", "candidate", skills.StatusProposed, skills.TrustTrusted, false)
	putSkill(t, st, "other", "foreign", skills.StatusLive, skills.TrustTrusted, true)
	return st
}

func TestCompareSkillRuns(t *testing.T) {
	without := effectReport(
		eval.TaskResult{TaskID: "a", Score: 50},
		eval.TaskResult{TaskID: "b", Passed: true, Score: 100},
		eval.TaskResult{TaskID: "c", Passed: true, Score: 80},
		eval.TaskResult{TaskID: "d", Skipped: true},
		eval.TaskResult{TaskID: "e", Passed: true, Score: 100},
	)
	with := effectReport(
		eval.TaskResult{TaskID: "a", Passed: true, Score: 90},
		eval.TaskResult{TaskID: "b", Score: 0},
		eval.TaskResult{TaskID: "c", Passed: true, Score: 100},
		eval.TaskResult{TaskID: "d", Passed: true, Score: 100},
		eval.TaskResult{TaskID: "e", Ungraded: true},
	)
	e := compareSkillRuns([]*eval.Report{without}, []*eval.Report{with})
	if e.Compared != 3 || e.Runs != 1 || fmt.Sprint(e.Better) != "[a]" || fmt.Sprint(e.Worse) != "[b]" {
		t.Fatalf("compared %d, runs %d, better %v, worse %v", e.Compared, e.Runs, e.Better, e.Worse)
	}
	if got := fmt.Sprintf("%.2f %.2f %+.2f", e.Without, e.With, e.Delta); got != "76.67 63.33 -13.33" {
		t.Fatalf("without, with, delta = %s", got)
	}
	e.Skill = "candidate"
	if line := e.Line(); line != "candidate: -13.3 points and +0.0 checks passed a run over 3 checks, each side run once (with it 63.3, without it 76.7); better: a; worse: b" {
		t.Fatalf("line = %q", line)
	}
}

func TestCompareSkillRuns_ACheckCountsOnlyWhenItChangesInMostRuns(t *testing.T) {
	pass := func(id string) eval.TaskResult { return eval.TaskResult{TaskID: id, Passed: true, Score: 100} }
	fail := func(id string) eval.TaskResult { return eval.TaskResult{TaskID: id} }
	without := []*eval.Report{
		effectReport(pass("steady"), pass("wobbly"), pass("broken"), fail("fixed")),
		effectReport(pass("steady"), pass("wobbly"), pass("broken"), fail("fixed")),
		effectReport(pass("steady"), fail("wobbly"), pass("broken"), pass("fixed")),
	}
	with := []*eval.Report{
		effectReport(pass("steady"), fail("wobbly"), fail("broken"), pass("fixed")),
		effectReport(pass("steady"), pass("wobbly"), fail("broken"), pass("fixed")),
		effectReport(pass("steady"), pass("wobbly"), fail("broken"), pass("fixed")),
	}
	e := compareSkillRuns(without, with)
	if e.Runs != 3 || e.Compared != 4 || fmt.Sprint(e.Better) != "[fixed]" || fmt.Sprint(e.Worse) != "[broken]" {
		t.Fatalf("runs %d, compared %d, better %v, worse %v: a check that fails one run in three on both sides is not a change", e.Runs, e.Compared, e.Better, e.Worse)
	}
	e.Skill = "candidate"
	if !strings.Contains(e.Line(), "each side run 3 times") {
		t.Fatalf("line = %q", e.Line())
	}
}

func TestSkillSets_TheSkillIsTheOnlyDifference(t *testing.T) {
	ctx := context.Background()
	st := effectStore(t)

	without, with, target, err := skillSets(ctx, st, "main", "candidate")
	if err != nil {
		t.Fatal(err)
	}
	defer without.Close()
	defer with.Close()
	if a, b := skillNames(t, without), skillNames(t, with); a != "base" || b != "base candidate" || target.Name != "candidate" {
		t.Fatalf("for a proposed skill: without %q, with %q, target %q", a, b, target.Name)
	}

	without2, with2, _, err := skillSets(ctx, st, "main", "base")
	if err != nil {
		t.Fatal(err)
	}
	defer without2.Close()
	defer with2.Close()
	if a, b := skillNames(t, without2), skillNames(t, with2); a != "" || b != "base" {
		t.Fatalf("for a skill in use: without %q, with %q", a, b)
	}

	if _, _, _, err := skillSets(ctx, st, "main", "nobody"); err == nil {
		t.Fatal("a skill that does not exist was accepted")
	}
}

func TestMeasureSkillEffect_RunsTheSameChecksWithAndWithoutTheSkill(t *testing.T) {
	ctx := context.Background()
	st := effectStore(t)
	var runs []string
	run := func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		has, _ := set.GetByName(ctx, evalSkillAgent, "candidate")
		runs = append(runs, fmt.Sprintf("%v/%v/%v", has != nil, only["t1"], len(only)))
		if has != nil {
			return effectReport(eval.TaskResult{TaskID: "t1", Passed: true, Score: 100}, eval.TaskResult{TaskID: "t2", Passed: true, Score: 100}), nil
		}
		return effectReport(eval.TaskResult{TaskID: "t1", Score: 50}, eval.TaskResult{TaskID: "t2", Passed: true, Score: 100}), nil
	}
	pick := func(*skills.Skill) []string { return []string{"t1", "t2"} }

	e, err := measureSkillEffect(ctx, "", st, "main", "candidate", 1, pick, oneSetup, run)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(runs) != "[false/true/2 true/true/2]" {
		t.Fatalf("runs = %v, want one without the skill, then one with it, on the same two checks", runs)
	}
	target, _ := st.GetByName(ctx, "main", "candidate")
	if e.Skill != "candidate" || e.Delta != 25 || e.Compared != 2 || fmt.Sprint(e.Better) != "[t1]" || len(e.Worse) != 0 || e.Digest != skillDigest(target) {
		t.Fatalf("effect = %+v", e)
	}
	if _, err := time.Parse(time.RFC3339, e.TS); err != nil {
		t.Fatalf("time %q: %v", e.TS, err)
	}

	runs = nil
	e, err = measureSkillEffect(ctx, "", st, "main", "candidate", 3, pick, oneSetup, run)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(runs) != "[false/true/2 true/true/2 false/true/2 true/true/2 false/true/2 true/true/2]" || e.Runs != 3 || e.Delta != 25 || fmt.Sprint(e.Better) != "[t1]" {
		t.Fatalf("three runs a side: runs = %v, effect = %+v", runs, e)
	}

	down := errors.New("endpoint down")
	if _, err := measureSkillEffect(ctx, "", st, "main", "candidate", 1, pick, oneSetup, func(context.Context, *skills.Store, map[string]bool) (*eval.Report, error) { return nil, down }); !errors.Is(err, down) {
		t.Fatalf("a failed run: %v", err)
	}
	if _, err := measureSkillEffect(ctx, "", st, "main", "candidate", 1, func(*skills.Skill) []string { return nil }, oneSetup, run); err == nil {
		t.Fatal("measuring with no checks should be refused")
	}
	ungraded := func(context.Context, *skills.Store, map[string]bool) (*eval.Report, error) {
		return effectReport(eval.TaskResult{TaskID: "t1", Ungraded: true}), nil
	}
	if _, err := measureSkillEffect(ctx, "", st, "main", "candidate", 1, pick, oneSetup, ungraded); err == nil {
		t.Fatal("two runs with nothing graded cannot be compared")
	}
}

func TestSkillEffectsFile_KeepsTheLatestForEachSkill(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "eval-artifacts")
	if got := readSkillEffects(dir); got == nil || len(got) != 0 {
		t.Fatalf("no file yet: %v", got)
	}
	for _, e := range []skillEffect{{Skill: "a", Delta: 1, Digest: "d1"}, {Skill: "b", Delta: 2}, {Skill: "a", Delta: -3, Digest: "d2", Worse: []string{"t9"}}} {
		if err := appendSkillEffect(dir, e); err != nil {
			t.Fatal(err)
		}
	}
	got := readSkillEffects(dir)
	if len(got) != 2 || got["a"].Delta != -3 || got["a"].Digest != "d2" || fmt.Sprint(got["a"].Worse) != "[t9]" || got["b"].Delta != 2 {
		t.Fatalf("effects = %+v", got)
	}
}

func TestEvalSkills_ACheckRunCarriesTheSet(t *testing.T) {
	ctx := context.Background()
	st := memSkills(t)
	putSkill(t, st, evalSkillAgent, "base", skills.StatusLive, skills.TrustTrusted, true)

	tr, err := openEvalTaskWith(ctx, st, "eval-x", &eval.Task{}, &stubSurface{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	if _, ok := tr.tools.Get(agent.SkillReadTool); !ok {
		t.Fatal("the check's agent has no skill_read")
	}
	out, isErr, err := tr.disp.Dispatch(ctx, model.ToolCall{Name: agent.SkillReadTool, Arguments: json.RawMessage(`{"name":"base"}`)})
	if err != nil || isErr || !strings.Contains(out, "1. Do base.") {
		t.Fatalf("skill_read = %q, %v, %v", out, isErr, err)
	}
	cards, err := evalSkillSource(&eval.Task{}, st).RetrieveSkills(ctx, nil, 3)
	if err != nil || len(cards) != 1 || cards[0].Name != "base" {
		t.Fatalf("skills offered = %+v, %v", cards, err)
	}

	if evalSkillSource(&eval.Task{}, nil) != nil {
		t.Fatal("a check run with no set should offer what its task carries, here nothing")
	}
	bare, err := openEvalTaskWith(ctx, nil, "eval-x", &eval.Task{}, &stubSurface{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bare.close()
	if _, ok := bare.tools.Get(agent.SkillReadTool); ok {
		t.Fatal("a check run with no set has skill_read")
	}
}

func TestSkillEffectTasks_AreFitnessChecksUpToTheLimit(t *testing.T) {
	ctx := context.Background()
	all := skillEffectTasks(ctx, "", nil, nil, 0)
	few := skillEffectTasks(ctx, "", nil, nil, 5)
	if len(all) < 10 || len(few) != 5 || fmt.Sprint(few) != fmt.Sprint(all[:5]) {
		t.Fatalf("all %d checks, first five %v", len(all), few)
	}
	for _, id := range all {
		if !strings.HasPrefix(id, "fitness-") {
			t.Fatalf("%s is not a fitness check", id)
		}
	}
}

func TestSkillEffects_ShowsTheCurrentVersionAndWhatIsRunning(t *testing.T) {
	ctx := context.Background()
	c := &commonFlags{agent: "main", dataDir: t.TempDir()}
	st := effectStore(t)
	base, _ := st.GetByName(ctx, "main", "base")
	dir := filepath.Join(c.dataDir, "eval-artifacts")
	for _, e := range []skillEffect{
		{Skill: "base", Digest: skillDigest(base), Delta: 2.5, Compared: 12, Better: []string{"t1"}, TS: "2026-12-23T23:40:00Z"},
		{Skill: "candidate", Digest: "an-older-version", Delta: 9},
	} {
		if err := appendSkillEffect(dir, e); err != nil {
			t.Fatal(err)
		}
	}
	m := &skillEffects{c: c, st: st, base: ctx}
	v := m.views()
	if got := v["base"]; !got.Measured || got.Delta != 2.5 || got.Compared != 12 || fmt.Sprint(got.Better) != "[t1]" || got.When == "" || got.When == "2026-12-23T23:40:00Z" {
		t.Fatalf("base = %+v", got)
	}
	if _, stale := v["candidate"]; stale {
		t.Fatal("a measurement of an earlier version of the skill is shown")
	}

	m.running, m.failed = "candidate", map[string]string{"base": "the model did not answer"}
	v = m.views()
	if !v["candidate"].Running || v["candidate"].Measured || v["base"].Failed != "the model did not answer" || !v["base"].Measured {
		t.Fatalf("views = %+v", v)
	}
	if _, err := m.measure("base"); err == nil || !strings.Contains(err.Error(), "Already measuring candidate") {
		t.Fatalf("a second measurement: %v", err)
	}

	var none *skillEffects
	if none.views() != nil {
		t.Fatal("a Tenant without skills should report that it cannot measure")
	}
	if _, err := none.measure("base"); err == nil {
		t.Fatal("a Tenant without skills started a measurement")
	}
}

func splitPoints(shown, hidden int, passed func(n int) bool) eval.TaskResult {
	r := eval.TaskResult{TaskID: "own-a"}
	for n := range shown + hidden {
		r.Points = append(r.Points, eval.PointResult{Passed: passed(n), Hidden: n >= shown})
	}
	return r
}

func TestCompareSkillRuns_CountsHeldBackPointsApart(t *testing.T) {
	plain := func(ok bool) eval.TaskResult { return eval.TaskResult{TaskID: "fitness-1", Passed: ok} }
	without := []*eval.Report{effectReport(splitPoints(3, 2, func(n int) bool { return n >= 3 }), plain(false))}
	with := []*eval.Report{effectReport(splitPoints(3, 2, func(n int) bool { return n < 4 }), plain(true))}
	e := compareSkillRuns(without, with)
	if e.Gain != 4 || e.Compared != 4 || e.GainHidden != -1 || e.ComparedHidden != 2 || len(e.Better) != 4 || len(e.Worse) != 1 {
		t.Fatalf("effect = %+v", e)
	}
	e.Skill = "s"
	if want := "s: +33.3 points and +4.0 checks a run on 4 shown, -1.0 on 2 held back, each side run once ("; !strings.HasPrefix(e.Line(), want) {
		t.Errorf("line = %q\nwant   %q", e.Line(), want)
	}
	thirds := func(passes int) (out []*eval.Report) {
		for run := range 3 {
			out = append(out, effectReport(splitPoints(1, 3, func(int) bool { return run < passes })))
		}
		return out
	}
	if e := compareSkillRuns(thirds(3), thirds(2)); e.GainHidden != -1 {
		t.Errorf("three points down a third each = %v, want exactly -1", e.GainHidden)
	}
}

func TestEffectRuns_KeepWhichPointsWereHeldBack(t *testing.T) {
	dir := t.TempDir()
	if err := saveEffectRun(dir, effectRunLine{Skill: "s", Digest: "d", Side: "with"}, effectReport(splitPoints(1, 1, func(int) bool { return true }))); err != nil {
		t.Fatal(err)
	}
	got := tallyChecks([]*eval.Report{readEffectRuns(dir, "s", "d")[effectRunKey("with", 0)]})
	if len(got) != 2 || got["own-a#1"].hidden || !got["own-a#2"].hidden {
		t.Fatalf("tallies = %+v", got)
	}
}

func TestMeasureSkillEffect_AnswersWhenEveryPointIsHeldBack(t *testing.T) {
	run := func(context.Context, *skills.Store, map[string]bool) (*eval.Report, error) {
		return effectReport(splitPoints(0, 2, func(int) bool { return true })), nil
	}
	e, err := measureSkillEffect(context.Background(), "", effectStore(t), "main", "candidate", 1, func(*skills.Skill) []string { return []string{"own-a"} }, oneSetup, run)
	if err != nil || e.Compared != 0 || e.ComparedHidden != 2 {
		t.Fatalf("%+v, %v", e, err)
	}
}
