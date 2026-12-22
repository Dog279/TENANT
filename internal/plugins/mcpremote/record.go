package mcpremote

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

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

type recordRef struct {
	path, server string
}

func NormalAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if len(host) > 1 && strings.HasSuffix(host, ".") {
		host = host[:len(host)-1]
	}
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	u.Host = host
	u.Fragment, u.RawFragment = "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return u.String()
}

func addressHost(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func remoteRecord(dir, serverURL string) recordRef {
	addr := NormalAddress(serverURL)
	ref := recordRef{path: ToolRecordPath(dir, addr), server: addr}
	if raw := ToolRecordPath(dir, serverURL); raw != ref.path && ref.path != "" {
		if _, err := os.Stat(ref.path); errors.Is(err, os.ErrNotExist) {
			_ = os.Rename(raw, ref.path)
		}
	}
	return ref
}

func RemoveToolRecord(dir, server string) error {
	var errs []error
	for _, p := range []string{ToolRecordPath(dir, NormalAddress(server)), ToolRecordPath(dir, server)} {
		if p == "" {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

const maxHostRecords = 256

func SeedHostRecord(dir, serverURL string) error {
	ref := remoteRecord(dir, serverURL)
	host := addressHost(ref.server)
	if ref.path == "" || host == "" {
		return nil
	}
	if _, err := os.Stat(ref.path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	matches, unsure := hostRecords(dir, host)
	if len(matches) == 0 && !unsure {
		return nil
	}
	tools := map[string]recordedTool{}
	if len(matches) == 1 && !unsure {
		tools = matches[0]
	}
	b, err := json.Marshal(toolRecord{Server: ref.server, Tools: tools})
	if err != nil {
		return err
	}
	return fsperm.Replace(ref.path, b)
}

func hostRecords(dir, host string) (matches []map[string]recordedTool, unsure bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	read := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "tools-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if read++; read > maxHostRecords {
			return matches, true
		}
		server, tools, err := readRecordFile(filepath.Join(dir, e.Name()))
		switch {
		case err != nil:
			unsure = true
		case addressHost(NormalAddress(server)) == host:
			matches = append(matches, tools)
		}
	}
	return matches, unsure
}

func readRecordFile(path string) (string, map[string]recordedTool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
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
	if rec.Tools == nil {
		rec.Tools = map[string]recordedTool{}
	}
	return rec.Server, rec.Tools, err
}

func loadToolRecord(path string) (map[string]recordedTool, error) {
	if path == "" {
		return nil, nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	_, tools, err := readRecordFile(path)
	if err != nil {
		return map[string]recordedTool{}, err
	}
	return tools, nil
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
	if err := saveToolRecord(d.record.path, d.record.server, d.accepted, d.marks); err != nil {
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

func (d *Dispatcher) HeldDetail() (text, marks map[string]string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	text, marks = make(map[string]string, len(d.pending)), make(map[string]string, len(d.pending))
	for name, s := range d.pending {
		old, wasAccepted := d.accepted[name]
		text[name] = heldDetail(d.label, name, heldDef{old, d.marks[name]}, heldDef{s, d.heldMark[name]}, wasAccepted)
		marks[name] = defMark(s, d.heldMark[name])
	}
	return text, marks
}

var markKey = []byte(rand.Text())

func defMark(s model.ToolSpec, readOnly bool) string {
	mac := hmac.New(sha256.New, markKey)
	fmt.Fprintf(mac, "%q %q %q %q %t %t", s.Name, s.Description, s.Parameters, s.Returns, s.Gated, readOnly)
	return hex.EncodeToString(mac.Sum(nil)[:4])
}

var markedName = regexp.MustCompile(`(?s)^(.+)@([0-9a-f]{8})$`)

var ErrHeldChanged = errors.New("the definition changed after it was read, so nothing was accepted")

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

func (d *Dispatcher) Confirm(names ...string) ([]string, error) {
	d.mu.Lock()
	want := make(map[string]bool, len(names))
	for _, name := range names {
		if m := markedName.FindStringSubmatch(name); m != nil {
			name = m[1]
			if s, held := d.pending[name]; held && defMark(s, d.heldMark[name]) != m[2] {
				d.mu.Unlock()
				return nil, fmt.Errorf("%s: %w; read it again with /mcp held %s", name, ErrHeldChanged, d.label)
			}
		}
		want[name] = true
	}
	var done []string
	for name, s := range d.pending {
		if len(names) > 0 && !want[name] {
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
	return done, nil
}
