//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

// TENANT_TEST_NO_EXEC makes every process of the tests, the helper processes
// that stand in for a child too, run as on a system with no exec, so that a
// whole update between real processes can be run that way:
//
//	TENANT_TEST_NO_EXEC=1 go test -run TestFleetUpdateRealProcesses ./cmd/tenant/
func init() {
	if os.Getenv("TENANT_TEST_NO_EXEC") != "" {
		childExec = func(string, []string, []string) error { return syscall.ENOSYS }
	}
}

// A system whose exec answers "function not implemented" (VMware ESXi, seen
// 2026-11-28: a machine's update was rolled back at the restart) gets the
// restart Windows has: the process stays as the keeper of the new version.
func TestChildReplaceWithoutExec(t *testing.T) {
	prevExec, prevCmd := childExec, childCommand
	t.Cleanup(func() { childExec, childCommand = prevExec, prevCmd })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// A child a keeper started asks the keeper for its restart: no exec.
	childExec = func(string, []string, []string) error { t.Error("a kept child called exec"); return nil }
	var exit exitError
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", true, log); !errors.As(err, &exit) || exit.code != childRestartCode {
		t.Fatalf("a kept child: %v, want exit code %d", err, childRestartCode)
	}

	// An exec that fails for any other reason is not a replacement, and
	// starts nothing: the caller puts the old binary back.
	childExec = func(string, []string, []string) error { return syscall.EACCES }
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", false, log); !errors.Is(err, errNotReplaced) {
		t.Fatalf("exec refused: %v, want errNotReplaced", err)
	}

	// No exec: the new version runs as a kept process. It asks for one
	// restart, then stops by itself, and that is this process's end.
	childExec = func(string, []string, []string) error { return syscall.ENOSYS }
	codes, started := []int{childRestartCode, 0}, 0
	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		if !slices.Contains(args, "--kept") {
			return exec.CommandContext(ctx, exe, args...) // the command line exec is handed
		}
		if want := []string{"child", "run", "--dir", "/x/dir", "--kept"}; exe != "/x/tenant" || !slices.Equal(args, want) {
			t.Errorf("the kept child is %s %v, want /x/tenant %v", exe, args, want)
		}
		started++
		return exec.CommandContext(ctx, "/bin/sh", "-c", fmt.Sprintf("exit %d", codes[min(started, len(codes))-1]))
	}
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", false, log); err != nil {
		t.Fatalf("no exec: %v, want the kept child's own end", err)
	}
	if started != 2 {
		t.Fatalf("the kept child was started %d times, want 2: once, and once more when it asked", started)
	}

	// A new version that cannot be started at all is not a replacement.
	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/x/no-such-binary", args...)
	}
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", false, log); !errors.Is(err, errNotReplaced) {
		t.Fatalf("no exec and no start: %v, want errNotReplaced", err)
	}
}
