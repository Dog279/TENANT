package logs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

const (
	defaultRingCap      = 10000
	defaultRetention    = 30 * 24 * time.Hour
	defaultMaxField     = 4096
	defaultMaxFileBytes = 64 << 20
	backfillLines       = 300
	backfillMaxBytes    = 512 << 10
	tailReadMax         = 1 << 20
	scanEvery           = 5 * time.Second
	tailEvery           = time.Second
	pruneEvery          = time.Hour
	sourcesScanMinGap   = 2 * time.Second
)

type Options struct {
	RingCap       int
	Retention     time.Duration
	MaxFieldBytes int
	MaxFileBytes  int64
	MinLevel      slog.Level
	Now           func() time.Time
	Budget        func() store.Budget
	RateLimit     func() (perSecond float64, burst int)
	AuditDeny     func() bool
}

type SourceInfo struct {
	Name   string
	Native bool
	Count  int
	LastAt time.Time
	Err    string
}

type FileInfo struct {
	Name    string
	Size    int64
	ModTime time.Time
}

type Hub struct {
	root  string
	opts  Options
	epoch string

	scrub Scrubber

	mu       sync.Mutex
	ring     []Entry
	next     uint64
	sources  map[string]*source
	lastScan time.Time
	closed   bool
	subs     map[chan struct{}]struct{}
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	pipe atomic.Pointer[pipeline]
	hk   housekeeper
	lb   logbook

	foreignSizes map[string]int64

	auditFails atomic.Int64
}

type source struct {
	name   string
	dir    string
	native bool
	count  int
	lastAt time.Time
	err    string

	f     *os.File
	fday  string
	fidx  int
	fsize int64

	tailPath string
	tailOff  int64
	partial  []byte
}

func Open(root string, opts Options) (*Hub, error) {
	if opts.RingCap <= 0 {
		opts.RingCap = defaultRingCap
	}
	if opts.Retention == 0 {
		opts.Retention = defaultRetention
	}
	if opts.MaxFieldBytes == 0 {
		opts.MaxFieldBytes = defaultMaxField
	}
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = defaultMaxFileBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if root != "" {
		root = filepath.Clean(root)
		if err := fsperm.MkdirAll(root); err != nil {
			return nil, fmt.Errorf("logs: create %s: %w", root, err)
		}
	}
	return &Hub{
		root:    root,
		opts:    opts,
		epoch:   runtrace.BootID(),
		next:    1,
		sources: map[string]*source{},
		subs:    map[chan struct{}]struct{}{},
		stop:    make(chan struct{}),
	}, nil
}

func NewMemory(capacity int) *Hub {
	h, _ := Open("", Options{RingCap: capacity})
	return h
}

func (h *Hub) Root() string { return h.root }

func (h *Hub) Start(ctx context.Context) {
	if h.root == "" {
		return
	}
	h.mu.Lock()
	added := h.scanLocked()
	var seed []Entry
	for _, s := range added {
		seed = append(seed, h.tailInitLocked(s)...)
	}
	sort.SliceStable(seed, func(i, j int) bool { return seed[i].At.Before(seed[j].At) })
	for _, e := range seed {
		h.appendLocked(e)
	}
	h.pruneLocked()
	h.mu.Unlock()
	if len(seed) > 0 {
		h.wake()
	}
	h.wg.Add(1)
	go h.run(ctx)
	if h.pipe.Load() != nil {
		h.Housekeep("retention", retainEvery, h.retain)
		h.Housekeep("checkpoint", 0, h.checkpointWAL)
		h.Housekeep("intake", 0, h.intake)
		h.Housekeep("dead processes", bootsEvery, h.CheckBoots)
		h.Housekeep("integrity", integrityEvery, h.checkIntegrity)
		h.wg.Add(1)
		go h.housekeep(ctx)
	}
}

func (h *Hub) run(ctx context.Context) {
	defer h.wg.Done()
	scanT := time.NewTicker(scanEvery)
	tailT := time.NewTicker(tailEvery)
	pruneT := time.NewTicker(pruneEvery)
	defer scanT.Stop()
	defer tailT.Stop()
	defer pruneT.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.stop:
			return
		case <-tailT.C:
			h.tailTick()
		case <-scanT.C:
			h.scanTick()
		case <-pruneT.C:
			h.mu.Lock()
			busy := h.pruneLocked()
			h.mu.Unlock()
			if busy > 0 {
				h.Logf("logbook", slog.LevelInfo, "logbook: old log files another process has open were not deleted; retrying at the next prune", "files", busy)
			}
		}
	}
}

