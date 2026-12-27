package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

const (
	loopRule   = "Before writing, read the skill state-findings (skills/state-findings/SKILL.md, or skill_read)."
	loopChange = `{"instructions":["Be brief.","` + loopRule + `"],"skills":[{"name":"state-findings","description":"When numbers are reported.","recipe":"Say who is highest and by how much."},{"name":"base","description":"when base fits","recipe":"1. Do base twice."}],"why":"Findings were not said in words."}`
)

type loopRig struct {
	*improveLoop
	t       *testing.T
	llm     *testllm.Fake
	reply   string
	log     bytes.Buffer
	sides   []string
	kept    string
	score   func(changed bool, run int) (shown, held int)
	outages int
	runMu   sync.Mutex // runs of a side can go at the same time
}

func newLoopRig(t *testing.T) *loopRig {
	t.Helper()
	r := &loopRig{t: t, llm: testllm.New(), reply: loopChange, kept: t.TempDir()}
	r.score = func(changed bool, _ int) (int, int) {
		if changed {
			return 5, 1
		}
		return 2, 1
	}
	st := effectStore(t)
	r.improveLoop = &improveLoop{
		dataDir: t.TempDir(), cfgDir: t.TempDir(), agentID: "main", runs: 3, atOnce: 1, st: st, out: &r.log,
		models: func([]*eval.Task) (string, error) { return "m", nil },
		accept: func(context.Context) bool { return false },
		run:    r.fakeRun,
		llm:    func(context.Context) (model.LLM, string, error) { return r.llm, "judge-model", nil },
	}
	r.llm.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(req.JSONSchema) == 0 {
			return &model.GenerateResponse{Text: "1. No ranking.\n2. b\n3. c\n4. d\n5. e\n6. f\n", FinishReason: "stop"}, nil
		}
		return &model.GenerateResponse{Text: r.reply, FinishReason: "stop"}, nil
	}
	if err := soulWith(soul.NewDefault("main"), []string{"Be brief."}).Save(r.cfgDir); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(r.kept, "files", "outputs", "memo.md"), "THE MEMO")
	own := checksDir(r.dataDir, checksOwn)
	writeTestFile(t, filepath.Join(own, "own-w.files", "ledger.csv"), "THE LEDGER")
	writeTestFile(t, filepath.Join(own, "own-w.yaml"), "id: own-w\ncategory: own\nsubset: own\nmode: live\nprompt: Close the March ledger.\nwork: {files: own-w.files}\nexpected:\n"+
		"  points: [shown one, shown two, shown three, shown four, shown five, HELD SIX, HELD SEVEN]\n  hidden: [6, 7]\n")
	return r
}

func (r *loopRig) fakeRun(sl *soul.Soul) skillEffectRun {
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		has, err := set.GetByName(ctx, evalSkillAgent, "state-findings")
		if err != nil {
			return nil, err
		}
		changed := has != nil || slices.Contains(sl.Instructions.Items, loopRule)
		side := "before"
		if changed {
			side = "after"
		}
		r.runMu.Lock()
		defer r.runMu.Unlock()
		n := 0
		for _, s := range r.sides {
			if s == side {
				n++
			}
		}
		r.sides = append(r.sides, side)
		if r.outages > 0 {
			r.outages--
			return effectReport(eval.TaskResult{TaskID: "own-w", Ungraded: true, Failures: []string{"endpoint down"}}), nil
		}
		shown, held := r.score(changed, n)
		res := eval.TaskResult{TaskID: "own-w", Kept: r.kept, Failures: []string{"point 6: HELD SIX"}}
		for i := range 7 {
			p := eval.PointResult{Point: "x", Passed: i < shown, Why: fmt.Sprintf("why %d", i+1)}
			if i >= 5 {
				p = eval.PointResult{Point: "HELD", Passed: i-5 < held, Why: "HELD why", Hidden: true}
			}
			res.Points = append(res.Points, p)
		}
		return effectReport(res), nil
	}
}

