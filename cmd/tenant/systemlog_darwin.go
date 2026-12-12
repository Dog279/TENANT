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

// systemLogSource is the tag Tenant writes as. A variable for the live test,
// which writes under a tag of its own.
var systemLogSource = "tenant"

// systemLogTool is the system's own program for putting a line in its log.
const systemLogTool = "/usr/bin/logger"

// systemLogger is what openSystemLog answers with on a Mac: there is nothing
// to hold open, a line is one run of systemLogTool.
type systemLogger struct{}

func (systemLogger) Close() error { return nil }

// openSystemLog checks that the system's logger is there to run. It writes
// nothing.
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

// writeSystemLog writes msg to the Mac's log as a daemon error, with the
// system's logger. Go's log/syslog writes to the socket /var/run/syslog, which
// takes the line and, on macOS 26 at least, does not carry it into the log
// that `log show` reads: the write returned no error and the line was nowhere
// (TEN-651). logger goes through the system library, and its line is read
// back with
//
//	/usr/bin/log show --last 10m --predicate 'eventMessage CONTAINS "did not start"'
func writeSystemLog(msg string) error {
	if _, err := openSystemLog(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// "--": the message is never read as one of logger's options.
	cmd := exec.CommandContext(ctx, systemLogTool, "-p", "daemon.err", "-t", systemLogSource, "--", msg)
	if out, err := procprotect.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("%s: %w: %s", systemLogTool, err, strings.TrimSpace(string(out)))
	}
	return nil
}
