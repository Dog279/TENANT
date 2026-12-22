//go:build unix

package fsperm

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const openNoFollow = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC

var beforeRepairOpen func(dir, name string)

func repairPath(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return false, nil
	}
	if info.Mode().IsRegular() {
		dir := filepath.Dir(path)
		dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return false, &os.PathError{Op: "open", Path: dir, Err: err}
		}
		defer func() { _ = unix.Close(dfd) }()
		return tightenFileAt(dfd, filepath.Base(path), path, uint32(info.Mode().Perm()))
	}
	fd, err := unix.Open(path, openNoFollow, 0)
	if skippedOpen(err) {
		return false, nil
	}
	if err != nil {
		return false, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd)
	_, changed, err := tightenFD(fd, path)
	return changed, err
}

func repairTree(root string) (int, error) {
	fd, err := unix.Open(root, openNoFollow, 0)
	if skippedOpen(err) {
		return 0, nil
	}
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: root, Err: err}
	}
	return repairFD(fd, root)
}

func repairFD(fd int, path string) (int, error) {
	defer unix.Close(fd)
	isDir, changed, err := tightenFD(fd, path)
	if err != nil {
		return 0, err
	}
	fixed := 0
	if changed {
		fixed++
	}
	if !isDir {
		return fixed, nil
	}
	names, err := dirNames(fd, path)
	if err != nil {
		return fixed, err
	}
	for _, name := range names {
		child := filepath.Join(path, name)
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if skippedOpen(err) {
				continue
			}
			return fixed, &os.PathError{Op: "fstatat", Path: child, Err: err}
		}
		if kind := uint32(st.Mode) & unix.S_IFMT; kind != unix.S_IFDIR && kind != unix.S_IFREG {
			continue
		}
		if beforeRepairOpen != nil {
			beforeRepairOpen(path, name)
		}
		if uint32(st.Mode)&unix.S_IFMT == unix.S_IFREG {
			changed, err := tightenFileAt(fd, name, child, uint32(st.Mode))
			if changed {
				fixed++
			}
			if err != nil {
				return fixed, err
			}
			continue
		}
		cfd, err := unix.Openat(fd, name, openNoFollow, 0)
		if skippedOpen(err) {
			continue
		}
		if err != nil {
			return fixed, &os.PathError{Op: "openat", Path: child, Err: err}
		}
		n, err := repairFD(cfd, child)
		fixed += n
		if err != nil {
			return fixed, err
		}
	}
	return fixed, nil
}

func tightenFD(fd int, path string) (isDir, changed bool, err error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return false, false, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	mode := uint32(st.Mode)
	var maximum uint32
	switch mode & unix.S_IFMT {
	case unix.S_IFDIR:
		isDir, maximum = true, uint32(PrivateDirMode)
	case unix.S_IFREG:
		maximum = uint32(PrivateFileMode)
	default:
		return false, false, nil
	}
	perm := mode & 0o777
	if perm&^maximum == 0 {
		return isDir, false, nil
	}
	if err := unix.Fchmod(fd, perm&maximum); err != nil {
		return isDir, false, &os.PathError{Op: "fchmod", Path: path, Err: err}
	}
	return isDir, true, nil
}

func tightenFileAt(dirfd int, name, path string, mode uint32) (bool, error) {
	perm := mode & 0o777
	if perm&^uint32(PrivateFileMode) == 0 {
		return false, nil
	}
	err := chmodNoFollow(dirfd, name, perm&uint32(PrivateFileMode))
	if skippedOpen(err) {
		return false, nil
	}
	if err != nil {
		return false, &os.PathError{Op: "fchmodat", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false, nil
	}
	if uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR && uint32(st.Mode)&0o777 == perm&uint32(PrivateFileMode) {
		return false, reopenSwappedDir(dirfd, name, path)
	}
	return uint32(st.Mode)&unix.S_IFMT == unix.S_IFREG, nil
}

func reopenSwappedDir(dirfd int, name, path string) error {
	fd, err := unix.Openat(dirfd, name, openNoFollow|unix.O_DIRECTORY, 0)
	if skippedOpen(err) || errors.Is(err, unix.ENOTDIR) {
		return nil
	}
	if errors.Is(err, unix.EACCES) {
		if err := chmodNoFollow(dirfd, name, uint32(PrivateDirMode)); err != nil && !skippedOpen(err) {
			return &os.PathError{Op: "fchmodat", Path: path, Err: err}
		}
		return nil
	}
	if err != nil {
		return &os.PathError{Op: "openat", Path: path, Err: err}
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Fchmod(fd, uint32(PrivateDirMode)); err != nil {
		return &os.PathError{Op: "fchmod", Path: path, Err: err}
	}
	return nil
}

func dirNames(fd int, path string) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, &os.PathError{Op: "dup", Path: path, Err: err}
	}
	dir := os.NewFile(uintptr(dup), path)
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func skippedOpen(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) ||
		errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENXIO)
}
