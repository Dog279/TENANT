//go:build windows

package main

import (
	"context"
	"log/slog"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// childNoWindow gives a process a child starts a console with no window. A
// child under the service manager has no console, and Windows would open a
// window for every console program it starts.
func childNoWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// childReplace gives this process's place to the binary now at exe. Windows
// has no exec: a child an older process keeps exits and is started again by
// it; any other becomes the keeper of the new one, which the service manager
// and the logon task go on seeing as this process.
func childReplace(ctx context.Context, exe, dir string, kept bool, log *slog.Logger) error {
	if kept {
		return exitError{code: childRestartCode}
	}
	return childKeep(ctx, exe, dir, log)
}
