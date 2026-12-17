//go:build !windows

package runtrace

import (
	"os"
	"path/filepath"
	"testing"
)

// runs.db is owner-only like Tenant's other stores: a new one is made so, and
// one an older Tenant made 0644 is tightened when it is next opened.
func TestOpenMakesRunsDBPrivate(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "runs.db")
	older := filepath.Join(dir, "older-runs.db")
	if err := os.WriteFile(older, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(older, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fresh, older} {
		s, err := Open(path, Config{})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm&^0o600 != 0 {
			t.Errorf("%s is %v after Open, want at most 0600", filepath.Base(path), perm)
		}
	}
}