func (r *loopRig) loop() *loopRecord {
	r.t.Helper()
	rec, err := r.once(context.Background())
	if err != nil {
		r.t.Fatalf("%v\n%s", err, r.log.String())
	}
	return rec
}

func (r *loopRig) live() string {
	r.t.Helper()
	ctx := context.Background()
	list, err := trustedSkills(ctx, r.st, "main")
	if err != nil {
		r.t.Fatal(err)
	}
	var parts []string
	for _, sk := range list {
		parts = append(parts, sk.Name+"="+sk.Recipe)
	}
	sl, err := soul.Load(r.cfgDir, "main")
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.Join(append(parts, sl.Instructions.Items...), "|")
}

const (
	liveBefore = "base=1. Do base.|Be brief."
	liveAfter  = "base=1. Do base twice.|state-findings=Say who is highest and by how much.|Be brief.|" + loopRule
)

func TestImproveLoop_Outcomes(t *testing.T) {
	fixed := func(shown, held int) func(bool, int) (int, int) {
		return func(changed bool, _ int) (int, int) {
			if changed {
				return shown, held
			}
			return 2, 1
		}
	}
	for _, tc := range []struct {
		name    string
		yes     bool
		reply   string
		score   func(bool, int) (int, int)
		verdict string
		outcome string
		runs    int
		live    string
	}{
		{name: "kept and applied", yes: true, verdict: loopKept, outcome: loopApplied, runs: 6, live: liveAfter},
		{name: "kept and waiting", verdict: loopKept, outcome: loopWaiting, runs: 6, live: liveBefore},
		{name: "a gain on the shown ones only", yes: true, score: func(c bool, _ int) (int, int) {
			if c {
				return 5, 0
			}
			return 2, 2
		}, verdict: loopNoGain, runs: 6, live: liveBefore},
		{name: "a gain on the held-back ones only", yes: true, score: func(c bool, _ int) (int, int) {
			if c {
				return 5, 2
			}
			return 5, 0
		}, verdict: loopKept, outcome: loopApplied, runs: 6, live: liveAfter},
		{name: "no clear gain", yes: true, score: fixed(3, 1), verdict: loopNoGain, runs: 6, live: liveBefore},
		{name: "dropped", yes: true, score: fixed(2, 1), verdict: loopDropped, runs: 4, live: liveBefore},
		{name: "nothing to try", yes: true, reply: `{"instructions":[],"skills":[],"why":"It is chance."}`, verdict: loopNothing, runs: 3, live: liveBefore},
		{name: "refused", yes: true, reply: `{"instructions":["Pass own-w."],"skills":[],"why":"x"}`, verdict: "refused: it repeats the check own-w", runs: 3, live: liveBefore},
		{name: "refused, the name is taken", yes: true, reply: `{"instructions":[],"skills":[{"name":"candidate","description":"d","recipe":"r"}],"why":"x"}`,
			verdict: `refused: there is already another skill "candidate"`, runs: 3, live: liveBefore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLoopRig(t)
			r.accept = func(context.Context) bool { return tc.yes }
			if tc.reply != "" {
				r.reply = tc.reply
			}
			if tc.score != nil {
				r.score = tc.score
			}
			rec := r.loop()
			if rec.State != loopDone || rec.Verdict != tc.verdict || rec.Outcome != tc.outcome || len(r.sides) != tc.runs || r.live() != tc.live {
				t.Errorf("verdict %q, outcome %q, %d runs, live %q\n%s", rec.Verdict, rec.Outcome, len(r.sides), r.live(), r.log.String())
			}
			stored, err := findLoop(r.dir(), rec.Time)
			if err != nil || stored.Verdict != tc.verdict || len(stored.Before) != 3 || len(stored.Notes) != 1 || stored.Change == nil {
				t.Errorf("stored %+v, %v", stored, err)
			}
		})
	}
}

