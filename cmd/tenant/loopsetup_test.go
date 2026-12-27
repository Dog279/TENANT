package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/version"
)

const ownPoints = "category: own\nsubset: own\nmode: live\nprompt: Close March.\nexpected:\n  points: [The total is given]\n"

func (r *loopRig) eachRun(before func(run int) error) {
	fake := r.improveLoop.run
	n := 0
	r.improveLoop.run = func(sl *soul.Soul) skillEffectRun {
		run := fake(sl)
		return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
			n++
			if err := before(n); err != nil {
				return nil, err
			}
			return run(ctx, set, only)
		}
	}
}

func TestImproveLoop_ACheckEditedDuringTheBaselineClosesTheLoop(t *testing.T) {
	r := newLoopRig(t)
	path := checkFile(r.dataDir, checksOwn, "own-w")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r.eachRun(func(run int) error {
		if run == 2 {
			writeTestFile(t, path, strings.Replace(string(text), "shown one", "another point", 1))
		}
		return nil
	})
	rec := r.loop()
	if rec.State != loopDone || rec.Verdict != loopStale || len(r.sides) != 2 {
		t.Fatalf("%q, %q after %d runs", rec.State, rec.Verdict, len(r.sides))
	}
	if got := readEffectRuns(r.dir(), "", rec.Baseline); len(got) != 1 {
		t.Errorf("%d runs are stored for the old checks, want the one before the edit", len(got))
	}
	if next := r.loop(); next.Baseline == rec.Baseline || next.Verdict != loopKept || len(r.sides) != 8 {
		t.Errorf("the next loop: %q on %s after %d runs", next.Verdict, next.Baseline, len(r.sides))
	}
}

func TestImproveLoop_AChangeThatCannotBeMeasuredEnds(t *testing.T) {
	r := newLoopRig(t)
	broken := errors.New("HELD: the run failed")
	r.eachRun(func(run int) error {
		if run > 3 {
			return broken
		}
		return nil
	})
	first, err := r.once(context.Background())
	if !errors.Is(err, broken) || first.State != loopMeasuring {
		t.Fatalf("the first pass: %v, %+v", err, first)
	}
	second := r.loop()
	if second.Time != first.Time || second.State != loopDone || !strings.HasPrefix(second.Verdict, loopUnmeasured+": with the change, run 1: HELD") || second.Outcome != "" || r.live() != liveBefore {
		t.Fatalf("the second pass: %+v", second)
	}
	asked := len(r.llm.Generated)
	third, _ := r.once(context.Background())
	if third.Time == first.Time {
		t.Fatal("the same loop went on")
	}
	improver := r.llm.Generated[asked+1].Messages[1].Content
	if !strings.Contains(improver, loopUnmeasured+": skills state-findings, base") || strings.Contains(improver, "HELD") {
		t.Errorf("the next loop is not told what was tried, or is told too much:\n%s", improver)
	}
}

func TestImproveLoop_APassThatGotFurtherDoesNotCount(t *testing.T) {
	r := newLoopRig(t)
	good := 4
	r.eachRun(func(run int) error {
		if run > good {
			return errors.New("the run failed")
		}
		return nil
	})
	for pass := range 2 {
		if rec, err := r.once(context.Background()); err == nil || rec.State != loopMeasuring {
			t.Fatalf("pass %d: %v, %+v", pass+1, err, rec)
		}
		good = 7
	}
	good = 1000
	if rec := r.loop(); rec.Verdict != loopKept {
		t.Errorf("%+v", rec)
	}
}

func TestImproveLoop_ACheckThatCannotRunStopsItBeforeAnyRun(t *testing.T) {
	r := newLoopRig(t)
	r.ready = func(_ context.Context, only map[string]bool) error { return fmt.Errorf("no: %v", only) }
	if rec, err := r.once(context.Background()); rec != nil || err == nil || !strings.Contains(err.Error(), "own-w") || len(r.sides) != 0 {
		t.Errorf("%+v, %v after %d runs", rec, err, len(r.sides))
	}
}

func evalFlags(t *testing.T, args ...string) (*commonFlags, *pluginFlags) {
	t.Helper()
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	c, pf := bindCommon(fs), bindPluginFlags(fs)
	if err := fs.Parse(append([]string{"--data", t.TempDir(), "--config", t.TempDir(), "--web=false"}, args...)); err != nil {
		t.Fatal(err)
	}
	if err := c.resolve(); err != nil {
		t.Fatal(err)
	}
	return c, pf
}

