package logs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/runtrace"
)

const HousekeeperLease = leaseName

const MinSecretLen = minSecretLen

const mirrorOnlyExt = ".mirror-only"

type MirrorOnly struct {
	Boot    string    `json:"boot"`
	PID     int       `json:"pid"`
	Host    string    `json:"host"`
	Since   time.Time `json:"since"`
	Why     string    `json:"why"`
	Running bool      `json:"-"`
	Path    string    `json:"-"`
}

func (h *Hub) markMirrorOnly(why string) {
	if h.root == "" {
		return
	}
	id := runtrace.BootID()
	dir := filepath.Join(h.root, "boots")
	lockPath := filepath.Join(dir, id+".lock")
	if why == "" {
		_ = os.Remove(filepath.Join(dir, id+mirrorOnlyExt))
		if l := h.lb.mark.Swap(nil); l != nil {
			_ = l.Release()
			_ = os.Remove(lockPath)
		}
		return
	}
	if fsperm.MkdirAll(dir) != nil {
		return
	}
	if h.lb.boot.Load() == nil && h.lb.mark.Load() == nil {
		if l, err := datalock.ExclusiveFile(lockPath); err == nil {
			h.lb.mark.Store(l)
		}
	}
	p := process()
	b, _ := json.Marshal(MirrorOnly{Boot: id, PID: p.PID, Host: p.Host, Since: time.Now().UTC(), Why: why})
	_ = fsperm.WriteFile(filepath.Join(dir, id+mirrorOnlyExt), b)
}

func MirrorOnlyProcesses(root string) ([]MirrorOnly, error) {
	dir := filepath.Join(root, "boots")
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []MirrorOnly
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), mirrorOnlyExt)
		if !ok || !ValidID(id) || !e.Type().IsRegular() {
			continue
		}
		var m MirrorOnly
		path := filepath.Join(dir, e.Name())
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		m.Boot, m.Path, m.Running = id, path, BootAlive(root, id)
		out = append(out, m)
	}
	return out, nil
}

func BootAlive(root, id string) bool {
	if !ValidID(id) {
		return false
	}
	path := filepath.Join(root, "boots", id+".lock")
	if _, err := os.Stat(path); err != nil {
		return false
	}
	l, err := datalock.ExclusiveFile(path)
	if err != nil {
		return errors.Is(err, datalock.ErrBusy)
	}
	_ = l.Release()
	return false
}
