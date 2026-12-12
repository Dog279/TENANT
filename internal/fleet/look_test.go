package fleet

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"tenant/internal/datalock"
)

// A look at a fleet or a child makes nothing. Before, each look took its lock
// by opening the lock file with O_CREATE and making its folder: looking at a
// folder another process was deleting made it again, or left the delete
// "directory not empty". The watch's read once a second did that to about
// half of the deletions that met it (TEN-664).
func TestALookMakesNothing(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if AuditHeld(gone) {
		t.Error("AuditHeld found a child in a folder that is not there")
	}
	if _, held := CurrentHolder(gone); held {
		t.Error("CurrentHolder found a master in a folder that is not there")
	}
	if n := len(Open(gone).states(true)); n != 0 {
		t.Errorf("a store in a folder that is not there has %d machines", n)
	}
	if _, err := os.Stat(gone); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a look made the folder: %v", err)
	}

	// A fleet.json with no lock file beside it (a restore, a copy) is read,
	// and the read makes no lock file; the next save does.
	m := newMaster(t)
	box, _ := m.add(t, "box", StateConfirmed)
	lock := StorePath(m.dir) + ".lock"
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if got := Open(m.dir).states(true)[box.ID]; got != StateConfirmed {
		t.Errorf("fleet.json without its lock file reads %q", got)
	}
	if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a read made the lock file: %v", err)
	}
	if err := m.store.Pause(box.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("a save made no lock file: %v", err)
	}

	// The race itself: the watch's forced read beside the deletion of the
	// folder. Nothing is left once both are done. Not on Windows, where a
	// file that is open cannot be deleted, so a read can still leave the
	// deletion unfinished; it no longer makes the folder again there either.
	if runtime.GOOS == "windows" {
		return
	}
	for i := 0; i < 200; i++ {
		dir := filepath.Join(t.TempDir(), "cfg")
		if err := Open(dir).SetAddresses([]string{"127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var rmErr error
		wg.Add(2)
		go func() { defer wg.Done(); Open(dir).states(true) }()
		go func() { defer wg.Done(); rmErr = os.RemoveAll(dir) }()
		wg.Wait()
		_, statErr := os.Stat(dir)
		if rmErr != nil || statErr == nil {
			t.Fatalf("run %d: the delete = %v, and the folder is there after it: %v", i, rmErr, statErr == nil)
		}
	}
}

// Whoever takes the fleet's holder lock removes a holder file left by a
// process that died holding the fleet. Before, a look in the moment between a
// new master taking the fleet and recording itself named the dead process
// (TEN-664).
func TestADeadHoldersRecordIsRemoved(t *testing.T) {
	m := newMaster(t)
	path := filepath.Join(m.dir, holderFileName)
	dead := Holder{PID: 999999, Role: "serve", Address: "10.9.9.9:9777", Since: time.Unix(1, 0).UTC()}
	stale := func() {
		t.Helper()
		b, err := json.Marshal(dead)
		if err != nil {
			t.Fatal(err)
		}
		if err := writePrivate(path, b); err != nil {
			t.Fatal(err)
		}
	}
	// The lock file is there, as after any crash.
	l, err := datalock.ExclusiveFile(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}

	stale()
	if _, held := CurrentHolder(m.dir); held {
		t.Error("CurrentHolder found the dead process holding the fleet")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dead process's record is still there: %v", err)
	}

	// A master that takes the fleet removes it too, before it starts to
	// serve and records itself: a look from then on finds the fleet held and
	// no record yet, which a caller waits out, and never the dead process.
	stale()
	mgr, err := newManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0", Role: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.hold(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dead process's record is still there once the fleet is taken: %v", err)
	}
	if h, held := CurrentHolder(m.dir); !held || h.PID != 0 {
		t.Errorf("a look while the fleet is taken and not yet recorded = %+v, %v; want held, by nobody named yet", h, held)
	}
	mgr.release()
}