func (h *Hub) Close() error {
	h.stopOnce.Do(func() { close(h.stop) })
	h.wg.Wait()
	if p := h.pipe.Swap(nil); p != nil {
		p.close()
	}
	if h.Degraded() != "" {
		h.markMirrorOnly("")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, s := range h.sources {
		if s.f != nil {
			_ = s.f.Close()
			s.f = nil
		}
	}
	return nil
}

func (h *Hub) now() time.Time { return h.opts.Now() }

func (h *Hub) Log(e Entry) {
	if e.Level < h.opts.MinLevel && !h.debugging(e.Source) {
		return
	}
	if p := h.pipe.Load(); p != nil && p.logEntry(e) {
		return
	}
	e.Source = cleanSource(e.Source)
	if e.At.IsZero() {
		e.At = h.now()
	}
	e = h.scrub.Entry(e, h.opts.MaxFieldBytes)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	s := h.sourceLocked(e.Source, true)
	if h.root != "" {
		h.writeLocked(s, e.At, e.Line())
	}
	h.appendLocked(e)
	h.mu.Unlock()
	h.wake()
}

func (h *Hub) Logf(source string, level slog.Level, msg string, kv ...any) {
	e := Entry{Source: source, Level: level, Msg: msg}
	for i := 0; i+1 < len(kv); i += 2 {
		e.Fields = append(e.Fields, Field{Key: fmt.Sprint(kv[i]), Value: fmt.Sprint(kv[i+1])})
	}
	h.Log(e)
}

func (h *Hub) sourceLocked(name string, native bool) *source {
	s := h.sources[name]
	if s == nil {
		s = &source{name: name}
		if h.root != "" {
			s.dir = filepath.Join(h.root, name)
		}
		h.sources[name] = s
	}
	if native && !s.native {
		if s.tailPath != "" {
			h.tailReadLocked(s)
		}
		s.native = true
	}
	return s
}

func (h *Hub) appendLocked(e Entry) {
	e.Seq = h.next
	h.next++
	h.ring = append(h.ring, e)
	s := h.sourceLocked(e.Source, false)
	s.count++
	if e.At.After(s.lastAt) {
		s.lastAt = e.At
	}
	if over := len(h.ring) - h.opts.RingCap; over > 0 {
		for _, old := range h.ring[:over] {
			if os := h.sources[old.Source]; os != nil && os.count > 0 {
				os.count--
			}
		}
		h.ring = h.ring[over:]
	}
}

func (h *Hub) wake() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *Hub) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *Hub) Epoch() string { return h.epoch }

func (h *Hub) Since(cursor uint64) ([]Entry, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	head := h.next - 1
	if len(h.ring) == 0 || cursor >= head {
		return nil, head
	}
	i := sort.Search(len(h.ring), func(i int) bool { return h.ring[i].Seq > cursor })
	out := make([]Entry, len(h.ring)-i)
	copy(out, h.ring[i:])
	return out, head
}

func (h *Hub) Snapshot() ([]Entry, uint64) { return h.Since(0) }

func (h *Hub) Head() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.next - 1
}

func (h *Hub) Sources() []SourceInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.root != "" && !h.closed && h.now().Sub(h.lastScan) > sourcesScanMinGap {
		for _, s := range h.scanLocked() {
			for _, e := range h.tailInitLocked(s) {
				h.appendLocked(e)
			}
		}
	}
	out := make([]SourceInfo, 0, len(h.sources))
	for _, s := range h.sources {
		out = append(out, SourceInfo{Name: s.name, Native: s.native, Count: s.count, LastAt: s.lastAt, Err: s.err})
	}
	sort.Slice(out, func(i, j int) bool { return SourceLess(out[i].Name, out[j].Name) })
	return out
}

var preferredOrder = map[string]int{
	"turns": 0, "subagents": 1, "approvals": 2, "discord": 3, "imessage": 4, "cron": 5,
	"eval": 6, "improve": 7, "model": 8, "route": 9, "memory": 10, "mcp": 11,
	"peering": 12, "dashboard": 13, "sandbox": 14, "privacy": 15, "shutdown": 16,
	"system": 99,
}

func Builtin(name string) bool {
	_, ok := preferredOrder[name]
	return ok
}

func SourceLess(a, b string) bool {
	ra, oka := preferredOrder[a]
	rb, okb := preferredOrder[b]
	switch {
	case oka && okb:
		return ra < rb
	case oka:
		return ra < preferredOrder["system"]
	case okb:
		return rb == preferredOrder["system"]
	}
	return a < b
}

func (h *Hub) writeLocked(s *source, at time.Time, line string) {
	day := at.Format("2006-01-02")
	if s.f == nil || s.fday != day {
		h.rollLocked(s, day)
	}
	if s.f == nil {
		return
	}
	if s.fsize+int64(len(line))+1 > h.opts.MaxFileBytes {
		_ = s.f.Close()
		s.f = nil
		s.fidx++
		h.openFileLocked(s, day)
		if s.f == nil {
			return
		}
	}
	n, err := s.f.WriteString(line + "\n")
	if err != nil {
		s.err = "write: " + err.Error()
		return
	}
	s.fsize += int64(n)
	s.err = ""
}

