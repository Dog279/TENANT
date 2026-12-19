package fleet

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"tenant/internal/datalock"
)

func AtRestPaths(dir string) []string {
	return []string{StorePath(dir), MasterIdentityPath(dir), MasterOldIdentityPath(dir), filepath.Join(dir, holderFileName), KeyPath(dir)}
}

func KeyPath(dir string) string { return filepath.Join(dir, "fleet-key") }

func takeHolder(path string, create bool) (*datalock.Lock, error) {
	take := datalock.ExclusiveFileIfThere
	if create {
		take = datalock.ExclusiveFile
	}
	lock, err := take(path + ".lock")
	if fi, serr := os.Lstat(path); err == nil && serr == nil && fi.Mode().IsRegular() {
		_ = os.Remove(path)
	}
	return lock, err
}

func LockPaths(dir string) []string {
	return []string{StorePath(dir) + ".lock", filepath.Join(dir, holderFileName+".lock")}
}

func CurrentHolder(dir string) (h Holder, held bool) {
	path := filepath.Join(dir, holderFileName)
	lock, err := takeHolder(path, false)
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
