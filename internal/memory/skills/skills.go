package skills

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/memory/cosine"

	_ "modernc.org/sqlite"
)

const (
	StatusLive       = "live"
	StatusProposed   = "proposed"
	StatusTombstoned = "tombstoned"
)

type Skill struct {
	ID           int64
	AgentID      string
	Name         string
	Description  string
	Recipe       string
	Status       string
	Enabled      bool
	SuccessCount int
	EmbedderID   string
	Embedding    []float32
	SourceRunIDs []string
	CreatedAt    time.Time

	Trust         string
	Origin        string
	Version       string
	RequiresTools []string
	Package       *PackageInfo
}

const schema = `
CREATE TABLE IF NOT EXISTS skills (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id      TEXT NOT NULL,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL,
    recipe        TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'live',
    enabled       INTEGER NOT NULL DEFAULT 1,
    success_count INTEGER NOT NULL DEFAULT 0,
    embedder_id   TEXT,
    embedding     TEXT,
    embedding_blob BLOB,
    source_run_ids TEXT,
    created_at    INTEGER NOT NULL,
    trust         TEXT NOT NULL DEFAULT 'trusted',
    origin        TEXT NOT NULL DEFAULT '',
    version       TEXT NOT NULL DEFAULT '',
    requires_tools TEXT,
    package       TEXT
);
CREATE INDEX IF NOT EXISTS idx_skills_agent ON skills(agent_id, status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_skills_name ON skills(agent_id, name);

-- skill_history: append-only audit log of skill mutations. Each Upsert
-- on a PRE-EXISTING skill snapshots the prior row's (description,
-- recipe, status) into here BEFORE overwriting — so /skills history,
-- /skills diff, and /skills revert can answer "what did this look like
-- before the last change?". A fresh skill (first insert) has no
-- history entry; the current row IS the v1.
--
-- prior_* fields are the OLD values (the ones that were just replaced).
-- change_source tags what kind of change made it: "operator" (manual
-- /skills add or skill_save tool call), "induction" (background job
-- proposed it), "revert" (operator restored a prior version), "seed"
-- (bulk install of a starter bundle). Surfaces "who did this" in
-- /skills history without us needing a separate audit log.
CREATE TABLE IF NOT EXISTS skill_history (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    skill_id           INTEGER NOT NULL,
    agent_id           TEXT NOT NULL,
    name               TEXT NOT NULL,
    version            INTEGER NOT NULL,
    prior_description  TEXT NOT NULL,
    prior_recipe       TEXT NOT NULL,
    prior_status       TEXT NOT NULL,
    change_source      TEXT NOT NULL DEFAULT 'operator',
    changed_at         INTEGER NOT NULL,
    prior_trust        TEXT NOT NULL DEFAULT '',
    prior_requires_tools TEXT
);
CREATE INDEX IF NOT EXISTS idx_skill_history_skill ON skill_history(skill_id, version DESC);
CREATE INDEX IF NOT EXISTS idx_skill_history_lookup ON skill_history(agent_id, name, version DESC);`

type Store struct{ db *sql.DB }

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
				return nil, fmt.Errorf("skills: prepare private database: %w", err)
			}
		}
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", fsperm.SQLiteURIPath(path))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("skills: open: %w", err)
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("skills: schema: %w", err)
	}
	if err := ensureSkillColumn(db, "source_run_ids", "TEXT"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("skills: migrate source_run_ids: %w", err)
	}
	for _, col := range []struct{ table, name, def string }{
		{"skills", "trust", "TEXT NOT NULL DEFAULT 'trusted'"},
		{"skills", "origin", "TEXT NOT NULL DEFAULT ''"},
		{"skills", "version", "TEXT NOT NULL DEFAULT ''"},
		{"skills", "requires_tools", "TEXT"},
		{"skills", "package", "TEXT"},
		{"skill_history", "prior_trust", "TEXT NOT NULL DEFAULT ''"},
		{"skill_history", "prior_requires_tools", "TEXT"},
	} {
		if err := ensureColumn(db, col.table, col.name, col.def); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("skills: migrate %s.%s: %w", col.table, col.name, err)
		}
	}
	if err := ensureSkillColumn(db, "embedding_blob", "BLOB"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("skills: migrate embedding_blob: %w", err)
	}
	return &Store{db: db}, nil
}

