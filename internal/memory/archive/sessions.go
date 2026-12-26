package archive

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	SessionTitleKind = "session_title"
	SessionTitleMax  = 80
	sessionTitleIn   = 4 << 10
	titleByAgent     = "agent"
	TitleEvery       = 10
)

var (
	ErrNoSession    = errors.New("archive: no such session")
	ErrTitleTooLong = errors.New("archive: session title too long")
)

const (
	sessionPeek     = 512
	sessionBuf      = 64 << 10
	sessionLineMax  = 4 << 20
	sessionScanMax  = 1 << 30
	sessionFilesMax = 50000
	sessionHeadKeys = 8
	sessionSettled  = 5 * time.Second
)

type SessionInfo struct {
	ID       string
	Title    string
	LastUsed time.Time
	Messages int
	TitleDue bool
	Replay   Replay
}

type SessionIndex struct {
	dir    string
	agent  string
	writer *Writer
	mu     sync.Mutex
	files  map[string]*sessionFile

	resultCap int
	hideAuto  bool
}

func NewSessionIndex(w *Writer, agentID string) *SessionIndex {
	return &SessionIndex{dir: w.baseDir, agent: agentID, writer: w, files: map[string]*sessionFile{}}
}

type lineHead struct {
	ts      time.Time
	agentID string
	origin  string
	role    string
}

type sessionTail struct {
	lineHead
	ok    bool
	clean bool
}

type sessionScan struct {
	first    string
	title    string
	titled   bool
	auto     string
	autoAt   int
	asked    bool
	messages int
	replay   Replay
}

type sessionFile struct {
	size  int64
	mtime time.Time
	tail  *sessionTail
	scan  *sessionScan
}

type sessionCand struct {
	id   string
	path string
	file *sessionFile
	tail sessionTail
}

type sessionLine struct {
	TS      time.Time `json:"ts"`
	AgentID string    `json:"agent_id"`
	Origin  string    `json:"origin"`
	Role    string    `json:"role"`
	Content string    `json:"content"`
	Meta    titleMeta `json:"meta"`

	ToolCalls    []ToolCall `json:"tool_calls"`
	PromptTokens int        `json:"prompt_tokens"`
}

type titleMeta struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	By       string `json:"by"`
	Messages int    `json:"messages"`
}

func IsAgentTitle(role string, meta json.RawMessage) bool {
	var m titleMeta
	return json.Unmarshal(meta, &m) == nil && role == "system" && m.Kind == SessionTitleKind && m.By == titleByAgent
}

func (ix *SessionIndex) HideAgentTitles(hide bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.hideAuto = hide
}

func (ix *SessionIndex) List(limit int) ([]SessionInfo, error) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	months, err := sessionMonths(ix.dir)
	if err != nil || limit <= 0 {
		return nil, err
	}
	seen, live := map[string]bool{}, map[string]bool{}
	var out []SessionInfo
	room := sessionFilesMax
	for i := 0; i < len(months) && len(out) < limit && room > 0; i++ {
		for _, c := range ix.month(months[i], seen, live, &room) {
			if len(out) == limit {
				break
			}
			if info, ok := ix.session(c, months[i+1:], live); ok {
				out = append(out, info)
			}
		}
	}
	for p := range ix.files {
		if !live[p] {
			delete(ix.files, p)
		}
	}
	return out, nil
}

func sessionMonths(baseDir string) ([]string, error) {
	root := ArchiveDir(baseDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("archive: read root %s: %w", root, err)
	}
	var months []string
	for _, e := range entries {
		if _, err := time.Parse("2006-01", e.Name()); err == nil && e.IsDir() {
			months = append(months, e.Name())
		}
	}
	slices.Reverse(months)
	return months, nil
}

