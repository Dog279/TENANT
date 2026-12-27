package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	jobPump  = "Work out why the pump in the second hall leaks every Monday morning."
	jobOrder = "List the open orders of the last week and what each still waits for."
	jobAgain = "Please do the same for the other pump that we talked about before."
)

func newIntakeRig(t *testing.T) (draftRig, checkIntake) {
	t.Helper()
	r := newDraftRig(t)
	rs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rs.Close() })
	return r, checkIntake{checkDrafter: r.checkDrafter, runs: rs, tools: func(context.Context) (func(string) bool, func(), error) {
		return func(tool string) bool { return tool == "web_search" }, func() {}, nil
	}}
}

func (k checkIntake) turn(t *testing.T, r draftRig, prompt, run string, tools ...string) string {
	t.Helper()
	rec := runtrace.Run{TraceID: run, AgentID: "main", Source: "tui", Outcome: "success"}
	for _, name := range tools {
		rec.ToolCalls = append(rec.ToolCalls, runtrace.ToolCall{Name: name, Outcome: "success"})
	}
	if err := errors.Join(k.runs.Start(context.Background(), rec), k.runs.Finish(context.Background(), rec)); err != nil {
		t.Fatal(err)
	}
	return r.turn(t, prompt, run, "")
}

func (k checkIntake) mustRun(t *testing.T, limit int, accept bool, want string) {
	t.Helper()
	tally, err := k.run(context.Background(), intakeWindow, limit, accept)
	if err != nil || tally.String() != want {
		t.Fatalf("intake: %q, %v, want %q", tally, err, want)
	}
}

func inFolder(t *testing.T, dataDir, id string) string {
	t.Helper()
	folder, err := draftedIn(dataDir, id)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestIntake_WritesChecksWithoutPointsAndRemembersTheRest(t *testing.T) {
	r, k := newIntakeRig(t)
	pump := k.turn(t, r, jobPump, "r1", "web_search")
	again := k.turn(t, r, jobAgain, "r2")
	k.turn(t, r, "Run the backup script now and tell me what it printed.", "r3", "os_exec")
	k.mustRun(t, 6, false, "1 taken in, 1 skipped, 1 not self-contained")
	for _, want := range []string{"taken in as " + pump + " (proposed): Work out why", "skipped (it used os_exec, which a check run does not have): Run the backup", "not self-contained (It leans on an earlier message.): Please do"} {
		if !strings.Contains(r.said.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, r.said)
		}
	}
	data, err := os.ReadFile(checkFile(k.dataDir, checksProposed, pump))
	if err != nil {
		t.Fatal(err)
	}
	got, err := eval.LoadOwnTask(data, "x")
	if err != nil || !got.ByComparison() || got.Origin != originIntake || got.Source != "r1" || got.Prompt != jobPump || got.Description != jobPump || got.HeldBack != nil || got.Work != nil {
		t.Fatalf("task = %+v, %v", got, err)
	}
	if text := string(data); strings.Contains(text, "expected") || !strings.Contains(text, "origin: intake") {
		t.Errorf("the file holds:\n%s", text)
	}
	if unfit, err := readUnfit(k.dataDir); err != nil || len(unfit) != 1 || unfit[0].ID != again || unfit[0].Why != "It leans on an earlier message." || unfit[0].When.IsZero() {
		t.Errorf("ledger = %+v, %v", unfit, err)
	}
	calls := len(r.fake.Generated)
	k.mustRun(t, 6, false, "0 taken in, 1 skipped")
	if len(r.fake.Generated) != calls {
		t.Error("a second run asked about the same turns again")
	}
}

func TestIntake_SkipsTurnsThatHaveACheckInAnyFolder(t *testing.T) {
	for _, folder := range checkFolders {
		r, k := newIntakeRig(t)
		writeOwnCheck(t, k.dataDir, folder, k.turn(t, r, jobPump, "r1"))
		k.mustRun(t, 6, true, "0 taken in")
		if len(r.fake.Generated) != 0 {
			t.Errorf("%s: the model was asked about a turn that has a check", folder)
		}
	}
}

