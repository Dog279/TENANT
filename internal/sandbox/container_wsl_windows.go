//go:build windows

package sandbox

import (
	"context"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"tenant/internal/procprotect"
)

func probeWSLOS(ctx context.Context) (wsl, kernel string) {
	exe, err := wslExePath()
	if err != nil {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := procprotect.Output(exec.CommandContext(ctx, exe, "--version"))
	if err != nil {
		return "", ""
	}
	return parseWSLVersion(decodeConsoleOutput(out))
}

func wslExePath() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wsl.exe"), nil
}
