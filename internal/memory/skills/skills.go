// Package skills implements T4 of Tenant's memory architecture: the
// procedural / skill-library layer (Voyager / Hermes pattern). A skill
// is a named, reusable RECIPE — a short procedure the agent can follow
// using its existing tools — with an intent embedding so the most
// relevant skills can be retrieved per task and injected into the
// prompt. Skills are created two ways: manually (a human or the agent
// saves one) and by a background induction job that mines repeated
// successful tool sequences out of episodes (those land as `proposed`
// for human review before going live).
//
// Storage: its own SQLite file, pure-Go (modernc), brute-force cosine
// over the small set of live skills — same transparency/simplicity
// choice as the wiki tier. No FTS vtable, no decay (skills earn their
// keep via success_count, not freshness).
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

// Status values for a skill's lifecycle.
const (
	StatusLive       = "live"       // active, eligible for retrieval
	StatusProposed   = "proposed"   // induced; awaiting human accept/reject
	StatusTombstoned = "tombstoned" // soft-deleted
)

// Skill is one reusable procedure.
type Skill struct {
	ID           int64
	AgentID      string
	Name         string
	Description  string // one line: what this skill is for (drives retrieval)
	Recipe       string // the steps to follow
	Status       string
	Enabled      bool
	SuccessCount int
	EmbedderID   string
	Embedding    []float32
	SourceRunIDs []string // provenance for induced proposals
	CreatedAt    time.Time

	// Trust, provenance and requirements (TEN-298; trust.go).

	// Trust is TrustTrusted or TrustUntrusted: only a trusted skill is ever
	// offered to the agent. On write, "" keeps the stored value, and a new
	// skill is trusted, unless the write widens RequiresTools (see Upsert).
	Trust string
	// Origin is how the skill came to be: operator, agent, induction, seed or
	// import. "" for a skill saved before TEN-298. On write, "" keeps it.
	Origin string
	// Version is the version an imported package declares; "" otherwise. On
	// write, "" keeps it.
	Version string
	// RequiresTools lists the tools the skill expects to use: an imported
	// package's allowed-tools. It decides only whether the skill is eligible
	// where those tools are available; it never approves or enables a tool.
	// On write, nil keeps the stored list.
	RequiresTools []string
	// Package is an imported skill's provenance; nil for a native skill. On
	// write, nil keeps it.
	Package *PackageInfo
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

// Store is the T4 skill library.
type Store struct{ db *sql.DB }

// Open opens (creating if needed) the skills DB. ":memory:" for tests.
func Open(path string) (*Store, error) { return open(path, true) }

// OpenExisting opens the skills DB like Open, but only when the file already
// exists, and without changing its permissions. Plain `tenant doctor` uses it
// so its audit neither creates a database nor tightens one before reporting
// on it (TEN-333).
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
		dsn = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", path)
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
	// TEN-298: trust, provenance and requirements. Rows from before it are
	// trusted, as they always were.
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
	// Idempotent upgrade for PRE-EXISTING DBs created before the BLOB column
	// (TEN-283): CREATE TABLE IF NOT EXISTS won't add a column to an already-
	// existing table.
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

// DB exposes the underlying *sql.DB. Use sparingly — most callers should
// use the typed methods. Required for `tenant doctor` to run PRAGMA
// integrity_check against the file.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Upsert inserts a new skill or replaces an existing one of the same
// (agent, name). Returns the row id. When the skill already exists, the
// PRIOR (description, recipe, status) snapshot is appended to
// skill_history before the update — so /skills history / diff / revert
// can answer "what did this look like before the last change?". The
// snapshot + the update run in ONE transaction; a failed update leaves
// history untouched.
//
// changeSource (free-text) tags what kind of change made it. The empty
// string defaults to "operator". Pass "induction" / "revert" / "seed"
// from the relevant call sites; they show up in /skills history.
func (s *Store) Upsert(ctx context.Context, sk *Skill) (int64, error) {
	return s.UpsertWithSource(ctx, sk, "operator")
}

// UpsertWithSource is Upsert + an explicit changeSource tag. Most callers
// should stick with Upsert; bulk-installers (gstack seeds) and the
// induction job pass "seed" / "induction" so the history shows the lineage.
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

	// Wrap the snapshot + update in a single tx so a crash mid-Upsert can't
	// leave a "phantom" history row pointing at an update that never
	// actually replaced anything.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("skills: begin tx: %w", err)
	}
	defer tx.Rollback() // no-op after a successful Commit

	// Snapshot the prior row (if any) into skill_history. We read the
	// CURRENT row's id + content + the next version number. New skills
	// (no prior row) skip this step — there's nothing to record.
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
		// A write that widens what the skill expects to use, with no explicit
		// trust decision, makes it untrusted: a skill never gains reach
		// without the operator seeing it (TEN-298).
		if trust == "" {
			trust = priorTrust
			if sk.RequiresTools != nil && widens(decodeTools(priorReqs), sk.RequiresTools) {
				trust = TrustUntrusted
			}
		}
		// Existing skill — version = (max(skill_history.version) for this skill) + 1.
		// COALESCE handles "no prior history" (first edit).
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

	// Write BOTH the new float32 BLOB (the going-forward canonical form,
	// matching episodic/semantic) AND the legacy JSON TEXT. Keeping the JSON
	// in sync means a rollback to an older binary that only reads `embedding`
	// still sees current vectors — backward- AND forward-compatible.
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
		// Conflict-update path — look up the id.
		_ = tx.QueryRowContext(ctx, `SELECT id FROM skills WHERE agent_id=? AND name=?`, sk.AgentID, sk.Name).Scan(&id)
	}
	// Genesis audit row for a brand-new AUTO-ACCEPTED skill (TEN-152): a net-new
	// insert normally skips history ("the live row IS v1"), but an auto-accepted
	// skill went live WITHOUT manual review — record its machine origin durably so
	// `/skills history` attributes it after the fact, not just a one-off feed line.
	// Scoped to "auto-accept" only, so operator/seed/induction inserts keep the
	// existing no-history-until-edited convention.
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
	if changeSource != "trust" && changeSource != "distrust" { // SetTrust: the trust change is the news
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

// Get returns a skill by id.
func (s *Store) Get(ctx context.Context, id int64) (*Skill, error) {
	return scan(s.db.QueryRowContext(ctx, selectCols+` WHERE id=?`, id))
}

// ListFilter scopes List.
type ListFilter struct {
	AgentID         string
	Status          string // "" = any non-tombstoned
	IncludeDisabled bool
}

// List returns skills matching the filter, newest first.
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

// ListAll returns EVERY skill row — all agents, all statuses (including
// disabled and tombstoned). Unlike List (which is the retrieval-facing,
// agent+live filter), this is the maintenance view used by
// `tenant memory reembed` to backfill the float32 BLOB / re-embed after a
// dimension switch, so no stored row is left behind. Ordered by id for a
// stable, batch-friendly traversal.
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

// BloblessIDs returns the ids of skill rows that have NO float32 BLOB yet
// (legacy JSON-only rows from a pre-TEN-283 DB). `tenant memory reembed` uses
// this to backfill BLOBs even when the existing JSON vector is already at the
// live dimension (so the dimension-skip optimization doesn't strand a row in
// JSON-only form). Returns ids ascending.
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

// Hit is a ranked retrieval result.
type Hit struct {
	Skill *Skill
	Score float64
}

// Query drives Search.
type Query struct {
	AgentID   string
	Embedding []float32
	Keywords  []string
	K         int
	// Available, when set, reports whether a tool a skill requires is
	// available here; a skill that needs a missing one is not returned.
	Available func(tool string) bool
}

// Search returns the top-K eligible skills (live, enabled and trusted, with
// their required tools available; see Skill.Eligible) by cosine similarity to
// the query embedding, with a small lexical boost. Brute force — fine at
// skill-library scale.
func (s *Store) Search(ctx context.Context, q Query) ([]Hit, error) {
	if q.K <= 0 {
		q.K = 3
	}
	all, err := s.List(ctx, ListFilter{AgentID: q.AgentID, Status: StatusLive})
	if err != nil {
		return nil, err
	}
	kw := strings.ToLower(strings.Join(q.Keywords, " "))
	hits := make([]Hit, 0, len(all))
	for _, sk := range all {
		if ok, _ := sk.Eligible(q.Available); !ok {
			continue // an untrusted skill never reaches the prompt (TEN-298)
		}
		score := cosine.Similarity(q.Embedding, sk.Embedding)
		if kw != "" && (strings.Contains(strings.ToLower(sk.Name), kw) || strings.Contains(strings.ToLower(sk.Description), kw)) {
			score += 0.05
		}
		hits = append(hits, Hit{Skill: sk, Score: score})
	}
	// simple selection sort for top-K (small N)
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

// SetEnabled toggles a skill by id.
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

// SetEnabledByName toggles by (agent,name); returns whether it matched.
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

// Accept promotes a proposed skill to live+enabled.
func (s *Store) Accept(ctx context.Context, id int64) error {
	name, err := s.change(ctx, id, "accept", `status=?, enabled=1`, StatusLive)
	if name != "" {
		Accepted.Log(ctx, "skill", name, "skill_id", id)
	}
	return err
}

// Tombstone soft-deletes a skill.
func (s *Store) Tombstone(ctx context.Context, id int64) error {
	name, err := s.change(ctx, id, "tombstone", `status=?, enabled=0`, StatusTombstoned)
	if name != "" {
		Tombstoned.Log(ctx, "skill", name, "skill_id", id)
	}
	return err
}

// change sets columns (set, with args) on skill id, snapshotting the row it
// replaces into skill_history as changeSource, in one transaction. It returns
// the skill's name once the change is committed; "" and no error when there
// is no such skill.
func (s *Store) change(ctx context.Context, id int64, changeSource, set string, args ...any) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("skills: begin tx: %w", err)
	}
	defer tx.Rollback() // no-op after a successful Commit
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

// IncSuccess bumps a skill's success counter (used after a turn that
// followed it succeeded).
func (s *Store) IncSuccess(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE skills SET success_count=success_count+1 WHERE id=?`, id)
	return err
}

// Count returns live skills for an agent.
func (s *Store) Count(ctx context.Context, agentID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skills WHERE agent_id=? AND status=?`, agentID, StatusLive).Scan(&n)
	return n, err
}