func TestIntake_AModelFailureStopsItAndAnUnreadableReplyDoesNot(t *testing.T) {
	r, k := newIntakeRig(t)
	k.turn(t, r, jobPump, "r1")
	reply := func(text string, err error) {
		r.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			return &model.GenerateResponse{Text: text, FinishReason: "stop"}, err
		}
	}
	reply("Sure.", nil)
	k.mustRun(t, 6, false, "0 taken in, 1 skipped")
	reply("", errors.New("the model did not answer"))
	if _, err := k.run(context.Background(), intakeWindow, 6, false); err == nil || !strings.Contains(err.Error(), "the model did not answer") {
		t.Fatalf("err = %v", err)
	}
	if unfit, _ := readUnfit(k.dataDir); len(unfit) != 0 {
		t.Errorf("neither says anything about the turn: %+v", unfit)
	}
}

func TestCheckDraft_MarkedSharesTheSeenLedger(t *testing.T) {
	ctx, r := context.Background(), newDraftRig(t)
	id := r.turn(t, jobAgain, "r1", episodic.FeedbackAck)
	for range 2 {
		if _, err := r.fromMarked(ctx, 5); err != nil {
			t.Fatal(err)
		}
	}
	if unfit, err := readUnfit(r.dataDir); err != nil || len(unfit) != 1 || unfit[0].ID != id || len(r.fake.Generated) != 1 {
		t.Fatalf("ledger %+v, %v after %d model calls, want one of each", unfit, err, len(r.fake.Generated))
	}
}

