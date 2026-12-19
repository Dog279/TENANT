//go:build !windows && !darwin

package main

import "log/syslog"

var systemLogSource = "tenant"

func openSystemLog() (*syslog.Writer, error) {
	return syslog.New(syslog.LOG_ERR|syslog.LOG_DAEMON, systemLogSource)
}

func writeSystemLog(msg string) error {
	w, err := openSystemLog()
	if err != nil {
		return err
	}
	defer w.Close()
	return w.Err(msg)
}
