package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

func TestProfileStarterRunsSandboxedJobsOnlyWhenAskedFor(t *testing.T) {
	p := execProfile{Backend: "restricted", Policy: sandbox.Policy{Enforce: true, WorkDir: t.TempDir()}}
	start := profileStarter(func(context.Context) (execProfile, string, error) { return p, "local", nil })
	var log bytes.Buffer
	if _, err := start(context.Background(), "echo hi", &log); !errors.Is(err, osys.ErrNoBackground) {
		t.Fatalf("a foreground command on a sandboxed surface was started, not left to the runner: %v", err)
	}
	proc, err := start(osys.AsBackground(context.Background()), "echo in-the-sandbox", &log)
	if err != nil {
		t.Fatalf("background on a sandboxed surface: %v", err)
	}
	out, _ := io.ReadAll(proc.Stdout())
	if err := proc.Wait(); err != nil || !strings.Contains(string(out), "in-the-sandbox") {
		t.Fatalf("the job: %q %v (stderr %q)", out, err, log.String())
	}
	dir := realTemp(t)
	proc, err = start(osys.WithWorkDir(osys.AsBackground(context.Background()), dir), "pwd -P", &log)
	if err != nil {
		t.Fatalf("a model-chosen work dir on a sandboxed surface: %v", err)
	}
	out, _ = io.ReadAll(proc.Stdout())
	if err := proc.Wait(); err != nil || strings.TrimSpace(string(out)) != dir {
		t.Fatalf("the job ran in %q (%v), want %s", out, err, dir)
	}
}
