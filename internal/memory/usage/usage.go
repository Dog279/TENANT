package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"tenant/internal/fsperm"

	_ "modernc.org/sqlite"
)

const schema = `CREATE TABLE IF NOT EXISTS token_usage (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	ts         TEXT    NOT NULL,
	agent_id   TEXT    NOT NULL,
	model      TEXT    NOT NULL,
	tokens_in  INTEGER NOT NULL,
	tokens_out INTEGER NOT NULL
);`

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if err := fsperm.PrepareFile(path); err != nil {
			return nil, fmt.Errorf("usage: prepare private database: %w", err)
		}
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", fsperm.SQLiteURIPath(path))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("usage: open: %w", err)
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("usage: init schema: %w", err)
	}
	var n int
	err = db.QueryRow(`SELECT count(*) FROM pragma_table_info('token_usage') WHERE name = 'trace_id'`).Scan(&n)
	if err == nil && n == 0 {
		_, err = db.Exec(`ALTER TABLE token_usage ADD COLUMN trace_id TEXT`)
	}
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("usage: migrate trace_id: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Record(ctx context.Context, agentID, model string, in, out int, traceID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO token_usage (ts, agent_id, model, tokens_in, tokens_out, trace_id) VALUES (?, ?, ?, ?, ?, ?)`,
		time.Now().UTC().Format(time.RFC3339), agentID, model, in, out, traceID)
	if err != nil {
		return fmt.Errorf("usage: record: %w", err)
	}
	return nil
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}
