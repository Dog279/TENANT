package episodic

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Query struct {
	AgentIDs   []string
	Visibility []string
	Embedding  []float32
	Keywords   string
	K          int
	After      time.Time
	Before     time.Time
}

type Hit struct {
	Episode *Episode
	Score   float64
	VecRank int
	FTSRank int
}

const candidateLimit = 50

func (s *Store) Search(ctx context.Context, q Query) ([]Hit, error) {
	if q.K <= 0 {
		q.K = 10
	}
	if len(q.Embedding) == 0 && q.Keywords == "" {
		return nil, fmt.Errorf("episodic: Search requires Embedding or Keywords")
	}

	vecSim := map[int64]float64{}
	vecRank := map[int64]int{}
	if len(q.Embedding) > 0 {
		ranked, err := s.vectorSearch(ctx, q)
		if err != nil {
			return nil, err
		}
		for i, vh := range ranked {
			vecSim[vh.id] = vh.sim
			vecRank[vh.id] = i + 1
		}
	}

	ftsRank := map[int64]int{}
	if q.Keywords != "" {
		ranked, err := s.ftsSearch(ctx, q)
		if err != nil {
			return nil, err
		}
		for i, id := range ranked {
			ftsRank[id] = i + 1
		}
	}

	ids := map[int64]bool{}
	for id := range vecSim {
		ids[id] = true
	}
	for id := range ftsRank {
		ids[id] = true
	}

	hits := make([]Hit, 0, len(ids))
	for id := range ids {
		ep, err := s.Get(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("episodic: hydrate %d: %w", id, err)
		}
		hits = append(hits, Hit{
			Episode: ep,
			Score:   fuseRelevance(vecSim[id], vecRank[id] > 0, ftsRank[id]),
			VecRank: vecRank[id],
			FTSRank: ftsRank[id],
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Episode.ID > hits[j].Episode.ID
	})
	if len(hits) > q.K {
		hits = hits[:q.K]
	}
	return hits, nil
}

func fuseRelevance(cosine float64, hasVec bool, ftsRank int) float64 {
	v := cosine
	if v < 0 {
		v = 0
	}
	var fts float64
	if ftsRank > 0 {
		fts = 1.0 / float64(ftsRank)
	}
	switch {
	case hasVec && ftsRank > 0:
		return 0.7*v + 0.3*fts
	case hasVec:
		return v
	default:
		return 0.5 * fts
	}
}

type vecHit struct {
	id  int64
	sim float64
}

func (s *Store) vectorSearch(ctx context.Context, q Query) ([]vecHit, error) {
	where, args := buildFilterClause(q)
	rows, err := s.db.QueryContext(ctx,
		`SELECT e.id, e.embedding FROM episodes e WHERE `+where, args...)
	if err != nil {
		if isCorruptionError(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("episodic: vec scan: %w", err)
	}
	defer rows.Close()

	var all []vecHit
	for rows.Next() {
		var id int64
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			if isCorruptionError(err) {
				return all, nil
			}
			return nil, fmt.Errorf("episodic: vec scan row: %w", err)
		}
		vec, err := decodeEmbedding(blob)
		if err != nil {
			continue
		}
		all = append(all, vecHit{id: id, sim: cosineSimilarity(q.Embedding, vec)})
	}
	if err := rows.Err(); err != nil {
		if isCorruptionError(err) {
			return all, nil
		}
		return nil, fmt.Errorf("episodic: vec iter: %w", err)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].sim > all[j].sim })
	if len(all) > candidateLimit {
		all = all[:candidateLimit]
	}
	return all, nil
}

func (s *Store) ftsSearch(ctx context.Context, q Query) ([]int64, error) {
	where, args := buildFilterClause(q)
	args = append([]any{q.Keywords}, args...)
	rows, err := s.db.QueryContext(ctx, `
        SELECT e.id
        FROM episodes_fts f
        JOIN episodes e ON e.id = f.rowid
        WHERE f.episodes_fts MATCH ?
          AND `+where+`
        ORDER BY f.rank
        LIMIT `+fmt.Sprint(candidateLimit),
		args...)
	if err != nil {
		if isCorruptionError(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("episodic: fts: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			if isCorruptionError(err) {
				return out, nil
			}
			return nil, fmt.Errorf("episodic: fts scan: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		if isCorruptionError(err) {
			return out, nil
		}
		return nil, fmt.Errorf("episodic: fts iter: %w", err)
	}
	return out, nil
}

func buildFilterClause(q Query) (string, []any) {
	var clauses []string
	var args []any

	clauses = append(clauses, "e.tombstoned = 0")

	if len(q.AgentIDs) > 0 {
		var exactIDs []string
		var likes []string
		for _, id := range q.AgentIDs {
			if strings.HasSuffix(id, "*") {
				likes = append(likes, "e.agent_id LIKE ?")
				args = append(args, strings.TrimSuffix(id, "*")+"%")
			} else {
				exactIDs = append(exactIDs, id)
			}
		}
		var parts []string
		if len(exactIDs) > 0 {
			parts = append(parts, "e.agent_id IN ("+placeholders(len(exactIDs))+")")
			for _, id := range exactIDs {
				args = append(args, id)
			}
		}
		parts = append(parts, likes...)
		clauses = append(clauses, "("+strings.Join(parts, " OR ")+")")
		args = args[:len(args)-len(q.AgentIDs)]
		for _, id := range exactIDs {
			args = append(args, id)
		}
		for _, id := range q.AgentIDs {
			if strings.HasSuffix(id, "*") {
				args = append(args, strings.TrimSuffix(id, "*")+"%")
			}
		}
	}
	if len(q.Visibility) > 0 {
		clauses = append(clauses, "e.visibility IN ("+placeholders(len(q.Visibility))+")")
		for _, v := range q.Visibility {
			args = append(args, v)
		}
	}
	if !q.After.IsZero() {
		clauses = append(clauses, "e.ts > ?")
		args = append(args, q.After.UTC().Unix())
	}
	if !q.Before.IsZero() {
		clauses = append(clauses, "e.ts < ?")
		args = append(args, q.Before.UTC().Unix())
	}
	return strings.Join(clauses, " AND "), args
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	out := make([]string, n)
	for i := range out {
		out[i] = "?"
	}
	return strings.Join(out, ", ")
}

func isCorruptionError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{
		"database disk image is malformed",
		"file is not a database",
		"SQLITE_CORRUPT",
		"SQLITE_NOTADB",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}