func ensureSkillColumn(db *sql.DB, column, definition string) error {
	return ensureColumn(db, "skills", column, definition)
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

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) Upsert(ctx context.Context, sk *Skill) (int64, error) {
	return s.UpsertWithSource(ctx, sk, "operator")
}

func (s *Store) UpsertWithSource(ctx context.Context, sk *Skill, changeSource string) (int64, error) {
	if strings.TrimSpace(sk.Name) == "" || strings.TrimSpace(sk.Description) == "" {
		return 0, fmt.Errorf("skills: name and description required")
	}
	if sk.Status == "" {
		sk.Status = StatusLive
	}
	if sk.CreatedAt.IsZero() {
		sk.CreatedAt = time.Now().UTC()
	}
	if strings.TrimSpace(changeSource) == "" {
		changeSource = "operator"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("skills: begin tx: %w", err)
	}
	defer tx.Rollback()

	var (
		priorID    int64
		priorDesc  string
		priorRcp   string
		priorStat  string
		priorTrust string
		priorReqs  sql.NullString
	)
	trust := sk.Trust
	row := tx.QueryRowContext(ctx,
		`SELECT id, description, recipe, status, trust, requires_tools FROM skills WHERE agent_id=? AND name=?`,
		sk.AgentID, sk.Name)
	if scanErr := row.Scan(&priorID, &priorDesc, &priorRcp, &priorStat, &priorTrust, &priorReqs); scanErr == nil {
		if trust == "" {
			trust = priorTrust
			if sk.RequiresTools != nil && widens(decodeTools(priorReqs), sk.RequiresTools) {
				trust = TrustUntrusted
			}
		}
		var nextVersion int
		_ = tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(version), 0) + 1 FROM skill_history WHERE skill_id=?`,
			priorID).Scan(&nextVersion)
		if _, herr := tx.ExecContext(ctx, `
            INSERT INTO skill_history
                (skill_id, agent_id, name, version, prior_description, prior_recipe, prior_status, change_source, changed_at, prior_trust, prior_requires_tools)
            VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			priorID, sk.AgentID, sk.Name, nextVersion, priorDesc, priorRcp, priorStat, changeSource, time.Now().UTC().Unix(), priorTrust, priorReqs); herr != nil {
			return 0, fmt.Errorf("skills: history snapshot: %w", herr)
		}
	} else if trust == "" {
		trust = TrustTrusted
	}
	if trust != TrustTrusted && trust != TrustUntrusted {
		return 0, fmt.Errorf("skills: unknown trust %q", trust)
	}

	emb, _ := json.Marshal(sk.Embedding)
	sourceRuns, _ := json.Marshal(sk.SourceRunIDs)
	requires, _ := json.Marshal(sk.RequiresTools)
	pkg, _ := json.Marshal(sk.Package)
	res, err := tx.ExecContext(ctx, `
        INSERT INTO skills (agent_id,name,description,recipe,status,enabled,success_count,embedder_id,embedding,embedding_blob,source_run_ids,created_at,trust,origin,version,requires_tools,package)
        VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
        ON CONFLICT(agent_id,name) DO UPDATE SET
            description=excluded.description, recipe=excluded.recipe, status=excluded.status,
            embedder_id=excluded.embedder_id, embedding=excluded.embedding, embedding_blob=excluded.embedding_blob,
            source_run_ids=CASE WHEN excluded.source_run_ids='null' THEN skills.source_run_ids ELSE excluded.source_run_ids END,
            trust=excluded.trust,
            origin=CASE WHEN excluded.origin='' THEN skills.origin ELSE excluded.origin END,
            version=CASE WHEN excluded.version='' THEN skills.version ELSE excluded.version END,
            requires_tools=CASE WHEN excluded.requires_tools='null' THEN skills.requires_tools ELSE excluded.requires_tools END,
            package=CASE WHEN excluded.package='null' THEN skills.package ELSE excluded.package END`,
		sk.AgentID, sk.Name, sk.Description, sk.Recipe, sk.Status, boolToInt(sk.Enabled || sk.Status == StatusLive),
		sk.SuccessCount, sk.EmbedderID, string(emb), encodeEmbedding(sk.Embedding), string(sourceRuns), sk.CreatedAt.Unix(),
		trust, sk.Origin, sk.Version, string(requires), string(pkg))
	if err != nil {
		return 0, fmt.Errorf("skills: upsert: %w", err)
	}
	id, _ := res.LastInsertId()
	if id == 0 {
		_ = tx.QueryRowContext(ctx, `SELECT id FROM skills WHERE agent_id=? AND name=?`, sk.AgentID, sk.Name).Scan(&id)
	}
	if priorID == 0 && changeSource == "auto-accept" {
		if _, herr := tx.ExecContext(ctx, `
            INSERT INTO skill_history
                (skill_id, agent_id, name, version, prior_description, prior_recipe, prior_status, change_source, changed_at, prior_trust, prior_requires_tools)
            VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			id, sk.AgentID, sk.Name, 1, sk.Description, sk.Recipe, sk.Status, changeSource, time.Now().UTC().Unix(), trust, string(requires)); herr != nil {
			return 0, fmt.Errorf("skills: genesis history: %w", herr)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("skills: commit: %w", err)
	}
	sk.Trust = trust
	if changeSource != "trust" && changeSource != "distrust" {
		kv := []any{"skill", sk.Name, "skill_id", id, "source", changeSource, "status", sk.Status, "trust", trust}
		if len(sk.SourceRunIDs) > 0 {
			kv = append(kv, "source_runs", sk.SourceRunIDs)
		}
		Saved.Log(ctx, kv...)
	}
	if priorID != 0 && priorTrust != trust {
		TrustChanged.Log(ctx, "skill", sk.Name, "skill_id", id, "trust", trust, "prior", priorTrust, "source", changeSource)
	}
	return id, nil
}

func (s *Store) Get(ctx context.Context, id int64) (*Skill, error) {
	return scan(s.db.QueryRowContext(ctx, selectCols+` WHERE id=?`, id))
}

type ListFilter struct {
	AgentID         string
	Status          string
	IncludeDisabled bool
}

func (s *Store) List(ctx context.Context, f ListFilter) ([]*Skill, error) {
	q := selectCols + ` WHERE agent_id=?`
	args := []any{f.AgentID}
	if f.Status != "" {
		q += ` AND status=?`
		args = append(args, f.Status)
	} else {
		q += ` AND status!=?`
		args = append(args, StatusTombstoned)
	}
	if !f.IncludeDisabled {
		q += ` AND enabled=1`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Skill
	for rows.Next() {
		sk, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

func (s *Store) ListAll(ctx context.Context) ([]*Skill, error) {
	rows, err := s.db.QueryContext(ctx, selectCols+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Skill
	for rows.Next() {
		sk, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

func (s *Store) BloblessIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM skills WHERE embedding_blob IS NULL OR length(embedding_blob)=0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type Hit struct {
	Skill *Skill
	Score float64
}

type Query struct {
	AgentID   string
	Base      string
	Embedding []float32
	Keywords  []string
	K         int
	Available func(tool string) bool
}

func (s *Store) Search(ctx context.Context, q Query) ([]Hit, error) {
	if q.K <= 0 {
		q.K = 3
	}
	all, err := s.LiveOver(ctx, q.AgentID, q.Base)
	if err != nil {
		return nil, err
	}
	kw := strings.ToLower(strings.Join(q.Keywords, " "))
	hits := make([]Hit, 0, len(all))
	for _, sk := range all {
		if ok, _ := sk.Eligible(q.Available); !ok {
			continue
		}
		score := cosine.Similarity(q.Embedding, sk.Embedding)
		if kw != "" && (strings.Contains(strings.ToLower(sk.Name), kw) || strings.Contains(strings.ToLower(sk.Description), kw)) {
			score += 0.05
		}
		hits = append(hits, Hit{Skill: sk, Score: score})
	}
	for i := 0; i < len(hits) && i < q.K; i++ {
		max := i
		for j := i + 1; j < len(hits); j++ {
			if hits[j].Score > hits[max].Score {
				max = j
			}
		}
		hits[i], hits[max] = hits[max], hits[i]
	}
	if len(hits) > q.K {
		hits = hits[:q.K]
	}
	return hits, nil
}

func (s *Store) SetEnabled(ctx context.Context, id int64, on bool) error {
	source, state := "disable", "disabled"
	if on {
		source, state = "enable", "enabled"
	}
	name, err := s.change(ctx, id, source, `enabled=?`, boolToInt(on))
	if name != "" {
		Toggled.Log(ctx, "skill", name, "skill_id", id, "state", state)
	}
	return err
}

func (s *Store) SetEnabledByName(ctx context.Context, agentID, name string, on bool) (bool, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM skills WHERE agent_id=? AND name=?`, agentID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.SetEnabled(ctx, id, on)
}

func (s *Store) Accept(ctx context.Context, id int64) error {
	name, err := s.change(ctx, id, "accept", `status=?, enabled=1`, StatusLive)
	if name != "" {
		Accepted.Log(ctx, "skill", name, "skill_id", id)
	}
	return err
}

func (s *Store) Tombstone(ctx context.Context, id int64) error {
	name, err := s.change(ctx, id, "tombstone", `status=?, enabled=0`, StatusTombstoned)
	if name != "" {
		Tombstoned.Log(ctx, "skill", name, "skill_id", id)
	}
	return err
}

func (s *Store) change(ctx context.Context, id int64, changeSource, set string, args ...any) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("skills: begin tx: %w", err)
	}
	defer tx.Rollback()
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM skills WHERE id=?`, id).Scan(&name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
        INSERT INTO skill_history
            (skill_id, agent_id, name, version, prior_description, prior_recipe, prior_status, change_source, changed_at, prior_trust, prior_requires_tools)
        SELECT id, agent_id, name, (SELECT COALESCE(MAX(version), 0) + 1 FROM skill_history WHERE skill_id=?),
            description, recipe, status, ?, ?, trust, requires_tools
        FROM skills WHERE id=?`, id, changeSource, time.Now().UTC().Unix(), id); err != nil {
		return "", fmt.Errorf("skills: history snapshot: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE skills SET `+set+` WHERE id=?`, append(args, id)...); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("skills: commit: %w", err)
	}
	return name, nil
}

