//go:build windows

package fleet

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows/svc/eventlog"
)

const osLogSource = "TenantChild"

func OpenOSLog() (write func(line string) error, done func(), err error) {
	l, err := eventlog.Open(osLogSource)
	if err != nil {
		return nil, nil, fmt.Errorf("fleet: the event log: %w", err)
	}
	return func(line string) error { return l.Info(1, line) }, func() { _ = l.Close() }, nil
}

func RegisterOSLog() error {
	err := eventlog.InstallAsEventCreate(osLogSource, eventlog.Info|eventlog.Warning|eventlog.Error)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("fleet: register the event source: %w", err)
	}
	return nil
}

func UnregisterOSLog() error { return eventlog.Remove(osLogSource) }