func TestImproveLoop_WorseIsSaidApart(t *testing.T) {
	r := newLoopRig(t)
	r.score = func(changed bool, n int) (int, int) {
		switch {
		case !changed:
			return 3, 2
		case n == 0:
			return 5, 1
		}
		return 1, 0
	}
	if rec := r.loop(); rec.Verdict != loopWorse || rec.GainHidden != -1.666667 || rec.Outcome != "" {
		t.Errorf("record = %+v", rec)
	}
}

func TestImproveLoop_TheImproverSeesNothingHeldBack(t *testing.T) {
	r := newLoopRig(t)
	r.loop()
	if len(r.llm.Generated) != 2 {
		t.Fatalf("%d model calls, want the reader and the improver", len(r.llm.Generated))
	}
	reader, improver := r.llm.Generated[0].Messages[1].Content, r.llm.Generated[1].Messages[1].Content
	for _, want := range []string{"Close the March ledger.", "THE LEDGER", "THE MEMO"} {
		if !strings.Contains(reader, want) {
			t.Errorf("the reader was not shown %q", want)
		}
	}
	for _, want := range []string{"Close the March ledger.", "shown three", `"runs_failed":3,"runs":3`, "why 5", "1. No ranking.", "Be brief.", "1. Do base."} {
		if !strings.Contains(improver, want) {
			t.Errorf("the improver was not shown %q", want)
		}
	}
	if strings.Contains(reader+improver, "HELD") || strings.Contains(improver, "shown one") {
		t.Errorf("a held-back or a passed point reached the model:\n%s", improver)
	}
	ledger, err := os.ReadFile(filepath.Join(r.dir(), skillEffectRunsFile))
	if err != nil || strings.Contains(string(ledger), "HELD") {
		t.Errorf("the ledger holds a held-back point's text, or cannot be read: %v", err)
	}
}

func TestImproveLoop_ABaselineIsUsedAgainWhileTheSetupIsTheSame(t *testing.T) {
	r := newLoopRig(t)
	r.reply = `{"instructions":[],"skills":[],"why":"no"}`
	first := r.loop()
	if second := r.loop(); len(r.sides) != 3 || second.Time == first.Time || second.Baseline != first.Baseline {
		t.Fatalf("%d runs, %s then %s", len(r.sides), first.Baseline, second.Baseline)
	}
	if _, err := r.st.UpsertWithSource(context.Background(), &skills.Skill{AgentID: "main", Name: "base", Description: "d", Recipe: "changed"}, "operator"); err != nil {
		t.Fatal(err)
	}
	if third := r.loop(); len(r.sides) != 6 || third.Baseline == first.Baseline {
		t.Errorf("%d runs after a skill changed", len(r.sides))
	}
}

func TestImproveLoop_AnOutageIsTriedOnceMoreThenStopsTheLoop(t *testing.T) {
	r := newLoopRig(t)
	r.outages = 1
	if rec := r.loop(); rec.Verdict != loopKept || len(r.sides) != 7 {
		t.Fatalf("one outage: %q after %d runs", rec.Verdict, len(r.sides))
	}
	r = newLoopRig(t)
	r.outages = 2
	rec, err := r.once(context.Background())
	if err == nil || !strings.Contains(err.Error(), "endpoint down") || rec.State != loopBaseline || rec.Error == "" || len(r.sides) != 2 {
		t.Fatalf("two outages: %v, %+v", err, rec)
	}
	if got := readEffectRuns(r.dir(), "", rec.Baseline); len(got) != 0 {
		t.Errorf("an ungraded run was stored: %v", got)
	}
	if again := r.loop(); again.Time != rec.Time || again.Verdict != loopKept || again.Error != "" || len(r.sides) != 8 {
		t.Errorf("the next call should go on with the same loop: %+v after %d runs", again, len(r.sides))
	}
}