func (s *Store) IncSuccess(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE skills SET success_count=success_count+1 WHERE id=?`, id)
	return err
}

func (s *Store) Count(ctx context.Context, agentID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skills WHERE agent_id=? AND status=?`, agentID, StatusLive).Scan(&n)
	return n, err
}

func (s *Store) UpdateEmbedding(ctx context.Context, id int64, vec []float32, embedderID string) error {
	emb, _ := json.Marshal(vec)
	_, err := s.db.ExecContext(ctx,
		`UPDATE skills SET embedding_blob = ?, embedding = ?, embedder_id = ? WHERE id = ?`,
		encodeEmbedding(vec), string(emb), embedderID, id)
	return err
}

const selectCols = `SELECT id,agent_id,name,description,recipe,status,enabled,success_count,embedder_id,embedding,embedding_blob,source_run_ids,created_at,trust,origin,version,requires_tools,package FROM skills`

type rowScanner interface {
	Scan(dest ...any) error
}

func scan(row rowScanner) (*Skill, error) {
	var sk Skill
	var enabled, created int64
	var embJSON, embID, sourceRuns, requires, pkg sql.NullString
	var embBlob []byte
	if err := row.Scan(&sk.ID, &sk.AgentID, &sk.Name, &sk.Description, &sk.Recipe, &sk.Status,
		&enabled, &sk.SuccessCount, &embID, &embJSON, &embBlob, &sourceRuns, &created,
		&sk.Trust, &sk.Origin, &sk.Version, &requires, &pkg); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("skills: not found")
		}
		return nil, err
	}
	sk.Enabled = enabled != 0
	sk.EmbedderID = embID.String
	sk.CreatedAt = time.Unix(created, 0).UTC()
	if vec, derr := decodeEmbedding(embBlob); derr == nil && len(vec) > 0 {
		sk.Embedding = vec
	} else if embJSON.Valid && embJSON.String != "" {
		_ = json.Unmarshal([]byte(embJSON.String), &sk.Embedding)
	}
	if sourceRuns.Valid && sourceRuns.String != "" {
		_ = json.Unmarshal([]byte(sourceRuns.String), &sk.SourceRunIDs)
	}
	sk.RequiresTools = decodeTools(requires)
	if pkg.Valid && pkg.String != "" && pkg.String != "null" {
		var info PackageInfo
		if json.Unmarshal([]byte(pkg.String), &info) == nil {
			sk.Package = &info
		}
	}
	return &sk, nil
}

