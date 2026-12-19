package store

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tenant/internal/fsperm"
)

const (
	chunkRows   = 500
	stepRows    = 10_000
	vacuumPages = 256
	sizeRounds  = 3
)

type Report struct {
	Deleted  map[string]int64
	Full     map[string]int64
	Archived []string
	Kept     []string
	Over     bool
	Size     int64

	Chunks  int
	MaxRows int
	MaxLock time.Duration
}

func (s *Store) Retain(ctx context.Context, b Budget, now time.Time) (Report, error) {
	rep := Report{Deleted: map[string]int64{}, Full: map[string]int64{}}
	dir, err := s.archiveDir(ctx)
	if err != nil {
		return rep, err
	}
	r := &retention{s: s, b: b, rep: &rep, names: map[int64]string{}, archiveDir: dir}
	logs, err := r.policies(ctx)
	if err != nil {
		return rep, err
	}
	for _, l := range logs {
		if l.MaxAge <= 0 {
			continue
		}
		where, args := "log_id = ? AND time_ns < ?", []any{l.id, now.Add(-l.MaxAge).UnixNano()}
		if l.name == SecurityLog {
			where = "log_id = ? AND rec < coalesce((SELECT min(rec) FROM events WHERE log_id = ? AND time_ns >= ?), 1 << 62)"
			args = []any{l.id, l.id, now.Add(-l.MaxAge).UnixNano()}
		}
		if _, err := r.sweep(ctx, l.archive(), -1, where, args...); err != nil {
			return rep, err
		}
	}
	if age := b.Diagnostic.MaxAge; age > 0 {
		if _, err := r.sweep(ctx, "", -1, diagnostic+" AND time_ns < ?", r.security, now.Add(-age).UnixNano()); err != nil {
			return rep, err
		}
	}
	if err := r.pruneRollups(ctx, logs, now); err != nil {
		return rep, err
	}
	for round := 0; ; round++ {
		if err := s.compact(ctx); err != nil {
			return rep, err
		}
		if round == sizeRounds {
			break
		}
		if n, err := r.fit(ctx); err != nil || n == 0 {
			if err != nil {
				return rep, err
			}
			break
		}
	}
	db, wal, err := s.Size(ctx)
	rep.Size = db + wal
	return rep, err
}

const diagnostic = `channel = 1 AND log_id != ?`

type retention struct {
	s          *Store
	b          Budget
	rep        *Report
	names      map[int64]string
	security   int64
	archiveDir string
}

func (r *retention) policies(ctx context.Context) ([]logPolicy, error) {
	logs, err := r.s.logPolicies(ctx, r.b)
	for _, l := range logs {
		r.names[l.id] = l.name
		if l.name == SecurityLog {
			r.security = l.id
		}
	}
	return logs, err
}

func (l logPolicy) archive() string {
	if l.OnFull == Archive || l.name == SecurityLog {
		return l.name
	}
	return ""
}

func (r *retention) fit(ctx context.Context) (int64, error) {
	logs, err := r.policies(ctx)
	if err != nil {
		return 0, err
	}
	db, wal, err := r.s.Size(ctx)
	if err != nil {
		return 0, err
	}
	size := db + wal
	var total int64
	for _, l := range logs {
		total += l.bytes
	}
	r.rep.Kept, r.rep.Over = nil, false
	if total <= 0 || size <= 0 {
		return 0, nil
	}
	payload := func(disk int64) int64 { return int64(float64(disk) * float64(total) / float64(size)) }
	before := r.deleted()
	var freed int64
	var shed []string
	for _, l := range logs {
		if l.OnFull != Archive && l.OnFull != Keep {
			shed = append(shed, strconv.FormatInt(l.id, 10))
		}
		if l.MaxBytes <= 0 || l.bytes <= payload(l.MaxBytes) {
			continue
		}
		if l.OnFull == Keep {
			r.rep.Kept = append(r.rep.Kept, l.name)
			continue
		}
		was := r.rep.Deleted[l.name]
		n, err := r.sweep(ctx, l.archive(), l.bytes-payload(l.MaxBytes), "log_id = ?", l.id)
		r.rep.Full[l.name] += r.rep.Deleted[l.name] - was
		if err != nil {
			return 0, err
		}
		freed += n
	}
	var diag int64
	if err := r.s.r.QueryRowContext(ctx, `SELECT coalesce(sum(bytes), 0) FROM events WHERE channel = 1`).Scan(&diag); err != nil {
		return 0, fmt.Errorf("store: retain: %w", err)
	}
	if max := r.b.Diagnostic.MaxBytes; max > 0 && diag > payload(max) {
		n, err := r.sweep(ctx, "", diag-payload(max), diagnostic, r.security)
		if err != nil {
			return 0, err
		}
		freed += n
	}
	if r.b.TotalBytes > 0 && size > r.b.TotalBytes {
		want := payload(size-r.b.TotalBytes) - freed
		if want > 0 {
			n, err := r.sweep(ctx, "", want, diagnostic, r.security)
			if err != nil {
				return 0, err
			}
			want -= n
		}
		if want > 0 && len(shed) > 0 {
			n, err := r.sweep(ctx, "", want, "log_id IN ("+strings.Join(shed, ",")+")")
			if err != nil {
				return 0, err
			}
			want -= n
		}
		r.rep.Over = want > 0
	}
	return r.deleted() - before, nil
}

