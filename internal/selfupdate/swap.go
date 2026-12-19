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

var ErrPrevInUse = errors.New("the previous version is still running and holds the .prev binary; restart Tenant, then retry")

var ErrUnverified = errors.New("refused to install the new binary: nothing verified the release it came from (no verdict), so nothing was changed")

var (
	linkFn   = os.Link
	renameFn = os.Rename
)

func PrevPath(exe string) string { return sibling(exe, ".prev") }

func newPath(exe string) string { return sibling(exe, ".new") }

func RemoveParked(exe string) {
	if runtime.GOOS == "windows" {
		_ = os.Remove(newPath(exe))
	}
}

var heldFor = 15 * time.Second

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

func heldNow(err error) bool {
	return errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32))
}

func sibling(exe, tag string) string {
	if ext := filepath.Ext(exe); strings.EqualFold(ext, ".exe") {
		return strings.TrimSuffix(exe, ext) + tag + ext
	}
	return exe + tag
}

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
			_ = os.Remove(prev)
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
	_ = os.Remove(parked)
	return nil
}

func vouches(v *verdict) bool {
	return v != nil && v.basis >= bySignature && v.basis <= byMaster
}
