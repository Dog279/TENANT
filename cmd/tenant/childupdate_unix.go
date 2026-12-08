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

// childExec is exec(2). Tests replace it.
var childExec = syscall.Exec

// childReplace gives this process's place to the binary now at exe: it
// execs it, with the command line the units run, so the process the service
// manager watches carries on as the new version. Every file this process
// opened closes on exec, the audit log's lock with it. It returns only when
// the exec failed.
//
// A system with no exec for a running program (VMware ESXi answers "function
// not implemented") is served as Windows is: this process stays as the keeper
// of the new one (childKeep), and a child a keeper started asks the keeper
// for its restart.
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
