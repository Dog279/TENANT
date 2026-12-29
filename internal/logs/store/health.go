package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
)

var ErrCorrupt = errors.New("store: logbook.db is corrupt")

var ErrIndex = errors.New("only its search index is damaged; tenant doctor --fix rebuilds it")

const rebuildKey = "fts.rebuild"

func corrupt(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		if c := se.Code() & 0xff; c == sqlite3.SQLITE_CORRUPT || c == sqlite3.SQLITE_NOTADB {
			return fmt.Errorf("%w: %w", ErrCorrupt, err)
		}
	}
	return err
}

func lockFile(path string) string { return strings.TrimSuffix(path, ".db") + ".lock" }

func SchemaVersion() int { return len(migrations) }

func Quarantine(path string) (string, error) {
	lock, err := datalock.ExclusiveFile(lockFile(path))
	if err != nil {
		return "", fmt.Errorf("store: quarantine: %w", err)
	}
	defer lock.Release()
	to := path + ".corrupt-" + time.Now().UTC().Format("20060102-150405")
	var moved []string
	for _, side := range []string{"", "-wal", "-shm", "-journal"} {
		err := os.Rename(path+side, to+side)
		switch {
		case err == nil:
			moved = append(moved, side)
		case side != "" && errors.Is(err, fs.ErrNotExist):
		default:
			for _, m := range slices.Backward(moved) {
				_ = os.Rename(to+m, path+m)
			}
			return "", fmt.Errorf("store: quarantine: %w", err)
		}
	}
	return to, nil
}

const (
	salvageSkip  = 500
	salvageTries = 1000
)

func Salvage(ctx context.Context, from string, to *Store) (n int, err error) {
	db, err := sql.Open("sqlite", "file:"+fsperm.SQLiteURIPath(from)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return 0, fmt.Errorf("store: salvage: %w", err)
	}
	defer db.Close()
	var errs []error
	for seq, tries := int64(0), 0; tries < salvageTries && ctx.Err() == nil; {
		evs, err := queryEvents(ctx, db, selectEvents+` WHERE e.seq > ? ORDER BY e.seq LIMIT ?`, seq, salvageSkip)
		if err != nil && len(evs) == 0 {
			errs = append(errs, fmt.Errorf("after seq %d: %w", seq, err))
			seq, tries = seq+salvageSkip, tries+1
			continue
		}
		if len(evs) == 0 {
			break
		}
		tries, seq = 0, int64(evs[len(evs)-1].Seq)
		for i := range evs {
			evs[i].Seq = 0
			evs[i].Keywords = append(slices.Clip(evs[i].Keywords), "recovered")
		}
		switch err := to.Commit(ctx, evs); {
		case errors.Is(err, ErrNoChainKey):
			if len(errs) == 0 || !errors.Is(errs[len(errs)-1], ErrNoChainKey) {
				errs = append(errs, err)
			}
		case err != nil:
			return n, fmt.Errorf("store: salvage: %w", err)
		}
		for _, e := range evs {
			if e.Seq != 0 {
				n++
			}
		}
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return n, fmt.Errorf("store: salvage: %w", errors.Join(errs...))
	}
	return n, nil
}

func (s *Store) quickCheck(ctx context.Context) ([]string, error) {
	tx, err := s.r.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: check: %w", corrupt(err))
	}
	defer tx.Rollback()
	var refreshed int64
	_ = tx.QueryRowContext(ctx, `SELECT rowid FROM events_fts WHERE events_fts MATCH 'refresh' LIMIT 1`).Scan(&refreshed)
	rows, err := tx.QueryContext(ctx, `PRAGMA quick_check(10)`)
	if err != nil {
		return nil, fmt.Errorf("store: check: %w", corrupt(err))
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, fmt.Errorf("store: check: %w", err)
		}
		if line != "ok" {
			found = append(found, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: check: %w", corrupt(err))
	}
	return found, nil
}

func indexOnly(found []string) bool {
	return !slices.ContainsFunc(found, func(l string) bool { return !strings.Contains(l, "events_fts") })
}

func (s *Store) Check(ctx context.Context) error {
	found, err := s.quickCheck(ctx)
	if err != nil {
		return err
	}
	switch {
	case len(found) > 0 && indexOnly(found):
		return fmt.Errorf("%w: %w: %s", ErrCorrupt, ErrIndex, strings.Join(found, "; "))
	case len(found) > 0:
		return fmt.Errorf("%w: %s", ErrCorrupt, strings.Join(found, "; "))
	}
	mark, err := s.Meta(ctx, rebuildKey)
	if err != nil {
		return fmt.Errorf("store: check: %w", corrupt(err))
	}
	if began, _, _ := strings.Cut(mark, " "); began != "" {
		return fmt.Errorf("%w: %w: a rebuild that began %s is running or did not finish", ErrCorrupt, ErrIndex, began[:min(len(began), 35)])
	}
	return nil
}

type Lost struct{ Dropped, Suppressed int64 }

func (s *Store) AddLost(ctx context.Context, lost map[string]Lost) error {
	if len(lost) == 0 {
		return nil
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: counters: %w", err)
	}
	defer tx.Rollback()
	for log, l := range lost {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO names (kind, name) VALUES ('log', ?)`, log); err != nil {
			return fmt.Errorf("store: counters: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO logs (log_id, dropped, suppressed)
			VALUES ((SELECT id FROM names WHERE kind = 'log' AND name = ?), ?, ?)
			ON CONFLICT (log_id) DO UPDATE SET dropped = coalesce(dropped, 0) + excluded.dropped,
			suppressed = coalesce(suppressed, 0) + excluded.suppressed`, log, l.Dropped, l.Suppressed); err != nil {
			return fmt.Errorf("store: counters: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: counters: %w", err)
	}
	return nil
}

func (s *Store) Fill(ctx context.Context, b Budget) (map[string]float64, error) {
	logs, err := s.logPolicies(ctx, b)
	if err != nil {
		return nil, err
	}
	db, wal, err := s.Size(ctx)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, l := range logs {
		total += l.bytes
	}
	out := map[string]float64{}
	if total <= 0 {
		return out, nil
	}
	for _, l := range logs {
		if l.MaxBytes > 0 {
			out[l.name] = float64(l.bytes) / float64(total) * float64(db+wal) / float64(l.MaxBytes)
		}
	}
	return out, nil
}
