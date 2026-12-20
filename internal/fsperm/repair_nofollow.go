//go:build unix && !linux

package fsperm

import "golang.org/x/sys/unix"

func chmodNoFollow(dirfd int, name string, mode uint32) error {
	return unix.Fchmodat(dirfd, name, mode, unix.AT_SYMLINK_NOFOLLOW)
}
