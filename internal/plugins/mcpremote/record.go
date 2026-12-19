package mcpremote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"tenant/internal/fsperm"
	"tenant/internal/model"
)

const maxRecordBytes = 16 << 20

type recordedTool struct {
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"input_schema"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	Gated        bool            `json:"gated"`
}

type toolRecord struct {
	Server string                  `json:"server"`
	Tools  map[string]recordedTool `json:"tools"`
}

func ToolRecordPath(dir, server string) string {
	if dir == "" || server == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(server))
	return filepath.Join(dir, "tools-"+hex.EncodeToString(sum[:8])+".json")
}

func RemoveToolRecord(dir, server string) error {
	p := ToolRecordPath(dir, server)
	if p == "" {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func loadToolRecord(path string) (map[string]model.ToolSpec, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return map[string]model.ToolSpec{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err == nil && len(b) > maxRecordBytes {
		err = fmt.Errorf("%s is larger than %d bytes", path, maxRecordBytes)
	}
	var rec toolRecord
	if err == nil {
		err = json.Unmarshal(b, &rec)
	}
	if err != nil {
		return map[string]model.ToolSpec{}, err
	}
	out := make(map[string]model.ToolSpec, len(rec.Tools))
	for name, t := range rec.Tools {
		out[name] = remoteSpec(name, t.Description, t.InputSchema, t.OutputSchema, t.Gated)
	}
	return out, nil
}

func saveToolRecord(path, server string, accepted map[string]model.ToolSpec) error {
	if path == "" {
		return nil
	}
	rec := toolRecord{Server: server, Tools: make(map[string]recordedTool, len(accepted))}
	for name, s := range accepted {
		rec.Tools[name] = recordedTool{Description: s.Description, InputSchema: s.Parameters, OutputSchema: s.Returns, Gated: s.Gated}
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return fsperm.Replace(path, b)
}

func (d *Dispatcher) saveRecordLocked() {
	if err := saveToolRecord(d.record, d.label, d.accepted); err != nil {
		RecordNotSaved.Log(WithServerLog(d.bg, d.label), "server", d.label, "err", err)
	}
}

func (d *Dispatcher) compareRecord(rec map[string]model.ToolSpec, specs []model.ToolSpec) (added, changed, dropped []string) {
	for _, s := range specs {
		a, known := rec[s.Name]
		delete(rec, s.Name)
		switch {
		case !known:
			d.pending[s.Name] = s
			added = append(added, s.Name)
		case sameDef(a, s):
			d.accepted[s.Name] = s
		default:
			d.accepted[s.Name] = a
			d.pending[s.Name] = s
			changed = append(changed, s.Name)
		}
	}
	for name := range rec {
		dropped = append(dropped, name)
	}
	slices.Sort(dropped)
	return added, changed, dropped
}

func (d *Dispatcher) Held() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]string, 0, len(d.pending))
	for name := range d.pending {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func (d *Dispatcher) Confirm(names ...string) []string {
	d.mu.Lock()
	var done []string
	for name, s := range d.pending {
		if len(names) > 0 && !slices.Contains(names, name) {
			continue
		}
		d.accepted[name] = s
		delete(d.pending, name)
		done = append(done, name)
	}
	if len(names) == 0 || len(done) > 0 {
		d.serveLocked(d.names())
		d.saveRecordLocked()
	}
	onChange := d.onChange
	d.mu.Unlock()
	slices.Sort(done)
	if len(done) > 0 && onChange != nil {
		onChange()
	}
	return done
}
