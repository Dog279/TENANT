package selfupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// ErrPrevInUse is Swap's refusal on Windows when the previous version is
// still running: Windows never deletes a mapped image, so tenant.prev.exe
// cannot make way until that process exits.
var ErrPrevInUse = errors.New("the previous version is still running and holds the .prev binary; restart Tenant, then retry")

// ErrUnverified is Swap's refusal of a binary that no verdict vouches for
// (Decide, TEN-636). Nothing was changed.
var ErrUnverified = errors.New("refused to install the new binary: nothing verified the release it came from (no verdict), so nothing was changed")

// Test seams: TestSwapNoGap fails each to prove what every step leaves behind.
var (
	linkFn   = os.Link
	renameFn = os.Rename
)

// PrevPath is where Swap keeps the binary it replaced: exe + ".prev", with a
// Windows ".exe" kept last (tenant.prev.exe) so the name stays runnable.
func PrevPath(exe string) string { return sibling(exe, ".prev") }

// newPath is where Rollback parks the binary it demotes on Windows.
func newPath(exe string) string { return sibling(exe, ".new") }

// RemoveParked deletes the binary Rollback set aside on Windows
// (tenant.new.exe), once no process runs it. Rollback cannot do it itself:
// the binary it demotes is the one that is still running, and Windows does
// not delete a running image. So the next Tenant to start from exe calls
// this, and so does the next update (TEN-658: the file stayed for good). A
// file that is still held stays for the next call. On other systems Rollback
// parks nothing, and a file of that name is not Tenant's to delete.
func RemoveParked(exe string) {
	if runtime.GOOS == "windows" {
		_ = os.Remove(newPath(exe))
	}
}

// heldFor is how long a rename waits for a file that another handle has
// open. It was 5 seconds until a staged binary stayed held for longer on a
// machine with an endpoint security agent, in the middle of a full test run
// (2026-12-08). A variable so that the test of a file that stays held does
// not take as long.
var heldFor = 15 * time.Second

// held runs a rename of file again while Windows refuses it because another
// handle has the file open. A binary that has just run or been written is
// held for an instant by its own process on the way out or by a virus
// scanner, and so is the running binary at the moment another process starts
// from it. A rename then fails with access denied or a sharing violation
// (errors 5 and 32; windows-latest, 2026-11-27: a fleet machine's update
// rolled back at its swap, right after the trial run). The instant passes,
// so the rename is tried again, for heldFor in all, before the caller is
// told. held reports how long it waited, and an error for a file that stayed
// held names the file.
func held(file string, rename func() error) (time.Duration, error) {
	err := rename()
	if runtime.GOOS != "windows" || !heldNow(err) {
		return 0, err
	}
	start := time.Now()
	for heldNow(err) && time.Since(start) < heldFor {
		time.Sleep(100 * time.Millisecond)
		err = rename()
	}
	waited := time.Since(start)
	if heldNow(err) {
		return waited, fmt.Errorf("%s stayed open in another program for %s (a virus scanner, or a process that has not finished exiting): %w",
			filepath.Base(file), waited.Round(time.Second), err)
	}
	return waited, err
}

// heldNow reports whether err is what Windows answers for a file that
// another handle has open: access denied, or a sharing violation.
func heldNow(err error) bool {
	return errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32))
}

func sibling(exe, tag string) string {
	if ext := filepath.Ext(exe); strings.EqualFold(ext, ".exe") {
		return strings.TrimSuffix(exe, ext) + tag + ext
	}
	return exe + tag
}

// Swap installs staged (a smoke-tested binary on exe's filesystem) as exe,
// keeps the old binary at PrevPath(exe) for Rollback, and gives the new file
// the old one's mode. v is the verdict on the archive staged came from
// (Decide): without one Swap refuses with ErrUnverified and touches nothing.
//
// Unix: a hard link puts the old binary under both names, then one rename
// replaces the exe entry atomically, so there is no instant at which exe is
// missing, and a failure before the rename leaves exe untouched. A filesystem
// without hard links falls back to the two renames below.
//
// Windows: a running image may be renamed but not replaced or deleted, so the
// old binary is renamed aside and the new one renamed in. Between those two
// syscalls there is no tenant.exe; an OS stop landing there leaves the
// operator one line, `ren tenant.new.exe tenant.exe` (whatever the staged
// file is called). Either binary still open in another handle is waited for
// (held): the one that runs, at the first rename, and the staged one, at the
// second. A first rename that fails has touched nothing; a second rename
// that fails puts the old binary back itself.
//
// waited is how long the renames waited for a held file, for the caller to
// say so: zero on Unix, and on Windows when nothing held either file.
//
// Swap takes only a verdict that names a case Decide gives (vouches): another
// package cannot name the type, but Go's type inference can make a zero one
// (new(T), T inferred from Swap's own signature), which names no case.
func Swap(exe, staged string, v *verdict) (waited time.Duration, err error) {
	if !vouches(v) {
		return 0, ErrUnverified
	}
	info, err := os.Stat(exe)
	if err != nil {
		return 0, err
	}
	if err := os.Chmod(staged, info.Mode().Perm()); err != nil {
		return 0, err
	}
	prev := PrevPath(exe)
	if err := os.Remove(prev); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if runtime.GOOS == "windows" {
			return 0, fmt.Errorf("%w (%v)", ErrPrevInUse, err)
		}
		return 0, err
	}
	if runtime.GOOS != "windows" && linkFn(exe, prev) == nil {
		if err := renameFn(staged, exe); err != nil {
			_ = os.Remove(prev) // exe was never touched; a spare link to it would only confuse a rollback
			return 0, err
		}
		return 0, nil
	}
	waited, err = held(exe, func() error { return os.Rename(exe, prev) })
	if err != nil {
		return waited, err
	}
	w, err := held(staged, func() error { return renameFn(staged, exe) })
	waited += w
	if err != nil {
		if _, back := held(prev, func() error { return os.Rename(prev, exe) }); back != nil {
			return waited, fmt.Errorf("%w; and %s could not be put back (%v): rename it to %s by hand", err, prev, back, filepath.Base(exe))
		}
		return waited, err
	}
	return waited, nil
}

// Rollback puts PrevPath(exe) back as exe. On Unix one rename does it with no
// gap. On Windows the running new binary is first renamed to tenant.new.exe
// (it cannot be replaced while mapped), then the old one renamed in: the
// same two-syscall gap as Swap, with the same one-line fix.
func Rollback(exe string) error {
	prev := PrevPath(exe)
	if _, err := os.Stat(prev); err != nil {
		return fmt.Errorf("nothing to roll back to: %w", err)
	}
	if runtime.GOOS != "windows" {
		return os.Rename(prev, exe)
	}
	parked := newPath(exe)
	if _, err := held(exe, func() error { return os.Rename(exe, parked) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := held(prev, func() error { return os.Rename(prev, exe) }); err != nil {
		return fmt.Errorf("%w: %s is parked at %s; rename it back by hand", err, filepath.Base(exe), filepath.Base(parked))
	}
	_ = os.Remove(parked) // fails while the demoted binary still runs; RemoveParked deletes it after it has exited
	return nil
}

// vouches reports whether v is a verdict Decide could have given: one that
// names a case. A nil one, or a zero one made without Decide, does not.
func vouches(v *verdict) bool {
	return v != nil && v.basis >= bySignature && v.basis <= byMaster
}
