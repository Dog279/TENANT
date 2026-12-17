//go:build !windows

package fsperm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Supported reports whether POSIX owner/group/world modes are enforceable.
func Supported() bool { return true }

func passOn(string) error { return nil }

func restrict(path string, maximum os.FileMode) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	return os.Chmod(path, mode&maximum)
}

// createAbsent makes path, an empty private file, without opening it there.
// A file made by opening it is closed again, and that close would drop a lock
// SQLite took on the file in this process the moment it appeared (TEN-701):
// so the empty file is made under a name of its own and linked into place. A
// file that appeared meanwhile is kept. Where the file system makes no hard
// links, the file is made by opening it after all.
func createAbsent(path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".new-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Close(); err != nil {
		return err
	}
	switch err := os.Link(name, path); {
	case errors.Is(err, fs.ErrExist):
	case err != nil:
		return createByOpening(path)
	}
	return restrict(path, PrivateFileMode)
}
