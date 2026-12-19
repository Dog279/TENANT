package fleet

import (
	"errors"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
	if was := set(0); was.PrivilegeCount == 1 {
		t.Cleanup(func() { set(was.Privileges[0].Attributes) })
	}
}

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

func TestChildFileOutlastsAFileHeldForItselfAlone(t *testing.T) {
	withoutBackupPrivilege(t)
	path := ChildPath(t.TempDir())
	c := validChild()
	c.Ceiling = CeilingFull
	if err := SaveChild(path, c); err != nil {
		t.Fatal(err)
	}

	held := holdUnshared(t, path)
	release := time.AfterFunc(150*time.Millisecond, func() { _ = syscall.CloseHandle(held) })
	defer release.Stop()
	if got, err := OpenChild(path).Current(); err != nil || got.Ceiling != CeilingFull {
		t.Fatalf("a read while the file was held for a moment: %+v, %v", got, err)
	}

	stuck := holdUnshared(t, path)
	f := OpenChild(path)
	start := time.Now()
	got, err := f.Current()
	if !errors.Is(err, syscall.Errno(32)) || got.Serves("os_read_file") {
		_ = syscall.CloseHandle(stuck)
		t.Fatalf("a read of a file held for good: %+v, %v; want the sharing violation and a Child that serves nothing", got, err)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond || waited > 10*time.Second {
		t.Errorf("the read gave up after %s, want about a second", waited)
	}

	if err := syscall.CloseHandle(stuck); err != nil {
		t.Fatal(err)
	}
	if got := must(f.Current())(t); got.Ceiling != CeilingFull {
		t.Errorf("after the file was let go: %+v", got)
	}
}
