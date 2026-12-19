package main

import (
	"runtime/debug"
	"sync/atomic"

	"tenant/internal/lifecycle"
	"tenant/internal/logs"
)

func startBootRecord(hub *logs.Hub, life *lifecycle.Group, role string) (onPanic func()) {
	var crashed atomic.Bool
	onPanic = func() {
		if r := recover(); r != nil {
			crashed.Store(true)
			panic(r)
		}
	}
	debug.SetTraceback("all")
	life.Add(lifecycle.Release, "log book", hub.Flush)
	if stop := hub.BeginBoot(role); stop != nil {
		life.AddFunc(lifecycle.Release, "boot record", func() {
			if !crashed.Load() {
				stop()
			}
		})
	}
	return onPanic
}
