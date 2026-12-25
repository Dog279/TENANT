package archive

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/model"
)

const (
	OriginOperator = "operator"
	OriginCron     = "cron"
	OriginRelay    = "relay"
	OriginSubAgent = "sub-agent"
)

type Event struct {
	Timestamp  time.Time      `json:"ts"`
	AgentID    string         `json:"agent_id"`
	SessionID  string         `json:"session_id"`
	Origin     string         `json:"origin,omitempty"`
	TraceID    string         `json:"trace_id,omitempty"`
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []ToolCall     `json:"tool_calls,omitempty"`
	ToolResult *ToolResult    `json:"tool_result,omitempty"`
	Metadata   map[string]any `json:"meta,omitempty"`

	PromptTokens int `json:"prompt_tokens,omitempty"`
}

const MaxPromptTokens = 100_000_000

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	CallID  string                `json:"call_id"`
	Content string                `json:"content,omitempty"`
	IsError bool                  `json:"is_error,omitempty"`
	Labels  []model.InfoFlowLabel `json:"labels,omitempty"`
	Read    *ToolRead             `json:"read,omitempty"`
}

type ToolRead struct {
	Labels []model.InfoFlowLabel `json:"labels,omitempty"`
	Text   string                `json:"text,omitempty"`
}

var ErrParse = errors.New("not a JSON event")

func DefaultDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "tenant"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local", "tenant"), nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "tenant"), nil
	default:
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			return filepath.Join(x, "tenant"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "tenant"), nil
	}
}

func ArchiveDir(baseDir string) string {
	return filepath.Join(baseDir, "archive")
}

func PathFor(baseDir string, ts time.Time, sessionID string) string {
	month := ts.UTC().Format("2006-01")
	safe := sanitizeSession(sessionID)
	return filepath.Join(ArchiveDir(baseDir), month, safe+".jsonl")
}

type WriterOptions struct {
	SyncInterval int
}

type Writer struct {
	baseDir      string
	syncInterval int
	mu           sync.Mutex
	pending      map[string]int
	checkedTail  map[string]bool
}

func NewWriter(baseDir string) *Writer {
	return NewWriterWithOptions(baseDir, WriterOptions{})
}

func (w *Writer) BaseDir() string { return w.baseDir }

func NewWriterWithOptions(baseDir string, opts WriterOptions) *Writer {
	interval := opts.SyncInterval
	if interval < 2 {
		interval = 1
	}
	return &Writer{
		baseDir:      baseDir,
		syncInterval: interval,
		pending:      make(map[string]int),
		checkedTail:  make(map[string]bool),
	}
}

func (w *Writer) Reader() *Reader { return NewReader(w.baseDir) }

func (w *Writer) Append(e Event) error {
	if e.SessionID == "" {
		return errors.New("archive: Event.SessionID required")
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}
	for i := range e.ToolCalls {
		if len(bytes.TrimSpace(e.ToolCalls[i].Arguments)) == 0 {
			e.ToolCalls[i].Arguments = json.RawMessage("{}")
		}
	}
	line, err := json.Marshal(&e)
	if err != nil {
		return fmt.Errorf("archive: marshal event: %w", err)
	}
	path := PathFor(w.baseDir, e.Timestamp, e.SessionID)

	w.mu.Lock()
	defer w.mu.Unlock()

	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return fmt.Errorf("archive: mkdir %s: %w", filepath.Dir(path), err)
	}
	if !w.checkedTail[path] {
		if err := repairTruncatedTail(path); err != nil {
			return err
		}
		w.checkedTail[path] = true
	}
	f, err := openArchiveFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return fmt.Errorf("archive: open %s: %w", path, err)
	}
	record := append(line, '\n')
	pending := w.pending[path] + 1
	syncNow := pending >= w.syncInterval

	n, writeErr := f.Write(record)
	if writeErr == nil && n != len(record) {
		writeErr = io.ErrShortWrite
	}
	var syncErr error
	if writeErr == nil && syncNow {
		syncErr = f.Sync()
	}
	closeErr := f.Close()

	if writeErr == nil {
		if syncNow && syncErr == nil {
			delete(w.pending, path)
		} else {
			w.pending[path] = pending
		}
	} else {
		w.checkedTail[path] = false
	}

	var errs []error
	if writeErr != nil {
		errs = append(errs, fmt.Errorf("archive: write %s: %w", path, writeErr))
	}
	if syncErr != nil {
		errs = append(errs, fmt.Errorf("archive: sync %s: %w", path, syncErr))
	}
	if closeErr != nil {
		errs = append(errs, fmt.Errorf("archive: close %s: %w", path, closeErr))
	}
	return errors.Join(errs...)
}

func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	paths := make([]string, 0, len(w.pending))
	for path := range w.pending {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var errs []error
	for _, path := range paths {
		f, err := openArchiveFile(path, os.O_RDWR)
		if err != nil {
			errs = append(errs, fmt.Errorf("archive: open for flush %s: %w", path, err))
			continue
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr == nil {
			delete(w.pending, path)
		} else {
			errs = append(errs, fmt.Errorf("archive: sync %s: %w", path, syncErr))
		}
		if closeErr != nil {
			errs = append(errs, fmt.Errorf("archive: close %s: %w", path, closeErr))
		}
	}
	return errors.Join(errs...)
}

type Filter struct {
	AgentID   string
	SessionID string
	Role      string
	After     time.Time
	Before    time.Time
}

type Reader struct {
	baseDir string
}

func NewReader(baseDir string) *Reader {
	return &Reader{baseDir: baseDir}
}

func (r *Reader) Stream(filter Filter) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		files, err := r.listFiles(filter)
		if err != nil {
			yield(Event{}, err)
			return
		}
		for _, path := range files {
			if !streamFile(path, filter, yield) {
				return
			}
		}
	}
}

