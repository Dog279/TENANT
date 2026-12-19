package datalock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var ErrBusy = errors.New("datalock: busy")

type Lock struct {
	f *os.File
}

const FileName = ".tenant.lock"

func Path(dataDir string) string { return filepath.Join(dataDir, FileName) }

func Shared(dataDir string) (*Lock, error) { return acquire(Path(dataDir), false) }

func Exclusive(dataDir string) (*Lock, error) { return acquire(Path(dataDir), true) }

func ExclusiveFile(path string) (*Lock, error) { return acquire(path, true) }

func ExclusiveFileIfThere(path string) (*Lock, error) { return take(path, true, false) }

var fileWait = 10 * time.Second

func File(path string, exclusive bool) (*Lock, error) { return file(path, exclusive, true) }

func FileIfThere(path string, exclusive bool) (*Lock, error) { return file(path, exclusive, false) }

func file(path string, exclusive, create bool) (*Lock, error) {
	deadline := time.Now().Add(fileWait)
	for {
		l, err := take(path+".lock", exclusive, create)
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			return l, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func acquire(path string, exclusive bool) (*Lock, error) { return take(path, exclusive, true) }

func take(path string, exclusive, create bool) (*Lock, error) {
	flag := os.O_RDWR
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("datalock: %w", err)
		}
		flag |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flag, 0o600)
	if err != nil {
		return nil, fmt.Errorf("datalock: %w", err)
	}
	if err := lockFile(f, exclusive); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := unlockFile(l.f)
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	l.f = nil
	return err
}
