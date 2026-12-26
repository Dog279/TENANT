package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/eval"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/plugins/osys"
)

const (
	draftGood = `{"self_contained":true,"why_not":"","points":["The answer names the inlet valve","It gives the pressure as 4 bar","It says the seal is worn","It recommends a new seal"]}`
	draftNot  = `{"self_contained":false,"why_not":"It leans on an earlier message.","points":[]}`
)

type draftRig struct {
	checkDrafter
	fake *testllm.Fake
	said *strings.Builder
}

func newDraftRig(t *testing.T) draftRig {
	t.Helper()
	es, err := episodic.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = es.Close() })
	reg := model.NewEmptyRegistry()
	if err := reg.Add(model.Profile{ID: "p", Role: model.RolePlanner, Model: "m", Backend: "fake", Endpoint: "http://x", ContextLength: 4000}); err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		text := draftGood
		if strings.Contains(req.Messages[1].Content, "do the same") {
			text = draftNot
		}
		return &model.GenerateResponse{Text: text, FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	said := &strings.Builder{}
	return draftRig{fake: fake, said: said, checkDrafter: checkDrafter{
		dataDir: t.TempDir(), agentID: "main", episodic: es, out: said,
		model: func() (*model.Router, model.Role, string) { return router, model.RolePlanner, "" },
	}}
}

func (r draftRig) turn(t *testing.T, prompt, run, feedback string) string {
	t.Helper()
	ctx := context.Background()
	id, err := r.episodic.Insert(ctx, &episodic.Episode{AgentID: "main", Prompt: prompt, Response: "The seal is worn.", SourceRunID: run, EmbedderID: "x", Embedding: []float32{1, 0}})
	if err != nil {
		t.Fatal(err)
	}
	if feedback != "" {
		if err := r.episodic.SetUserFeedback(ctx, id, feedback); err != nil {
			t.Fatal(err)
		}
	}
	ep, err := r.episodic.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return checkID(ep)
}

func TestCheckDraft_WritesAProposedCheckThatLoads(t *testing.T) {
	ctx, r := context.Background(), newDraftRig(t)
	prompt := "Why does the pump leak?\r\n  - look at: the \"inlet\" #1\n\n"
	id := r.turn(t, prompt, "run-1", "")
	if err := r.fromRun(ctx, "run-1"); err != nil {
		t.Fatal(err)
	}
	tasks, bad := eval.LoadOwnTasks(checksDir(r.dataDir, checksProposed))
	if len(bad) != 0 || len(tasks) != 1 {
		t.Fatalf("proposed = %v, %v\n%s", tasks, bad, r.said)
	}
	got := tasks[0]
	if got.ID != id || got.Prompt != prompt || got.Source != "run-1" || got.Description != "Why does the pump leak?" || got.Category != "own" || len(got.Expected.Points) != 4 {
		t.Fatalf("task = %+v", got)
	}
	if err := r.fromRun(ctx, "run-1"); err != nil || len(r.fake.Generated) != 1 || !strings.Contains(r.said.String(), "was already drafted") {
		t.Fatalf("a second draft of the turn: %v after %d model calls\n%s", err, len(r.fake.Generated), r.said)
	}
	if err := r.fromRun(ctx, "run-9"); err == nil || !strings.Contains(err.Error(), "no stored turn") {
		t.Fatalf("an unknown run: %v", err)
	}
}

func TestCheckDraft_ATurnThatLeansOnAnEarlierOneIsNotWritten(t *testing.T) {
	r := newDraftRig(t)
	r.turn(t, "do the same for the other pump", "run-1", "")
	if err := r.fromRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	if tasks, _ := eval.LoadOwnTasks(checksDir(r.dataDir, checksProposed)); len(tasks) != 0 || !strings.Contains(r.said.String(), "It leans on an earlier message.") {
		t.Fatalf("tasks = %v, said %s", tasks, r.said)
	}
}

