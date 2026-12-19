package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"tenant/internal/datalock"
)

type dirSwap struct {
	target       string
	staged       string
	aside        string
	movedAside   bool
	removedEmpty bool
	movedIn      bool
}

func swapDirs(swaps []*dirSwap) error {
	for i, s := range swaps {
		if err := s.do(); err != nil {
			for j := i - 1; j >= 0; j-- {
				if uerr := swaps[j].undo(); uerr != nil {
					err = errors.Join(err, uerr)
				}
			}
			return err
		}
	}
	return nil
}

func (s *dirSwap) do() error {
	if _, err := os.Lstat(s.target); err == nil {
		if removeIfEmpty(s.target) {
			s.removedEmpty = true
		} else {
			if err := os.Rename(s.target, s.aside); err != nil {
				return fmt.Errorf("backup: move %s aside: %w", s.target, err)
			}
			s.movedAside = true
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: %w", err)
	}
	if err := os.Rename(s.staged, s.target); err != nil {
		err = fmt.Errorf("backup: move the restored copy into %s: %w", s.target, err)
		if uerr := s.putBack(); uerr != nil {
			return fmt.Errorf("%w; %v", err, uerr)
		}
		return err
	}
	s.movedIn = true
	return nil
}

func (s *dirSwap) putBack() error {
	if s.movedAside {
		if err := os.Rename(s.aside, s.target); err != nil {
			return fmt.Errorf("putting the original back failed (%v): it is at %s", err, s.aside)
		}
		s.movedAside = false
	}
	if s.removedEmpty {
		if err := os.Mkdir(s.target, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("recreating the empty %s failed: %v", s.target, err)
		}
		s.removedEmpty = false
	}
	return nil
}

func (s *dirSwap) undo() error {
	if s.movedIn {
		if err := os.Rename(s.target, s.staged); err != nil {
			return fmt.Errorf("backup: undo %s: %w (the restored copy is still in place; the original is at %s)", s.target, err, s.aside)
		}
		s.movedIn = false
	}
	if err := s.putBack(); err != nil {
		return fmt.Errorf("backup: undo %s: %v", s.target, err)
	}
	return nil
}

func removeIfEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 1 {
		return false
	}
	if len(entries) == 1 {
		if entries[0].Name() != datalock.FileName || !entries[0].Type().IsRegular() {
			return false
		}
		if err := os.Remove(filepath.Join(dir, datalock.FileName)); err != nil {
			return false
		}
	}
	return os.Remove(dir) == nil
}
