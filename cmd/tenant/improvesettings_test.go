package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/dashboard"
	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/distill"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/sme"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

func saveImprove(t *testing.T, cfgDir string, set func(*improveConfig)) {
	t.Helper()
	if err := persistLaunchConfig(cfgDir, &launchConfig{}, func(lc *launchConfig) { set(&lc.Improve) }); err != nil {
		t.Fatal(err)
	}
}

func everyImproveJob(ic *improveConfig) {
	ic.EvalEvery, ic.GradeEvery, ic.IntakeEvery = "24h", "24h", "24h"
	ic.CandidateEvery, ic.LoopEvery, ic.JobsEvery, ic.SoulNudgeEvery, ic.ReflectEvery = "24h", "24h", "24h", "24h", "24h"
}

func TestServeImprove_EachSwitchStopsItsOwnGroupOnly(t *testing.T) {
	c := &commonFlags{agent: "main", backend: "echo", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	saveImprove(t, c.cfgDir, everyImproveJob)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &distill.Distiller{}
	sched, _ := buildServeImprove(ctx, serveImproveDeps{
		c: c, pf: &pluginFlags{}, on: true, router: model.NewRouter(model.NewEmptyRegistry(), slog.Default()), distiller: d,
		distillJob: improve.NewDistillJob(d, nil, "main"), skills: effectStore(t), stores: &stores{}, sme: &sme.Store{}, degraded: &degradedState{},
		feed: make(chan string, 1), distillEvery: time.Hour, profileEvery: time.Hour, log: slog.Default(),
	})
	defer sched.Stop()
	wired := sched.Off
	stopped := func() (off, on []string) {
		sched.Off = func(job string) bool {
			if wired(job) {
				off = append(off, job)
			} else {
				on = append(on, job)
			}
			return true
		}
		sched.RunAll(ctx)
		return off, on
	}
	memory := []string{"distill", "fleet-distill", "consolidate", "feedback-protect", "user-profile"}
	quality := []string{"eval-nightly", "grade", "improve-intake"}
	improvement := []string{"skill-induction", "candidate-check", "improve-loop", "improve-jobs", "soul-nudge", "reflect"}
	no := false
	for name, tc := range map[string]struct {
		set func(*improveConfig)
		off []string
		on  []string
	}{
		"both absent":     {func(*improveConfig) {}, nil, slices.Concat(memory, quality, improvement)},
		"quality off":     {func(ic *improveConfig) { ic.Quality = &no }, quality, slices.Concat(memory, improvement)},
		"improvement off": {func(ic *improveConfig) { ic.Improvement = &no }, improvement, slices.Concat(memory, quality)},
		"both off":        {func(ic *improveConfig) { ic.Quality, ic.Improvement = &no, &no }, slices.Concat(quality, improvement), memory},
	} {
		saveImprove(t, c.cfgDir, func(ic *improveConfig) {
			ic.Quality, ic.Improvement = nil, nil
			tc.set(ic)
		})
		off, on := stopped()
		for _, l := range [][]string{off, on, tc.off, tc.on} {
			slices.Sort(l)
		}
		if !slices.Equal(off, tc.off) || !slices.Equal(on, tc.on) {
			t.Errorf("%s: off %v, on %v", name, off, on)
		}
	}
	writeTestFile(t, filepath.Join(c.cfgDir, "config.json"), "{")
	if off, _ := stopped(); len(off) != len(quality)+len(improvement) {
		t.Errorf("with a config that cannot be read neither group may run: off %v", off)
	}
}

func TestLoopJob_CutByTheTimeLimitGoesOnTheNextNight(t *testing.T) {
	r := newLoopRig(t)
	saveImprove(t, r.cfgDir, func(ic *improveConfig) { ic.TimeLimit = "6h" })
	b := &improveBudget{cfgDir: r.cfgDir}
	r.stop = b.stop
	job := budgetedJob{loopJob{r.improveLoop}, b}
	fake := r.improveLoop.run
	after := 2
	r.improveLoop.run = func(sl *soul.Soul) skillEffectRun {
		run := fake(sl)
		return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
			if after--; after == 0 {
				b.began = b.began.Add(-6 * time.Hour)
			}
			return run(ctx, set, only)
		}
	}
	ctx := context.Background()
	res, err := job.Run(ctx)
	if err != nil || res.Changed || !strings.Contains(res.Summary, "the time limit of 6h is used up") {
		t.Fatalf("%+v, %v", res, err)
	}
	loops, _ := readLoops(r.dir())
	if len(loops) != 1 || loops[0].State != loopBaseline || loops[0].Error != "" || loops[0].Verdict != "" || len(r.sides) != 2 {
		t.Fatalf("a cut loop must stay unfinished, without an error: %+v, runs %v", loops[0], r.sides)
	}
	if res, err = job.Run(ctx); err != nil || len(r.sides) != 2 || !strings.Contains(res.Summary, "used up") {
		t.Fatalf("the same night has no time left: %+v, %v, runs %v", res, err, r.sides)
	}
	b.since = b.since.Add(-improveNight)
	if res, err = job.Run(ctx); err != nil || !strings.Contains(res.Summary, loops[0].Time+"  kept") || len(r.sides) != 6 {
		t.Fatalf("the next night goes on with it: %+v, %v, runs %v", res, err, r.sides)
	}
}