// UpdateEmbedding rewrites one skill's stored vector + embedder id, leaving the
// description/recipe untouched. Used by `tenant memory reembed` to backfill
// BLOBs and re-embed after switching embed models (a new embedder's dimension
// makes old vectors unsearchable — cosine zeroes on a length mismatch). Mirrors
// the episodic/semantic UpdateEmbedding. Writes BOTH the canonical BLOB and the
// legacy JSON so the row stays consistent for older binaries (TEN-283).
func (s *Store) UpdateEmbedding(ctx context.Context, id int64, vec []float32, embedderID string) error {
	emb, _ := json.Marshal(vec)
	_, err := s.db.ExecContext(ctx,
		`UPDATE skills SET embedding_blob = ?, embedding = ?, embedder_id = ? WHERE id = ?`,
		encodeEmbedding(vec), string(emb), embedderID, id)
	return err
}

// --- internals ---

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
	// Read blob-first (the canonical going-forward form), falling back to the
	// legacy JSON TEXT column so a PRE-BLOB skills.db (blob NULL) stays fully
	// searchable with NO migration step (TEN-283). A row written by the new
	// Upsert has both; either path yields the same vector.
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

// --- embedding BLOB codec (mirrors episodic/semantic) ------------------
//
// Embeddings are stored as little-endian float32 BLOBs; length is implicit
// from byte length / 4. Pinning to little-endian keeps the DB portable
// across architectures (x86_64 dev box ↔ ARM Mac).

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