func (h *Hub) rollLocked(s *source, day string) {
	if s.f != nil {
		_ = s.f.Close()
		s.f = nil
	}
	s.fidx = 0
	if ents, err := os.ReadDir(s.dir); err == nil {
		for _, e := range ents {
			if d, idx, ok := splitSegment(e.Name()); ok && d == day && idx > s.fidx {
				s.fidx = idx
			}
		}
	}
	h.openFileLocked(s, day)
	if s.f != nil && s.fsize >= h.opts.MaxFileBytes {
		_ = s.f.Close()
		s.f = nil
		s.fidx++
		h.openFileLocked(s, day)
	}
}

var segmentRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:\.(\d+))?\.log$`)

func splitSegment(name string) (day string, idx int, ok bool) {
	m := segmentRe.FindStringSubmatch(name)
	if m == nil {
		return "", 0, false
	}
	if m[2] != "" {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return "", 0, false
		}
		idx = n
	}
	return m[1], idx, true
}

func fileLess(a, b string) bool {
	da, ia, oka := splitSegment(a)
	db, ib, okb := splitSegment(b)
	switch {
	case oka && okb:
		if da != db {
			return da > db
		}
		return ia > ib
	case oka:
		return true
	case okb:
		return false
	}
	return a > b
}

func (h *Hub) openFileLocked(s *source, day string) {
	name := day + ".log"
	if s.fidx > 0 {
		name = fmt.Sprintf("%s.%d.log", day, s.fidx)
	}
	if err := fsperm.MkdirAll(s.dir); err != nil {
		s.err = "mkdir: " + err.Error()
		return
	}
	f, err := fsperm.OpenFile(filepath.Join(s.dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		s.err = "open: " + err.Error()
		return
	}
	var size int64
	if st, serr := f.Stat(); serr == nil {
		size = st.Size()
	}
	s.f, s.fday, s.fsize = f, day, size
}

var fileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.(log|txt)$`)