func TestLoopJob_SwitchedOffOrABadLimitStopsIt(t *testing.T) {
	r := newLoopRig(t)
	b := &improveBudget{cfgDir: r.cfgDir}
	r.stop = b.stop
	job := budgetedJob{loopJob{r.improveLoop}, b}
	saveImprove(t, r.cfgDir, func(ic *improveConfig) { ic.TimeLimit = "6 hours" })
	if _, err := job.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "improve.time_limit") {
		t.Errorf("a limit nobody can read must not mean no limit: %v", err)
	}
	no := false
	saveImprove(t, r.cfgDir, func(ic *improveConfig) { ic.TimeLimit, ic.Improvement = "", &no })
	if res, err := job.Run(context.Background()); err != nil || !strings.Contains(res.Summary, "switched off") || len(r.sides) != 0 {
		t.Errorf("%+v, %v, runs %v", res, err, r.sides)
	}
}

func TestCandidateJob_CutByTheTimeLimitKeepsItsFinishedRuns(t *testing.T) {
	ctx, dir, calls := context.Background(), t.TempDir(), 0
	st := effectStore(t)
	j := candidateJobFor(t, st, dir, &calls, 100, false)
	b := &improveBudget{cfgDir: t.TempDir()}
	saveImprove(t, b.cfgDir, func(ic *improveConfig) { ic.TimeLimit = "1h" })
	run := j.run
	j.run = b.bound(func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		b.began = b.began.Add(-time.Hour)
		return run(ctx, set, only)
	})
	job := budgetedJob{j, b}
	if res, err := job.Run(ctx); err != nil || calls != 1 || !strings.Contains(res.Summary, "used up") || len(readSkillEffects(dir)) != 0 {
		t.Fatalf("%+v, %v, %d runs", res, err, calls)
	}
	b.since = b.since.Add(-improveNight)
	if res, err := job.Run(ctx); err != nil || calls != 2 || !strings.Contains(res.Summary, "checked 1 proposed skill") {
		t.Fatalf("%+v, %v, %d runs", res, err, calls)
	}
}

func TestImproveLoop_AtOnceComesFromTheSettings(t *testing.T) {
	c := &commonFlags{agent: "main", cfgDir: t.TempDir(), dataDir: t.TempDir()}
	router := model.NewRouter(model.NewEmptyRegistry(), slog.Default())
	b := &improveBudget{cfgDir: c.cfgDir}
	night := evidenceJobs{c: c, pf: &pluginFlags{}, skills: effectStore(t), router: router, log: slog.Default()}.loop(b)
	page := newDashLoops(context.Background(), c, &pluginFlags{}, effectStore(t), router, nil, slog.Default()).l
	for _, want := range []int{config.ImproveAtOnceMax, 2} {
		if night.agents() != want || page.agents() != want {
			t.Errorf("the job runs %d at once and the page %d, want %d", night.agents(), page.agents(), want)
		}
		saveImprove(t, c.cfgDir, func(ic *improveConfig) { ic.AtOnce = 2 })
	}
	if page.atOnce = 3; page.agents() != 3 {
		t.Error("--at-once should win over the setting")
	}
}

func TestImproveLoop_ApprovalDecidesWhetherAKeptChangeGoesLive(t *testing.T) {
	no := false
	for name, tc := range map[string]struct {
		set     func(*improveConfig)
		outcome string
		live    string
	}{
		"by itself, unless set":  {func(*improveConfig) {}, loopApplied, liveAfter},
		"auto_accept has no say": {func(ic *improveConfig) { ic.AutoAccept = "on"; ic.Approval = "ask" }, loopWaiting, liveBefore},
		"ask":                    {func(ic *improveConfig) { ic.Approval = "ask" }, loopWaiting, liveBefore},
		"switched off meanwhile": {func(ic *improveConfig) { ic.Improvement = &no }, loopWaiting, liveBefore},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLoopRig(t)
			saveImprove(t, r.cfgDir, tc.set)
			r.accept = keptGoesLive(r.cfgDir)
			if rec := r.loop(); rec.Verdict != loopKept || rec.Outcome != tc.outcome || r.live() != tc.live {
				t.Errorf("%s, %s, live %q", rec.Verdict, rec.Outcome, r.live())
			}
		})
	}
}

func TestDashEval_ImproveSettingsAreSavedAndShown(t *testing.T) {
	dir := t.TempDir()
	d := dashEval{ev: evalTUIControl{sched: newEvalSchedule(nil, "off"), cfgDir: dir, dataDir: t.TempDir()}}
	want := dashboard.ImproveSettingsView{Quality: true, Improvement: true, Live: true, AtOnce: 4, AtOnceMax: 4}
	if got := d.ImproveSettings(); got != want {
		t.Errorf("by default: %+v", got)
	}
	if err := d.SetImproveSwitch(dashboard.QualityGroup, false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetImproveLimits(2, " 6h ", true); err != nil {
		t.Fatal(err)
	}
	want.Quality, want.AtOnce, want.TimeLimit, want.Ask = false, 2, "6h", true
	if got := d.ImproveSettings(); got != want {
		t.Errorf("as set: %+v", got)
	}
	if _, err := d.RunNow(); err == nil || d.ev.sched.Pending() {
		t.Errorf("a check was queued with quality off: %v", err)
	}
	if !strings.Contains(d.ev.Status(), "quality is switched off") {
		t.Errorf("status = %q", d.ev.Status())
	}
	for _, bad := range []struct {
		atOnce int
		limit  string
	}{{0, ""}, {5, ""}, {2, "soon"}, {2, "-1h"}} {
		if d.SetImproveLimits(bad.atOnce, bad.limit, false) == nil {
			t.Errorf("%+v was saved", bad)
		}
	}
	if err := d.SetImproveSwitch(dashboard.QualityGroup, true); err != nil {
		t.Fatal(err)
	}
	if ic, _ := savedImprove(dir); ic.Quality != nil || ic.Approval != "ask" {
		t.Errorf("saved = %+v", ic)
	}
}
