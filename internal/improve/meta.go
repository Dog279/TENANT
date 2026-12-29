package improve

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"

	"tenant/internal/fsperm"

	_ "modernc.org/sqlite"
)

const metaSchema = `
CREATE TABLE IF NOT EXISTS tenant_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);`

type Meta struct {
	db *sql.DB
}

func OpenMeta(path string) (*Meta, error) { return openMeta(path, true) }

func OpenMetaExisting(path string) (*Meta, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return openMeta(path, false)
}

func openMeta(path string, prepare bool) (*Meta, error) {
	dsn := path
	if path != ":memory:" {
		if prepare {
			if err := fsperm.PrepareFile(path); err != nil {
				return nil, fmt.Errorf("improve: prepare private meta database: %w", err)
			}
		}
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", fsperm.SQLiteURIPath(path))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("improve: open meta: %w", err)
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	if _, err := db.ExecContext(context.Background(), metaSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("improve: init meta schema: %w", err)
	}
	return &Meta{db: db}, nil
}

func (m *Meta) Close() error {
	if m.db == nil {
		return nil
	}
	err := m.db.Close()
	m.db = nil
	return err
}

func (m *Meta) Get(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := m.db.QueryRowContext(ctx, `SELECT value FROM tenant_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("improve: meta get %q: %w", key, err)
	}
	return v, true, nil
}

func (m *Meta) Set(ctx context.Context, key, value string) error {
	_, err := m.db.ExecContext(ctx, `
        INSERT INTO tenant_meta (key, value, updated_at)
        VALUES (?, ?, unixepoch())
        ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
    `, key, value)
	if err != nil {
		return fmt.Errorf("improve: meta set %q: %w", key, err)
	}
	return nil
}

func (m *Meta) GetInt64(ctx context.Context, key string) (int64, bool, error) {
	s, ok, err := m.Get(ctx, key)
	if err != nil || !ok {
		return 0, ok, err
	}
	var n int64
	if _, err := fmt.Sscan(s, &n); err != nil {
		return 0, true, fmt.Errorf("improve: meta %q not an int64 (%q): %w", key, s, err)
	}
	return n, true, nil
}

func (m *Meta) SetInt64(ctx context.Context, key string, n int64) error {
	return m.Set(ctx, key, fmt.Sprintf("%d", n))
}
