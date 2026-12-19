package semantic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

const DefaultImportance = 0.5

const ProtectImportance = 0.9

const (
	heatSaturation = 5.0
	heatRecencyTau = 30 * 24 * time.Hour
)

type Signals struct {
	FactID       int64
	Importance   float64
	ConfirmCount int64
	AccessCount  int64
	LastAccessed time.Time
	Pinned       bool
	Protected    bool
	ValidFrom    time.Time
	ValidTo      time.Time
	ProjectID    string
}

func defaultSignals(id int64) Signals {
	return Signals{FactID: id, Importance: DefaultImportance}
}

func MergeProtected(sig Signals) bool {
	if sig.Pinned || sig.Protected {
		return true
	}
	return sig.Importance >= ProtectImportance && sig.AccessCount > 0
}

func heatScore(sig Signals, now time.Time) float64 {
	if sig.AccessCount <= 0 {
		return 0
	}
	h := 1 - math.Exp(-float64(sig.AccessCount)/heatSaturation)
	if !sig.LastAccessed.IsZero() {
		if age := now.Sub(sig.LastAccessed); age > 0 {
			h *= math.Exp(-float64(age) / float64(heatRecencyTau))
		}
	}
	return h
}

const signalsCols = `fact_id, importance, confirm_count, access_count, last_accessed,
	pinned, protected, valid_from, valid_to, project_id`

func (s *Store) GetSignals(ctx context.Context, id int64) (Signals, error) {
	return getSignals(ctx, s.db, id)
}

func getSignals(ctx context.Context, q dbtx, id int64) (Signals, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+signalsCols+` FROM fact_signals WHERE fact_id = ?`, id)
	sig, err := scanSignals(row)
	if errors.Is(err, ErrNotFound) {
		return defaultSignals(id), nil
	}
	return sig, err
}

