package episodic

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	FeedbackAck  = "ack"
	FeedbackUndo = "undo"
)

func validFeedback(f string) bool {
	return f == "" || f == FeedbackAck || f == FeedbackUndo
}

func (s *Store) SetUserFeedback(ctx context.Context, id int64, feedback string) error {
	if !validFeedback(feedback) {
		return fmt.Errorf("episodic: invalid feedback %q (want %q, %q, or \"\")", feedback, FeedbackAck, FeedbackUndo)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE episodes SET user_feedback=? WHERE id=? AND tombstoned=0`,
		nullString(feedback), id)
	if err != nil {
		return fmt.Errorf("episodic: set feedback: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) LatestID(ctx context.Context, agentID, sessionID string) (int64, error) {
	if agentID == "" {
		return 0, fmt.Errorf("episodic: empty agentID")
	}
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM episodes WHERE tombstoned=0 AND agent_id=? AND (?='' OR session_id=?) ORDER BY id DESC LIMIT 1`,
		agentID, sessionID, sessionID).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("episodic: latest id: %w", err)
	}
	return id, nil
}

func (s *Store) AckedEpisodeIDs(ctx context.Context, agentID string) ([]int64, error) {
	q := `SELECT id FROM episodes WHERE tombstoned=0 AND user_feedback=?`
	args := []any{FeedbackAck}
	if agentID != "" {
		q += ` AND agent_id=?`
		args = append(args, agentID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("episodic: acked ids: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("episodic: acked ids scan: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("episodic: acked ids iter: %w", err)
	}
	return out, nil
}

func (s *Store) FeedbackStats(ctx context.Context, agentID string, n int) (acks, undos int, err error) {
	if agentID == "" || n <= 0 {
		return 0, 0, nil
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT user_feedback FROM episodes
         WHERE tombstoned = 0 AND agent_id = ?
           AND user_feedback IS NOT NULL AND user_feedback != ''
         ORDER BY id DESC
         LIMIT ?`, agentID, n)
	if err != nil {
		return 0, 0, fmt.Errorf("episodic: feedback stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var fb string
		if err := rows.Scan(&fb); err != nil {
			return 0, 0, fmt.Errorf("episodic: feedback stats scan: %w", err)
		}
		switch fb {
		case FeedbackAck:
			acks++
		case FeedbackUndo:
			undos++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("episodic: feedback stats iter: %w", err)
	}
	return acks, undos, nil
}
