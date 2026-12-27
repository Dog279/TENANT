package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func seedImproveData(t *testing.T) (dataDir, cfgDir string) {
	t.Helper()
	ctx := context.Background()
	dataDir, cfgDir = t.TempDir(), t.TempDir()
	es, err := episodic.Open(filepath.Join(dataDir, "episodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range []episodic.Episode{
		{Prompt: "say hi", Response: "hi"},
		{Prompt: "rotate the logs", Response: "I could not finish", SourceRunID: "cli-run"},
	} {
		ep.AgentID, ep.EmbedderID, ep.Embedding = "main", "x", []float32{1, 0}
		if _, err := es.Insert(ctx, &ep); err != nil {
			t.Fatal(err)
		}
	}
	if err := es.Close(); err != nil {
		t.Fatal(err)
	}
	rs, err := runtrace.Open(filepath.Join(dataDir, "runs.db"), runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	r := runtrace.Run{TraceID: "cli-run", AgentID: "main", Source: "cron", Outcome: "error", ErrorClass: "loop_ceiling",
		ToolCalls: []runtrace.ToolCall{{Name: "os_exec", Arguments: `{"cmd":"logrotate"}`, Result: "exit status 2", Outcome: "error"}}}
	if err := rs.Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := rs.Finish(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := rs.Close(); err != nil {
		t.Fatal(err)
	}
	return dataDir, cfgDir
}

func TestCmdImproveEvidenceShowsATroubledTurn(t *testing.T) {
	ctx := context.Background()
	dataDir, cfgDir := seedImproveData(t)
	out, err := captureTenantStdout(t, func() error {
		return cmdImprove(ctx, []string{"evidence", "--backend", "echo", "--data", dataDir, "--config", cfgDir})
	})
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(out, "CASE 2")
	for _, s := range []string{"request: rotate the logs", "the run failed (loop_ceiling)", `1. os_exec {"cmd":"logrotate"} → error: exit status 2`} {
		if !strings.Contains(first, s) {
			t.Errorf("the first case lacks %q:\n%s", s, out)
		}
	}
	if !strings.Contains(out, "request: say hi") {
		t.Errorf("the quiet turn is missing:\n%s", out)
	}
	if err := cmdImprove(ctx, []string{"status"}); err == nil {
		t.Error("an unknown subcommand should be refused")
	}
}

func TestCmdImproveGradeRunsTheGraderOverNewTurns(t *testing.T) {
	ctx := context.Background()
	dataDir, cfgDir := seedImproveData(t)
	grade := func() string {
		out, err := captureTenantStdout(t, func() error {
			return cmdImprove(ctx, []string{"grade", "--backend", "echo", "--data", dataDir, "--config", cfgDir})
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := grade(); !strings.Contains(out, "grade: 0 turns graded") || !strings.Contains(out, "1 answers from the grader could not be read") {
		t.Fatalf("the echo model is no grader, so its one answer should be set aside:\n%s", out)
	}
	if out := grade(); !strings.Contains(out, "grade: no new turns") {
		t.Fatalf("a second run should find nothing new:\n%s", out)
	}
}

func TestGradeLine(t *testing.T) {
	for _, tc := range []struct {
		v    runtrace.Verdict
		want string
	}{
		{runtrace.Verdict{}, "not a task  say hi"},
		{runtrace.Verdict{Task: true, Done: true}, "done        say hi"},
		{runtrace.Verdict{Task: true, Summary: "every_part: one file is left"}, "NOT DONE    say hi\n            every_part: one file is left"},
	} {
		if got := gradeLine("say hi", tc.v); got != tc.want {
			t.Errorf("gradeLine = %q, want %q", got, tc.want)
		}
	}
}

func TestGradeModel_AQualityModelGetsRealTurnsOnlyWithTheSavedEgressPermission(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	own := model.NewRouter(model.NewEmptyRegistry(), slog.Default())
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}

	if r, role, note := gradeModel(c, own, slog.Default()); r != own || role != model.RolePlanner || note != "" {
		t.Fatalf("with no quality model the agent's own model grades, quietly: role %q, note %q", role, note)
	}

	if err := persistLaunchConfig(c.cfgDir, &launchConfig{}, func(lc *launchConfig) {
		lc.Improve.QualityModel, lc.Improve.QualityModelKind = "claude-test", "anthropic"
	}); err != nil {
		t.Fatal(err)
	}
	r, role, note := gradeModel(c, own, slog.Default())
	if r != own || role != model.RolePlanner || !strings.Contains(note, "saved egress permission") {
		t.Fatalf("without the permission the agent's own model must grade and say why: role %q, note %q", role, note)
	}

	if err := os.WriteFile(settingsPath(c.cfgDir, "main"), []byte(`{"permissions":{"egress":"allow"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, role, note = gradeModel(c, own, slog.Default())
	if r != own || role != model.RolePlanner || !strings.Contains(note, "could not be set up") {
		t.Fatalf("with the permission the quality model is tried; with no key it cannot be set up: role %q, note %q", role, note)
	}
}
