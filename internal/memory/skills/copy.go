package skills

import (
	"context"
	"fmt"
)

const copiedCols = `name,description,recipe,status,enabled,success_count,embedder_id,embedding,embedding_blob,source_run_ids,created_at,trust,origin,version,requires_tools,package`

func (s *Store) CopyAgent(ctx context.Context, from, to, name string) error {
	if from == "" || to == "" || from == to {
		return fmt.Errorf("skills: cannot copy the skills of %q to %q", from, to)
	}
	return s.replaceAgent(ctx, from, to, name)
}

func (s *Store) DropAgent(ctx context.Context, agentID string) error {
	return s.replaceAgent(ctx, "", agentID, "")
}

func (s *Store) replaceAgent(ctx context.Context, from, to, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("skills: begin tx: %w", err)
	}
	defer tx.Rollback()
	for _, table := range []string{"skill_history", "skills"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE agent_id=? AND (?='' OR name=?)`, to, name, name); err != nil {
			return fmt.Errorf("skills: clear %s: %w", to, err)
		}
	}
	if from != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO skills (agent_id,`+copiedCols+`) SELECT ?,`+copiedCols+
			` FROM skills WHERE agent_id=? AND status=? AND (?='' OR name=?)`, to, from, StatusLive, name, name); err != nil {
			return fmt.Errorf("skills: copy to %s: %w", to, err)
		}
	}
	return tx.Commit()
}
