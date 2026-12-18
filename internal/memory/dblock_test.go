//go:build darwin || linux

package memory_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/skills"
)

// TestSecondOpenKeepsTheDatabaseLocked: serve opens skills.db twice in one
// process (the tool mux, then serve itself). The second open must leave the
// first one's SQLite lock in place: without it another program that opens
// the database and closes it believes it was the last connection, and
// deletes the -wal and -shm under the running process, which from then on
// never sees another process's writes (TEN-701). The lock is looked for
// from another process: F_GETLK never reports the caller's own locks.
func TestSecondOpenKeepsTheDatabaseLocked(t *testing.T) {
	type closer interface{ Close() error }
	opens := []struct {
		name string
		open func(string) (closer, error)
	}{
		{"skills.db", func(p string) (closer, error) { return skills.Open(p) }},
		{"episodes.db", func(p string) (closer, error) { return episodic.Open(p) }},
		{"facts.db", func(p string) (closer, error) { return semantic.Open(p) }},
	}
	for _, o := range opens {
		t.Run(o.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), o.name)
			first, err := o.open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Close()
			if got := probeLock(t, path); got != "held" {
				t.Fatalf("after the first open the probe saw %q, want held", got)
			}
			second, err := o.open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			if got := probeLock(t, path); got != "held" {
				t.Fatalf("the second open dropped the first one's lock: the probe saw %q", got)
			}
		})
	}
}

// probeLock asks a child process whether a lock is held on SQLite's SHARED
// range of path (PENDING_BYTE + 2, 510 bytes): "held" or "free".
func probeLock(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLockProbe$")
	cmd.Env = append(os.Environ(), "TENANT_LOCK_PROBE="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lock probe: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if a, ok := strings.CutPrefix(line, "probe: "); ok {
			return a
		}
	}
	t.Fatalf("lock probe printed no answer:\n%s", out)
	return ""
}

// TestHelperLockProbe is the child probeLock runs; on its own it does nothing.
func TestHelperLockProbe(t *testing.T) {
	path := os.Getenv("TENANT_LOCK_PROBE")
	if path == "" {
		t.Skip("helper process for probeLock")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Start: 0x40000002, Len: 510}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lock); err != nil {
		t.Fatal(err)
	}
	answer := "held"
	if lock.Type == syscall.F_UNLCK {
		answer = "free"
	}
	_, _ = os.Stdout.WriteString("probe: " + answer + "\n")
}
