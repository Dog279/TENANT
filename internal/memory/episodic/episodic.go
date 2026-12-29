package episodic

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"time"

	"tenant/internal/fsperm"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const (
	VisibilityPrivate = "private"
	VisibilityShared  = "shared"
	VisibilityPublic  = "public"
)

const (
	OutcomeSuccess = "success"
	OutcomeError   = "error"
	OutcomeUnknown = "unknown"
)

type Episode struct {
	ID           int64
	AgentID      string
	Visibility   string
	SessionID    string
	SourceRunID  string
	Timestamp    time.Time
	Prompt       string
	Response     string
	ToolCalls    []ToolCallRef
	Outcome      string
	UserFeedback string
	Tags         []string
	EmbedderID   string
	Embedding    []float32
	Tombstoned   bool
}

type ToolCallRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

var ErrNotFound = errors.New("episodic: episode not found")

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) { return open(path, true) }

func OpenExisting(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return open(path, false)
}

func open(path string, prepare bool) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if prepare {
			if err := fsperm.PrepareFile(path); err != nil {
				return nil, fmt.Errorf("episodic: prepare private database: %w", err)
			}
		}
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", fsperm.SQLiteURIPath(path))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("episodic: open: %w", err)
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	return OpenDB(db)
}

func OpenDB(db *sql.DB) (*Store, error) {
	if _, err := db.ExecContext(context.Background(), schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("episodic: init schema: %w", err)
	}
	if err := ensureColumn(db, "episodes", "source_run_id", "TEXT"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("episodic: migrate source_run_id: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_episodes_source_run ON episodes(source_run_id)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("episodic: index source_run_id: %w", err)
	}
	return &Store{db: db}, nil
}

func ensureColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + definition)
	return err
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) DB() *sql.DB { return s.db }
