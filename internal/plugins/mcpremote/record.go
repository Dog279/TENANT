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
	ReadOnly     bool            `json:"read_only"`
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

func loadToolRecord(path string) (map[string]recordedTool, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return map[string]recordedTool{}, err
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
		return map[string]recordedTool{}, err
	}
	if rec.Tools == nil {
		rec.Tools = map[string]recordedTool{}
	}
	return rec.Tools, nil
}

func saveToolRecord(path, server string, accepted map[string]model.ToolSpec, marks map[string]bool) error {
	if path == "" {
		return nil
	}
	rec := toolRecord{Server: server, Tools: make(map[string]recordedTool, len(accepted))}
	for name, s := range accepted {
		rec.Tools[name] = recordedTool{Description: s.Description, InputSchema: s.Parameters, OutputSchema: s.Returns, ReadOnly: marks[name]}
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
	if err := saveToolRecord(d.record, d.label, d.accepted, d.marks); err != nil {
		RecordNotSaved.Log(WithServerLog(d.bg, d.label), "server", d.label, "err", err)
	}
}

func (d *Dispatcher) compareRecord(rec map[string]recordedTool, specs []model.ToolSpec, marks map[string]bool) (added, changed, dropped []string) {
	for _, s := range specs {
		t, known := rec[s.Name]
		delete(rec, s.Name)
		a := remoteSpec(s.Name, t.Description, t.InputSchema, t.OutputSchema, d.gatedFor(s.Name, t.ReadOnly))
		switch {
		case !known:
			d.pending[s.Name], d.heldMark[s.Name] = s, marks[s.Name]
			added = append(added, s.Name)
		case sameDef(a, t.ReadOnly, s, marks[s.Name]):
			d.accepted[s.Name], d.marks[s.Name] = s, marks[s.Name]
		default:
			d.accepted[s.Name], d.marks[s.Name] = a, t.ReadOnly
			d.pending[s.Name], d.heldMark[s.Name] = s, marks[s.Name]
			changed = append(changed, s.Name)
		}
	}
	for name := range rec {
		dropped = append(dropped, name)
	}
	slices.Sort(dropped)
	return added, changed, dropped
}

func (d *Dispatcher) acceptLocked(name string, s model.ToolSpec) {
	d.accepted[name], d.marks[name] = s, d.heldMark[name]
	delete(d.pending, name)
	delete(d.heldMark, name)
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

func (d *Dispatcher) HeldUnasked() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []string
	for name, s := range d.pending {
		if !s.Gated {
			out = append(out, name)
		}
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
		d.acceptLocked(name, s)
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
