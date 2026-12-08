package main

// TEN-575: on a sandboxed surface, background: true runs the command as a job
// under that surface's backend (Seatbelt here), while its foreground commands
// keep the runner; a model-chosen work dir is refused there as the runner
// refuses it.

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
	ctx := osys.WithWorkDir(osys.AsBackground(context.Background()), t.TempDir())
	if _, err := start(ctx, "echo hi", &log); err == nil || !strings.Contains(err.Error(), "cd inside the command") {
		t.Fatalf("a model-chosen work dir on a sandboxed surface: %v", err)
	}
}
