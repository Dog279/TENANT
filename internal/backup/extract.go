package backup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"tenant/internal/fsperm"
)

func extract(r *Reader, roots map[string]string) error {
	return r.Each(func(e Entry, content io.Reader) error {
		root, rel, _ := strings.Cut(e.Path, "/")
		base, ok := roots[root]
		if !ok || base == "" {
			return fmt.Errorf("backup: no restore target for the %s root", root)
		}
		dst := filepath.Join(base, filepath.FromSlash(rel))
		if relOut, err := filepath.Rel(base, dst); err != nil || !filepath.IsLocal(relOut) {
			return fmt.Errorf("backup: %s resolves outside %s", e.Path, base)
		}
		if err := fsperm.MkdirAll(filepath.Dir(dst)); err != nil {
			return fmt.Errorf("backup: create %s: %w", filepath.Dir(dst), err)
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fsperm.PrivateFileMode)
		if err != nil {
			return fmt.Errorf("backup: restore %s: %w", e.Path, err)
		}
		if _, err := io.Copy(f, content); err != nil {
			_ = f.Close()
			return fmt.Errorf("backup: restore %s: %w", e.Path, err)
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return fmt.Errorf("backup: restore %s: %w", e.Path, err)
		}
		return f.Close()
	})
}

var errNotEmpty = errors.New("backup: staging directory is not empty")

func emptyDir(dir string) error {
	if err := fsperm.MkdirAll(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%w: %s", errNotEmpty, dir)
	}
	return nil
}
