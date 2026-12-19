//go:build darwin

package osys

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|unix.O_NOFOLLOW_ANY, perm)
	if errors.Is(err, syscall.EINVAL) {
		return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
	}
	return f, linkAppeared(path, err)
}
