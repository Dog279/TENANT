//go:build darwin || linux

package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSizeKeepsTheDatabaseLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logbook.db")
	s := open(t, path, "boot-1")
	defer s.Close()
	if got := probeSQLiteLock(t, path); got != "held" {
		t.Fatalf("after Open the probe saw %q, want held", got)
	}
	if _, _, err := s.Size(ctx); err != nil {
		t.Fatal(err)
	}
	if got := probeSQLiteLock(t, path); got != "held" {
		t.Fatalf("Size dropped the process's lock on the database: the probe saw %q", got)
	}
}

func probeSQLiteLock(t *testing.T, path string) string {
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

func TestHelperLockProbe(t *testing.T) {
	path := os.Getenv("TENANT_LOCK_PROBE")
	if path == "" {
		t.Skip("helper process for probeSQLiteLock")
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
