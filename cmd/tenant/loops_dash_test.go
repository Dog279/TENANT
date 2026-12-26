package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/improve"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

func dashRig(t *testing.T) (*loopRig, dashEval) {
	r := newLoopRig(t)
	return r, dashEval{loops: &dashLoops{l: r.improveLoop, base: context.Background()}}
}

func TestDashLoops_RunShowsTheLoopAndApplyMakesItLive(t *testing.T) {
	r, d := dashRig(t)
	r.improveLoop.live = soul.NewLive(soul.NewDefault("main"))
	release := make(chan struct{})
	answer := r.llm.GenerateFn
	r.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		<-release
		return answer(ctx, req)
	}
	if v := d.Loops(); len(v.Loops) != 0 || v.Running || v.NoChecks {
		t.Fatalf("before any loop: %+v", v)
	}
	if _, err := d.RunLoop(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the loop reads the work", func() bool {
		v := d.Loops()
		return v.Running && len(v.Loops) == 1 && v.Loops[0].State == "Running: reading"
	})
	if _, err := d.RunLoop(); err != loopIsBusy {
		t.Errorf("a second loop: %v", err)
	}
	close(release)
	eventually(t, "the loop ends", func() bool { return !d.Loops().Running })
	v := d.Loops()
	if v.Failed != "" || v.Waiting() != 1 {
		t.Fatalf("view = %+v", v)
	}
	row := v.Loops[0]
	if row.State != "kept · Waiting for your OK" || row.Gains != "+3.0 shown · +0.0 held back" || row.Changed() != "state-findings, base + instructions" || row.Checks != "own-w" {
		t.Errorf("row = %+v", row)
	}
	if got := strings.Join(row.Runs, "|"); got != "before: 2/5, 2/5, 2/5 · after: 5/5, 5/5, 5/5|held back · before: 1/2, 1/2, 1/2 · after: 1/2, 1/2, 1/2" {
		t.Errorf("runs = %q", got)
	}
	if strings.Contains(fmt.Sprintf("%+v", v), "HELD") {
		t.Errorf("the view holds a held-back point: %+v", v)
	}
	for _, when := range []string{"", "../loops/" + row.ID, row.ID + ".json"} {
		if d.ApplyLoop(when) == nil || d.DismissLoop(when) == nil {
			t.Errorf("%q names no loop and was taken", when)
		}
	}
	if err := d.ApplyLoop(row.ID); err != nil || r.live() != liveAfter || d.Loops().Loops[0].State != "kept · Live" {
		t.Errorf("%v, live %q", err, r.live())
	}
	if got := r.improveLoop.live.Load().Instructions.Items; len(got) != 2 {
		t.Errorf("the running agent still has %q", got)
	}
}

func TestDashLoops_AFailedApplyIsSaidInTheRowAndItCanBeDismissed(t *testing.T) {
	r, d := dashRig(t)
	rec := r.loop()
	if err := soulWith(soul.NewDefault("main"), []string{"Mine."}).Save(r.cfgDir); err != nil {
		t.Fatal(err)
	}
	if d.ApplyLoop(rec.Time) == nil {
		t.Fatal("a change was written over newer instructions")
	}
	if row := d.Loops().Loops[0]; !row.Waiting || row.Failed != "not applied: the standing instructions have changed since the loop measured them" {
		t.Errorf("row = %+v", row)
	}
	if err := d.DismissLoop(rec.Time); err != nil {
		t.Fatal(err)
	}
	if row := d.Loops().Loops[0]; row.Waiting || row.Failed != "" || row.State != "kept · Dismissed" {
		t.Errorf("row = %+v", row)
	}
}

func TestDashLoops_StoppedBusyAbsentAndOld(t *testing.T) {
	r, d := dashRig(t)
	at := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for i := range loopsShown + 2 {
		rec := &loopRecord{Time: at.Add(time.Duration(i) * time.Second).Format(loopTimeFormat), State: loopBaseline}
		if i == loopsShown {
			rec.Error = `the check own-w could not be graded, twice: judge: no JSON in the reply: "HELD SIX"`
		}
		if err := rec.save(r.dir()); err != nil {
			t.Fatal(err)
		}
	}
	v := d.Loops()
	if len(v.Loops) != loopsShown || v.Running || v.Loops[0].State != "Stopped: baseline" || strings.Contains(v.Loops[1].Failed, "HELD") || !strings.Contains(v.Loops[1].Failed, "no JSON") {
		t.Errorf("view = %+v", v)
	}
	held, err := datalock.ExclusiveFile(filepath.Join(r.dir(), "loop.lock"))
	if err != nil {
		t.Fatal(err)
	}
	v = d.Loops()
	if !v.Running || v.Loops[0].State != "Running: baseline" || v.Loops[1].State != "Stopped: baseline" {
		t.Errorf("while another process runs a loop: %+v", v)
	}
	if _, err := d.RunLoop(); err != loopIsBusy {
		t.Errorf("a second loop: %v", err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	d.loops.l.only = []string{"own-x"}
	if _, err := d.RunLoop(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the start fails", func() bool { return strings.Contains(d.Loops().Failed, `no live check "own-x"`) })
	if none := (dashEval{}); none.Loops() != nil || none.ApplyLoop("x") == nil || none.DismissLoop("x") == nil {
		t.Error("a Tenant without the control should show no card and refuse")
	}
}

func TestImproveLoop_TheImproverIsToldWhatWasTried(t *testing.T) {
	r := newLoopRig(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	past := func(hour int, why, verdict string, checks ...string) {
		t.Helper()
		rec := &loopRecord{
			Time: at.Add(time.Duration(hour) * time.Hour).Format(loopTimeFormat), Agent: "main", State: loopDone, Checks: checks, Verdict: verdict,
			After: []loopCount{{}}, Gain: 0.5, Change: &improve.Change{Why: why, Skills: []improve.ChangedSkill{{Name: "past-skill", Recipe: "PAST RECIPE"}}, Instructions: []string{"PAST RULE"}},
		}
		if err := rec.save(r.dir()); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		past(i, fmt.Sprintf("why-%d", i), loopNoGain, "own-w")
	}
	past(20, "why-refused", loopRefused+": it repeats the check SECRET-ID", "own-w")
	past(21, "why-other", loopWorse, "own-other")
	past(22, "why-nothing", loopNothing, "own-w")
	past(23, "why-stale", loopStale, "own-w")
	r.loop()
	shown := r.llm.Generated[1].Messages[1].Content
	last := -1
	for _, want := range []string{"refused: skills past-skill; 1 standing instructions: why-refused", "no clear gain (+0.5 shown, +0.0 held back): skills past-skill; 1 standing instructions: why-7", "why-6", "why-1"} {
		at := strings.Index(shown, want)
		if at <= last {
			t.Errorf("%q is missing or out of order:\n%s", want, shown)
		}
		last = at
	}
	for _, not := range []string{"why-0", "why-other", "why-nothing", "why-stale", "SECRET-ID", "PAST", "HELD"} {
		if strings.Contains(shown, not) {
			t.Errorf("the improver was shown %q:\n%s", not, shown)
		}
	}
}
