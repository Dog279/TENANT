package semantic

import (
	"context"
	"fmt"
	"strings"
)

type ListFilter struct {
	AgentIDs          []string
	Visibility        []string
	Limit             int
	IncludeTombstoned bool
	IncludeSuperseded bool
}

func (s *Store) List(ctx context.Context, f ListFilter) ([]*Fact, error) {
	clauses := []string{"1=1"}
	var args []any

	if !f.IncludeTombstoned {
		clauses = append(clauses, "tombstoned = 0")
	}
	if !f.IncludeSuperseded {
		clauses = append(clauses, "superseded_by IS NULL")
	}
	if len(f.AgentIDs) > 0 {
		clauses = append(clauses, "agent_id IN ("+placeholders(len(f.AgentIDs))+")")
		for _, id := range f.AgentIDs {
			args = append(args, id)
		}
	}
	if len(f.Visibility) > 0 {
		clauses = append(clauses, "visibility IN ("+placeholders(len(f.Visibility))+")")
		for _, v := range f.Visibility {
			args = append(args, v)
		}
	}

	q := `SELECT id, agent_id, visibility, fact, source_episodes, source_run_ids, confidence,
              first_seen, last_confirmed, superseded_by, embedder_id, embedding, tombstoned
          FROM facts WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY last_confirmed DESC`
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: list: %w", err)
	}
	defer rows.Close()

	var out []*Fact
	for rows.Next() {
		fct, err := scanFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, fct)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: list iter: %w", err)
	}
	return out, nil
}

func (s *Store) ListPage(ctx context.Context, agentID string, afterID int64, limit int) ([]*Fact, error) {
	if limit <= 0 {
		limit = 50
	}
	clauses := []string{"tombstoned = 0", "superseded_by IS NULL", "agent_id = ?"}
	args := []any{agentID}
	if afterID > 0 {
		clauses = append(clauses, "id < ?")
		args = append(args, afterID)
	}
	q := `SELECT id, agent_id, visibility, fact, source_episodes, source_run_ids, confidence,
	             first_seen, last_confirmed, superseded_by, embedder_id, embedding, tombstoned
	         FROM facts WHERE ` + strings.Join(clauses, " AND ") +
		fmt.Sprintf(" ORDER BY id DESC LIMIT %d", limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: listpage: %w", err)
	}
	defer rows.Close()

	var out []*Fact
	for rows.Next() {
		fct, err := scanFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, fct)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: listpage iter: %w", err)
	}
	return out, nil
}