func TestCheckDraft_MarkedTakesTheNewestGoodTurnsWithNoCheck(t *testing.T) {
	ctx, r := context.Background(), newDraftRig(t)
	oldest := r.turn(t, "task one", "r1", episodic.FeedbackAck)
	middle := r.turn(t, "task two", "r2", episodic.FeedbackAck)
	r.turn(t, "task bad", "r3", episodic.FeedbackUndo)
	r.turn(t, "task unmarked", "r4", "")
	newest := r.turn(t, "task three", "r5", episodic.FeedbackAck)
	if tally, err := r.fromMarked(ctx, 2); err != nil || tally.String() != "2 drafted" {
		t.Fatalf("%s, %v", tally, err)
	}
	if err := moveCheck(r.said, r.dataDir, newest, checksDismissed, checksProposed); err != nil {
		t.Fatal(err)
	}
	where := func() string {
		var out []string
		for _, id := range []string{oldest, middle, newest} {
			folder, err := draftedIn(r.dataDir, id)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, folder)
		}
		return strings.Join(out, ",")
	}
	if got := where(); got != ",proposed,dismissed" {
		t.Fatalf("after two: %s\n%s", got, r.said)
	}
	if _, err := r.fromMarked(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if got := where(); got != "proposed,proposed,dismissed" || len(r.fake.Generated) != 3 {
		t.Fatalf("after the rest: %s, %d model calls", got, len(r.fake.Generated))
	}
}

func writeOwnCheck(t *testing.T, dataDir, folder, id string) {
	t.Helper()
	body := "id: " + id + "\ncategory: own\nsubset: own\nmode: live\nprompt: Why does the pump in the second hall leak every Monday?\nexpected:\n  points:\n    - The answer names the worn seal on the inlet valve as the cause\n    - It gives the pressure\n"
	if err := os.MkdirAll(checksDir(dataDir, folder), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkFile(dataDir, folder, id), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCmdImproveCheck_ListShowAcceptDismiss(t *testing.T) {
	ctx, dataDir, cfgDir := context.Background(), t.TempDir(), t.TempDir()
	run := func(args ...string) (string, error) {
		return captureTenantStdout(t, func() error {
			return cmdImprove(ctx, append(append([]string{"check"}, args...), "--data", dataDir, "--config", cfgDir))
		})
	}
	must := func(want string, args ...string) {
		t.Helper()
		if out, err := run(args...); err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v: %v, want %q in:\n%s", args, err, want, out)
		}
	}
	must("no checks of your own yet", "list")
	writeOwnCheck(t, dataDir, checksProposed, "own-a")
	must("proposed  own-a", "list")
	must(" 2. It gives the pressure", "show", "own-a")
	must("accepted own-a", "accept", "own-a")
	must("live      own-a", "list")

	out, err := captureTenantStdout(t, func() error {
		return cmdEval(ctx, []string{"--subset", "own", "--list", "--data", dataDir, "--config", cfgDir})
	})
	if err != nil || !strings.Contains(out, "1 task(s) in subset own") || !strings.Contains(out, "own-a") {
		t.Fatalf("eval --list: %v\n%s", err, out)
	}

	writeOwnCheck(t, dataDir, checksProposed, "own-a")
	if _, err := run("accept", "own-a"); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Fatalf("accepting over a live check: %v", err)
	}
	if err := os.Remove(checkFile(dataDir, checksProposed, "own-a")); err != nil {
		t.Fatal(err)
	}
	must("dismissed own-a", "dismiss", "own-a")
	if folder, _ := draftedIn(dataDir, "own-a"); folder != checksDismissed {
		t.Fatalf("own-a is in %q", folder)
	}
	for _, args := range [][]string{{"accept", "own-a"}, {"accept"}, {"show", "../own-a"}, {"draft"}, {"draft", "--run", "x", "--marked"}, {"list", "own-a"}, {"other"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v should be refused", args)
		}
	}
}

