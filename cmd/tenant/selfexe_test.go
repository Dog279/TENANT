package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// selfExe on a system with no /proc (VMware ESXi): os.Executable fails, and
// the path the process was started with stands in, when it names a real file.
func TestSelfExeVia(t *testing.T) {
	noProc := errors.New("readlink /proc/self/exe: no such file or directory")
	fail := func() (string, error) { return "", noProc }
	bin := filepath.Join(t.TempDir(), "tenant")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := selfExeVia(func() (string, error) { return "/real/tenant", nil }, bin); err != nil || got != "/real/tenant" {
		t.Errorf("os.Executable works: got %q, %v; want its answer", got, err)
	}
	if got, err := selfExeVia(fail, bin); err != nil || got != bin {
		t.Errorf("no /proc, started by path: got %q, %v; want %q", got, err, bin)
	}
	t.Chdir(filepath.Dir(bin))
	if got, err := selfExeVia(fail, "."+string(filepath.Separator)+"tenant"); err != nil || got != bin {
		t.Errorf("no /proc, started by a relative path: got %q, %v; want %q", got, err, bin)
	}
	for _, arg0 := range []string{filepath.Join(filepath.Dir(bin), "gone"), filepath.Dir(bin) + string(filepath.Separator), "no-such-command-tenant-test"} {
		if got, err := selfExeVia(fail, arg0); !errors.Is(err, noProc) {
			t.Errorf("no /proc, arg0 %q: got %q, %v; want os.Executable's error", arg0, got, err)
		}
	}
}
