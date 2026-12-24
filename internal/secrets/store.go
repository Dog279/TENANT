package secrets

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
)

const (
	fileMode = 0o600
	dirMode  = 0o700
)

type Protection struct {
	Path      string
	Exists    bool
	Protected bool
	Mechanism string
	Detail    string
}

func ReadFile(path string) ([]byte, error) {
	if path == "" {
		return nil, &os.PathError{Op: "read", Path: path, Err: os.ErrInvalid}
	}
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	if err := Harden(path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func Peek(path string) ([]byte, error) {
	if path == "" {
		return nil, &os.PathError{Op: "read", Path: path, Err: os.ErrInvalid}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("secrets: refusing symlink %s", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("secrets: %s is not a regular file", path)
	}
	return os.ReadFile(path)
}

var onWrite atomic.Pointer[func(path string)]

func OnWrite(fn func(path string)) {
	if fn == nil {
		onWrite.Store(nil)
		return
	}
	onWrite.Store(&fn)
}

func wrote(path string) {
	if fn := onWrite.Load(); fn != nil {
		(*fn)(path)
	}
}

func WriteFile(path string, data []byte) error {
	if path == "" {
		return &os.PathError{Op: "write", Path: path, Err: os.ErrInvalid}
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := renameFile(tmp, path); err != nil {
		return err
	}
	defer wrote(path)
	if err := protectPath(path, false); err != nil {
		return fmt.Errorf("secrets: protect %s: %w", path, err)
	}
	report := Probe(path)
	if !report.Protected {
		if report.Detail == "" {
			report.Detail = "effective protection could not be verified"
		}
		return fmt.Errorf("secrets: %s: %s", path, report.Detail)
	}
	return nil
}

func HandOver(path string, data []byte) error {
	if path == "" {
		return &os.PathError{Op: "write", Path: path, Err: os.ErrInvalid}
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if report := Probe(tmp); !report.Protected {
		return fmt.Errorf("secrets: %s: %s", path, cmp.Or(report.Detail, "effective protection could not be verified"))
	}
	if err := renameFile(tmp, path); err != nil {
		return err
	}
	wrote(path)
	return nil
}

func writeTemp(path string, data []byte) (tmp string, err error) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if err := ensurePrivateDir(dir, true); err != nil {
		return "", fmt.Errorf("secrets: protect parent %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, base+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp = f.Name()
	if err := writeSyncClose(f, data); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := protectPath(tmp, false); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("secrets: protect temporary file: %w", err)
	}
	return tmp, nil
}

var (
	linkFile   = os.Link
	renameFile = os.Rename
)

func CreateExclusive(path string, data []byte) (created bool, err error) {
	if path == "" {
		return false, &os.PathError{Op: "create", Path: path, Err: os.ErrInvalid}
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := linkFile(tmp, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		if created, err := createExclusiveInPlace(path, data); !created || err != nil {
			return created, err
		}
	}
	defer wrote(path)
	report := Probe(path)
	if !report.Protected {
		if report.Detail == "" {
			report.Detail = "effective protection could not be verified"
		}
		return true, fmt.Errorf("secrets: %s: %s", path, report.Detail)
	}
	return true, nil
}

func createExclusiveInPlace(path string, data []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	if err := protectPath(path, false); err != nil {
		_ = f.Close()
		return true, fmt.Errorf("secrets: protect %s: %w", path, err)
	}
	return true, writeSyncClose(f, data)
}

func writeSyncClose(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func Harden(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("secrets: refusing symlink %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("secrets: %s is not a regular file", path)
	}
	if err := ensurePrivateDir(filepath.Dir(path), false); err != nil {
		return err
	}
	if ok, _, _, err := probePath(path, false); err != nil || !ok {
		if err := protectPath(path, false); err != nil {
			return err
		}
	}
	report := Probe(path)
	if !report.Protected {
		if report.Detail == "" {
			report.Detail = "effective protection could not be verified"
		}
		return errors.New(report.Detail)
	}
	return nil
}

func ProtectFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("secrets: refusing symlink %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("secrets: %s is not a regular file", path)
	}
	if err := protectPath(path, false); err != nil {
		return err
	}
	ok, _, detail, err := probePath(path, false)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("secrets: %s: %s", path, detail)
	}
	return nil
}

func Probe(path string) Protection {
	report := Protection{Path: path}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		report.Detail = "not present"
		return report
	}
	if err != nil {
		report.Detail = err.Error()
		return report
	}
	report.Exists = true
	if info.Mode()&os.ModeSymlink != 0 {
		report.Detail = "secret path is a symlink"
		return report
	}
	if !info.Mode().IsRegular() {
		report.Detail = "secret path is not a regular file"
		return report
	}
	fileOK, mechanism, fileDetail, err := probePath(path, false)
	report.Mechanism = mechanism
	if err != nil {
		report.Detail = err.Error()
		return report
	}
	dir := filepath.Dir(path)
	dirOK, dirMechanism, dirDetail, err := probePath(dir, true)
	if report.Mechanism == "" {
		report.Mechanism = dirMechanism
	}
	if err != nil {
		report.Detail = err.Error()
		return report
	}
	report.Protected = fileOK && dirOK
	if !fileOK {
		report.Detail = fileDetail
	} else if !dirOK {
		report.Detail = dirDetail
	} else {
		report.Detail = fileDetail + "; " + dirDetail
	}
	return report
}

func ensurePrivateDir(path string, create bool) error {
	if create {
		if err := os.MkdirAll(path, dirMode); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("secrets: parent %s is not a real directory", path)
	}
	if ok, _, _, err := probePath(path, true); err == nil && ok {
		return nil
	}
	if err := protectPath(path, true); err != nil {
		return err
	}
	ok, _, detail, err := probePath(path, true)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New(detail)
	}
	return nil
}
