package semantic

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

//go:embed signals_schema.sql
var signalsSchemaSQL string

//go:embed provenance_schema.sql
var provenanceSchemaSQL string

const (
	VisibilityPrivate = "private"
	VisibilityShared  = "shared"
	VisibilityPublic  = "public"
)

type Fact struct {
	ID             int64
	AgentID        string
	Visibility     string
	Fact           string
	SourceEpisodes []int64
	SourceRunIDs   []string
	Confidence     float64
	FirstSeen      time.Time
	LastConfirmed  time.Time
	SupersededBy   int64
	EmbedderID     string
	Embedding      []float32
	Tombstoned     bool
	OriginJob      string
	OriginModel    string
}

const (
	decayGrace      = 30 * 24 * time.Hour
	baseFullDecay   = 365 * 24 * time.Hour
	decayHorizonK   = 4.0
	minDecayStretch = 0.25
)

func (f *Fact) EffectiveConfidence(now time.Time) float64 {
	return f.effectiveConfidenceWithHorizon(now, baseFullDecay)
}

func (f *Fact) effectiveConfidenceWithHorizon(now time.Time, fullDecay time.Duration) float64 {
	if fullDecay <= decayGrace {
		fullDecay = decayGrace + time.Hour
	}
	age := now.Sub(f.LastConfirmed)
	switch {
	case age < decayGrace:
		return f.Confidence
	case age >= fullDecay:
		return 0
	default:
		decayRange := fullDecay - decayGrace
		decayProgress := float64(age-decayGrace) / float64(decayRange)
		return f.Confidence * (1.0 - decayProgress)
	}
}

func scaledFullDecay(importance float64) time.Duration {
	stretch := 1 + decayHorizonK*(importance-DefaultImportance)
	if stretch < minDecayStretch {
		stretch = minDecayStretch
	}
	return time.Duration(float64(baseFullDecay) * stretch)
}

func (f *Fact) EffectiveConfidenceWithSignals(now time.Time, sig Signals) float64 {
	if sig.Pinned {
		return f.Confidence
	}
	return f.effectiveConfidenceWithHorizon(now, scaledFullDecay(sig.Importance))
}

var ErrNotFound = errors.New("semantic: fact not found")

type Store struct {
	db    *sql.DB
	quiet bool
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
				return nil, fmt.Errorf("semantic: prepare private database: %w", err)
			}
		}
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", fsperm.SQLiteURIPath(path))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("semantic: open: %w", err)
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("semantic: enable foreign_keys: %w", err)
		}
	}
	st, err := OpenDB(db)
	if err != nil {
		return nil, err
	}
	st.quiet = path == ":memory:"
	return st, nil
}

func OpenDB(db *sql.DB) (*Store, error) {
	if _, err := db.ExecContext(context.Background(), schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("semantic: init schema: %w", err)
	}
	if err := ensureFactColumn(db, "source_run_ids", "TEXT"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("semantic: migrate source_run_ids: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), signalsSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("semantic: init signals schema: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), provenanceSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("semantic: init provenance schema: %w", err)
	}
	return &Store{db: db, quiet: true}, nil
}

func ensureFactColumn(db *sql.DB, column, definition string) error {
	rows, err := db.Query(`PRAGMA table_info(facts)`)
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
	_, err = db.Exec(`ALTER TABLE facts ADD COLUMN ` + column + ` ` + definition)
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
