package eval

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxOwnTaskBytes = 1 << 20

var ownTaskID = regexp.MustCompile(`^own-[A-Za-z0-9._-]+$`)

func LoadOwnTask(data []byte, path string) (*Task, error) {
	if len(data) > maxOwnTaskBytes {
		return nil, fmt.Errorf("eval: %s is larger than %d bytes", path, maxOwnTaskBytes)
	}
	t, err := LoadTask(data, path)
	if err != nil {
		return nil, err
	}
	if t.Subset != SubsetOwn || t.Mode != ModeLive || !ownTaskID.MatchString(t.ID) {
		return nil, fmt.Errorf("eval: %s: an own check needs subset own, mode live and an id that starts with own- and holds only letters, digits, dots, dashes and underscores", path)
	}
	if err := t.checkWorkDir(); err != nil {
		return nil, err
	}
	return t, nil
}

func LoadOwnTasks(dir string) ([]*Task, []error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{fmt.Errorf("eval: own checks: %w", err)}
	}
	var out []*Task
	var bad []error
	from := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		t, err := readOwnTask(path)
		if err == nil && from[t.ID] != "" {
			err = fmt.Errorf("eval: %s: the id %s is already used by %s", path, t.ID, from[t.ID])
		}
		if err != nil {
			bad = append(bad, err)
			continue
		}
		from[t.ID] = e.Name()
		out = append(out, t)
	}
	return out, bad
}

func readOwnTask(path string) (*Task, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("eval: own check: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("eval: %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("eval: own check: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxOwnTaskBytes+1))
	if err != nil {
		return nil, fmt.Errorf("eval: read %s: %w", path, err)
	}
	return LoadOwnTask(data, path)
}
