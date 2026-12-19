//go:build windows

package main

import (
	"context"
	"log/slog"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func childNoWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func childReplace(ctx context.Context, exe, dir string, kept bool, log *slog.Logger) error {
	if kept {
		return exitError{code: childRestartCode}
	}
	return childKeep(ctx, exe, dir, log)
}
