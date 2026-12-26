package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"tenant/internal/eval"
	"tenant/internal/fsperm"
)

const checkFileMax = 1 << 20

func importCheck(w io.Writer, dataDir, folder string) error {
	data, err := readCheckYAML(filepath.Join(folder, "check.yaml"))
	if err != nil {
		return err
	}
	proposed := checksDir(dataDir, checksProposed)
	if err := fsperm.MkdirAll(proposed); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(proposed, ".import-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staged) }()
	t, err := stageCheck(data, folder, staged)
	if err != nil {
		return err
	}
	dst := checkFile(dataDir, checksProposed, t.ID)
	switch where, err := draftedIn(dataDir, t.ID); {
	case err != nil:
		return err
	case where != "":
		return fmt.Errorf("%s is already there: %s", t.ID, checkFile(dataDir, where, t.ID))
	}
	if err := fsperm.WriteFile(t.FilePath, data); err != nil {
		return err
	}
	if err := moveCheckFiles(t, dst); err != nil {
		return err
	}
	fmt.Fprintf(w, "imported %s, %d points: it waits for `tenant improve check accept %s`\n", t.ID, len(t.Expected.Points), t.ID)
	return nil
}

func readCheckYAML(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > checkFileMax {
		return nil, fmt.Errorf("%s must be a regular file of at most %d bytes", path, checkFileMax)
	}
	return os.ReadFile(path)
}

func stageCheck(data []byte, folder, staged string) (*eval.Task, error) {
	t, err := eval.LoadTask(data, filepath.Join(folder, "check.yaml"))
	if err != nil {
		return nil, err
	}
	source := filepath.Join(folder, "files")
	named := t.Work != nil && t.Work.Files != ""
	if named && t.Work.Files != t.ID+".files" {
		return nil, fmt.Errorf("work.files must be %q, the name files/ gets once it is imported, not %q", t.ID+".files", t.Work.Files)
	}
	if _, err := os.Lstat(source); err == nil && !named {
		return nil, fmt.Errorf("%s is there, but check.yaml does not name it: set work.files to %q", source, t.ID+".files")
	} else if err != nil && (named || !errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	if named {
		if _, err := copyRegularTree(source, filepath.Join(staged, t.Work.Files), workCopyMax); err != nil {
			return nil, err
		}
	}
	return eval.LoadOwnTask(data, filepath.Join(staged, "check.yaml"))
}
