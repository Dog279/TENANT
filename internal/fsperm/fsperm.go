package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"tenant/internal/procprotect"
)

const (
	PrivateDirMode  fs.FileMode = 0o700
	PrivateFileMode fs.FileMode = 0o600
)

type Issue struct {
	Path string
	Mode fs.FileMode
	Want fs.FileMode
}

func Audit(path string) (*Issue, error) {
	if isVolumeRoot(path) {
		return nil, fmt.Errorf("fsperm: refusing to audit filesystem root %s", path)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
		return nil, nil
	}
	want := PrivateFileMode
	if info.IsDir() {
		want = PrivateDirMode
	}
	if info.Mode().Perm()&^want == 0 {
		return nil, nil
	}
	return &Issue{Path: path, Mode: info.Mode().Perm(), Want: want}, nil
}

func Repair(path string) (bool, error) {
	if isVolumeRoot(path) {
		return false, fmt.Errorf("fsperm: refusing to repair filesystem root %s", path)
	}
	return repairPath(path)
}

func MkdirAll(path string) error {
	made, err := mkdirAll(path)
	if err != nil {
		return err
	}
	if isVolumeRoot(path) {
		return nil
	}
	for i := len(made) - 1; i >= 0; i-- {
		if err := passOn(made[i]); err != nil {
			return err
		}
	}
	return restrict(path, PrivateDirMode)
}

func mkdirAll(path string) (made []string, err error) {
	var missing []string
	for p := filepath.Clean(path); ; {
		if _, err := os.Stat(p); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, p)
		up := filepath.Dir(p)
		if up == p {
			break
		}
		p = up
	}
	procprotect.Ordinary(func() {
		for i := len(missing) - 1; i >= 0 && err == nil; i-- {
			switch e := os.Mkdir(missing[i], PrivateDirMode); {
			case e == nil:
				made = append(made, missing[i])
			case !errors.Is(e, fs.ErrExist):
				err = e
			}
		}
	})
	if err != nil {
		return made, err
	}
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		err = &fs.PathError{Op: "mkdir", Path: path, Err: errors.New("not a directory")}
	}
	return made, err
}

func WriteFile(path string, data []byte) error {
	f, err := OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func OpenFile(path string, flag int) (*os.File, error) {
	var f *os.File
	var err error
	procprotect.Ordinary(func() { f, err = os.OpenFile(path, flag, PrivateFileMode) })
	if err != nil {
		return nil, err
	}
	if err := restrict(path, PrivateFileMode); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func RestrictFile(path string) error { return restrict(path, PrivateFileMode) }

func RestrictDir(path string) error { return restrict(path, PrivateDirMode) }

func PrepareFile(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." && !isVolumeRoot(dir) {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			if err := MkdirAll(dir); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	if _, err := os.Stat(path); err == nil {
		return tightenExisting(path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("fsperm: %s is a symbolic link to a file that does not exist: create the file it points at first", path)
	}
	return createAbsent(path)
}

func tightenExisting(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("fsperm: %s is not a regular file", path)
	}
	return restrict(path, PrivateFileMode)
}

func createByOpening(path string) error {
	f, err := OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if errors.Is(err, fs.ErrExist) {
		return tightenExisting(path)
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func AuditTree(root string) ([]Issue, error) {
	if isVolumeRoot(root) {
		return nil, fmt.Errorf("fsperm: refusing to audit filesystem root %s", root)
	}
	var issues []Issue
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		issue, err := Audit(path)
		if err != nil {
			return err
		}
		if issue != nil {
			issues = append(issues, *issue)
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return issues, err
}

func isVolumeRoot(path string) bool {
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean)
	return clean == volume+string(filepath.Separator)
}

func RepairTree(root string) (int, error) {
	if isVolumeRoot(root) {
		return 0, fmt.Errorf("fsperm: refusing to repair filesystem root %s", root)
	}
	return repairTree(root)
}
