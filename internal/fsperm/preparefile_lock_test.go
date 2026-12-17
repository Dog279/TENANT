//go:build darwin || linux

package fsperm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// sqliteShared is the byte range SQLite's unix VFS takes its SHARED lock on:
// from PENDING_BYTE + 2 (0x40000002) for 510 bytes.
const sqliteShared, sqliteSharedLen = 0x40000002, 510

// TestPrepareFileKeepsTheProcessesLocks: a POSIX lock belongs to the
// process and the file, so closing any descriptor of the file drops every
// lock the process holds on it. PrepareFile on a database this process
// already has open (serve opens skills.db twice) must not drop SQLite's
// lock, or another program believes it is the last connection and deletes
// the -wal and -shm under the running process (TEN-701). The lock is
// looked for from another process: F_GETLK never reports the caller's own.
func TestPrepareFileKeepsTheProcessesLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skills.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lock := syscall.Flock_t{Type: syscall.F_RDLCK, Start: sqliteShared, Len: sqliteSharedLen}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock); err != nil {
		t.Fatal(err)
	}
	if got := probeLock(t, path); got != "held" {
		t.Fatalf("before PrepareFile the probe saw %q, want held", got)
	}
	if err := PrepareFile(path); err != nil {
		t.Fatal(err)
	}
	if got := probeLock(t, path); got != "held" {
		t.Fatalf("PrepareFile on an open database dropped this process's lock: the probe saw %q", got)
	}
	assertAtMost(t, path, PrivateFileMode)
}

// TestPrepareFileRefusesADirectory: a path that is a folder (an operator's
// --sql-db, say) is an error, and its mode is left as it was.
func TestPrepareFileRefusesADirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db-folder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	err := PrepareFile(dir)
	if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Fatalf("PrepareFile on a folder: got %v, want an error saying it is not a regular file", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("PrepareFile changed the folder's mode to %v", info.Mode().Perm())
	}
}

// probeLock asks a child process whether a lock is held on SQLite's SHARED
// range of path, and returns its answer: "held" or "free".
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
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Start: sqliteShared, Len: sqliteSharedLen}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lock); err != nil {
		t.Fatal(err)
	}
	answer := "held"
	if lock.Type == syscall.F_UNLCK {
		answer = "free"
	}
	_, _ = os.Stdout.WriteString("probe: " + answer + "\n")
}