func (s *Store) SignalsBatch(ctx context.Context, ids []int64) (map[int64]Signals, error) {
	out := make(map[int64]Signals, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+signalsCols+` FROM fact_signals WHERE fact_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: signals batch: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		sig, serr := scanSignals(rows)
		if serr != nil {
			return nil, serr
		}
		out[sig.FactID] = sig
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: signals batch iter: %w", err)
	}
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			out[id] = defaultSignals(id)
		}
	}
	return out, nil
}

func (s *Store) UpsertSignals(ctx context.Context, sig Signals) error {
	return upsertSignals(ctx, s.db, sig)
}

func upsertSignals(ctx context.Context, q dbtx, sig Signals) error {
	if sig.FactID == 0 {
		return errors.New("semantic: UpsertSignals requires FactID")
	}
	_, err := q.ExecContext(ctx, `
        INSERT INTO fact_signals
            (fact_id, importance, confirm_count, access_count, last_accessed,
             pinned, protected, valid_from, valid_to, project_id)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(fact_id) DO UPDATE SET
            importance    = excluded.importance,
            confirm_count = excluded.confirm_count,
            access_count  = excluded.access_count,
            last_accessed = excluded.last_accessed,
            pinned        = excluded.pinned,
            protected     = excluded.protected,
            valid_from    = excluded.valid_from,
            valid_to      = excluded.valid_to,
            project_id    = excluded.project_id`,
		sig.FactID, clampImportance(sig.Importance), sig.ConfirmCount, sig.AccessCount,
		nullableUnix(sig.LastAccessed), boolToInt(sig.Pinned), boolToInt(sig.Protected),
		nullableUnix(sig.ValidFrom), nullableUnix(sig.ValidTo), nullString(sig.ProjectID))
	if err != nil {
		return fmt.Errorf("semantic: upsert signals: %w", err)
	}
	return nil
}

func (s *Store) ReinforceImportance(ctx context.Context, id int64, newImportance float64) error {
	cur, err := s.GetSignals(ctx, id)
	if err != nil {
		return err
	}
	newImportance = clampImportance(newImportance)
	n := cur.ConfirmCount
	if n < 0 {
		n = 0
	}
	cur.Importance = (cur.Importance*float64(n) + newImportance) / float64(n+1)
	cur.ConfirmCount = n + 1
	return s.UpsertSignals(ctx, cur)
}

func (s *Store) BumpAccess(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("semantic: bumpaccess tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
        INSERT INTO fact_signals (fact_id, access_count, last_accessed)
        VALUES (?, 1, ?)
        ON CONFLICT(fact_id) DO UPDATE SET
            access_count  = access_count + 1,
            last_accessed = excluded.last_accessed`)
	if err != nil {
		return fmt.Errorf("semantic: bumpaccess prep: %w", err)
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, id, now); err != nil {
			return fmt.Errorf("semantic: bumpaccess exec: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Store) SetPinned(ctx context.Context, id int64, pinned bool) error {
	cur, err := s.GetSignals(ctx, id)
	if err != nil {
		return err
	}
	cur.Pinned = pinned
	return s.UpsertSignals(ctx, cur)
}

func (s *Store) SetProtected(ctx context.Context, id int64, protected bool) error {
	cur, err := s.GetSignals(ctx, id)
	if err != nil {
		return err
	}
	cur.Protected = protected
	return s.UpsertSignals(ctx, cur)
}

func (s *Store) SetValidTo(ctx context.Context, id int64, t time.Time) error {
	cur, err := s.GetSignals(ctx, id)
	if err != nil {
		return err
	}
	cur.ValidTo = t
	return s.UpsertSignals(ctx, cur)
}

func (s *Store) FactsAsOf(ctx context.Context, agentID string, t time.Time, limit int) ([]*Fact, error) {
	if limit <= 0 {
		limit = 50
	}
	ts := t.UTC().Unix()
	clauses := "f.tombstoned = 0 AND (sg.valid_from IS NULL OR sg.valid_from <= ?) AND (sg.valid_to IS NULL OR sg.valid_to > ?)"
	args := []any{ts, ts}
	if agentID != "" {
		clauses = "f.agent_id = ? AND " + clauses
		args = append([]any{agentID}, args...)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
        SELECT f.id, f.agent_id, f.visibility, f.fact, f.source_episodes, f.source_run_ids, f.confidence,
               f.first_seen, f.last_confirmed, f.superseded_by, f.embedder_id, f.embedding, f.tombstoned
        FROM facts f LEFT JOIN fact_signals sg ON sg.fact_id = f.id
        WHERE `+clauses+`
        ORDER BY f.last_confirmed DESC
        LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: facts as-of: %w", err)
	}
	defer rows.Close()
	var out []*Fact
	for rows.Next() {
		f, serr := scanFact(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: facts as-of iter: %w", err)
	}
	return out, nil
}

func (s *Store) PinnedFacts(ctx context.Context, agentID string, limit int) ([]*Fact, error) {
	if limit <= 0 {
		limit = 5
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT f.id, f.agent_id, f.visibility, f.fact, f.source_episodes, f.source_run_ids, f.confidence,
               f.first_seen, f.last_confirmed, f.superseded_by, f.embedder_id, f.embedding, f.tombstoned
        FROM facts f JOIN fact_signals sg ON sg.fact_id = f.id
        WHERE sg.pinned = 1 AND f.tombstoned = 0 AND f.superseded_by IS NULL AND f.agent_id = ?
        ORDER BY sg.importance DESC, f.id DESC
        LIMIT ?`, agentID, limit)
	if err != nil {
		return nil, fmt.Errorf("semantic: pinned facts: %w", err)
	}
	defer rows.Close()
	var out []*Fact
	for rows.Next() {
		f, serr := scanFact(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: pinned facts iter: %w", err)
	}
	return out, nil
}

func (s *Store) MergeProtectedStats(ctx context.Context, agentID string) (protectedN, liveN int, err error) {
	if err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM facts WHERE agent_id = ? AND tombstoned = 0 AND superseded_by IS NULL`,
		agentID).Scan(&liveN); err != nil {
		return 0, 0, fmt.Errorf("semantic: protected stats live: %w", err)
	}
	if err = s.db.QueryRowContext(ctx, `
        SELECT COUNT(*) FROM facts f JOIN fact_signals sg ON sg.fact_id = f.id
        WHERE f.agent_id = ? AND f.tombstoned = 0 AND f.superseded_by IS NULL
          AND (sg.pinned = 1 OR sg.protected = 1 OR (sg.importance >= ? AND sg.access_count > 0))`,
		agentID, ProtectImportance).Scan(&protectedN); err != nil {
		return 0, 0, fmt.Errorf("semantic: protected stats: %w", err)
	}
	return protectedN, liveN, nil
}

func (s *Store) DampenHeat(ctx context.Context, agentID string, topN int) error {
	if topN <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
        UPDATE fact_signals SET access_count = (access_count + 1) / 2
        WHERE fact_id IN (
            SELECT sg.fact_id FROM fact_signals sg JOIN facts f ON f.id = sg.fact_id
            WHERE f.agent_id = ? AND sg.access_count > 1
            ORDER BY sg.access_count DESC
            LIMIT ?)`, agentID, topN)
	if err != nil {
		return fmt.Errorf("semantic: dampen heat: %w", err)
	}
	return nil
}

func scanSignals(row rowScanner) (Signals, error) {
	var (
		sig          Signals
		lastAccessed sql.NullInt64
		validFrom    sql.NullInt64
		validTo      sql.NullInt64
		projectID    sql.NullString
		pinnedInt    int
		protectedInt int
	)
	err := row.Scan(
		&sig.FactID, &sig.Importance, &sig.ConfirmCount, &sig.AccessCount,
		&lastAccessed, &pinnedInt, &protectedInt, &validFrom, &validTo, &projectID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Signals{}, ErrNotFound
		}
		return Signals{}, fmt.Errorf("semantic: scan signals: %w", err)
	}
	sig.Pinned = pinnedInt != 0
	sig.Protected = protectedInt != 0
	if lastAccessed.Valid {
		sig.LastAccessed = time.Unix(lastAccessed.Int64, 0).UTC()
	}
	if validFrom.Valid {
		sig.ValidFrom = time.Unix(validFrom.Int64, 0).UTC()
	}
	if validTo.Valid {
		sig.ValidTo = time.Unix(validTo.Int64, 0).UTC()
	}
	if projectID.Valid {
		sig.ProjectID = projectID.String
	}
	return sig, nil
}

func clampImportance(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func nullableUnix(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Unix()
}
