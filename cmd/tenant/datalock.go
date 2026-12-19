package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"tenant/internal/datalock"
)

var holdDataDir = func(string) error { return nil }

var (
	heldMu    sync.Mutex
	heldLocks = map[string]*datalock.Lock{}
)

func lockDataDirForProcess(dir string) error {
	key := filepath.Clean(dir)
	heldMu.Lock()
	defer heldMu.Unlock()
	if heldLocks[key] != nil {
		return nil
	}
	l, err := datalock.Shared(key)
	if errors.Is(err, datalock.ErrBusy) {
		return fmt.Errorf("a restore is replacing %s right now; run this again when it finishes", key)
	}
	if err != nil {
		return nil
	}
	heldLocks[key] = l
	return nil
}
