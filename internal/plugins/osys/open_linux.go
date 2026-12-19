//go:build linux

package osys

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	how := unix.OpenHow{Flags: uint64(flag | unix.O_CLOEXEC), Resolve: unix.RESOLVE_NO_SYMLINKS}
	if flag&os.O_CREATE != 0 {
		how.Mode = uint64(perm.Perm())
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &how)
	if err == nil {
		return os.NewFile(uintptr(fd), path), nil
	}
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
	}
	return nil, linkAppeared(path, &os.PathError{Op: "open", Path: path, Err: err})
}
