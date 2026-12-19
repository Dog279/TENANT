package main

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/eval"
	"tenant/internal/logs/event"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestEvalNightlyJob_SmokeArtifact(t *testing.T) {
	c := captureChannelEvents(t)
	tmp := t.TempDir()
	j := &evalNightlyJob{
		c:            &commonFlags{dataDir: tmp},
		pf:           &pluginFlags{},
		subset:       eval.SubsetSmoke,
		artifactDir:  filepath.Join(tmp, "artifacts"),
		baselinePath: filepath.Join(tmp, "does-not-exist.json"),
	}

	res, err := j.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Changed {
		t.Error("eval job must report Changed=false (it observes, never mutates)")
	}
	if got, _ := res.Details["overall"].(float64); got != 100 {
		t.Errorf("overall = %v, want 100 (smoke fixtures all pass)", res.Details["overall"])
	}
	if got, _ := res.Details["regressed"].(bool); got {
		t.Error("regressed = true, want false (no baseline present)")
	}

	entries, err := os.ReadDir(j.artifactDir)
	if err != nil {
		t.Fatalf("read artifact dir: %v", err)
	}
	reports, sawTrend := 0, false
	for _, e := range entries {
		switch {
		case strings.HasPrefix(e.Name(), "eval-") && strings.HasSuffix(e.Name(), ".json"):
			reports++
		case e.Name() == "trend.jsonl":
			sawTrend = true
		}
	}
	if reports != 1 {
		t.Fatalf("want exactly 1 report artifact in %s, got %d (entries: %v)", j.artifactDir, reports, entries)
	}
	if !sawTrend {
		t.Error("nightly run should have appended trend.jsonl (TEN-158)")
	}

	run := c.matching(eval.Run, event.OpStop)
	if len(run) != 1 || eventField(run[0], "overall").Value != 100.0 {
		t.Fatalf("run stop events = %v, want one with overall 100", run)
	}
	tasks := c.matching(eval.TaskRun, event.OpStop)
	if len(tasks) == 0 || len(tasks) != len(c.matching(eval.TaskRun, event.OpStart)) {
		t.Fatalf("task activities: %d stopped of %d started", len(tasks), len(c.matching(eval.TaskRun, event.OpStart)))
	}
	for _, e := range c.matching(eval.TaskRun, event.OpStart) {
		if e.Corr.RelatedID != run[0].Corr.ActivityID {
			t.Fatal("a task is not a child activity of its run")
		}
	}
	for _, e := range tasks {
		if r := eventField(e, "result").Value; r != "pass" {
			t.Errorf("task %v result = %v, want pass", eventField(e, "task").Value, r)
		}
	}
	if len(c.matching(eval.BaselineMissing, "")) != 1 || len(c.matching(eval.TrendUpdated, "")) != 1 {
		t.Error("the missing baseline and the trend update are not both catalogued")
	}
}

func TestEvalRegressionIsCatalogued(t *testing.T) {
	c := captureChannelEvents(t)
	tmp := t.TempDir()
	base, now := &eval.Report{Subset: eval.SubsetSmoke}, &eval.Report{Subset: eval.SubsetSmoke}
	for _, id := range strings.Split("abcdefghij", "") {
		base.Results = append(base.Results, eval.TaskResult{TaskID: id, Score: 100})
		now.Results = append(now.Results, eval.TaskResult{TaskID: id, Score: 80})
	}
	b, err := json.Marshal(eval.NewBaseline(base, "then", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tmp, "baseline.smoke.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if e := trendEntryFor(context.Background(), now, path, ""); !e.Regressed {
		t.Fatalf("entry = %+v, want a regression", e)
	}
	if got := c.matching(eval.Regression, ""); len(got) != 1 || !strings.Contains(got[0].Msg, "regressed against its baseline") {
		t.Fatalf("regression events = %v", got)
	}
}

func TestEvalSurfaceIsReadCommsSafe(t *testing.T) {
	mux := newToolMux()
	mux.Add("os", stubPlugin{Specs: []model.ToolSpec{
		{Name: "os_read_file"},
		{Name: "os_write_file", Gated: true},
		{Name: "os_exec", Gated: true},
	}})
	mux.Add("discord", stubPlugin{Specs: []model.ToolSpec{
		{Name: "discord_send_message", Gated: true},
	}})
	mux.Add("team", stubPlugin{Specs: []model.ToolSpec{
		{Name: "spawn_agent"},
		{Name: "team_await"},
	}})

	view, disp := restrictReadComms(mux, mux, "quality evals", nil)
	surface := &evalSurface{view, disp}

	got := map[string]bool{}
	for _, sp := range surface.All() {
		got[sp.Name] = true
	}
	if !got["os_read_file"] {
		t.Error("read tool missing from the eval surface")
	}
	for _, banned := range []string{"os_write_file", "os_exec", "discord_send_message", "spawn_agent", "team_await"} {
		if got[banned] {
			t.Errorf("%s is exposed to eval agents — an eval run can act on the world", banned)
		}
	}

	out, handled, err := surface.Dispatch(context.Background(), model.ToolCall{Name: "os_write_file"})
	if err != nil || !handled {
		t.Fatalf("refusal should be a handled tool result, got handled=%v err=%v", handled, err)
	}
	if !strings.Contains(out, "read/research-only") {
		t.Errorf("refusal should explain the surface, got: %s", out)
	}
}

func TestEvalTurnsStayOutOfRunsDB(t *testing.T) {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.Bool("web", false, "")
	if err := fs.Parse([]string{"-web=false"}); err != nil {
		t.Fatal(err)
	}
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir(), fs: fs}
	h := &eval.Harness{}
	cleanup, err := wireLiveHarness(context.Background(), h, c, &pluginFlags{}, eval.SubsetSmoke, qualityOpts{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	runner, done, err := h.AgentFactory(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, _, err := runner.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	st, err := runtrace.Open(filepath.Join(c.dataDir, "runs.db"), runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if runs, err := st.List(context.Background()); err != nil || len(runs) != 0 {
		t.Fatalf("eval turns in the operator's runs.db: %d (err = %v), want none", len(runs), err)
	}
}

func TestCmdEval_OutWritesTheReport(t *testing.T) {
	p := filepath.Join(t.TempDir(), "run.json")
	if err := cmdEval(context.Background(), []string{"--subset", "smoke", "--backend", "echo", "--quiet", "--out", p}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var rep eval.Report
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatalf("--out file is not a report: %v\n%s", err, data)
	}
	if rep.Subset != eval.SubsetSmoke || len(rep.Results) == 0 || rep.Aggregates.PassCount != len(rep.Results) {
		t.Fatalf("--out report = subset %q, %d results, %d passed", rep.Subset, len(rep.Results), rep.Aggregates.PassCount)
	}
}

func TestCmdEval_OutWrittenBeforeAnyTaskFinishes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "run.json")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = cmdEval(ctx, []string{"--subset", "smoke", "--backend", "echo", "--quiet", "--out", p})
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("a run stopped before its first task left no --out file: %v", err)
	}
	var rep eval.Report
	if err := json.Unmarshal(data, &rep); err != nil || rep.Subset != eval.SubsetSmoke || len(rep.Results) != 0 {
		t.Fatalf("--out file = %s (err %v), want an empty smoke report", data, err)
	}
}
