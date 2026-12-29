package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/logs/event"
	"tenant/internal/logs/query"

	_ "modernc.org/sqlite"
)

const SecurityLog = "security"

const pollEvery = 500 * time.Millisecond

var migrations = []string{`
CREATE TABLE names (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, name TEXT NOT NULL, UNIQUE (kind, name));
CREATE TABLE events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  log_id INTEGER NOT NULL, provider_id INTEGER NOT NULL,
  event_id INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 0,
  time_ns INTEGER NOT NULL, level INTEGER NOT NULL, channel INTEGER NOT NULL DEFAULT 0,
  task_id INTEGER, opcode INTEGER, keywords TEXT,
  msg TEXT NOT NULL, data TEXT, dtypes TEXT,
  trace_id BLOB, activity_id BLOB, related_id BLOB,
  session_id TEXT, approval_id TEXT, tool_call_id TEXT,
  actor TEXT, surface TEXT,
  pid INTEGER, role INTEGER, boot_id BLOB, host INTEGER, proc_version INTEGER,
  bytes INTEGER NOT NULL,
  rec INTEGER, salt BLOB, data_hash BLOB, hash BLOB
);
CREATE UNIQUE INDEX events_rec ON events(rec) WHERE rec IS NOT NULL;
CREATE INDEX events_time     ON events(time_ns);
CREATE INDEX events_log_time ON events(log_id, time_ns);
CREATE INDEX events_admin    ON events(time_ns) WHERE level <= 3;
CREATE INDEX events_id       ON events(provider_id, event_id, time_ns);
CREATE INDEX events_trace    ON events(trace_id)    WHERE trace_id    IS NOT NULL;
CREATE INDEX events_activity ON events(activity_id) WHERE activity_id IS NOT NULL;
CREATE INDEX events_related  ON events(related_id)  WHERE related_id  IS NOT NULL;
CREATE VIRTUAL TABLE events_fts USING fts5(msg, content='', contentless_delete=1);
CREATE TABLE rollup (minute INTEGER, log_id INTEGER, level INTEGER, n INTEGER,
  PRIMARY KEY (minute, log_id, level)) WITHOUT ROWID;
CREATE TABLE logs (log_id INTEGER PRIMARY KEY, display TEXT, grp TEXT, kind TEXT,
  max_bytes INTEGER, max_age_s INTEGER, on_full TEXT, min_level INTEGER, enabled INTEGER,
  debug_until_ns INTEGER, bytes INTEGER, dropped INTEGER, suppressed INTEGER, cleared_ns INTEGER);
CREATE TABLE boots (boot_id BLOB PRIMARY KEY, pid INTEGER, role INTEGER, version TEXT, host TEXT,
  started_ns INTEGER, heartbeat_ns INTEGER, stopped_ns INTEGER, clean INTEGER, reported INTEGER);
CREATE TABLE leases (name TEXT PRIMARY KEY, boot_id BLOB, expires_ns INTEGER);
CREATE TABLE views (name TEXT PRIMARY KEY, filter TEXT NOT NULL, builtin INTEGER, created_ns INTEGER);
`,
	`CREATE INDEX events_diag ON events(time_ns, bytes) WHERE channel = 1;`,
	`CREATE TABLE rollup_hour (hour INTEGER, log_id INTEGER, level INTEGER, n INTEGER,
  PRIMARY KEY (hour, log_id, level)) WITHOUT ROWID;
CREATE TABLE rollup_id (hour INTEGER, provider_id INTEGER, event_id INTEGER, n INTEGER,
  PRIMARY KEY (hour, provider_id, event_id)) WITHOUT ROWID;
INSERT INTO rollup_hour (hour, log_id, level, n) SELECT minute / 60, log_id, level, sum(n) FROM rollup GROUP BY 1, 2, 3;
INSERT INTO rollup_id (hour, provider_id, event_id, n)
  SELECT time_ns / 3600000000000, provider_id, event_id, count(*) FROM events WHERE level <= 3 GROUP BY 1, 2, 3;`,
}

type Options struct {
	BootID   string
	ChainKey []byte
	ReadOnly bool
}