func (r *Reader) listFiles(filter Filter) ([]string, error) {
	root := ArchiveDir(r.baseDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("archive: read root %s: %w", root, err)
	}
	var out []string
	for _, m := range entries {
		if !m.IsDir() {
			continue
		}
		if !filter.After.IsZero() && m.Name() < filter.After.UTC().Format("2006-01") {
			continue
		}
		if !filter.Before.IsZero() && m.Name() > filter.Before.UTC().Format("2006-01") {
			continue
		}
		monthDir := filepath.Join(root, m.Name())
		files, err := os.ReadDir(monthDir)
		if err != nil {
			return nil, fmt.Errorf("archive: read %s: %w", monthDir, err)
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			if filter.SessionID != "" && strings.TrimSuffix(f.Name(), ".jsonl") != sanitizeSession(filter.SessionID) {
				continue
			}
			out = append(out, filepath.Join(monthDir, f.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

func streamFile(path string, filter Filter, yield func(Event, error) bool) bool {
	f, err := os.Open(path)
	if err != nil {
		return yield(Event{}, fmt.Errorf("archive: open %s: %w", path, err))
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	sc.Split(splitCompleteJSONLines)
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			if !yield(Event{}, fmt.Errorf("archive: parse %s: %w: %w", path, ErrParse, err)) {
				return false
			}
			continue
		}
		if !filter.matches(e) {
			continue
		}
		if !yield(e, nil) {
			return false
		}
	}
	if err := sc.Err(); err != nil {
		return yield(Event{}, fmt.Errorf("archive: scan %s: %w", path, err))
	}
	return true
}

func splitCompleteJSONLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) != 0 {
		return len(data), nil, nil
	}
	return 0, nil, nil
}

func (f Filter) matches(e Event) bool {
	if f.AgentID != "" && e.AgentID != f.AgentID {
		return false
	}
	if f.Role != "" && e.Role != f.Role {
		return false
	}
	if !f.After.IsZero() && !e.Timestamp.After(f.After) {
		return false
	}
	if !f.Before.IsZero() && !e.Timestamp.Before(f.Before) {
		return false
	}
	return true
}

func SessionFileName(sessionID string) string { return sanitizeSession(sessionID) + ".jsonl" }

func ValidSessionID(id string) bool {
	return id != "" && len(id) <= 128 && id != "_unknown" && sanitizeSession(id) == id
}

func sanitizeSession(id string) string {
	if id == "" {
		return "_unknown"
	}
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func repairTruncatedTail(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("archive: open for recovery %s: %w", path, err)
	}

	info, statErr := f.Stat()
	if statErr != nil {
		closeErr := f.Close()
		return errors.Join(
			fmt.Errorf("archive: stat for recovery %s: %w", path, statErr),
			wrapCloseError(path, closeErr),
		)
	}
	if info.Size() == 0 {
		return wrapCloseError(path, f.Close())
	}

	last := []byte{0}
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		closeErr := f.Close()
		return errors.Join(
			fmt.Errorf("archive: read for recovery %s: %w", path, err),
			wrapCloseError(path, closeErr),
		)
	}
	if last[0] == '\n' {
		return wrapCloseError(path, f.Close())
	}

	const blockSize = 64 * 1024
	buf := make([]byte, blockSize)
	truncateAt := int64(0)
	for end := info.Size(); end > 0; {
		start := end - int64(len(buf))
		if start < 0 {
			start = 0
		}
		n, readErr := f.ReadAt(buf[:end-start], start)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			closeErr := f.Close()
			return errors.Join(
				fmt.Errorf("archive: read for recovery %s: %w", path, readErr),
				wrapCloseError(path, closeErr),
			)
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			truncateAt = start + int64(i) + 1
			break
		}
		end = start
	}

	truncateErr := f.Truncate(truncateAt)
	var syncErr error
	if truncateErr == nil {
		syncErr = f.Sync()
	}
	closeErr := f.Close()
	var errs []error
	if truncateErr != nil {
		errs = append(errs, fmt.Errorf("archive: truncate torn tail %s: %w", path, truncateErr))
	}
	if syncErr != nil {
		errs = append(errs, fmt.Errorf("archive: sync recovered file %s: %w", path, syncErr))
	}
	if err := wrapCloseError(path, closeErr); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func wrapCloseError(path string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("archive: close %s: %w", path, err)
}

type archiveFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

var testFileFactory func(path string, flag int) (archiveFile, error)

func openArchiveFile(path string, flag int) (archiveFile, error) {
	if testFileFactory != nil {
		return testFileFactory(path, flag)
	}
	f, err := fsperm.OpenFile(path, flag)
	if err != nil {
		return nil, err
	}
	return f, nil
}
