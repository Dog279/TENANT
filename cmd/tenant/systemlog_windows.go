//go:build windows

package main

import "golang.org/x/sys/windows/svc/eventlog"

var systemLogSource = "Tenant"

func openSystemLog() (*eventlog.Log, error) { return eventlog.Open(systemLogSource) }

func writeSystemLog(msg string) error {
	l, err := openSystemLog()
	if err != nil {
		return err
	}
	defer l.Close()
	return l.Error(1, msg)
}
