package fleet

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"tenant/internal/datalock"
)

// AtRestPaths are the master's fleet files that hold something worth
// stealing or forging: fleet.json, the master's identity, the record of
// which process holds the fleet, and the fleet key that every machine's
// memory is encrypted to (KeyPath). They are written owner-only; doctor
// audits them and the file tools refuse them.
func AtRestPaths(dir string) []string {
	return []string{StorePath(dir), MasterIdentityPath(dir), MasterOldIdentityPath(dir), filepath.Join(dir, holderFileName), KeyPath(dir)}
}

// KeyPath is the master's fleet key under its config dir (TEN-532): sealed by
// the operating system's secret protector where there is one, an owner-only
// file otherwise. Only shadow.CreateKey and shadow.OpenKey read or write it;
// nothing may read it into a Go string.
func KeyPath(dir string) string { return filepath.Join(dir, "fleet-key") }

// takeHolder takes the lock on the fleet's holder file at path, exclusively,
// making the lock file only when create is set. Having it, it removes the
// holder file: while the lock is held by whoever took it, a holder file there
// was left by a process that died holding the fleet. Left there, it named the
// dead process to anyone who looked while a new master started, between
// taking the fleet and recording itself, about 3 ms (TEN-664); with no file, a
// reader finds the fleet held and no record yet, and waits for the record.
//
// ponytail: a look in the instant between taking the lock and removing the
// file still finds the old record and names the dead process. Closing that
// needs the record tied to the lock it was written under.
func takeHolder(path string, create bool) (*datalock.Lock, error) {
	take := datalock.ExclusiveFileIfThere
	if create {
		take = datalock.ExclusiveFile
	}
	lock, err := take(path + ".lock")
	if fi, serr := os.Lstat(path); err == nil && serr == nil && fi.Mode().IsRegular() {
		// A record, and only a record: whatever else is there is not the
		// fleet's to remove. One that cannot be removed is overwritten when
		// the new master records itself.
		_ = os.Remove(path)
	}
	return lock, err
}

// LockPaths are the fleet's lock files. They hold nothing, but one that is
// replaced no longer excludes anybody, so nothing but the fleet writes them.
func LockPaths(dir string) []string {
	return []string{StorePath(dir) + ".lock", filepath.Join(dir, holderFileName+".lock")}
}

// CurrentHolder is the process that holds the fleet in dir right now, by its
// own account, for a process that is not it: the command line. held is false
// when no process holds the fleet, whatever a holder file left by a crash
// says.
//
// It finds out by trying the holder's lock for an instant. A master that
// starts in that instant is told the fleet is held; one that holds its fleet
// for long tries again, so the instant costs it a few seconds at worst.
func CurrentHolder(dir string) (h Holder, held bool) {
	path := filepath.Join(dir, holderFileName)
	lock, err := takeHolder(path, false) // no lock file: no master ever ran here, and looking makes none
	if err == nil {
		_ = lock.Release()
		return Holder{}, false
	}
	if !errors.Is(err, datalock.ErrBusy) {
		return Holder{}, false
	}
	if b, err := os.ReadFile(path); err == nil && len(b) <= 4<<10 {
		_ = json.Unmarshal(b, &h)
	}
	return h, true
}
