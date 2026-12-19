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

func init() {
	if os.Getenv("TENANT_TEST_NO_EXEC") != "" {
		childExec = func(string, []string, []string) error { return syscall.ENOSYS }
	}
}

func TestChildReplaceWithoutExec(t *testing.T) {
	prevExec, prevCmd := childExec, childCommand
	t.Cleanup(func() { childExec, childCommand = prevExec, prevCmd })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	childExec = func(string, []string, []string) error { t.Error("a kept child called exec"); return nil }
	var exit exitError
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", true, log); !errors.As(err, &exit) || exit.code != childRestartCode {
		t.Fatalf("a kept child: %v, want exit code %d", err, childRestartCode)
	}

	childExec = func(string, []string, []string) error { return syscall.EACCES }
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", false, log); !errors.Is(err, errNotReplaced) {
		t.Fatalf("exec refused: %v, want errNotReplaced", err)
	}

	childExec = func(string, []string, []string) error { return syscall.ENOSYS }
	codes, started := []int{childRestartCode, 0}, 0
	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		if !slices.Contains(args, "--kept") {
			return exec.CommandContext(ctx, exe, args...)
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

	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/x/no-such-binary", args...)
	}
	if err := childReplace(t.Context(), "/x/tenant", "/x/dir", false, log); !errors.Is(err, errNotReplaced) {
		t.Fatalf("no exec and no start: %v, want errNotReplaced", err)
	}
}
