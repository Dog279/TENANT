package fleet

import (
	"errors"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// withoutBackupPrivilege switches this process's backup privilege off until
// the test ends, where the session switched it on: an OpenSSH administrator
// session does. With it on, os.ReadFile reads a file that another handle
// holds for itself alone, so there is no held file for the read to wait out
// (seen on Windows Server 2025, 2026-12-07). An account that does not hold
// the privilege is left as it is.
func withoutBackupPrivilege(t *testing.T) {
	t.Helper()
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tok.Close() })
	name, err := windows.UTF16PtrFromString("SeBackupPrivilege")
	if err != nil {
		t.Fatal(err)
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		t.Fatal(err)
	}
	set := func(attributes uint32) (was windows.Tokenprivileges) {
		to := windows.Tokenprivileges{PrivilegeCount: 1}
		to.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: attributes}
		var n uint32
		if err := windows.AdjustTokenPrivileges(tok, false, &to, uint32(unsafe.Sizeof(was)), &was, &n); err != nil {
			t.Fatal(err)
		}
		return was
	}
	// was holds the privilege only if this changed it, that is, if it was on.
	if was := set(0); was.PrivilegeCount == 1 {
		t.Cleanup(func() { set(was.Privileges[0].Attributes) })
	}
}

// holdUnshared opens path as a scanner can have it: for itself alone, so
// that nothing else can open it to read until it is let go.
func holdUnshared(t *testing.T, path string) syscall.Handle {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// On Windows a file that something has open for itself alone cannot be read.
// The child's read of child.json waits a moment like that out. If the file
// stays held, the machine serves nothing, and it serves again at the first
// check after the file is let go, though the file itself did not change.
func TestChildFileOutlastsAFileHeldForItselfAlone(t *testing.T) {
	withoutBackupPrivilege(t)
	path := ChildPath(t.TempDir())
	c := validChild()
	c.Ceiling = CeilingFull
	if err := SaveChild(path, c); err != nil {
		t.Fatal(err)
	}

	// Held for a moment, as a scanner has a file that was just written.
	held := holdUnshared(t, path)
	release := time.AfterFunc(150*time.Millisecond, func() { _ = syscall.CloseHandle(held) })
	defer release.Stop()
	if got, err := OpenChild(path).Current(); err != nil || got.Ceiling != CeilingFull {
		t.Fatalf("a read while the file was held for a moment: %+v, %v", got, err)
	}

	// Held for good: the check gives up after about a second, and refuses.
	stuck := holdUnshared(t, path)
	f := OpenChild(path)
	start := time.Now()
	got, err := f.Current()
	if !errors.Is(err, syscall.Errno(32)) || got.Serves("os_read_file") { // ERROR_SHARING_VIOLATION
		_ = syscall.CloseHandle(stuck)
		t.Fatalf("a read of a file held for good: %+v, %v; want the sharing violation and a Child that serves nothing", got, err)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond || waited > 10*time.Second {
		t.Errorf("the read gave up after %s, want about a second", waited)
	}

	// Let go: the same file, not changed, is read at the next check.
	if err := syscall.CloseHandle(stuck); err != nil {
		t.Fatal(err)
	}
	if got := must(f.Current())(t); got.Ceiling != CeilingFull {
		t.Errorf("after the file was let go: %+v", got)
	}
}
