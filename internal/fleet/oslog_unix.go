//go:build !windows

package fleet

import (
	"fmt"
	"log/syslog"
)

func OpenOSLog() (write func(line string) error, done func(), err error) {
	w, err := syslog.New(syslog.LOG_AUTHPRIV|syslog.LOG_NOTICE, "tenant-child")
	if err != nil {
		return nil, nil, fmt.Errorf("fleet: the system log: %w", err)
	}
	return w.Notice, func() { _ = w.Close() }, nil
}

func RegisterOSLog() error   { return nil }
func UnregisterOSLog() error { return nil }
