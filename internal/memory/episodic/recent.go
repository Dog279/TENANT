package episodic

import (
	"context"
	"fmt"
)

func (s *Store) Recent(ctx context.Context, agentID string, n int) ([]*Episode, error) {
	if agentID == "" || n <= 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, agent_id, visibility, session_id, source_run_id, ts, prompt, response,
               tool_calls, outcome, user_feedback, tags, embedder_id, embedding, tombstoned
          FROM episodes
         WHERE tombstoned = 0 AND agent_id = ?
         ORDER BY id DESC
         LIMIT ?`, agentID, n)
	if err != nil {
		return nil, fmt.Errorf("episodic: recent: %w", err)
	}
	defer rows.Close()

	var out []*Episode
	for rows.Next() {
		ep, err := scanEpisode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("episodic: recent iter: %w", err)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
