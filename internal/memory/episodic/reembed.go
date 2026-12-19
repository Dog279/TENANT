package episodic

import "context"

func (s *Store) UpdateEmbedding(ctx context.Context, id int64, vec []float32, embedderID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE episodes SET embedding = ?, embedder_id = ? WHERE id = ?`,
		encodeEmbedding(vec), embedderID, id)
	return err
}