func encodeEmbedding(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	out := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(f))
	}
	return out
}

func decodeEmbedding(b []byte) ([]float32, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("skills: embedding BLOB length not multiple of 4")
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

type HistoryEntry struct {
	Version            int
	PriorDescription   string
	PriorRecipe        string
	PriorStatus        string
	ChangeSource       string
	ChangedAt          time.Time
	PriorTrust         string
	PriorRequiresTools []string
}

func (s *Store) History(ctx context.Context, agentID, name string) ([]HistoryEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT version, prior_description, prior_recipe, prior_status, change_source, changed_at, prior_trust, prior_requires_tools
        FROM skill_history
        WHERE agent_id=? AND name=?
        ORDER BY version DESC`, agentID, name)
	if err != nil {
		return nil, fmt.Errorf("skills: history query: %w", err)
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var (
			h    HistoryEntry
			ts   int64
			reqs sql.NullString
		)
		if err := rows.Scan(&h.Version, &h.PriorDescription, &h.PriorRecipe, &h.PriorStatus, &h.ChangeSource, &ts, &h.PriorTrust, &reqs); err != nil {
			return nil, fmt.Errorf("skills: history scan: %w", err)
		}
		h.ChangedAt = time.Unix(ts, 0).UTC()
		h.PriorRequiresTools = decodeTools(reqs)
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) GetHistoryEntry(ctx context.Context, agentID, name string, version int) (*HistoryEntry, error) {
	row := s.db.QueryRowContext(ctx, `
        SELECT version, prior_description, prior_recipe, prior_status, change_source, changed_at, prior_trust, prior_requires_tools
        FROM skill_history
        WHERE agent_id=? AND name=? AND version=?`, agentID, name, version)
	var (
		h    HistoryEntry
		ts   int64
		reqs sql.NullString
	)
	if err := row.Scan(&h.Version, &h.PriorDescription, &h.PriorRecipe, &h.PriorStatus, &h.ChangeSource, &ts, &h.PriorTrust, &reqs); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("skills: get history: %w", err)
	}
	h.ChangedAt = time.Unix(ts, 0).UTC()
	h.PriorRequiresTools = decodeTools(reqs)
	return &h, nil
}

func (s *Store) RevertTo(ctx context.Context, agentID, name string, version int) (*Skill, error) {
	entry, err := s.GetHistoryEntry(ctx, agentID, name, version)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, fmt.Errorf("skills: no history entry for %q version %d", name, version)
	}
	cur, err := s.GetByName(ctx, agentID, name)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, fmt.Errorf("skills: cannot revert %q — current row is missing", name)
	}
	cur.Description = entry.PriorDescription
	cur.Recipe = entry.PriorRecipe
	cur.Status = entry.PriorStatus
	if entry.PriorTrust != "" {
		cur.Trust = entry.PriorTrust
	}
	if cur.Package != nil && len(cur.Package.Scripts) > 0 {
		cur.Trust = TrustUntrusted
	}
	if entry.PriorRequiresTools != nil {
		cur.RequiresTools = entry.PriorRequiresTools
	}
	if _, err := s.UpsertWithSource(ctx, cur, "revert"); err != nil {
		return nil, err
	}
	return cur, nil
}

func (s *Store) GetByName(ctx context.Context, agentID, name string) (*Skill, error) {
	sk, err := scan(s.db.QueryRowContext(ctx, selectCols+` WHERE agent_id=? AND name=?`, agentID, name))
	if err != nil && err.Error() == "skills: not found" {
		return nil, nil
	}
	return sk, err
}
