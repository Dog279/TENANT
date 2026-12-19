package store

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Verification struct {
	Records    int64
	Head       Head
	Archives   int
	Tombstones int64
	Restores   []Restore
	Notes      []string
	Break      *Break
}

type Restore struct {
	Rec      int64
	Backup   string
	Restored Head
	Replaced Head
}

type Break struct {
	Rec    int64
	Where  string
	Reason string
}

func (b *Break) Error() string {
	return fmt.Sprintf("record %d (%s): %s", b.Rec, b.Where, b.Reason)
}

type VerifyOptions struct {
	Anchor  *Head
	Witness *Head
}

func (s *Store) Verify(ctx context.Context, opts VerifyOptions) (Verification, error) {
	if len(s.key) == 0 {
		return Verification{}, ErrNoChainKey
	}
	c := newChecker(s.key, opts)
	err := s.walk(ctx, c.check)
	var b *Break
	if errors.As(err, &b) {
		if b.Rec == 0 {
			b.Rec = c.v.Head.Rec + 1
		}
		c.brk = b
	} else if err != nil {
		return c.v, err
	}
	c.finish(opts, false)
	return c.v, nil
}

func (s *Store) archiveDir(ctx context.Context) (string, error) {
	path, err := s.file(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "archive"), nil
}

func (s *Store) walk(ctx context.Context, fn func(where string, l *line) error) error {
	tx, err := s.r.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: verify: %w", err)
	}
	defer tx.Rollback()
	var n int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM meta`).Scan(&n); err != nil {
		return fmt.Errorf("store: verify: %w", err)
	}
	dir, err := s.archiveDir(ctx)
	if err != nil {
		return err
	}
	files, err := securityArchives(dir)
	if err != nil {
		return fmt.Errorf("store: verify: %w", err)
	}
	for _, f := range files {
		where := "archive " + filepath.Base(f.path)
		err := readLines(f.path, parsed(func(l *line) error { return fn(where, l) }))
		var b *Break
		if err != nil && !errors.As(err, &b) {
			return &Break{Where: where, Reason: "unreadable: " + err.Error()}
		}
		if err != nil {
			return err
		}
	}
	for _, q := range []string{`e.rec IS NULL AND e.log_id = (SELECT id FROM names WHERE kind = 'log' AND name = '` + SecurityLog + `') LIMIT 1`,
		`e.rec IS NOT NULL ORDER BY e.rec`} {
		if err := s.walkRows(ctx, tx, q, fn); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) walkRows(ctx context.Context, tx *sql.Tx, where string, fn func(where string, l *line) error) error {
	unreadable := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Break{Where: "logbook.db", Reason: "a row can't be read: " + err.Error()}
	}
	rows, err := tx.QueryContext(ctx, archiveSelect+` WHERE `+where)
	if err != nil {
		return unreadable(err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var l line
		if err := rows.Scan(new(int64), new(int64), &raw); err != nil {
			return unreadable(err)
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			return unreadable(err)
		}
		if err := fn("logbook.db", &l); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return unreadable(err)
	}
	return nil
}

type archiveFile struct {
	path        string
	first, last int64
}

func securityArchives(dir string) ([]archiveFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []archiveFile
	for _, e := range entries {
		if log, ok := archiveLog(e.Name()); !ok || log != SecurityLog {
			continue
		}
		first, last, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(e.Name(), SecurityLog+"-"), ".ndjson.gz"), "-")
		f := archiveFile{path: filepath.Join(dir, e.Name())}
		var err1, err2 error
		f.first, err1 = strconv.ParseInt(first, 10, 64)
		f.last, err2 = strconv.ParseInt(last, 10, 64)
		if err1 == nil && err2 == nil {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b archiveFile) int { return cmp.Or(cmp.Compare(a.first, b.first), cmp.Compare(a.last, b.last)) })
	return out, nil
}

func readLines(path string, fn func([]byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	return scanLines(z, fn)
}

func scanLines(r io.Reader, fn func([]byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		if err := fn(sc.Bytes()); err != nil {
			return err
		}
	}
	return sc.Err()
}

func parsed(fn func(l *line) error) func([]byte) error {
	return func(b []byte) error {
		var l line
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		return fn(&l)
	}
}

type checker struct {
	key []byte
	v   Verification
	s   chainState
	brk *Break

	where string
	seen  map[int64]string
	at    map[int64]string
}

func newChecker(key []byte, opts VerifyOptions) *checker {
	c := &checker{key: key, s: chainState{link: genesisLink}, seen: map[int64]string{}, at: map[int64]string{}}
	for _, h := range []*Head{opts.Anchor, opts.Witness} {
		if h != nil {
			c.at[h.Rec] = ""
		}
	}
	return c
}

func (c *checker) check(where string, l *line) error {
	r := c.record(where, l)
	next, v := chainStep(c.s, r)
	if v == chainCutShort {
		return c.endSource()
	}
	if where != c.where {
		c.where = where
		if strings.HasPrefix(where, "archive ") {
			c.v.Archives++
		}
		for rec := range c.seen {
			if rec < r.rec-1 {
				delete(c.seen, rec)
			}
		}
	}
	c.s = next
	switch v {
	case chainNew:
		c.took(where, l, r)
	case chainAgain, chainClosing:
	default:
		return c.broke(v, where, l)
	}
	return nil
}

func (c *checker) record(where string, l *line) chainRecord {
	rec := l.rec()
	r := chainRecord{fresh: where != c.where, file: where != "logbook.db", bare: l.Log == "", chained: l.Rec != nil, rec: rec, hash: l.Hash}
	r.prior, r.hasPrior = c.seen[rec-1]
	r.twin, r.hasTwin = c.seen[rec]
	dh, content := l.content()
	r.content = content
	from, ok := chainFrom(c.s, r)
	if !ok || (r.bare && r.file) || (content != contentSalted && content != contentTomb) {
		return r
	}
	prev, err := hex.DecodeString(from)
	if err != nil {
		return r
	}
	r.from, r.link = from, hex.EncodeToString(link(c.key, prev, l.header(rec), dh))
	return r
}

func (l *line) content() ([]byte, chainContent) {
	dh, err := hex.DecodeString(l.DataHash)
	if err != nil || len(dh) != len(genesis) {
		return nil, contentNoHash
	}
	switch salt, err := hex.DecodeString(l.Salt); {
	case l.Salt != "":
		if err != nil || len(salt) != saltSize || !bytes.Equal(dataHash(salt, l.Msg, l.Data, l.Dtypes), dh) {
			return dh, contentChanged
		}
		return dh, contentSalted
	case l.Msg == Tombstone && l.Data == "" && l.Dtypes == "":
		return dh, contentTomb
	}
	return dh, contentNoSalt
}

func (c *checker) took(where string, l *line, r chainRecord) {
	c.v.Head = Head{Rec: r.rec, Hash: l.Hash}
	c.v.Records++
	if r.content == contentTomb {
		c.v.Tombstones++
	}
	if strings.HasPrefix(where, "archive ") {
		c.seen[r.rec] = r.link
	}
	if _, ok := c.at[r.rec]; ok {
		c.at[r.rec] = l.Hash
	}
	if l.Provider == ReanchorProvider && l.EventID == ReanchorID {
		var d struct {
			Backup       string `json:"backup"`
			RestoredRec  int64  `json:"restored_rec"`
			RestoredHash string `json:"restored_hash"`
			ReplacedRec  int64  `json:"replaced_rec"`
			ReplacedHash string `json:"replaced_hash"`
		}
		_ = json.Unmarshal([]byte(l.Data), &d)
		c.v.Restores = append(c.v.Restores, Restore{Rec: r.rec, Backup: d.Backup,
			Restored: Head{Rec: d.RestoredRec, Hash: d.RestoredHash}, Replaced: Head{Rec: d.ReplacedRec, Hash: d.ReplacedHash}})
	}
}

func (c *checker) broke(v chainVerdict, where string, l *line) error {
	rec, head := l.rec(), c.v.Head.Rec
	brk := func(rec int64, format string, args ...any) error {
		return &Break{Rec: rec, Where: where, Reason: fmt.Sprintf(format, args...)}
	}
	switch v {
	case chainBadClosing:
		return brk(rec, "the closing line names record %d with a hash the chain doesn't have", rec)
	case chainUnchained:
		return brk(head+1, "a security record (seq %d) has no record number: it was never chained", l.Seq)
	case chainOutOfOrder:
		return brk(rec, "record %d comes again after record %d, out of order", rec, head)
	case chainMissing:
		return brk(head+1, "records %d to %d are missing", head+1, rec-1)
	case chainNoHash:
		return brk(rec, "its data hash is missing or malformed")
	case chainChanged:
		return brk(rec, "its message or data was changed")
	case chainNoSalt:
		return brk(rec, "its salt is gone but it is not a privacy tombstone")
	case chainBadLink:
		return brk(rec, "its hash does not match: the record was changed, moved or forged, or the key is not the one that wrote it")
	case chainNotTwin:
		return brk(rec, "it differs from the copy of record %d verified before", rec)
	}
	return brk(rec, "record number %d is not valid", rec)
}

func (c *checker) endSource() error {
	if chainOpen(c.s) {
		return &Break{Rec: c.v.Head.Rec + 1, Where: c.where, Reason: "it has no closing (rec, hash) line: it was cut short"}
	}
	return nil
}

func (c *checker) finish(opts VerifyOptions, bundle bool) {
	if c.brk == nil {
		var b *Break
		if errors.As(c.endSource(), &b) {
			c.brk = b
		}
	}
	defer func() { c.v.Break = c.brk }()
	if c.brk != nil {
		return
	}
	if opts.Anchor == nil && !bundle {
		c.v.Notes = append(c.v.Notes, "no anchor: truncation and rollback of the database can't be detected")
	}
	for _, w := range []struct {
		name string
		h    *Head
	}{{"anchor", opts.Anchor}, {"witness", opts.Witness}} {
		h := w.h
		if h == nil || h.Rec == 0 {
			continue
		}
		if got := c.at[h.Rec]; got == h.Hash {
			continue
		}
		if i := slices.IndexFunc(c.v.Restores, func(r Restore) bool { return r.Replaced.Rec == h.Rec && r.Replaced.Hash == h.Hash }); i >= 0 && w.name == "witness" {
			c.v.Notes = append(c.v.Notes, fmt.Sprintf("the %s names record %d, which the restore at record %d replaced", w.name, h.Rec, c.v.Restores[i].Rec))
			continue
		}
		switch {
		case bundle && (h.Rec > c.v.Head.Rec || c.at[h.Rec] == ""):
			c.v.Notes = append(c.v.Notes, fmt.Sprintf("the %s, at record %d, is outside this bundle", w.name, h.Rec))
		case h.Rec > c.v.Head.Rec:
			c.brk = &Break{Rec: c.v.Head.Rec + 1, Where: w.name, Reason: fmt.Sprintf(
				"the chain ends at record %d, but the %s says record %d exists: the log was truncated or rolled back", c.v.Head.Rec, w.name, h.Rec)}
			return
		default:
			c.brk = &Break{Rec: h.Rec, Where: w.name, Reason: fmt.Sprintf(
				"record %d's hash differs from the %s's: the log was rolled back and written again", h.Rec, w.name)}
			return
		}
	}
}

const bundleFormat = "tenant.security-log.bundle/1"

type BundleHeader struct {
	Format  string    `json:"format"`
	Chain   string    `json:"chain"`
	Schema  string    `json:"schema"`
	Version string    `json:"version,omitempty"`
	Time    time.Time `json:"time"`
	Host    string    `json:"host,omitempty"`
	StoreID string    `json:"store_id"`
	Since   time.Time `json:"since,omitzero"`
	Until   time.Time `json:"until,omitzero"`
	Prev    Head      `json:"prev"`
	Anchor  *Head     `json:"anchor,omitempty"`
}

type ExportOptions struct {
	Since, Until  time.Time
	Host, Version string
	Anchor        *Head
}

func (s *Store) ExportSecurity(ctx context.Context, w io.Writer, opts ExportOptions) error {
	version, id := meta(ctx, s.r)
	hdr := BundleHeader{Format: bundleFormat, Schema: version, Version: opts.Version, Time: time.Now().UTC(), Host: opts.Host,
		StoreID: id, Since: opts.Since, Until: opts.Until, Anchor: opts.Anchor,
		Chain: "hash = HMAC-SHA256(key, prev hash ‖ header ‖ data_hash); data_hash = SHA-256(salt ‖ msg ‖ data ‖ dtypes); layout in docs/LOGGING.md"}
	enc := json.NewEncoder(w)
	started, done := false, false
	var last Head
	err := s.walk(ctx, func(_ string, l *line) error {
		t := time.Unix(0, l.TimeNS)
		switch {
		case l.Log == "" || l.rec() <= last.Rec || done:
			return nil
		case !started && !opts.Since.IsZero() && t.Before(opts.Since):
			last = Head{Rec: l.rec(), Hash: l.Hash}
			return nil
		case !opts.Until.IsZero() && !t.Before(opts.Until):
			done = true
			return nil
		}
		if !started {
			started, hdr.Prev = true, last
			if err := enc.Encode(hdr); err != nil {
				return err
			}
		}
		last = Head{Rec: l.rec(), Hash: l.Hash}
		return enc.Encode(l)
	})
	if err != nil {
		return err
	}
	if !started {
		hdr.Prev = last
		if err := enc.Encode(hdr); err != nil {
			return err
		}
	}
	return enc.Encode(Head{Rec: last.Rec, Hash: last.Hash})
}

func VerifyBundle(r io.Reader, key []byte) (BundleHeader, Verification, error) {
	var hdr BundleHeader
	br := bufio.NewReader(r)
	first, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return hdr, Verification{}, err
	}
	if err := json.Unmarshal(first, &hdr); err != nil || hdr.Format != bundleFormat {
		return hdr, Verification{}, fmt.Errorf("store: not a Security log bundle (want format %s)", bundleFormat)
	}
	opts := VerifyOptions{Anchor: hdr.Anchor}
	c := newChecker(key, opts)
	prev, err := prevHash(hdr.Prev)
	if err != nil {
		return hdr, Verification{}, err
	}
	c.v.Head = hdr.Prev
	c.s = chainState{rec: hdr.Prev.Rec, hash: hdr.Prev.Hash, link: hex.EncodeToString(prev)}
	c.seen[hdr.Prev.Rec] = c.s.link
	err = scanLines(br, parsed(func(l *line) error { return c.check("bundle", l) }))
	var b *Break
	switch {
	case errors.As(err, &b):
		c.brk = b
	case err != nil:
		c.brk = &Break{Rec: c.v.Head.Rec + 1, Where: "bundle", Reason: "unreadable: " + err.Error()}
	case c.where == "":
		c.brk = &Break{Rec: c.v.Head.Rec + 1, Where: "bundle", Reason: "it has no closing (rec, hash) line: it was cut short"}
	}
	c.finish(opts, true)
	return hdr, c.v, nil
}
