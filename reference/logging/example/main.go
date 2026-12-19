package main

import (
	"log/slog"
	"os"
	"time"

	tenantlog "tenant/reference/logging"
)

func main() {
	log := tenantlog.New("example-sidecar")

	if err := log.Ping(); err != nil {
		log.Warn("no live hub — lines wait in the spool for Tenant", "reason", err)
	}
	log.Info("started", "pid", os.Getpid(), "version", "0.1")

	slog.SetDefault(slog.New(log.Handler()))
	slog.Info("this line came through slog", "elapsed", 250*time.Millisecond)

	_ = log.Event("tool_call", "tool call disk_check", map[string]string{"tool": "disk_check", "args": `{"path":"/"}`})

	log.Error("something failed", "err", os.ErrNotExist)
}
