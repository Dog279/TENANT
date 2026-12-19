package fsperm

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"tenant/internal/procprotect"
)

func Replace(path string, data []byte) error {
	return replace(path, data, PrivateFileMode, true)
}

func ReplaceWithMode(path string, data []byte, mode os.FileMode) error {
	return replace(path, data, mode, false)
}

func replace(path string, data []byte, mode os.FileMode, private bool) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	var f *os.File
	var err error
	procprotect.Ordinary(func() { f, err = os.CreateTemp(dir, base+".*.tmp") })
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := Flush(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if private {
		if err := RestrictFile(tmp); err != nil {
			return err
		}
	} else if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	err = os.Rename(tmp, path)
	for i := 0; i < 20 && runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32))); i++ {
		time.Sleep(15 * time.Millisecond)
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return err
	}
	FlushDir(dir)
	sweepStale(dir, base)
	return nil
}

const staleAfter = 10 * time.Minute

func sweepStale(dir, base string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleAfter)
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, base+".") || !strings.HasSuffix(name, ".tmp") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func Flush(f *os.File) error { return syncFile(f) }

var syncFile = func(f *os.File) error { return f.Sync() }

func FlushDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
