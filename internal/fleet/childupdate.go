package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"tenant/internal/secrets"
)

const childUpdateFileName = "child-update.json"

const (
	StepTrial  = "trial"
	StepProven = "proven"
	StepCommit = "commit"
)

type ChildUpdate struct {
	UpdateReport
	Step     string    `json:"step,omitempty"`
	SHA256   string    `json:"sha256,omitempty"`
	Deadline time.Time `json:"deadline,omitzero"`
}

func ChildUpdatePath(dir string) string { return filepath.Join(dir, childUpdateFileName) }

func ReadChildUpdate(dir string) (u ChildUpdate, ok bool, err error) {
	b, err := secrets.Peek(ChildUpdatePath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return u, false, nil
	}
	if err != nil {
		return u, false, fmt.Errorf("fleet: child update: %w", err)
	}
	if len(b) > maxChildBytes {
		return u, false, errors.New("fleet: child update: the file is too large")
	}
	if err := json.Unmarshal(b, &u); err != nil {
		return ChildUpdate{}, false, fmt.Errorf("fleet: child update: %w", err)
	}
	return u, true, nil
}

func WriteChildUpdate(dir string, u ChildUpdate) error {
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(ChildUpdatePath(dir), append(b, '\n'))
}