type Store struct {
	w    *sql.DB
	r    *sql.DB
	id   [16]byte
	boot []byte
	key  []byte
	lock *datalock.Lock

	mu    sync.Mutex
	names map[string]int64

	subMu    sync.Mutex
	subs     map[chan struct{}]struct{}
	pollOnce sync.Once
	head     atomic.Uint64
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

type Cursor struct {
	StoreID [16]byte
	Seq     uint64
}

func (c Cursor) String() string {
	return hex.EncodeToString(c.StoreID[:]) + "." + strconv.FormatUint(c.Seq, 10)
}

func ParseCursor(s string) (Cursor, error) {
	var c Cursor
	id, seq, ok := strings.Cut(s, ".")
	n, err := strconv.ParseUint(seq, 10, 64)
	if !ok || err != nil || !parseID(&c.StoreID, id) {
		return c, fmt.Errorf("store: bad cursor %q", s)
	}
	c.Seq = n
	return c, nil
}

func parseID(id *[16]byte, s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.Decode(id[:], []byte(s))
	return err == nil
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

var ErrNotFound = errors.New("store: no such event")

func writerPragmas() []string {
	p := []string{"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "secure_delete(ON)", "auto_vacuum(INCREMENTAL)"}
	if runtime.GOOS == "darwin" {
		p = append(p, "fullfsync(ON)", "checkpoint_fullfsync(ON)")
	}
	return p
}

func Open(path string, opts Options) (*Store, error) {
	if opts.ReadOnly {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
	}
	lock, err := datalock.File(strings.TrimSuffix(path, ".db"), false)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	s, err := openDB(path, opts)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	s.lock = lock
	return s, nil
}

func openDB(path string, opts Options) (*Store, error) {
	pragmas := writerPragmas()
	if opts.ReadOnly {
		pragmas = []string{"busy_timeout(5000)", "query_only(1)"}
	} else if err := fsperm.PrepareFile(path); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	dsn := "file:" + fsperm.SQLiteURIPath(path) + "?_txlock=immediate"
	for _, p := range pragmas {
		dsn += "&_pragma=" + p
	}
	w, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite", "file:"+fsperm.SQLiteURIPath(path)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("store: open: %w", err)
	}
	s := &Store{w: w, r: r, boot: idBytes(opts.BootID), key: opts.ChainKey, names: map[string]int64{},
		subs: map[chan struct{}]struct{}{}, stop: make(chan struct{})}
	if opts.ReadOnly {
		_, id := meta(context.Background(), s.r)
		_ = s.setID(id)
		return s, nil
	}
	if err := s.migrate(context.Background()); err != nil {
		_ = s.Close()
		return nil, corrupt(err)
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if v, id := meta(ctx, s.r); v == strconv.Itoa(len(migrations)) && s.setID(id) == nil {
		return nil
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	version, id := meta(ctx, tx)
	v, _ := strconv.Atoi(version)
	if v > len(migrations) {
		return fmt.Errorf("store: logbook.db is schema version %d, newer than this build's %d", v, len(migrations))
	}
	for ; v < len(migrations); v++ {
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			return fmt.Errorf("store: migrate to version %d: %w", v+1, err)
		}
	}
	if id == "" {
		id = newID()
	}
	if err := s.setID(id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta (key, value) VALUES ('schema_version', ?), ('store_id', ?)`,
		strconv.Itoa(v), id); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return tx.Commit()
}

func meta(ctx context.Context, q queryer) (version, id string) {
	_ = q.QueryRowContext(ctx, `SELECT coalesce((SELECT value FROM meta WHERE key = 'schema_version'), ''),
		coalesce((SELECT value FROM meta WHERE key = 'store_id'), '')`).Scan(&version, &id)
	return version, id
}

func (s *Store) setID(id string) error {
	if !parseID(&s.id, id) {
		return fmt.Errorf("store: bad store_id %q in meta", id)
	}
	return nil
}

func (s *Store) StoreID() [16]byte { return s.id }

func (s *Store) Close() error {
	s.stopOnce.Do(func() { close(s.stop) })
	s.wg.Wait()
	err := errors.Join(s.r.Close(), s.w.Close())
	_ = s.lock.Release()
	return err
}

func (s *Store) Commit(ctx context.Context, batch []event.Event) error {
	if len(batch) == 0 {
		return nil
	}
	if len(s.key) == 0 && slices.ContainsFunc(batch, func(e event.Event) bool { return e.Log == SecurityLog }) {
		return s.commitWithoutSecurity(ctx, batch)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	defer tx.Rollback()
	ins, err := tx.PrepareContext(ctx, insertEvent)
	if err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	fts, err := tx.PrepareContext(ctx, `INSERT INTO events_fts (rowid, msg) VALUES (?, ?)`)
	if err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	in := interner{s: s, tx: tx, ctx: ctx, added: map[string]int64{}}
	seqs := make([]uint64, len(batch))
	for i := range batch {
		e := &batch[i]
		if e.Time.IsZero() {
			e.Time = time.Now().UTC()
		}
		r, err := in.row(e)
		if err != nil {
			return fmt.Errorf("store: commit: %w", err)
		}
		res, err := ins.ExecContext(ctx, r.args()...)
		if err != nil {
			return fmt.Errorf("store: commit: %w", err)
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("store: commit: %w", err)
		}
		if _, err := fts.ExecContext(ctx, seq, e.Msg); err != nil {
			return fmt.Errorf("store: commit: %w", err)
		}
		if e.Log == SecurityLog {
			if err := s.chain(ctx, tx, seq); err != nil {
				return fmt.Errorf("store: commit: %w", err)
			}
		}
		seqs[i] = uint64(seq)
	}
	if err := addRollups(ctx, tx, seqs[0], seqs[len(seqs)-1]); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	for k, id := range in.added {
		s.names[k] = id
	}
	for i := range batch {
		batch[i].Seq = seqs[i]
	}
	s.head.Store(seqs[len(seqs)-1])
	s.wake()
	return nil
}

func (s *Store) Since(ctx context.Context, from Cursor, limit int) (evs []event.Event, next Cursor, restarted bool, err error) {
	return s.Query(ctx, query.Filter{}, from, limit, false)
}

func (s *Store) Get(ctx context.Context, seq uint64) (event.Event, error) {
	e, err := scanEvent(s.r.QueryRowContext(ctx, selectEvents+` WHERE e.seq = ?`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, fmt.Errorf("store: get: %w", err)
	}
	return e, nil
}

type LogInfo struct {
	Name       string
	Events     int64
	Bytes      int64
	LastWrite  time.Time
	Dropped    int64
	Suppressed int64
	DebugUntil time.Time
	Cleared    time.Time
}

func (s *Store) Logs(ctx context.Context) ([]LogInfo, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT n.name, (SELECT count(*) FROM events e WHERE e.log_id = l.log_id), coalesce(l.bytes, 0),
		(SELECT max(e.time_ns) FROM events e WHERE e.log_id = l.log_id),
		coalesce(l.dropped, 0), coalesce(l.suppressed, 0), l.debug_until_ns, l.cleared_ns
		FROM logs l JOIN names n ON n.id = l.log_id ORDER BY n.name`)
	if err != nil {
		return nil, fmt.Errorf("store: logs: %w", err)
	}
	defer rows.Close()
	var out []LogInfo
	for rows.Next() {
		var li LogInfo
		var last, debug, cleared sql.NullInt64
		if err := rows.Scan(&li.Name, &li.Events, &li.Bytes, &last, &li.Dropped, &li.Suppressed, &debug, &cleared); err != nil {
			return nil, fmt.Errorf("store: logs: %w", err)
		}
		li.LastWrite, li.DebugUntil, li.Cleared = nsTime(last), nsTime(debug), nsTime(cleared)
		out = append(out, li)
	}
	return out, rows.Err()
}

func nsTime(ns sql.NullInt64) time.Time {
	if !ns.Valid {
		return time.Time{}
	}
	return time.Unix(0, ns.Int64).UTC()
}

func (s *Store) Subscribe() (wake <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	s.subMu.Lock()
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()
	s.pollOnce.Do(func() {
		s.wg.Add(1)
		go s.poll()
	})
	return ch, func() {
		s.subMu.Lock()
		delete(s.subs, ch)
		s.subMu.Unlock()
	}
}

func (s *Store) wake() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Store) poll() {
	defer s.wg.Done()
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		var max sql.NullInt64
		if err := s.r.QueryRow(`SELECT max(seq) FROM events`).Scan(&max); err != nil || !max.Valid {
			continue
		}
		if seq := uint64(max.Int64); seq > s.head.Load() {
			s.head.Store(seq)
			s.wake()
		}
	}
}

func (s *Store) TryLease(ctx context.Context, name string, ttl time.Duration) (bool, error) {
	if len(s.boot) == 0 {
		return false, errors.New("store: lease: no boot ID in Options")
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: lease: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UnixNano()
	var holder []byte
	var expires int64
	err = tx.QueryRowContext(ctx, `SELECT boot_id, expires_ns FROM leases WHERE name = ?`, name).Scan(&holder, &expires)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return false, fmt.Errorf("store: lease: %w", err)
	case expires > now && string(holder) != string(s.boot):
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO leases (name, boot_id, expires_ns) VALUES (?, ?, ?)`,
		name, s.boot, now+ttl.Nanoseconds()); err != nil {
		return false, fmt.Errorf("store: lease: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: lease: %w", err)
	}
	return true, nil
}

func Reidentify(path string) error {
	lock, err := datalock.ExclusiveFile(lockFile(path))
	if err != nil {
		return fmt.Errorf("store: reidentify: %w", err)
	}
	defer lock.Release()
	s, err := openDB(path, Options{})
	if err != nil {
		return err
	}
	_, err = s.w.Exec(`UPDATE meta SET value = ? WHERE key = 'store_id'`, newID())
	if err == nil {
		_, err = s.w.Exec(`UPDATE boots SET reported = 1 WHERE coalesce(clean, 0) = 0`)
	}
	return errors.Join(err, s.Close())
}

func (s *Store) commitWithoutSecurity(ctx context.Context, batch []event.Event) error {
	var keep []event.Event
	var at []int
	for i := range batch {
		if batch[i].Log != SecurityLog {
			keep, at = append(keep, batch[i]), append(at, i)
		}
	}
	if err := s.Commit(ctx, keep); err != nil {
		return err
	}
	for j, i := range at {
		batch[i].Seq, batch[i].Time = keep[j].Seq, keep[j].Time
	}
	return ErrNoChainKey
}
