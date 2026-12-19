//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"tenant/internal/procprotect"
)

var systemLogSource = "tenant"

const systemLogTool = "/usr/bin/logger"

type systemLogger struct{}

func (systemLogger) Close() error { return nil }

func openSystemLog() (systemLogger, error) {
	fi, err := os.Stat(systemLogTool)
	if err != nil {
		return systemLogger{}, err
	}
	if fi.IsDir() || fi.Mode()&0o111 == 0 {
		return systemLogger{}, fmt.Errorf("%s is not a program this account can run", systemLogTool)
	}
	return systemLogger{}, nil
}

func writeSystemLog(msg string) error {
	if _, err := openSystemLog(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, systemLogTool, "-p", "daemon.err", "-t", systemLogSource, "--", msg)
	if out, err := procprotect.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("%s: %w: %s", systemLogTool, err, strings.TrimSpace(string(out)))
	}
	return nil
}