// --- history (Option A: audit trail for skill edits) -------------------

// HistoryEntry is one prior snapshot of a skill. Returned by History()
// most-recent-first. version=1 is the OLDEST recorded edit; the highest
// version is the most recent edit. The CURRENT live skill is NOT in
// history — it's the row in the `skills` table; History() entries are
// the predecessors.
type HistoryEntry struct {
	Version          int
	PriorDescription string
	PriorRecipe      string
	PriorStatus      string
	ChangeSource     string    // "operator" | "induction" | "revert" | "seed" | "import" | "trust" | "distrust" | "accept" | "enable" | "disable" | "tombstone"
	ChangedAt        time.Time // when the OVERWRITE happened
	// PriorTrust and PriorRequiresTools are the trust and required tools the
	// snapshot had; "" and nil for a snapshot taken before TEN-298.
	PriorTrust         string
	PriorRequiresTools []string
}

// History returns every snapshot of (agent, name), newest first. Returns
// nil + nil when there is no history (a fresh skill that's never been
// edited, or an unknown name).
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

// GetHistoryEntry fetches one specific prior version (useful for /skills
// diff against a particular older version, or as the source-of-truth a
// /skills revert reads from). Returns (nil, nil) when not found.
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

// RevertTo restores a skill's (description, recipe, status) to the
// snapshot at the given version. The CURRENT state gets snapshotted into
// history (as a fresh row with change_source="revert") before being
// overwritten — so reverting is itself reversible. Embedding is NOT
// touched here; if the description changed, the caller should re-embed
// (via the wire-level AddSkill path).
//
// Returns the post-revert Skill so callers can re-embed against the new
// description. Errors if the version doesn't exist.
func (s *Store) RevertTo(ctx context.Context, agentID, name string, version int) (*Skill, error) {
	entry, err := s.GetHistoryEntry(ctx, agentID, name, version)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, fmt.Errorf("skills: no history entry for %q version %d", name, version)
	}
	// Load the CURRENT row so we preserve the bits we don't restore
	// (embedder_id, success_count, agent_id, created_at).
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
	// The version comes back with the trust and required tools it had, so a
	// restored package is exactly what the operator trusted (or did not).
	// Snapshots from before TEN-298 carry neither: the current ones stay.
	if entry.PriorTrust != "" {
		cur.Trust = entry.PriorTrust
	}
	// A revert brings back the instructions, not the scripts a package
	// installed (TEN-590): those stay as the last import left them, and the
	// trust being restored was given to other ones. So a skill with scripts
	// comes back untrusted, to be reviewed with the scripts it has now.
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

// GetByName looks up the live row for (agent, name). Returns (nil, nil)
// when not found (a hit-by-name helper; the existing Get() is by id).
func (s *Store) GetByName(ctx context.Context, agentID, name string) (*Skill, error) {
	sk, err := scan(s.db.QueryRowContext(ctx, selectCols+` WHERE agent_id=? AND name=?`, agentID, name))
	if err != nil && err.Error() == "skills: not found" {
		return nil, nil
	}
	return sk, err
}