func TestLoadCheckHarness_ABrokenFileDoesNotStopTheOthers(t *testing.T) {
	dataDir := t.TempDir()
	writeOwnCheck(t, dataDir, checksOwn, "own-a")
	if err := os.WriteFile(filepath.Join(checksDir(dataDir, checksOwn), "broken.yaml"), []byte("id: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := loadCheckHarness(dataDir)
	if err != nil || len(h.FilterSubset(eval.SubsetOwn)) != 1 || len(h.FilterSubset(eval.SubsetFitness)) == 0 {
		t.Fatalf("harness = %v, %v", h, err)
	}
	ids := skillEffectTasks(context.Background(), dataDir, nil, nil, 3)
	if len(ids) != 3 || ids[0] != "own-a" || !strings.HasPrefix(ids[1], "fitness-") {
		t.Fatalf("the pool without an embedder starts with your own checks: %v", ids)
	}
}

func TestNamesACheck_CoversYourOwnChecks(t *testing.T) {
	dataDir := t.TempDir()
	writeOwnCheck(t, dataDir, checksOwn, "own-a")
	for recipe, want := range map[string]string{
		"Pass OWN-A.": "own-a",
		"If asked: why does the pump in the second hall leak every monday?":       "own-a",
		"Say: the answer names the worn seal on the inlet valve as the cause.":    "own-a",
		"Always check that the answer is complete. It gives the pressure in bar.": "",
	} {
		if got := namesACheck(dataDir, &skills.Skill{Name: "s", Recipe: recipe}); got != want {
			t.Errorf("%q names %q, want %q", recipe, got, want)
		}
	}
}

func TestCompareSkillRuns_CountsSinglePoints(t *testing.T) {
	points := func(verdicts ...bool) eval.TaskResult {
		r := eval.TaskResult{TaskID: "own-a", Score: 50}
		for _, ok := range verdicts {
			r.Points = append(r.Points, eval.PointResult{Point: "p", Passed: ok})
		}
		return r
	}
	plain := eval.TaskResult{TaskID: "fitness-1", Passed: true, Score: 80}
	e := compareSkillRuns(
		[]*eval.Report{effectReport(points(true, false, true), plain)},
		[]*eval.Report{effectReport(points(true, true, false), plain)},
	)
	if e.Compared != 4 || fmt.Sprint(e.Better) != "[own-a#2]" || fmt.Sprint(e.Worse) != "[own-a#3]" || e.With != 70 || e.Without != 70 {
		t.Fatalf("effect = %+v", e)
	}
}

func TestEffectRuns_KeepThePointsAcrossACrash(t *testing.T) {
	dir := t.TempDir()
	rep := effectReport(eval.TaskResult{TaskID: "own-a", Points: []eval.PointResult{{Point: "p", Passed: true, Why: "w"}, {Point: "q"}}})
	if err := saveEffectRun(dir, effectRunLine{Skill: "s", Digest: "d", Side: "with"}, rep); err != nil {
		t.Fatal(err)
	}
	got := tallyChecks([]*eval.Report{readEffectRuns(dir, "s", "d")[effectRunKey("with", 0)]})
	if len(got) != 2 || got["own-a#1"].passed != 1 || got["own-a#2"].passed != 0 {
		t.Fatalf("tallies = %+v", got)
	}
}

func TestQualityForChecks_RealRequestsNeedTheEgressPermission(t *testing.T) {
	c := &commonFlags{agent: "main", cfgDir: t.TempDir()}
	lc := &launchConfig{}
	lc.Improve.QualityModel = "cloud-m"
	own, generic := []*eval.Task{{Subset: eval.SubsetOwn}}, []*eval.Task{{Subset: eval.SubsetFitness}}
	if got := qualityForChecks(c, generic, qualityOpts{}, lc).model; got != "cloud-m" {
		t.Errorf("generic checks are graded by %q", got)
	}
	if got := qualityForChecks(c, own, qualityOpts{}, lc).model; got != "" {
		t.Errorf("without the permission own checks are graded by %q", got)
	}
	if got := qualityForChecks(c, own, qualityOpts{model: "asked-for"}, lc).model; got != "asked-for" {
		t.Errorf("a model named for this run was replaced by %q", got)
	}
	if err := os.WriteFile(settingsPath(c.cfgDir, "main"), []byte(`{"permissions":{"egress":"allow"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := qualityForChecks(c, own, qualityOpts{}, lc).model; got != "cloud-m" {
		t.Errorf("with the permission own checks are graded by %q", got)
	}
}

func TestFileToolGuards_TheAgentCannotReadItsOwnChecks(t *testing.T) {
	data := t.TempDir()
	_, secret := fileToolGuards(t.TempDir(), data, "", &pluginFlags{}, nil)
	check := filepath.Join(data, ownChecksRoot, checksOwn, "own-20261225-aaaaaa.yaml")
	if err := (osys.Roots{Secret: secret}).Check(check, false); err == nil {
		t.Fatalf("the file tools may read %s, which holds the points a check is graded on", check)
	}
}
