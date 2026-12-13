package selfupdate

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPrevPath(t *testing.T) {
	for exe, want := range map[string]string{
		"/usr/local/bin/tenant":  "/usr/local/bin/tenant.prev",
		`C:\Tenant\tenant.exe`:   `C:\Tenant\tenant.prev.exe`,
		"tenant.EXE":             "tenant.prev.EXE",
		"/opt/tenant-1.2/tenant": "/opt/tenant-1.2/tenant.prev",
	} {
		if got := PrevPath(exe); got != want {
			t.Errorf("PrevPath(%q) = %q, want %q", exe, got, want)
		}
	}
}

// TestSwapNoGap runs real shell scripts as the binaries, so "runnable" is
// proven by running them, not by reading bytes.
func TestSwapNoGap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Unix swap path")
	}
	t.Cleanup(func() { linkFn, renameFn = os.Link, os.Rename })
	dir := t.TempDir()
	exe, prev := filepath.Join(dir, "tenant"), PrevPath(filepath.Join(dir, "tenant"))
	run := func(path string) string {
		t.Helper()
		out, err := exec.Command(path).Output()
		if err != nil {
			t.Fatalf("run %s: %v", path, err)
		}
		return strings.TrimSpace(string(out))
	}
	stage := func(says string) string {
		t.Helper()
		p := filepath.Join(dir, "staged")
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+says+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	absent := func(path, why string) {
		t.Helper()
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s exists: %s", path, why)
		}
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho old\n"), 0o750); err != nil {
		t.Fatal(err)
	}

	// A failure between the link and the rename: exe untouched, still old,
	// still runnable, and no .prev left to mislead a rollback.
	renameFn = func(string, string) error { return errors.New("injected") }
	if _, err := Swap(exe, stage("new"), vouched()); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("Swap with a failing rename = %v", err)
	}
	renameFn = os.Rename
	if got := run(exe); got != "old" {
		t.Fatalf("after a failed swap exe says %q, want old", got)
	}
	absent(prev, "a failed swap must not leave a prev")

	// The hard link holds the old binary under both names before the rename.
	linked := false
	linkFn = func(oldname, newname string) error {
		if err := os.Link(oldname, newname); err != nil {
			return err
		}
		if a, b := run(oldname), run(newname); a != "old" || b != "old" {
			t.Errorf("after Link: exe says %q, prev says %q; want both old", a, b)
		}
		linked = true
		return nil
	}
	staged := stage("new")
	if _, err := Swap(exe, staged, vouched()); err != nil {
		t.Fatal(err)
	}
	linkFn = os.Link
	if !linked {
		t.Fatal("the hard-link path was not taken")
	}
	if a, b := run(exe), run(prev); a != "new" || b != "old" {
		t.Fatalf("after Swap: exe says %q, prev says %q; want new and old", a, b)
	}
	absent(staged, "the staged file must be renamed in, not copied")
	if info, _ := os.Stat(exe); info.Mode().Perm() != 0o750 {
		t.Fatalf("exe mode = %o, want the old binary's 0750", info.Mode().Perm())
	}

	// Rollback restores the old binary and consumes prev.
	if err := Rollback(exe); err != nil {
		t.Fatal(err)
	}
	if got := run(exe); got != "old" {
		t.Fatalf("after Rollback exe says %q, want old", got)
	}
	absent(prev, "rollback must consume prev")
	if err := Rollback(exe); err == nil {
		t.Fatal("a second Rollback has nothing to restore and must say so")
	}

	// No hard links (the fallback): two renames, and a failed second rename
	// puts the old binary back.
	linkFn = func(string, string) error { return errors.New("operation not permitted") }
	renameFn = func(string, string) error { return errors.New("injected") }
	if _, err := Swap(exe, stage("new"), vouched()); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("fallback Swap with a failing rename = %v", err)
	}
	if got := run(exe); got != "old" {
		t.Fatalf("after a failed fallback swap exe says %q, want old", got)
	}
	absent(prev, "a failed fallback swap must put the old binary back under its own name")
	renameFn = os.Rename
	if _, err := Swap(exe, stage("new"), vouched()); err != nil {
		t.Fatal(err)
	}
	if a, b := run(exe), run(prev); a != "new" || b != "old" {
		t.Fatalf("after fallback Swap: exe says %q, prev says %q; want new and old", a, b)
	}
}