func TestImproveLoop_GoesOnAtTheStageItStoppedIn(t *testing.T) {
	r := newLoopRig(t)
	down, stopAt := errors.New("model down"), 2
	real := r.llm.GenerateFn
	r.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(r.llm.Generated) == stopAt {
			return nil, down
		}
		return real(ctx, req)
	}
	rec, err := r.once(context.Background())
	if !errors.Is(err, down) || rec.State != loopProposing || len(rec.Notes) != 1 {
		t.Fatalf("%v, %+v", err, rec)
	}
	calls := 0
	r.run = func(sl *soul.Soul) skillEffectRun {
		if calls++; calls == 2 {
			return func(context.Context, *skills.Store, map[string]bool) (*eval.Report, error) { return nil, down }
		}
		return r.fakeRun(sl)
	}
	if rec, err = r.once(context.Background()); !errors.Is(err, down) || rec.State != loopMeasuring || rec.Change == nil || len(rec.After) != 1 {
		t.Fatalf("%v, %+v", err, rec)
	}
	done := r.loop()
	if done.Time != rec.Time || done.Verdict != loopKept || len(r.sides) != 6 || len(r.llm.Generated) != 3 {
		t.Errorf("%+v after %d runs and %d model calls", done, len(r.sides), len(r.llm.Generated))
	}
}

func TestImproveLoop_AnUnfinishedLoopOnAnotherSetupIsClosed(t *testing.T) {
	r := newLoopRig(t)
	r.outages = 2
	old, _ := r.once(context.Background())
	if err := soulWith(soul.NewDefault("main"), []string{"Be long."}).Save(r.cfgDir); err != nil {
		t.Fatal(err)
	}
	if rec := r.loop(); rec.Time == old.Time {
		t.Error("the old loop went on with another baseline")
	}
	if closed, err := findLoop(r.dir(), old.Time); err != nil || closed.Verdict != loopStale {
		t.Errorf("%+v, %v", closed, err)
	}
}

func TestImproveLoop_ApplyAndDismiss(t *testing.T) {
	ctx := context.Background()
	r := newLoopRig(t)
	rec := r.loop()
	if err := r.applyWaiting(ctx, rec.Time); err != nil || r.live() != liveAfter {
		t.Fatalf("%v, live %q", err, r.live())
	}
	if hist, err := r.st.History(ctx, "main", "base"); err != nil || len(hist) != 1 {
		t.Errorf("history = %v, %v", hist, err)
	}
	if err := r.applyWaiting(ctx, rec.Time); err == nil {
		t.Error("an applied loop was applied again")
	}

	r = newLoopRig(t)
	rec = r.loop()
	if err := soulWith(soul.NewDefault("main"), []string{"Mine."}).Save(r.cfgDir); err != nil {
		t.Fatal(err)
	}
	if err := r.applyWaiting(ctx, rec.Time); err == nil || !strings.Contains(r.live(), "base=1. Do base.|Mine.") {
		t.Errorf("a change was written over newer instructions: %v, %q", err, r.live())
	}
	var out bytes.Buffer
	if err := loopRecords(&out, r.dir(), "dismiss", rec.Time); err != nil || !strings.Contains(out.String(), "kept, dismissed") {
		t.Errorf("%v, %s", err, out.String())
	}
	if err := r.applyWaiting(ctx, rec.Time); err == nil {
		t.Error("a dismissed loop was applied")
	}
	if err := loopRecords(&out, r.dir(), "dismiss", rec.Time); err == nil {
		t.Error("a dismissed loop was dismissed again")
	}
	out.Reset()
	if err := loopRecords(&out, r.dir(), "list", ""); err != nil || out.String() != rec.Time+"  kept, dismissed  +3.0 shown, +0.0 held back  state-findings, base, standing instructions\n" {
		t.Errorf("list: %v, %q", err, out.String())
	}
	out.Reset()
	if err := loopRecords(&out, r.dir(), "show", rec.Time); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"before, run 1 of 3: shown 2 of 5, held back 1 of 2", "Findings were not said in words.", "- " + loopRule, "SKILL state-findings", "1. No ranking."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show does not hold %q:\n%s", want, out.String())
		}
	}
	if err := loopRecords(&out, r.dir(), "show", "../../x"); err == nil {
		t.Error("a time that is no record was taken")
	}
}