func (ix *SessionIndex) month(name string, seen, live map[string]bool, room *int) []sessionCand {
	dir := filepath.Join(ArchiveDir(ix.dir), name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []sessionCand
	for _, e := range entries {
		id, jsonl := strings.CutSuffix(e.Name(), ".jsonl")
		if !jsonl || !e.Type().IsRegular() {
			continue
		}
		if *room <= 0 {
			break
		}
		*room--
		if !ValidSessionID(id) || seen[id] {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f := ix.fileOf(path, info)
		live[path] = true
		t, err := ix.tailOf(path, f)
		if err != nil {
			seen[id] = !errors.Is(err, fs.ErrNotExist)
			continue
		}
		if !t.ok {
			continue
		}
		seen[id] = true
		if ix.own(t.lineHead) {
			out = append(out, sessionCand{id: id, path: path, file: f, tail: t})
		}
	}
	slices.SortFunc(out, func(a, b sessionCand) int {
		return cmp.Or(b.tail.ts.Compare(a.tail.ts), strings.Compare(a.id, b.id))
	})
	return out
}

func (ix *SessionIndex) fileOf(path string, info fs.FileInfo) *sessionFile {
	f := ix.files[path]
	if f == nil || f.size != info.Size() || !f.mtime.Equal(info.ModTime()) {
		f = &sessionFile{size: info.Size(), mtime: info.ModTime()}
		ix.files[path] = f
	}
	return f
}

func (ix *SessionIndex) tailOf(path string, f *sessionFile) (sessionTail, error) {
	if f.tail != nil {
		return *f.tail, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return sessionTail{}, fmt.Errorf("archive: open %s: %w", path, err)
	}
	defer file.Close()
	line, clean, err := lastLine(file, f.size)
	if err != nil {
		return sessionTail{}, fmt.Errorf("archive: read %s: %w", path, err)
	}
	head, ok := headOf(line)
	f.tail = &sessionTail{lineHead: head, ok: ok, clean: clean}
	return *f.tail, nil
}

func (ix *SessionIndex) own(h lineHead) bool {
	return h.agentID == ix.agent && (h.origin == "" || h.origin == OriginOperator)
}

func (ix *SessionIndex) session(c sessionCand, older []string, live map[string]bool) (SessionInfo, bool) {
	newest, err := ix.scanOf(c.path, c.file)
	if err != nil {
		return SessionInfo{}, false
	}
	scans := []*sessionScan{newest}
	for _, m := range older {
		path := filepath.Join(ArchiveDir(ix.dir), m, c.id+".jsonl")
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return SessionInfo{}, false
		}
		live[path] = true
		s, err := ix.scanOf(path, ix.fileOf(path, info))
		if err != nil {
			return SessionInfo{}, false
		}
		scans = append(scans, s)
	}
	out := SessionInfo{ID: c.id, LastUsed: c.tail.ts}
	asked, title, auto, autoAt := false, "", "", 0
	for _, s := range slices.Backward(scans) {
		asked = asked || s.asked
		out.Messages += s.messages
		out.Replay.join(s.replay)
		out.Title = cmp.Or(out.Title, s.first)
		if s.titled {
			title = s.title
		}
		if s.auto != "" {
			auto, autoAt = s.auto, s.autoAt
		}
	}
	added := out.Messages - autoAt
	out.TitleDue = title == "" && (auto == "" || added < 0 || added >= TitleEvery)
	if ix.hideAuto {
		auto = ""
	}
	out.Title = cmp.Or(title, auto, out.Title)
	return out, asked
}

func (ix *SessionIndex) scanOf(path string, f *sessionFile) (*sessionScan, error) {
	if f.scan != nil {
		return f.scan, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	s := &sessionScan{}
	if err := scanSession(io.LimitReader(file, sessionScanMax), ix.agent, ix.resultCap, s); err != nil {
		return nil, err
	}
	f.scan = s
	return s, nil
}

func lastLine(f *os.File, size int64) (line []byte, clean bool, err error) {
	for _, window := range [...]int64{4 << 10, sessionBuf, sessionLineMax} {
		start := max(size-window, 0)
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		if end := bytes.LastIndexByte(buf, '\n'); end >= 0 {
			if begin := bytes.LastIndexByte(buf[:end], '\n'); begin >= 0 || start == 0 {
				return buf[begin+1 : end], end == len(buf)-1, nil
			}
		}
		if start == 0 {
			break
		}
	}
	return nil, false, nil
}

func peekLine(head []byte) (lineHead, bool) {
	var h lineHead
	dec := json.NewDecoder(bytes.NewReader(head))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return h, false
	}
	for i := 0; i < sessionHeadKeys; i++ {
		k, err := dec.Token()
		if err != nil {
			return h, false
		}
		if h.role != "" {
			switch k {
			case "content", "tool_calls", "tool_result", "meta", "prompt_tokens", json.Delim('}'):
				return h, h.agentID != "" && !h.ts.IsZero()
			}
			return h, false
		}
		v, err := dec.Token()
		if err != nil {
			return h, false
		}
		if _, nested := v.(json.Delim); nested {
			return h, false
		}
		s, _ := v.(string)
		switch k {
		case "ts":
			h.ts, _ = time.Parse(time.RFC3339Nano, s)
		case "agent_id":
			h.agentID = s
		case "origin":
			h.origin = s
		case "role":
			h.role = s
		}
	}
	return h, false
}

func scanSession(r io.Reader, agent string, resultCap int, s *sessionScan) error {
	br := bufio.NewReaderSize(r, sessionBuf)
	keep := resultBytesKept(resultCap)
	var line []byte
	fresh, skip, tool := true, false, false
	for {
		part, err := br.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if fresh {
			h, ok := peekLine(part[:min(len(part), sessionPeek)])
			skip = ok && h.agentID != agent
			tool = ok && !skip && h.role == "tool"
			fresh = false
		}
		switch {
		case tool:
			line = append(line, part[:min(len(part), keep-len(line))]...)
		case !skip && len(line)+len(part) > sessionLineMax:
			skip, line = true, line[:0]
		case !skip:
			line = append(line, part...)
		}
		if err == nil {
			switch {
			case tool:
				s.replay.addResult(line, resultCap)
			case !skip:
				s.add(line, agent, resultCap)
			}
			line, fresh, skip, tool = line[:0], true, false, false
		}
	}
}

func (s *sessionScan) add(line []byte, agent string, resultCap int) {
	var l sessionLine
	if json.Unmarshal(line, &l) != nil || l.AgentID != agent {
		return
	}
	switch {
	case l.Role == "system" && l.Meta.Kind == SessionTitleKind && l.Meta.By == titleByAgent:
		s.auto, s.autoAt = clipTitle(l.Meta.Title), l.Meta.Messages
	case l.Role == "system" && l.Meta.Kind == SessionTitleKind:
		s.title, s.titled = clipTitle(l.Meta.Title), true
	case l.Role == "user" && l.Meta.Kind != KindJudgeNudge:
		s.messages++
		s.asked = true
		if s.first == "" {
			s.first = clipTitle(l.Content)
		}
	case l.Role == "assistant" && strings.TrimSpace(l.Content) != "":
		s.messages++
	}
	if l.Role == "tool" {
		s.replay.addResult(line, resultCap)
		return
	}
	s.replay.addMessage(l)
}

func headOf(line []byte) (lineHead, bool) {
	if h, ok := peekLine(line[:min(len(line), sessionPeek)]); ok {
		return h, true
	}
	var l sessionLine
	if json.Unmarshal(line, &l) != nil {
		return lineHead{}, false
	}
	return lineHead{ts: l.TS, agentID: l.AgentID, origin: l.Origin, role: l.Role}, !l.TS.IsZero()
}

func clipTitle(s string) string {
	s = strings.ToValidUTF8(s[:min(len(s), 1<<10)], "")
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

func (ix *SessionIndex) Session(id string) (SessionInfo, error) {
	if !ValidSessionID(id) {
		return SessionInfo{}, ErrNoSession
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	months, err := sessionMonths(ix.dir)
	if err != nil {
		return SessionInfo{}, err
	}
	c, err := ix.locate(months, id)
	if err != nil {
		return SessionInfo{}, err
	}
	newest := slices.Index(months, filepath.Base(filepath.Dir(c.path)))
	info, ok := ix.session(c, months[newest+1:], map[string]bool{})
	if !ok {
		return SessionInfo{}, ErrNoSession
	}
	return info, nil
}

func (ix *SessionIndex) Rename(id, title string) error {
	return ix.writeTitle(id, title, map[string]any{})
}

func (ix *SessionIndex) SetAgentTitle(id, title string, messages int) error {
	return ix.writeTitle(id, title, map[string]any{"by": titleByAgent, "messages": messages})
}

func (ix *SessionIndex) writeTitle(id, title string, meta map[string]any) error {
	title, err := cleanTitle(title)
	if err != nil {
		return err
	}
	meta["at"], meta["kind"], meta["title"] = time.Now().UTC().Format(time.RFC3339), SessionTitleKind, title
	if !ValidSessionID(id) {
		return ErrNoSession
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.writer.mu.Lock()
	defer ix.writer.mu.Unlock()
	months, err := sessionMonths(ix.dir)
	if err != nil {
		return err
	}
	c, err := ix.locate(months, id)
	if err != nil {
		return err
	}
	return ix.writer.appendTitle(c, id, meta)
}

func (ix *SessionIndex) locate(months []string, id string) (sessionCand, error) {
	for _, m := range months {
		path := filepath.Join(ArchiveDir(ix.dir), m, id+".jsonl")
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return sessionCand{}, fmt.Errorf("archive: stat %s: %w", path, err)
		}
		f := ix.fileOf(path, info)
		t, err := ix.tailOf(path, f)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !t.ok {
			continue
		}
		if err != nil {
			return sessionCand{}, err
		}
		if !ix.own(t.lineHead) {
			break
		}
		return sessionCand{id: id, path: path, file: f, tail: t}, nil
	}
	return sessionCand{}, ErrNoSession
}

func cleanTitle(s string) (string, error) {
	if len(s) > sessionTitleIn {
		return "", ErrTitleTooLong
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > SessionTitleMax {
		return "", ErrTitleTooLong
	}
	return s, nil
}

func (w *Writer) appendTitle(c sessionCand, id string, meta map[string]any) error {
	record, err := json.Marshal(Event{
		Timestamp: c.tail.ts,
		AgentID:   c.tail.agentID,
		SessionID: id,
		Origin:    c.tail.origin,
		Role:      "system",
		Metadata:  meta,
	})
	if err != nil {
		return fmt.Errorf("archive: marshal session title: %w", err)
	}
	record = append(record, '\n')
	if !c.tail.clean {
		if time.Since(c.file.mtime) < sessionSettled {
			record = append([]byte{'\n'}, record...)
		} else if err := repairTruncatedTail(c.path); err != nil {
			return err
		}
	}
	f, err := openArchiveFile(c.path, os.O_APPEND|os.O_WRONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNoSession
	}
	if err != nil {
		return fmt.Errorf("archive: open %s: %w", c.path, err)
	}
	n, writeErr := f.Write(record)
	if writeErr == nil && n != len(record) {
		writeErr = io.ErrShortWrite
	}
	var syncErr error
	if writeErr == nil {
		syncErr = f.Sync()
	} else {
		w.checkedTail[c.path] = false
	}
	if err := errors.Join(writeErr, syncErr, f.Close()); err != nil {
		return fmt.Errorf("archive: write session title %s: %w", c.path, err)
	}
	return nil
}
