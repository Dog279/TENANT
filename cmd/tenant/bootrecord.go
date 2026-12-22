package main

import (
	"runtime/debug"
	"sync/atomic"

	"tenant/internal/lifecycle"
	"tenant/internal/logs"
)

func startBootRecord(hub *logs.Hub, life *lifecycle.Group, role string, toolStats func()) (onPanic func()) {
	var crashed atomic.Bool
	onPanic = func() {
		if r := recover(); r != nil {
			crashed.Store(true)
			panic(r)
		}
	}
	debug.SetTraceback("all")
	life.AddFunc(lifecycle.Record, "tool stats", toolStats)
	life.Add(lifecycle.Record, "log book", hub.Flush)
	if stop := hub.BeginBoot(role); stop != nil {
		life.AddFunc(lifecycle.Record, "boot record", func() {
			if !crashed.Load() {
				stop()
			}
		})
	}
	return onPanic
}