// TestSwapWindows is compile-checked everywhere and runs on Windows CI only.
func TestSwapWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Windows swap path")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "tenant.exe")
	prev := PrevPath(exe)
	if filepath.Base(prev) != "tenant.prev.exe" {
		t.Fatalf("prev = %s, want tenant.prev.exe", prev)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(b)
	}
	staged := filepath.Join(dir, "tenant.new.exe")
	write(exe, "old")
	write(staged, "new")

	// An old .prev held open (as the still-running previous version holds its
	// image) cannot be removed: the distinct error, and nothing touched.
	write(prev, "older")
	h, err := os.Open(prev)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Swap(exe, staged, vouched())
	if !errors.Is(err, ErrPrevInUse) || !strings.Contains(err.Error(), "restart Tenant, then retry") {
		t.Fatalf("Swap over a held prev = %v, want ErrPrevInUse", err)
	}
	if read(exe) != "old" || read(staged) != "new" {
		t.Fatal("a refused swap must touch nothing")
	}
	_ = h.Close()

	// The two-rename path.
	if _, err := Swap(exe, staged, vouched()); err != nil {
		t.Fatal(err)
	}
	if read(exe) != "new" || read(prev) != "old" {
		t.Fatalf("after Swap: exe = %q, prev = %q; want new and old", read(exe), read(prev))
	}
	if _, err := os.Stat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the staged file must be renamed in, not copied")
	}

	// Rollback parks the new binary and puts the old one back.
	if err := Rollback(exe); err != nil {
		t.Fatal(err)
	}
	if read(exe) != "old" {
		t.Fatalf("after Rollback exe = %q, want old", read(exe))
	}
	if _, err := os.Stat(prev); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("rollback must consume prev")
	}

	// The binary a rollback demotes is still running, so it stays parked
	// (TEN-658). RemoveParked leaves it while it is held, and deletes it once
	// the process has gone.
	parked := newPath(exe)
	if filepath.Base(parked) != "tenant.new.exe" {
		t.Fatalf("parked = %s, want tenant.new.exe", parked)
	}
	write(parked, "new, demoted")
	running, err := os.Open(parked)
	if err != nil {
		t.Fatal(err)
	}
	RemoveParked(exe)
	if read(parked) != "new, demoted" {
		t.Fatal("RemoveParked deleted a binary that is still open")
	}
	_ = running.Close()
	RemoveParked(exe)
	if _, err := os.Stat(parked); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("RemoveParked left %s after its process had gone", filepath.Base(parked))
	}
	if read(exe) != "old" {
		t.Fatal("RemoveParked touched the installed binary")
	}
}

// Off Windows a rollback parks nothing, so a file named like the parked
// binary is somebody else's, and stays.
func TestRemoveParkedIsWindowsOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows the parked binary is Tenant's own")
	}
	exe := filepath.Join(t.TempDir(), "tenant")
	if err := os.WriteFile(newPath(exe), []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	RemoveParked(exe)
	if _, err := os.Stat(newPath(exe)); err != nil {
		t.Fatalf("RemoveParked deleted %s on %s: %v", filepath.Base(newPath(exe)), runtime.GOOS, err)
	}
}

// TestSwapWaitsForAHeldBinary: on Windows a binary that has just run can
// still be open in another handle for an instant (its own process on the way
// out, a virus scanner), and a rename of it is refused meanwhile. Seen on
// windows-latest, 2026-11-27: a fleet machine's update rolled back at this
// rename, right after the trial run of the new binary. Swap and Rollback
// wait for the handle to go.
func TestSwapWaitsForAHeldBinary(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to rename a file another handle has open")
	}
	dir := t.TempDir()
	exe, staged := filepath.Join(dir, "tenant.exe"), filepath.Join(dir, "staged.exe")
	for path, content := range map[string]string{exe: "old", staged: "new"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hold := func(path string) {
		t.Helper()
		h, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, func() { _ = h.Close() })
	}
	hold(staged)
	hold(exe) // the binary that runs, at the moment a scanner looks at it (TEN-620)
	waited, err := Swap(exe, staged, vouched())
	if err != nil {
		t.Fatalf("Swap of two binaries held for an instant = %v", err)
	}
	if waited < 200*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("Swap says it waited %s for files held 300ms", waited)
	}
	hold(exe) // the new binary, as it is just after its process ended
	if err := Rollback(exe); err != nil {
		t.Fatalf("Rollback of a binary held for an instant = %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("after Rollback exe = %q, want old", b)
	}
}

// TestSwapNamesABinaryThatStaysHeld: a file that another program keeps open
// past the wait is not waited for without end. Swap gives up, says which
// file it was, and leaves the old binary as tenant.exe: untouched when the
// running binary was the one held, put back when the staged one was (TEN-620).
func TestSwapNamesABinaryThatStaysHeld(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to rename a file another handle has open")
	}
	was := heldFor
	heldFor = 300 * time.Millisecond
	t.Cleanup(func() { heldFor = was })

	for _, tc := range []struct{ name, held string }{
		{"the binary that runs", "tenant.exe"},
		{"the staged binary", "staged.exe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe, staged := filepath.Join(dir, "tenant.exe"), filepath.Join(dir, "staged.exe")
			for path, content := range map[string]string{exe: "old", staged: "new"} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			h, err := os.Open(filepath.Join(dir, tc.held))
			if err != nil {
				t.Fatal(err)
			}
			waited, err := Swap(exe, staged, vouched())
			_ = h.Close()
			if err == nil || !strings.Contains(err.Error(), tc.held+" stayed open in another program") {
				t.Fatalf("Swap with %s held for good = %v, want an error that names the file", tc.held, err)
			}
			if !errors.Is(err, syscall.Errno(32)) {
				t.Fatalf("the error must still carry what Windows said (a sharing violation): %v", err)
			}
			if waited < heldFor {
				t.Fatalf("Swap gave up after %s, before the %s it is to wait", waited, heldFor)
			}
			if b, _ := os.ReadFile(exe); string(b) != "old" {
				t.Fatalf("after a swap that gave up tenant.exe holds %q, want the old binary", b)
			}
			if b, _ := os.ReadFile(staged); string(b) != "new" {
				t.Fatalf("after a swap that gave up the staged file holds %q, want it left as it was", b)
			}
			if _, err := os.Stat(PrevPath(exe)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("after a swap that gave up there must be no .prev binary: %v", err)
			}
		})
	}
}
