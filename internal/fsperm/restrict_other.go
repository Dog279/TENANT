//go:build !windows

package fsperm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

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

func createAbsent(path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".new-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	err = os.Link(name, path)
	_ = os.Remove(name)
	switch {
	case err == nil:
		return restrict(path, PrivateFileMode)
	case errors.Is(err, fs.ErrExist):
		return tightenExisting(path)
	}
	return createByOpening(path)
}
