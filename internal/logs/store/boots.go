package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type Boot struct {
	ID                  string
	PID                 int
	Role, Version, Host string
	Started, Heartbeat  time.Time
}

func (s *Store) BeginBoot(ctx context.Context, b Boot) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: boot: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO names (kind, name) VALUES ('role', ?)`, b.Role); err != nil {
		return fmt.Errorf("store: boot: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO boots (boot_id, pid, role, version, host, started_ns, heartbeat_ns)
		VALUES (?, ?, (SELECT id FROM names WHERE kind = 'role' AND name = ?), ?, ?, ?, ?)`,
		idBytes(b.ID), b.PID, b.Role, b.Version, b.Host, b.Started.UnixNano(), b.Started.UnixNano()); err != nil {
		return fmt.Errorf("store: boot: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: boot: %w", err)
	}
	return nil
}

func (s *Store) Heartbeat(ctx context.Context, id string, at time.Time) error {
	if _, err := s.w.ExecContext(ctx, `UPDATE boots SET heartbeat_ns = ? WHERE boot_id = ?`, at.UnixNano(), idBytes(id)); err != nil {
		return fmt.Errorf("store: heartbeat: %w", err)
	}
	return nil
}

func (s *Store) EndBoot(ctx context.Context, id string, at time.Time) error {
	if _, err := s.w.ExecContext(ctx, `UPDATE boots SET stopped_ns = ?, heartbeat_ns = ?, clean = 1 WHERE boot_id = ?`,
		at.UnixNano(), at.UnixNano(), idBytes(id)); err != nil {
		return fmt.Errorf("store: boot: %w", err)
	}
	return nil
}

func (s *Store) Unfinished(ctx context.Context, self string) ([]Boot, error) {
	rows, err := s.r.QueryContext(ctx, bootSelect+`
		WHERE coalesce(b.clean, 0) = 0 AND coalesce(b.reported, 0) = 0 AND b.boot_id != ?`, idBytes(self))
	if err != nil {
		return nil, fmt.Errorf("store: boots: %w", err)
	}
	defer rows.Close()
	var out []Boot
	for rows.Next() {
		b, err := scanBoot(rows)
		if err != nil {
			return nil, fmt.Errorf("store: boots: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

const bootSelect = `SELECT b.boot_id, coalesce(b.pid, 0), coalesce(r.name, ''), coalesce(b.version, ''),
	coalesce(b.host, ''), coalesce(b.started_ns, 0), coalesce(b.heartbeat_ns, 0)
	FROM boots b LEFT JOIN names r ON r.id = b.role`

func scanBoot(sc scanner) (Boot, error) {
	var b Boot
	var id any
	var started, beat int64
	if err := sc.Scan(&id, &b.PID, &b.Role, &b.Version, &b.Host, &started, &beat); err != nil {
		return b, err
	}
	b.ID, b.Started, b.Heartbeat = idText(id), time.Unix(0, started).UTC(), time.Unix(0, beat).UTC()
	return b, nil
}

func (s *Store) MarkReported(ctx context.Context, id string) (bool, error) {
	res, err := s.w.ExecContext(ctx, `UPDATE boots SET reported = 1
		WHERE boot_id = ? AND coalesce(clean, 0) = 0 AND coalesce(reported, 0) = 0`, idBytes(id))
	if err != nil {
		return false, fmt.Errorf("store: boots: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) LastEvent(ctx context.Context, id string, since time.Time) (time.Time, error) {
	var last sql.NullInt64
	if err := s.r.QueryRowContext(ctx, `SELECT max(time_ns) FROM events WHERE time_ns >= ? AND boot_id = ?`,
		since.UnixNano(), idValue(id)).Scan(&last); err != nil {
		return since, fmt.Errorf("store: boots: %w", err)
	}
	if !last.Valid {
		return since, nil
	}
	return time.Unix(0, last.Int64).UTC(), nil
}
