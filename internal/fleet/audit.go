package fleet

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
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

	"tenant/internal/datalock"
)

const (
	auditDirName  = "audit"
	auditFileName = "audit.jsonl"
	auditLockName = "audit.lock"
	auditOldPre   = "audit-"
	auditOldSuf   = ".jsonl"

	maxAuditFile = 8 << 20
	maxAuditLine = 64 << 10
	maxAuditArgs = 2 << 10
	maxAuditAsks = 32
)

const (
	AuditCall        = "call"
	AuditDone        = "done"
	AuditRehome      = "rehome"
	AuditRekey       = "rekey"
	AuditUpdates     = "updates"
	AuditDesktop     = "desktop"
	AuditUnprotected = "unprotected"
)

const (
	AuditOK      = "ok"
	AuditError   = "error"
	AuditRefused = "refused"
)

const (
	AskAllowed = "allowed"
	AskDenied  = "denied"
	AskRefused = "refused"
)

type AuditAsk struct {
	Action string `json:"action"`
	Answer string `json:"answer"`
	Why    string `json:"why,omitempty"`
}

type AuditRecord struct {
	Seq          uint64     `json:"seq"`
	Time         time.Time  `json:"time"`
	Event        string     `json:"event"`
	Call         string     `json:"call"`
	Tool         string     `json:"tool"`
	Args         string     `json:"args,omitempty"`
	ArgsSHA256   string     `json:"args_sha256,omitempty"`
	Asked        []AuditAsk `json:"asked,omitempty"`
	AskedMore    int        `json:"asked_more,omitempty"`
	Outcome      string     `json:"outcome,omitempty"`
	Note         string     `json:"note,omitempty"`
	ResultSHA256 string     `json:"result_sha256,omitempty"`
	ResultBytes  int        `json:"result_bytes,omitempty"`
	By           string     `json:"by,omitempty"`
	From         string     `json:"from,omitempty"`
	To           string     `json:"to,omitempty"`
	Control      string     `json:"control,omitempty"`
	Prev         string     `json:"prev"`
}

func parseAuditRecord(line []byte) (AuditRecord, error) {
	var r AuditRecord
	if len(line) > maxAuditLine {
		return r, errors.New("longer than a record")
	}
	if err := decodeStrict(line, &r); err != nil {
		return AuditRecord{}, err
	}
	if _, err := parseDigest(r.Prev, sha256.Size); err != nil || r.Seq == 0 || r.Time.IsZero() ||
		(r.Event != AuditCall && r.Event != AuditDone && r.Event != AuditRehome && r.Event != AuditRekey && r.Event != AuditUpdates && r.Event != AuditUnprotected && r.Event != AuditDesktop) {
		return AuditRecord{}, errors.New("not an audit record")
	}
	return r, nil
}

func auditOSLine(r AuditRecord, hash string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "fleet audit seq=%d event=%s", r.Seq, r.Event)
	if r.Event == AuditUnprotected {
		fmt.Fprintf(&b, " control=%s sha256=%s", osLogWord(r.Control), hash)
		return b.String()
	}
	fmt.Fprintf(&b, " call=%s tool=%s", osLogWord(r.Call), osLogWord(r.Tool))
	if r.Outcome != "" {
		fmt.Fprintf(&b, " outcome=%s", osLogWord(r.Outcome))
	}
	fmt.Fprintf(&b, " sha256=%s", hash)
	return b.String()
}

func osLogWord(s string) string {
	if s == "" {
		return "-"
	}
	if len(s) > maxToolLen {
		s = s[:maxToolLen]
	}
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r >= 0x7f || r == '=' || r == '"' {
			return '_'
		}
		return r
	}, s)
}

func AuditDir(dir string) string { return filepath.Join(dir, auditDirName) }

type AuditLog struct {
	dir   string
	oslog func(line string)
	now   func() time.Time
	max   int64

	mu     sync.Mutex
	closed bool
	lock   *datalock.Lock
	f      *os.File
	size   int64
	seq    uint64
	prev   string
}

var ErrAuditHeld = errors.New("fleet: another child process is running on this directory: it holds the audit log")