func (r *retention) deleted() (n int64) {
	for _, d := range r.rep.Deleted {
		n += d
	}
	return n
}

func (r *retention) sweep(ctx context.Context, archive string, want int64, where string, args ...any) (int64, error) {
	pick := `SELECT e.seq, e.bytes FROM events e WHERE ` + where + ` ORDER BY e.time_ns, e.seq LIMIT ?`
	switch {
	case archive == SecurityLog:
		pick = archiveSelect + ` WHERE e.seq IN (SELECT seq FROM events WHERE ` + where + ` ORDER BY rec LIMIT ?) ORDER BY e.rec`
	case archive != "":
		pick = archiveSelect + ` WHERE ` + where + ` ORDER BY e.time_ns, e.seq LIMIT ?`
	}
	args = append(args, stepRows)
	var freed int64
	for want < 0 || freed < want {
		seqs, lines, err := r.pick(ctx, pick, args, want-freed)
		if err != nil || len(seqs) == 0 {
			return freed, err
		}
		if archive != "" {
			if err := r.archive(archive, seqs, lines); err != nil {
				return freed, err
			}
		}
		for len(seqs) > 0 {
			n := min(len(seqs), chunkRows)
			b, err := r.delete(ctx, seqs[:n])
			if err != nil {
				return freed, err
			}
			freed += b
			seqs = seqs[n:]
		}
		if len(lines) < stepRows {
			break
		}
	}
	return freed, nil
}

func (r *retention) pick(ctx context.Context, q string, args []any, want int64) (seqs []int64, lines [][]byte, err error) {
	rows, err := r.s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("store: retain: %w", err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var got int64
	for (want < 0 || got < want) && rows.Next() {
		var seq, bytes int64
		var line []byte
		dest := []any{&seq, &bytes, &line}[:len(cols)]
		if err := rows.Scan(dest...); err != nil {
			return nil, nil, fmt.Errorf("store: retain: %w", err)
		}
		seqs, lines, got = append(seqs, seq), append(lines, line), got+bytes
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("store: retain: %w", err)
	}
	return seqs, lines, nil
}

func (r *retention) delete(ctx context.Context, seqs []int64) (int64, error) {
	start := time.Now()
	tx, err := r.s.w.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: retain: %w", err)
	}
	defer tx.Rollback()
	del, err := tx.PrepareContext(ctx, `DELETE FROM events WHERE seq = ? RETURNING log_id, bytes`)
	if err != nil {
		return 0, fmt.Errorf("store: retain: %w", err)
	}
	fts, err := tx.PrepareContext(ctx, `DELETE FROM events_fts WHERE rowid = ?`)
	if err != nil {
		return 0, fmt.Errorf("store: retain: %w", err)
	}
	type tally struct{ n, bytes int64 }
	byLog := map[int64]*tally{}
	var freed int64
	for _, seq := range seqs {
		var id, b int64
		if err := del.QueryRowContext(ctx, seq).Scan(&id, &b); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return 0, fmt.Errorf("store: retain: %w", err)
		}
		if _, err := fts.ExecContext(ctx, seq); err != nil {
			return 0, fmt.Errorf("store: retain: %w", err)
		}
		t := byLog[id]
		if t == nil {
			t = &tally{}
			byLog[id] = t
		}
		t.n++
		t.bytes += b
		freed += b
	}
	for id, t := range byLog {
		if _, err := tx.ExecContext(ctx, `UPDATE logs SET bytes = max(coalesce(bytes, 0) - ?, 0) WHERE log_id = ?`, t.bytes, id); err != nil {
			return 0, fmt.Errorf("store: retain: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: retain: %w", err)
	}
	held := time.Since(start)
	r.rep.Chunks++
	r.rep.MaxRows = max(r.rep.MaxRows, len(seqs))
	r.rep.MaxLock = max(r.rep.MaxLock, held)
	for id, t := range byLog {
		r.rep.Deleted[r.names[id]] += t.n
	}
	return freed, nil
}