func TestImproveLoop_OneAtATimeAndOnlyWithSomethingToLearnFrom(t *testing.T) {
	r := newLoopRig(t)
	held, err := datalock.ExclusiveFile(filepath.Join(r.dir(), "loop.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.once(context.Background()); err == nil || !strings.Contains(err.Error(), "another improvement loop") {
		t.Errorf("a second loop: %v", err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	r.only = []string{"own-x"}
	if _, err := r.once(context.Background()); err == nil || !strings.Contains(err.Error(), `no live check "own-x"`) {
		t.Errorf("an unknown check: %v", err)
	}
	r.only = nil
	path := checkFile(r.dataDir, checksOwn, "own-w")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rec, err := r.once(context.Background()); rec != nil || err != nil || len(r.sides) != 0 {
		t.Errorf("without checks: %+v, %v", rec, err)
	}
	id := ""
	for i := 0; id == ""; i++ {
		if n := fmt.Sprintf("own-h%d", i); (&eval.Task{ID: n, Expected: eval.Expected{Points: []string{"p"}}}).PointHidden(1) {
			id = n
		}
	}
	writeTestFile(t, checkFile(r.dataDir, checksOwn, id), "id: "+id+"\ncategory: own\nsubset: own\nmode: live\nprompt: Do it.\nexpected:\n  points: [p]\n")
	if _, err := r.once(context.Background()); err == nil || !strings.Contains(err.Error(), "held back") {
		t.Errorf("with every point held back: %v", err)
	}
}

func TestPruneLoops_KeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for i := range loopsKept + 3 {
		if err := (&loopRecord{Time: at.Add(time.Duration(i) * time.Second).Format(loopTimeFormat)}).save(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneLoops(dir); err != nil {
		t.Fatal(err)
	}
	loops, err := readLoops(dir)
	if err != nil || len(loops) != loopsKept || loops[loopsKept-1].Time != "20261225T000003.000Z" {
		t.Fatalf("%d left, %v", len(loops), err)
	}
}

func TestCmdImproveLoop_Arguments(t *testing.T) {
	dirs := []string{"--data", t.TempDir(), "--config", t.TempDir(), "--backend", "echo"}
	for _, args := range [][]string{{"other"}, {"show"}, {"list", "x"}, {"--runs", "0"}, {"--runs", "21"}, {"--at-once", "5"}, {"--at-once", "-1"}} {
		if err := cmdImprove(context.Background(), append(append([]string{"loop"}, args...), dirs...)); err == nil || err.Error() != improveLoopUsage {
			t.Errorf("%v: %v", args, err)
		}
	}
	for want, args := range map[string][]string{loopNoChecks: {"--yes-apply"}, "no improvement loop has run yet": {"list"}} {
		out, err := captureTenantStdout(t, func() error {
			return cmdImprove(context.Background(), append(append([]string{"loop"}, args...), dirs...))
		})
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%v: %v, %q", args, err, out)
		}
	}
}

func TestLoopJob_AnAppliedChangeReachesTheRunningAgent(t *testing.T) {
	r := newLoopRig(t)
	r.accept = func(context.Context) bool { return true }
	r.improveLoop.live = soul.NewLive(soul.NewDefault("main"))
	res, err := loopJob{r.improveLoop}.Run(context.Background())
	if err != nil || !res.Changed || !strings.Contains(res.Summary, "kept, applied  +3.0 shown, +0.0 held back") {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := r.improveLoop.live.Load().Instructions.Items; !slices.Equal(got, []string{"Be brief.", loopRule}) {
		t.Errorf("the running agent still has %q", got)
	}
}

func TestImproveLoop_RunsOfASideCanGoAtTheSameTime(t *testing.T) {
	r := newLoopRig(t)
	r.atOnce = 3
	rec := r.loop()
	if rec.Verdict != loopKept || len(rec.Before) != 3 || len(rec.After) != 3 {
		t.Fatalf("verdict=%q before=%d after=%d, want the same result as one run at a time", rec.Verdict, len(rec.Before), len(rec.After))
	}
}