func OpenAudit(dir string, oslog func(line string)) (*AuditLog, error) {
	l := &AuditLog{dir: AuditDir(dir), oslog: oslog, now: time.Now, max: maxAuditFile}
	for try := 0; ; try++ {
		err := l.open()
		if !errors.Is(err, ErrAuditHeld) {
			return l, nil
		}
		if try == 5 {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func AuditHeld(dir string) bool {
	lock, err := datalock.ExclusiveFileIfThere(filepath.Join(AuditDir(dir), auditLockName))
	if err != nil {
		return errors.Is(err, datalock.ErrBusy)
	}
	_ = lock.Release()
	return false
}

func (l *AuditLog) Ready() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		return nil
	}
	return l.open()
}

func (l *AuditLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	var err error
	if l.f != nil {
		err, l.f = l.f.Close(), nil
	}
	_ = l.lock.Release()
	l.lock = nil
	return err
}

func (l *AuditLog) open() error {
	if l.closed {
		return errors.New("fleet: the audit log is closed")
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return fmt.Errorf("fleet: audit log: %w", err)
	}
	if l.lock == nil {
		lock, err := datalock.ExclusiveFile(filepath.Join(l.dir, auditLockName))
		if errors.Is(err, datalock.ErrBusy) {
			return ErrAuditHeld
		}
		if err != nil {
			return fmt.Errorf("fleet: audit log: %w", err)
		}
		l.lock = lock
	}
	f, err := os.OpenFile(filepath.Join(l.dir, auditFileName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("fleet: audit log: %w", err)
	}
	fail := func(err error) error {
		_ = f.Close()
		return fmt.Errorf("fleet: audit log: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	size := fi.Size()
	seq, prev, torn, err := auditEnd(f)
	if err == nil {
		_, err = f.Seek(0, io.SeekEnd)
	}
	if err != nil {
		return fail(err)
	}
	if old := auditFiles(l.dir, false); seq == 0 && len(old) > 0 {
		of, err := os.Open(old[len(old)-1])
		if err != nil {
			return fail(err)
		}
		oldSeq, oldPrev, _, err := auditEnd(of)
		_ = of.Close()
		if err != nil {
			return fail(err)
		}
		if seq = oldSeq; size == 0 {
			prev = oldPrev
		}
	}
	if torn {
		if _, err := f.Write([]byte{'\n'}); err != nil {
			return fail(err)
		}
		size++
	}
	l.f, l.size, l.seq, l.prev = f, size, seq, prev
	return nil
}

func auditEnd(r io.Reader) (seq uint64, prev string, torn bool, err error) {
	prev = auditStart
	torn, err = auditLines(r, func(line []byte, hash string) error {
		if rec, err := parseAuditRecord(line); err == nil {
			seq = rec.Seq
		}
		prev = hash
		return nil
	})
	return seq, prev, torn, err
}

func auditLines(r io.Reader, fn func(line []byte, hash string) error) (torn bool, err error) {
	br := bufio.NewReaderSize(r, 32<<10)
	for {
		h := sha256.New()
		var line []byte
		long, some, ended := false, false, false
		for !ended {
			piece, err := br.ReadSlice('\n')
			some = some || len(piece) > 0
			switch err {
			case nil:
				piece, ended = piece[:len(piece)-1], true
			case bufio.ErrBufferFull:
			case io.EOF:
				if !some {
					return false, nil
				}
				torn, ended = true, true
			default:
				return false, err
			}
			h.Write(piece)
			if long = long || len(line)+len(piece) > maxAuditLine; !long {
				line = append(line, piece...)
			}
		}
		if long {
			line = nil
		} else if line == nil {
			line = []byte{}
		}
		if err := fn(line, hex.EncodeToString(h.Sum(nil))); err != nil || torn {
			return torn, err
		}
	}
}

func auditFiles(dir string, current bool) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		n, ok := strings.CutPrefix(e.Name(), auditOldPre)
		if n, ok2 := strings.CutSuffix(n, auditOldSuf); ok && ok2 && len(n) == 20 && strings.Trim(n, "0123456789") == "" {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	slices.Sort(out)
	if current {
		if p := filepath.Join(dir, auditFileName); fileExists(p) {
			out = append(out, p)
		}
	}
	return out
}

func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func (l *AuditLog) append(rec AuditRecord) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		if err := l.open(); err != nil {
			return "", err
		}
	}
	if l.size >= l.max {
		if err := l.rotate(); err != nil {
			return "", err
		}
	}
	rec.Seq, rec.Time, rec.Prev = l.seq+1, l.now().UTC().Truncate(time.Millisecond), l.prev
	line, err := encode(rec)
	if err == nil && len(line) > maxAuditLine {
		err = errors.New("the record is longer than a record may be")
	}
	if err != nil {
		return "", fmt.Errorf("fleet: audit log: %w", err)
	}
	if _, err = l.f.Write(append(line, '\n')); err == nil {
		err = l.f.Sync()
	}
	if err != nil {
		_ = l.f.Truncate(l.size)
		_ = l.f.Close()
		l.f = nil
		return "", fmt.Errorf("fleet: audit log: %w", err)
	}
	hash := sha256Hex(line)
	l.size, l.seq, l.prev = l.size+int64(len(line))+1, rec.Seq, hash
	if l.oslog != nil {
		l.oslog(auditOSLine(rec, hash))
	}
	return hash, nil
}

func (l *AuditLog) Rehome(by, from, to string) error {
	_, err := l.append(AuditRecord{Event: AuditRehome, By: by, From: from, To: to})
	return err
}

func (l *AuditLog) DesktopChanged(by, from, to string) error {
	_, err := l.append(AuditRecord{Event: AuditDesktop, By: by, From: from, To: to})
	return err
}

func (l *AuditLog) UpdatesChanged(by, from, to string) error {
	_, err := l.append(AuditRecord{Event: AuditUpdates, By: by, From: from, To: to})
	return err
}

func (l *AuditLog) Unprotected(control, reason string) error {
	_, err := l.append(AuditRecord{Event: AuditUnprotected, Control: control, Note: reason})
	return err
}

func (l *AuditLog) rotate() error {
	cur := filepath.Join(l.dir, auditFileName)
	old := filepath.Join(l.dir, fmt.Sprintf("%s%020d%s", auditOldPre, l.seq, auditOldSuf))
	if err := l.f.Close(); err != nil {
		l.f = nil
		return fmt.Errorf("fleet: audit log: %w", err)
	}
	l.f = nil
	if err := steady(func() error { return os.Rename(cur, old) }); err != nil {
		return fmt.Errorf("fleet: audit log: %w", err)
	}
	seq, prev := l.seq, l.prev
	if err := l.open(); err != nil {
		return err
	}
	l.seq, l.prev = seq, prev
	return nil
}

type AuditSummary struct {
	Files    int
	Records  int
	First    uint64
	Last     uint64
	LastHash string
	Torn     int
}

type auditCheck struct {
	sum  AuditSummary
	prev string
}

func (c *auditCheck) line(where string, line []byte, hash string) error {
	rec, err := parseAuditRecord(line)
	next, v := auditStep(auditState{prev: c.prev, last: c.sum.Last}, auditLine{record: err == nil, num: rec.Seq, prev: rec.Prev, hash: hash})
	switch v {
	case auditNoStart:
		return fmt.Errorf("fleet: audit log: %s: the first record does not start a chain", where)
	case auditNotFollow:
		return fmt.Errorf("fleet: audit log: %s: record %d does not follow the line before it: the log was changed here", where, rec.Seq)
	case auditNotNext:
		return fmt.Errorf("fleet: audit log: %s: record %d follows record %d: records are missing or were put in", where, rec.Seq, c.sum.Last)
	case auditTorn:
		c.sum.Torn++
	case auditNext:
		if c.sum.First == 0 {
			c.sum.First = rec.Seq
		}
		c.sum.Records++
	}
	c.prev, c.sum.Last = next.prev, next.last
	return nil
}

func VerifyAudit(dir string) (AuditSummary, error) {
	dir = AuditDir(dir)
	var (
		c    auditCheck
		last string
	)
	read := func(f *os.File) error {
		c.sum.Files++
		n := 0
		_, err := auditLines(f, func(line []byte, hash string) error {
			n++
			return c.line(fmt.Sprintf("%s line %d", filepath.Base(f.Name()), n), line, hash)
		})
		return err
	}
	unread := func() (out []string) {
		for _, path := range auditFiles(dir, false) {
			if path > last {
				out = append(out, path)
			}
		}
		return out
	}
	open := func(path string) (f *os.File, err error) {
		err = steady(func() error { f, err = os.Open(path); return err })
		return f, err
	}
	for {
		for _, path := range unread() {
			f, err := open(path)
			if err != nil {
				return c.sum, fmt.Errorf("fleet: audit log: %w", err)
			}
			err = read(f)
			_ = f.Close()
			if err != nil {
				return c.sum, err
			}
			last = path
		}
		cur, err := open(filepath.Join(dir, auditFileName))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c.sum, fmt.Errorf("fleet: audit log: %w", err)
		}
		if len(unread()) != 0 {
			if cur != nil {
				_ = cur.Close()
			}
			continue
		}
		if cur != nil {
			err = read(cur)
			_ = cur.Close()
			if err != nil {
				return c.sum, err
			}
		}
		c.sum.LastHash = c.prev
		return c.sum, nil
	}
}