func TestChecksCanRun_NamesTheOneThatCannot(t *testing.T) {
	c, pf := evalFlags(t)
	own := checksDir(c.dataDir, checksOwn)
	writeTestFile(t, filepath.Join(own, "own-a.yaml"), "id: own-a\n"+ownPoints)
	writeTestFile(t, filepath.Join(own, "own-b.yaml"), "id: own-b\nwork: {}\n"+ownPoints)
	writeTestFile(t, filepath.Join(own, "own-c.yaml"), "id: own-c\n"+ownPoints+"  must_call: [{tool: no_such_tool}]\n")
	for id, want := range map[string]string{"own-a": "", "own-b": "own-b cannot be run: work checks are switched off", "own-c": "own-c cannot be run: tool unavailable: no_such_tool"} {
		if err := checksCanRun(context.Background(), c, pf, map[string]bool{id: true}); (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	saveImprove(t, c.cfgDir, func(ic *improveConfig) { ic.WorkChecks = true })
	if err := checksCanRun(context.Background(), c, pf, map[string]bool{"own-b": true}); err != nil {
		t.Errorf("with work checks on: %v", err)
	}
	c.logDir = filepath.Join(t.TempDir(), "a,b")
	if err := checksCanRun(context.Background(), c, pf, map[string]bool{"own-b": true}); err == nil || !strings.Contains(err.Error(), "own-b cannot be run: a work check cannot be kept out") {
		t.Errorf("with a comma in a closed folder: %v", err)
	}
}

func TestSkillEffectRunner_LeavesTheLiveSettingsAlone(t *testing.T) {
	c, pf := evalFlags(t)
	if err := persistLaunchConfig(c.cfgDir, &launchConfig{}, func(lc *launchConfig) { lc.PlanLoopCeiling = 7 }); err != nil {
		t.Fatal(err)
	}
	was := *c
	set := memSkills(t)
	writeTestFile(t, checkFile(c.dataDir, checksOwn, "own-a"), "id: own-a\n"+ownPoints)
	if _, err := skillEffectRunner(c, pf, nil, nil)(context.Background(), set, map[string]bool{"own-a": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := measuredWith(c, nil); err != nil {
		t.Fatal(err)
	}
	if *c != was || osFlagsOf(pf).on {
		t.Errorf("a run wrote the settings it was given: ceiling %d, os %v", c.planCeiling, osFlagsOf(pf).on)
	}
}

func TestMeasuredWith_FollowsWhatDecidesARun(t *testing.T) {
	c, _ := evalFlags(t)
	own := []*eval.Task{{ID: "own-a", Subset: eval.SubsetOwn}}
	last := ""
	step := func(name string, moves bool) {
		t.Helper()
		now, err := measuredWith(c, own)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (now != last) != moves {
			t.Errorf("%s: moved = %v, want %v\n%s", name, now != last, moves, now)
		}
		last = now
	}
	change := func(set func(*launchConfig)) {
		t.Helper()
		if err := persistLaunchConfig(c.cfgDir, &launchConfig{}, set); err != nil {
			t.Fatal(err)
		}
	}
	step("at first", true)
	change(func(lc *launchConfig) { lc.Improve.AtOnce, lc.Improve.TimeLimit = 2, "6h" })
	step("how many at once, and the time limit", false)
	change(func(lc *launchConfig) { lc.Improve.QualityModel, lc.Improve.QualityModelKind = "judge-m", "openai" })
	step("a quality model that may not see these checks", false)
	writeTestFile(t, settingsPath(c.cfgDir, "main"), `{"permissions":{"egress":"allow"}}`)
	step("the permission to use it", true)
	change(func(lc *launchConfig) { lc.Improve.QualityModelEndpoint = "http://other" })
	step("its endpoint", true)
	change(func(lc *launchConfig) { lc.Improve.QualityModelKind = "zai" })
	step("its kind", true)
	change(func(lc *launchConfig) { lc.Improve.WorkChecks = true })
	step("work checks", true)
	change(func(lc *launchConfig) { lc.Skills = map[string]*config.Skill{"web": {Enabled: true}} })
	step("a tool plugin", true)
	was := version.Version
	t.Cleanup(func() { version.Version = was })
	version.Version = "9.9.9"
	step("an update of Tenant", true)
}

func TestMeasuredWith_NeedsANamedModel(t *testing.T) {
	models := `{"data":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, models) }))
	defer srv.Close()
	c := &commonFlags{agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir(), backend: "vllm", vllmEndpoint: srv.URL}
	if _, err := measuredWith(c, nil); !errors.Is(err, errModelUnnamed) {
		t.Errorf("without a name: %v", err)
	}
	models = `{"data":[{"id":"Served-M"}]}`
	if with, err := measuredWith(c, nil); err != nil || !strings.Contains(with, "served-m") || c.vllmModel != "" {
		t.Errorf("%v, %s, live model %q", err, with, c.vllmModel)
	}
}

func TestMeasureSkillEffect_ResumesOnlyOnTheVerySameSetup(t *testing.T) {
	c, _ := evalFlags(t)
	ctx, dir, st := context.Background(), filepath.Join(c.dataDir, "eval-artifacts"), effectStore(t)
	pick := func(*skills.Skill) []string { return []string{"own-a"} }
	check := checkFile(c.dataDir, checksOwn, "own-a")
	writeTestFile(t, check, "id: own-a\n"+ownPoints)
	calls := 0
	measure := func() error {
		calls = 0
		_, err := measureSkillEffect(ctx, dir, st, "main", "candidate", 1, pick, skillEffectSetup(c), candidateRun(&calls, nil, 100))
		return err
	}
	again := func(name string, want int, change func()) {
		t.Helper()
		change()
		if err := measure(); err != nil || calls != want {
			t.Errorf("%s: %d runs, want %d, %v", name, calls, want, err)
		}
	}
	again("the first time", 2, func() {})
	again("nothing changed", 0, func() {})
	again("a point of the check", 2, func() { writeTestFile(t, check, "id: own-a\n"+strings.Replace(ownPoints, "total", "sum", 1)) })
	again("another live skill", 2, func() { putSkill(t, st, "main", "second", skills.StatusLive, skills.TrustTrusted, true) })
	again("the standing instructions", 2, func() {
		if err := soulWith(soul.NewDefault("main"), []string{"Be long."}).Save(c.cfgDir); err != nil {
			t.Fatal(err)
		}
	})
	again("the configuration", 2, func() {
		if err := persistLaunchConfig(c.cfgDir, &launchConfig{}, func(lc *launchConfig) { lc.ScriptTools = true }); err != nil {
			t.Fatal(err)
		}
	})
}

func TestMeasureSkillEffect_StopsWhenTheSetupChangesUnderIt(t *testing.T) {
	dir, setups, calls := t.TempDir(), 0, 0
	setup := func(context.Context, map[string]bool, []*skills.Skill) (string, error) {
		setups++
		return fmt.Sprint("setup ", setups/5), nil
	}
	_, err := measureSkillEffect(context.Background(), dir, effectStore(t), "main", "candidate", 3,
		func(*skills.Skill) []string { return []string{"t1"} }, setup, candidateRun(&calls, nil, 100))
	if !errors.Is(err, errSetupChanged) || calls != 2 || len(readEffectRuns(dir, "candidate", "setup 0")) != 1 {
		t.Errorf("%v after %d runs", err, calls)
	}
}

func TestLoopRecords_TwoMadeAtTheSameMomentHaveNamesOfTheirOwn(t *testing.T) {
	dir, at := t.TempDir(), time.Date(2026, 12, 26, 1, 2, 3, 0, time.UTC)
	for n := range 3 {
		r := &loopRecord{Began: at, Agent: fmt.Sprint(n)}
		if err := r.saveNew(dir); err != nil {
			t.Fatal(err)
		}
	}
	loops, err := readLoops(dir)
	if err != nil || len(loops) != 3 || loops[0].Agent != "2" || loops[0].Time != "20261226T010203.002Z" || !loops[0].made().Equal(at) {
		t.Fatalf("%d records, %v", len(loops), err)
	}
	if old := (&loopRecord{Time: "20261225T000003.000Z"}); !old.made().Equal(time.Date(2026, 12, 25, 0, 0, 3, 0, time.UTC)) {
		t.Errorf("a record of an earlier version was made at %s", old.made())
	}
}

func TestSkillEffectLedgers_DoNotGrowWithoutLimit(t *testing.T) {
	dir := t.TempDir()
	rep := effectReport(eval.TaskResult{TaskID: "t1", Passed: true})
	for n := range effectRunsKept + 5 {
		if err := saveEffectRun(dir, effectRunLine{Digest: "d", N: n}, rep); err != nil {
			t.Fatal(err)
		}
	}
	runs := readEffectRuns(dir, "", "d")
	if len(runs) != effectRunsKept || runs[effectRunKey("", 4)] != nil || runs[effectRunKey("", 5)] == nil {
		t.Errorf("%d runs kept", len(runs))
	}
	for i := range 5 {
		for _, name := range []string{"a", "b"} {
			if err := appendSkillEffect(dir, skillEffect{Skill: name, Runs: i}); err != nil {
				t.Fatal(err)
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, skillEffectsFile))
	if got := readSkillEffects(dir); err != nil || strings.Count(string(data), "\n") != 2 || got["a"].Runs != 4 || got["b"].Runs != 4 {
		t.Errorf("%v, %s", err, data)
	}
	path := filepath.Join(dir, skillEffectRunsFile)
	if err := trimArtifact(path, effectRunsKept, 300); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() > 300 || info.Size() == 0 {
		t.Errorf("%v, %v", info, err)
	}
}

func TestRunUnchanged_AChangedSetupExplainsAFailedRun(t *testing.T) {
	changed := false
	same := func() error {
		if changed {
			return errSetupChanged
		}
		return nil
	}
	_, err := runUnchanged(same, func() (*eval.Report, error) {
		changed = true
		return nil, errors.New("work checks are switched off")
	})
	if !errors.Is(err, errSetupChanged) {
		t.Error(err)
	}
}
