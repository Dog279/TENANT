//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
)

func childNoWindow(*exec.Cmd) {}

var childExec = syscall.Exec

func childReplace(ctx context.Context, exe, dir string, kept bool, log *slog.Logger) error {
	if kept {
		return exitError{code: childRestartCode}
	}
	cmd := childCommand(context.Background(), exe, "child", "run", "--dir", dir)
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	err := childExec(cmd.Path, cmd.Args, env)
	if errors.Is(err, syscall.ENOSYS) {
		log.Info("fleet child: this system cannot put a program in a running process's place; this process stays and keeps the new version as a process of its own", "exe", exe)
		return childKeep(ctx, exe, dir, log)
	}
	return fmt.Errorf("%w: exec %s: %v", errNotReplaced, cmd.Path, err)
}
