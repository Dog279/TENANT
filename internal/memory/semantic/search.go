package semantic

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
	Now        time.Time
}

type Hit struct {
	Fact    *Fact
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
		return nil, fmt.Errorf("semantic: Search requires Embedding or Keywords")
	}
	now := q.Now
	if now.IsZero() {
		now = time.Now().UTC()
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

	idList := make([]int64, 0, len(ids))
	for id := range ids {
		idList = append(idList, id)
	}
	sigs, err := s.SignalsBatch(ctx, idList)
	if err != nil {
		return nil, err
	}

	hits := make([]Hit, 0, len(ids))
	for id := range ids {
		fact, err := s.Get(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("semantic: hydrate %d: %w", id, err)
		}
		sig, ok := sigs[id]
		if !ok {
			sig = defaultSignals(id)
		}
		ec := fact.EffectiveConfidenceWithSignals(now, sig)
		if ec <= 0 {
			continue
		}
		relevance := fuseRelevance(vecSim[id], vecRank[id] > 0, ftsRank[id])
		score := relevance * qualityModulator(ec, sig, now)
		hits = append(hits, Hit{
			Fact:    fact,
			Score:   score,
			VecRank: vecRank[id],
			FTSRank: ftsRank[id],
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Fact.ID > hits[j].Fact.ID
	})
	if len(hits) > q.K {
		hits = hits[:q.K]
	}
	return hits, nil
}

const (
	importanceWeight = 0.4
	heatWeight       = 0.2
)

func qualityModulator(ec float64, sig Signals, now time.Time) float64 {
	q := ec
	q += importanceWeight * (sig.Importance - DefaultImportance)
	q += heatWeight * heatScore(sig, now)
	if q < 0 {
		q = 0
	}
	if q > 1 {
		q = 1
	}
	return 0.6 + 0.4*q
}

type vecHit struct {
	id  int64
	sim float64
}

func (s *Store) vectorSearch(ctx context.Context, q Query) ([]vecHit, error) {
	where, args := buildFilterClause(q)
	rows, err := s.db.QueryContext(ctx,
		`SELECT f.id, f.embedding FROM facts f WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: vec scan: %w", err)
	}
	defer rows.Close()

	var all []vecHit
	for rows.Next() {
		var id int64
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return nil, fmt.Errorf("semantic: vec scan row: %w", err)
		}
		vec, err := decodeEmbedding(blob)
		if err != nil {
			continue
		}
		all = append(all, vecHit{id: id, sim: cosineSimilarity(q.Embedding, vec)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: vec iter: %w", err)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].sim > all[j].sim })
	if len(all) > candidateLimit {
		all = all[:candidateLimit]
	}
	return all, nil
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

func (s *Store) ftsSearch(ctx context.Context, q Query) ([]int64, error) {
	where, args := buildFilterClause(q)
	args = append([]any{q.Keywords}, args...)
	rows, err := s.db.QueryContext(ctx, `
        SELECT f.id
        FROM facts_fts ff
        JOIN facts f ON f.id = ff.rowid
        WHERE ff.facts_fts MATCH ?
          AND `+where+`
        ORDER BY ff.rank
        LIMIT `+fmt.Sprint(candidateLimit),
		args...)
	if err != nil {
		return nil, fmt.Errorf("semantic: fts: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("semantic: fts scan: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("semantic: fts iter: %w", err)
	}
	return out, nil
}

func buildFilterClause(q Query) (string, []any) {
	clauses := []string{"f.tombstoned = 0", "f.superseded_by IS NULL"}
	var args []any

	if len(q.AgentIDs) > 0 {
		clauses = append(clauses, "f.agent_id IN ("+placeholders(len(q.AgentIDs))+")")
		for _, id := range q.AgentIDs {
			args = append(args, id)
		}
	}
	if len(q.Visibility) > 0 {
		clauses = append(clauses, "f.visibility IN ("+placeholders(len(q.Visibility))+")")
		for _, v := range q.Visibility {
			args = append(args, v)
		}
	}
	if !q.After.IsZero() {
		clauses = append(clauses, "f.first_seen > ?")
		args = append(args, q.After.UTC().Unix())
	}
	if !q.Before.IsZero() {
		clauses = append(clauses, "f.first_seen < ?")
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