func (r *retention) pruneRollups(ctx context.Context, logs []logPolicy, now time.Time) error {
	var longest time.Duration
	for _, l := range logs {
		if l.MaxAge <= 0 {
			return nil
		}
		longest = max(longest, l.MaxAge)
	}
	if longest == 0 {
		return nil
	}
	cutoff := now.Add(-longest).UnixNano() / int64(time.Minute)
	for _, q := range []struct {
		table, key string
		cutoff     int64
	}{
		{"rollup", "minute, log_id, level", cutoff},
		{"rollup_hour", "hour, log_id, level", cutoff / 60},
		{"rollup_id", "hour, provider_id, event_id", cutoff / 60},
	} {
		col, _, _ := strings.Cut(q.key, ",")
		for {
			res, err := r.s.w.ExecContext(ctx, `DELETE FROM `+q.table+` WHERE (`+q.key+`) IN
				(SELECT `+q.key+` FROM `+q.table+` WHERE `+col+` < ? LIMIT `+strconv.Itoa(chunkRows)+`)`, q.cutoff)
			if err != nil {
				return fmt.Errorf("store: retain: rollups: %w", err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				break
			}
		}
	}
	return nil
}

func (s *Store) compact(ctx context.Context) error {
	for last := int64(-1); ; {
		var free int64
		if err := s.w.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
			return fmt.Errorf("store: vacuum: %w", err)
		}
		if free == 0 || free == last {
			break
		}
		last = free
		if _, err := s.w.ExecContext(ctx, `PRAGMA incremental_vacuum(`+strconv.Itoa(vacuumPages)+`)`); err != nil {
			return fmt.Errorf("store: vacuum: %w", err)
		}
	}
	_, err := s.Checkpoint(ctx)
	return err
}

func (s *Store) Checkpoint(ctx context.Context) (busy bool, err error) {
	var b, log, done int64
	if err := s.w.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&b, &log, &done); err != nil {
		return false, fmt.Errorf("store: checkpoint: %w", err)
	}
	return b != 0, nil
}

func (s *Store) Size(ctx context.Context) (db, wal int64, err error) {
	path, err := s.file(ctx)
	if err != nil {
		return 0, 0, err
	}
	if db, err = fileSize(path); err != nil {
		return 0, 0, fmt.Errorf("store: size: %w", err)
	}
	if wal, err = fileSize(path + "-wal"); errors.Is(err, os.ErrNotExist) {
		return db, 0, nil
	} else if err != nil {
		return 0, 0, fmt.Errorf("store: size: %w", err)
	}
	return db, wal, nil
}

func (s *Store) file(ctx context.Context) (string, error) {
	var path string
	if err := s.r.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return "", fmt.Errorf("store: database path: %w", err)
	}
	return path, nil
}

var archiveSelect = `SELECT e.seq, e.bytes, json_object('seq', e.seq, 'time_ns', e.time_ns,
  'log', l.name, 'provider', p.name, 'event_id', e.event_id, 'version', e.version,
  'level', e.level, 'channel', e.channel, 'task', t.name, 'opcode', o.name, 'keywords', e.keywords,
  'msg', e.msg, 'data', e.data, 'dtypes', e.dtypes,
  'trace_id', ` + hexID("e.trace_id") + `, 'activity_id', ` + hexID("e.activity_id") + `, 'related_id', ` + hexID("e.related_id") + `,
  'session_id', e.session_id, 'approval_id', e.approval_id, 'tool_call_id', e.tool_call_id,
  'actor', e.actor, 'surface', e.surface,
  'pid', e.pid, 'role', r.name, 'boot_id', ` + hexID("e.boot_id") + `, 'host', h.name, 'proc_version', v.name,
  'bytes', e.bytes, 'rec', e.rec, 'salt', ` + hexID("e.salt") + `, 'data_hash', ` + hexID("e.data_hash") + `, 'hash', ` + hexID("e.hash") + `)
FROM events e
JOIN names l ON l.id = e.log_id
JOIN names p ON p.id = e.provider_id
LEFT JOIN names t ON t.id = e.task_id
LEFT JOIN names o ON o.id = e.opcode
LEFT JOIN names r ON r.id = e.role
LEFT JOIN names h ON h.id = e.host
LEFT JOIN names v ON v.id = e.proc_version`

func hexID(col string) string {
	return "CASE typeof(" + col + ") WHEN 'blob' THEN lower(hex(" + col + ")) ELSE " + col + " END"
}

func (r *retention) archive(log string, seqs []int64, lines [][]byte) error {
	first, last := seqs[0], seqs[len(seqs)-1]
	if log == SecurityLog {
		var a, z line
		if err := errors.Join(json.Unmarshal(lines[0], &a), json.Unmarshal(lines[len(lines)-1], &z)); err != nil {
			return fmt.Errorf("store: archive: %w", err)
		}
		first, last = a.rec(), z.rec()
		closing, _ := json.Marshal(Head{Rec: last, Hash: z.Hash})
		lines = append(lines[:len(lines):len(lines)], closing)
	}
	name := fmt.Sprintf("%s-%d-%d.ndjson.gz", log, first, last)
	if err := writeArchive(filepath.Join(r.archiveDir, name), lines); err != nil {
		return fmt.Errorf("store: archive: %w", err)
	}
	r.rep.Archived = append(r.rep.Archived, name)
	return nil
}

func writeArchive(path string, lines [][]byte) error {
	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".archive-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	z := gzip.NewWriter(f)
	for _, line := range lines {
		if _, err = z.Write(append(line, '\n')); err != nil {
			break
		}
	}
	err = errors.Join(err, z.Close(), f.Sync(), f.Close())
	if err == nil {
		err = fsperm.RestrictFile(f.Name())
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}
