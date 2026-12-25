package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/fsperm"
)

const reindexRows = 5_000

type Reindexed struct {
	Copy   string
	Events int64
}

var errTakenOver = errors.New("store: reindex: another rebuild started, so this one stopped")

func (s *Store) Reindex(ctx context.Context) (Reindexed, error) {
	path, err := s.file(ctx)
	if err != nil {
		return Reindexed{}, err
	}
	if kept := s.keptCopy(ctx, path); kept != "" {
		return s.rebuild(ctx, kept, false)
	}
	return s.reindexTo(ctx, path+".corrupt-"+time.Now().UTC().Format("20060102-150405")+"-index")
}

func (s *Store) reindexTo(ctx context.Context, to string) (Reindexed, error) {
	if err := s.copyTo(ctx, to); err != nil {
		return Reindexed{}, err
	}
	return s.rebuild(ctx, to, true)
}

func (s *Store) keptCopy(ctx context.Context, path string) string {
	mark, err := s.Meta(ctx, rebuildKey)
	if err != nil {
		return ""
	}
	_, name, _ := strings.Cut(mark, " ")
	if name != filepath.Base(name) || !strings.HasPrefix(name, filepath.Base(path)+".corrupt-") || !strings.HasSuffix(name, "-index") {
		return ""
	}
	kept := filepath.Join(filepath.Dir(path), name)
	if fi, err := os.Lstat(kept); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	if found, err := s.quickCheck(ctx); err != nil || len(found) > 0 {
		return ""
	}
	return kept
}

func (s *Store) rebuild(ctx context.Context, kept string, made bool) (Reindexed, error) {
	res := Reindexed{Copy: kept}
	mark := time.Now().UTC().Format(time.RFC3339Nano) + " " + filepath.Base(kept)
	hi, err := s.emptyIndex(ctx, mark)
	if err != nil {
		if made && s.dropCopy(ctx, kept, mark) {
			res.Copy = ""
		}
		return res, err
	}
	for cur := int64(0); cur < hi; {
		next, n, err := s.indexRows(ctx, mark, cur, hi, reindexRows)
		if err != nil {
			return res, err
		}
		if next <= cur {
			break
		}
		cur, res.Events = next, res.Events+n
	}
	return res, s.finish(ctx, mark)
}

func (s *Store) dropCopy(ctx context.Context, made, mark string) bool {
	now, err := s.Meta(context.WithoutCancel(ctx), rebuildKey)
	return err == nil && now != mark && os.Remove(made) == nil
}

func (s *Store) copyTo(ctx context.Context, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("store: reindex: %s is already there; try again in a second", filepath.Base(to))
	}
	err := fsperm.PrepareFile(to)
	if err == nil {
		_, err = s.w.ExecContext(ctx, `VACUUM INTO ?`, to)
	}
	if err != nil {
		_ = os.Remove(to)
		return fmt.Errorf("store: reindex: the copy was not made, so the index was not touched: %w", corrupt(err))
	}
	return nil
}

func (s *Store) emptyIndex(ctx context.Context, mark string) (hi int64, err error) {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: reindex: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO events_fts (events_fts) VALUES ('delete-all')`); err != nil {
		return 0, fmt.Errorf("store: reindex: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`, rebuildKey, mark); err != nil {
		return 0, fmt.Errorf("store: reindex: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&hi); err != nil {
		return 0, fmt.Errorf("store: reindex: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: reindex: %w", err)
	}
	return hi, nil
}

func (s *Store) indexRows(ctx context.Context, mark string, after, hi int64, rows int) (next, n int64, err error) {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	defer tx.Rollback()
	var now string
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, rebuildKey).Scan(&now)
	if errors.Is(err, sql.ErrNoRows) || err == nil && now != mark {
		return after, 0, errTakenOver
	}
	if err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	var last sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM (SELECT seq FROM events WHERE seq > ? AND seq <= ? ORDER BY seq LIMIT ?)`,
		after, hi, rows).Scan(&last); err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	if !last.Valid {
		return after, 0, nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO events_fts (rowid, msg) SELECT seq, msg FROM events WHERE seq > ? AND seq <= ? AND msg != ?`,
		after, last.Int64, Tombstone)
	if err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	if n, err = res.RowsAffected(); err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return after, 0, fmt.Errorf("store: reindex: %w", err)
	}
	return last.Int64, n, nil
}

func (s *Store) finish(ctx context.Context, mark string) error {
	res, err := s.w.ExecContext(ctx, `DELETE FROM meta WHERE key = ? AND value = ?`, rebuildKey, mark)
	if err != nil {
		return fmt.Errorf("store: reindex: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: reindex: %w", err)
	}
	if n == 0 {
		return errTakenOver
	}
	return nil
}