func (h *Hub) Files(source string) ([]FileInfo, error) {
	if h.root == "" {
		return nil, nil
	}
	if !ValidSource(source) {
		return nil, fmt.Errorf("logs: invalid source %q", source)
	}
	ents, err := os.ReadDir(filepath.Join(h.root, source))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []FileInfo
	for _, e := range ents {
		if e.IsDir() || !fileRe.MatchString(e.Name()) {
			continue
		}
		fi, ferr := statOpen(filepath.Join(h.root, source, e.Name()))
		if ferr != nil {
			continue
		}
		out = append(out, FileInfo{Name: e.Name(), Size: fi.Size(), ModTime: fi.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return fileLess(out[i].Name, out[j].Name) })
	return out, nil
}

func statOpen(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func (h *Hub) OpenFile(source, name string) (io.ReadCloser, FileInfo, error) {
	if h.root == "" {
		return nil, FileInfo{}, os.ErrNotExist
	}
	if !ValidSource(source) || !fileRe.MatchString(name) {
		return nil, FileInfo{}, fmt.Errorf("logs: invalid file %q/%q", source, name)
	}
	f, err := os.Open(filepath.Join(h.root, source, name))
	if err != nil {
		return nil, FileInfo{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, FileInfo{}, err
	}
	return f, FileInfo{Name: name, Size: st.Size(), ModTime: st.ModTime()}, nil
}

var recordDirs = map[string]bool{"boots": true, "crash": true, "archive": true, spoolDir: true}

func (h *Hub) scanLocked() []*source {
	h.lastScan = h.now()
	ents, err := os.ReadDir(h.root)
	if err != nil {
		return nil
	}
	var added []*source
	for _, e := range ents {
		if !e.IsDir() || !ValidSource(e.Name()) || recordDirs[e.Name()] {
			continue
		}
		if _, known := h.sources[e.Name()]; known {
			continue
		}
		s := h.sourceLocked(e.Name(), false)
		added = append(added, s)
	}
	return added
}

func (h *Hub) scanTick() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	var seed []Entry
	for _, s := range h.scanLocked() {
		seed = append(seed, h.tailInitLocked(s)...)
	}
	for _, s := range h.sources {
		if s.native {
			continue
		}
		newest := newestFile(s.dir)
		if newest != "" && newest != s.tailPath {
			if s.tailPath != "" {
				h.tailReadLocked(s)
			}
			s.tailPath, s.tailOff, s.partial = newest, 0, nil
			h.tailReadLocked(s)
		}
	}
	for _, e := range seed {
		h.appendLocked(e)
	}
	h.mu.Unlock()
	if len(seed) > 0 {
		h.wake()
	}
}

func (h *Hub) tailTick() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	var got int
	for _, s := range h.sources {
		if s.native || s.tailPath == "" {
			continue
		}
		got += h.tailReadLocked(s)
	}
	h.mu.Unlock()
	if got > 0 {
		h.wake()
	}
}

func (h *Hub) tailInitLocked(s *source) []Entry {
	newest := newestFile(s.dir)
	if newest == "" {
		return nil
	}
	lines, size := tailLines(newest, backfillLines, backfillMaxBytes)
	s.tailPath, s.tailOff, s.partial = newest, size, nil
	out := make([]Entry, 0, len(lines))
	for _, ln := range lines {
		if e, ok := h.lineEntry(s, ln); ok {
			out = append(out, e)
		}
	}
	return out
}

func (h *Hub) tailReadLocked(s *source) int {
	if s.tailPath == "" {
		return 0
	}
	st, err := os.Stat(s.tailPath)
	if err != nil {
		s.err = "tail: " + err.Error()
		return 0
	}
	if st.Size() < s.tailOff {
		s.tailOff, s.partial = 0, nil
	}
	if st.Size() == s.tailOff {
		return 0
	}
	f, err := os.Open(s.tailPath)
	if err != nil {
		s.err = "tail: " + err.Error()
		return 0
	}
	defer f.Close()
	if _, err := f.Seek(s.tailOff, io.SeekStart); err != nil {
		s.err = "tail: " + err.Error()
		return 0
	}
	buf, err := io.ReadAll(io.LimitReader(f, tailReadMax))
	if err != nil {
		s.err = "tail: " + err.Error()
		return 0
	}
	s.tailOff += int64(len(buf))
	s.err = ""
	data := append(s.partial, buf...)
	n := 0
	for {
		nl := bytes.IndexByte(data, '\n')
		if nl < 0 {
			break
		}
		line := string(data[:nl])
		data = data[nl+1:]
		if e, ok := h.lineEntry(s, line); ok {
			h.appendLocked(e)
			n++
		}
	}
	s.partial = append([]byte(nil), data...)
	return n
}

func (h *Hub) lineEntry(s *source, line string) (Entry, bool) {
	line = strings.TrimRight(line, "\r")
	if strings.TrimSpace(line) == "" {
		return Entry{}, false
	}
	e, ok := ParseLine(line)
	if !ok {
		e = Entry{At: h.now(), Level: slog.LevelInfo, Msg: line}
	}
	e.Source = s.name
	if e.Level < h.opts.MinLevel {
		return Entry{}, false
	}
	return h.scrub.Entry(e, 0), true
}

func newestFile(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var best string
	var bestT time.Time
	for _, e := range ents {
		if e.IsDir() || !fileRe.MatchString(e.Name()) {
			continue
		}
		fi, ferr := e.Info()
		if ferr != nil {
			continue
		}
		if best == "" || fi.ModTime().After(bestT) || (fi.ModTime().Equal(bestT) && e.Name() > filepath.Base(best)) {
			best, bestT = filepath.Join(dir, e.Name()), fi.ModTime()
		}
	}
	return best
}

func tailLines(path string, n int, maxBytes int64) ([]string, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0
	}
	size := st.Size()
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, size
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return nil, size
	}
	text := string(buf)
	if start > 0 {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		} else {
			text = ""
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, size
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, size
}

func (h *Hub) SetRetention(d time.Duration) {
	if d == 0 {
		d = defaultRetention
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opts.Retention = d
	h.pruneLocked()
}

var dayPrefixRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})`)

func (h *Hub) pruneLocked() (busy int) {
	if h.root == "" {
		return 0
	}
	now := h.now()
	g := h.hk.gate.Load()
	for _, s := range h.sources {
		keep := h.opts.Retention
		if g != nil {
			if keep = g.policy(s.name).MaxAge; keep == 0 {
				keep = -1
			}
		}
		if s.dir == "" || keep < 0 {
			continue
		}
		ents, err := os.ReadDir(s.dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() || !fileRe.MatchString(e.Name()) {
				continue
			}
			p := filepath.Join(s.dir, e.Name())
			if (s.f != nil && filepath.Base(s.f.Name()) == e.Name()) || p == s.tailPath {
				continue
			}
			var stamp time.Time
			if m := dayPrefixRe.FindStringSubmatch(e.Name()); m != nil {
				if d, derr := time.ParseInLocation("2006-01-02", m[1], time.Local); derr == nil {
					stamp = d.Add(24 * time.Hour)
				}
			}
			if stamp.IsZero() {
				fi, ferr := e.Info()
				if ferr != nil {
					continue
				}
				stamp = fi.ModTime()
			}
			if now.Sub(stamp) > keep {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					busy++
				}
			}
		}
	}
	return busy
}