func TestUnfitLedger_KeepsTheNewestAndSkipsABrokenLine(t *testing.T) {
	dataDir := t.TempDir()
	var b strings.Builder
	b.WriteString("not json\n")
	for i := range unfitMax {
		fmt.Fprintf(&b, "{\"id\":\"own-20260101-%06x\"}\n", i)
	}
	if err := os.MkdirAll(filepath.Dir(unfitPath(dataDir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unfitPath(dataDir), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := noteUnfit(dataDir, "own-20260102-ffffff", "why"); err != nil {
		t.Fatal(err)
	}
	got, err := readUnfit(dataDir)
	if err != nil || len(got) != unfitMax || got[0].ID != "own-20260101-000001" || got[unfitMax-1].ID != "own-20260102-ffffff" {
		t.Fatalf("%d lines, %v", len(got), err)
	}
}

func liveIntakeCheck(t *testing.T, dataDir string, n int) string {
	t.Helper()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n)
	task := ownTask(jobOrder, at, "r", originIntake)
	if err := writeCheck(dataDir, checksOwn, task); err != nil {
		t.Fatal(err)
	}
	return task.ID
}

func TestIntake_AcceptWritesLiveAndRetiresTheOldestIntakeChecks(t *testing.T) {
	r, k := newIntakeRig(t)
	writeOwnCheck(t, k.dataDir, checksOwn, "own-20200101-aaaaaa")
	var ids []string
	for n := range intakeLiveMax {
		ids = append(ids, liveIntakeCheck(t, k.dataDir, n))
	}
	pump := k.turn(t, r, jobPump, "r1")
	k.mustRun(t, 6, true, "1 taken in")
	for id, want := range map[string]string{pump: checksOwn, "own-20200101-aaaaaa": checksOwn, ids[0]: checksRetired, ids[1]: checksOwn} {
		if got := inFolder(t, k.dataDir, id); got != want {
			t.Errorf("%s is in %q, want %q", id, got, want)
		}
	}
	if !strings.Contains(r.said.String(), "retired "+ids[0]) {
		t.Errorf("the output does not name the retired check:\n%s", r.said)
	}

	old := ownTask(jobPump, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), "r", originIntake)
	if err := writeCheck(k.dataDir, checksProposed, old); err != nil {
		t.Fatal(err)
	}
	if err := moveCheck(io.Discard, k.dataDir, old.ID, checksOwn, checksProposed); err != nil {
		t.Fatal(err)
	}
	if inFolder(t, k.dataDir, old.ID) != checksOwn || inFolder(t, k.dataDir, ids[1]) != checksRetired {
		t.Error("the check just accepted stays, and the oldest other one is retired")
	}
	for _, row := range (&ownChecks{drafter: k.checkDrafter}).view().Checks {
		if row.ID == ids[0] {
			t.Error("a retired check is still listed")
		}
	}
}

func TestIntakeJob_FollowsTheConfig(t *testing.T) {
	c := &commonFlags{agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	e := evidenceJobs{c: c, pf: &pluginFlags{}, stores: &stores{}, log: slog.Default()}
	if j := e.intake(time.Hour); j.accept || j.max != intakeMax || j.since != intakeWindow || j.Name() != "improve-intake" {
		t.Errorf("by default: accept %v, max %d, since %s", j.accept, j.max, j.since)
	}
	e.cfg = config.Improve{IntakeAccept: true, IntakeMax: 1}
	j := e.intake(48 * time.Hour)
	if !j.accept || j.max != 1 || j.since != 48*time.Hour {
		t.Errorf("as set: accept %v, max %d, since %s", j.accept, j.max, j.since)
	}

	r, k := newIntakeRig(t)
	k.turn(t, r, jobPump, "r1")
	order := k.turn(t, r, jobOrder, "r2")
	j.checkIntake = k
	res, err := j.Run(context.Background())
	if err != nil || res.Summary != "intake: 1 taken in, 1 skipped" || !res.Changed || len(res.SourceRuns) != 1 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	tasks, _ := eval.LoadOwnTasks(checksDir(k.dataDir, checksOwn))
	if len(tasks) != 1 || inFolder(t, k.dataDir, tasks[0].ID) != checksOwn {
		t.Errorf("live checks: %v (the newest turn is %s)", tasks, order)
	}
}

func TestIntakeJob_IsRegisteredOnlyWhenSet(t *testing.T) {
	c := &commonFlags{agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	for every, want := range map[string]bool{"": false, "24h": true} {
		sched := improve.NewScheduler()
		evidenceJobs{c: c, pf: &pluginFlags{}, stores: &stores{}, log: slog.Default(), cfg: config.Improve{IntakeEvery: every}}.register(sched)
		if ran := sched.RunAll(context.Background()); (len(ran) == 1 && ran[0].JobName == "improve-intake") != want {
			t.Errorf("intake_every %q ran %+v", every, ran)
		}
	}
}

func TestDashChecks_IntakeSharesTheOneAtATimeState(t *testing.T) {
	r, k := newIntakeRig(t)
	k.turn(t, r, jobPump, "r1")
	release := make(chan struct{})
	answer := r.fake.GenerateFn
	r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		<-release
		return answer(ctx, req)
	}
	d := dashEval{checks: &ownChecks{drafter: r.checkDrafter, intake: k, base: context.Background()}}
	if _, err := d.IntakeChecks(); err != nil || !d.OwnChecks().TakingIn {
		t.Fatalf("the intake did not start: %v", err)
	}
	if _, err := d.DraftChecks(); err == nil {
		t.Error("a draft started while the intake runs")
	}
	if _, err := d.IntakeChecks(); err == nil {
		t.Error("a second intake started")
	}
	close(release)
	eventually(t, "the intake ends", func() bool { return !d.OwnChecks().Busy() })
	if v := d.OwnChecks(); v.Done != "1 taken in" || v.Failed != "" || v.Waiting() != 1 || len(v.Checks[0].Points) != 0 {
		t.Fatalf("view = %+v", v)
	}
	if _, err := (dashEval{}).IntakeChecks(); err == nil {
		t.Error("a Tenant without the control should refuse")
	}
}

func TestCmdImproveIntake_RunsOverTheStoredTurns(t *testing.T) {
	dataDir, cfgDir := seedImproveData(t)
	run := func(args ...string) (string, error) {
		return captureTenantStdout(t, func() error {
			return cmdImprove(context.Background(), append([]string{"intake", "--web=false", "--backend", "echo", "--data", dataDir, "--config", cfgDir}, args...))
		})
	}
	out, err := run()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(out), "0 taken in, 2 skipped") || !strings.Contains(out, "it came from cron") {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, args := range [][]string{{"--max", "0"}, {"--since", "0s"}, {"extra"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v should be refused", args)
		}
	}
}

func TestReplayTools_AreThoseOfACheckRun(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	c, pf := bindCommon(fs), bindPluginFlags(fs)
	if err := fs.Parse([]string{"--web=false", "--backend", "echo", "--data", t.TempDir(), "--config", t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := c.resolve(); err != nil {
		t.Fatal(err)
	}
	router, err := buildRouter(c, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	available, done, err := replayTools(c, pf, router, slog.Default())(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for tool, want := range map[string]bool{
		"memory_search": true, "recall": true, "skill_read": true,
		"memory_recall": false, "skill_save": false, "os_exec": false, "team_spawn": false, "no_such_tool": false,
	} {
		if available(tool) != want {
			t.Errorf("%s: available %v, want %v", tool, !want, want)
		}
	}
}
