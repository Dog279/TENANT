package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"tenant/internal/memory"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

var (
	DefaultBatchSize           = 15
	DefaultSimilarityThreshold = 0.88
	DefaultBorderlineThreshold = 0.80
	DefaultSummarizerRole      = model.RoleSummarizer
	DefaultEmbedderRole        = model.RoleEmbedder
)

type Distiller struct {
	Router              *model.Router
	SummarizerRouter    *model.Router
	Episodic            *episodic.Store
	Semantic            *semantic.Store
	AgentID             string
	BatchSize           int
	SimilarityThreshold float64
	SummarizerRole      model.Role
	EmbedderRole        model.Role
}

type RunResult struct {
	EpisodesProcessed int
	BatchesAttempted  int
	FactsExtracted    int
	FactsInserted     int
	FactsReaffirmed   int
	FactsSuperseded   int
	LastEpisodeID     int64
	SourceRunIDs      []string
	BatchErrors       []error
}

func (d *Distiller) Run(ctx context.Context, sinceEpisodeID int64) (*RunResult, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	batchSize := d.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	threshold := d.SimilarityThreshold
	if threshold <= 0 {
		threshold = DefaultSimilarityThreshold
	}

	episodes, err := d.Episodic.List(ctx, episodic.ListFilter{
		AgentIDs: []string{d.AgentID},
		SinceID:  sinceEpisodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("distill: list episodes: %w", err)
	}
	result := &RunResult{LastEpisodeID: sinceEpisodeID}
	if len(episodes) == 0 {
		return result, nil
	}

	summarizer, sumProfile, err := d.summarizerRouter().LLMForRole(ctx, d.summarizerRole())
	if err != nil {
		return nil, fmt.Errorf("distill: resolve summarizer: %w", err)
	}
	embedder, embProfile, err := d.Router.EmbedderForRole(ctx, d.embedderRole())
	if err != nil {
		return nil, fmt.Errorf("distill: resolve embedder: %w", err)
	}

	defer func() { result.SourceRunIDs = episodeRuns(episodes[:result.EpisodesProcessed]) }()
	for start := 0; start < len(episodes); start += batchSize {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		end := start + batchSize
		if end > len(episodes) {
			end = len(episodes)
		}
		batch := episodes[start:end]
		result.BatchesAttempted++

		extracted, err := d.extractBatch(ctx, summarizer, batch)
		if err != nil {
			memory.DistillBatchSkipped.Log(ctx, "step", "extract", "first_episode", batch[0].ID, "episodes", len(batch), "agent", d.AgentID, "err", err)
			result.BatchErrors = append(result.BatchErrors, fmt.Errorf("batch starting at episode %d: %w", batch[0].ID, err))
			result.EpisodesProcessed += len(batch)
			result.LastEpisodeID = batch[len(batch)-1].ID
			continue
		}

		result.FactsExtracted += len(extracted)

		ins, reaff, sup, err := d.persistFacts(ctx, summarizer, sumProfile.Model, embedder, string(embProfile.ID), extracted, threshold)
		if err != nil {
			memory.DistillBatchSkipped.Log(ctx, "step", "persist", "first_episode", batch[0].ID, "episodes", len(batch), "agent", d.AgentID, "err", err)
			result.BatchErrors = append(result.BatchErrors, fmt.Errorf("persist for batch starting at episode %d: %w", batch[0].ID, err))
		}
		result.FactsInserted += ins
		result.FactsReaffirmed += reaff
		result.FactsSuperseded += sup
		result.EpisodesProcessed += len(batch)
		result.LastEpisodeID = batch[len(batch)-1].ID
	}

	return result, nil
}

func (d *Distiller) validate() error {
	if d.Router == nil {
		return errors.New("distill: Router required")
	}
	if d.Episodic == nil {
		return errors.New("distill: Episodic store required")
	}
	if d.Semantic == nil {
		return errors.New("distill: Semantic store required")
	}
	if d.AgentID == "" {
		return errors.New("distill: AgentID required")
	}
	return nil
}

func (d *Distiller) summarizerRole() model.Role {
	if d.SummarizerRole != "" {
		return d.SummarizerRole
	}
	return DefaultSummarizerRole
}

func (d *Distiller) summarizerRouter() *model.Router {
	if d.SummarizerRouter != nil {
		return d.SummarizerRouter
	}
	return d.Router
}

func (d *Distiller) embedderRole() model.Role {
	if d.EmbedderRole != "" {
		return d.EmbedderRole
	}
	return DefaultEmbedderRole
}

func episodeRuns(eps []*episodic.Episode) []string {
	var out []string
	for _, e := range eps {
		if e.SourceRunID != "" {
			out = append(out, e.SourceRunID)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (d *Distiller) reinforceImportance(ctx context.Context, id int64, imp int) {
	if imp < 1 || imp > 10 {
		return
	}
	if err := d.Semantic.ReinforceImportance(ctx, id, float64(imp)/10.0); err != nil {
		memory.DistillStepFailed.Log(ctx, "step", "reinforce importance", "fact_id", id, "err", err)
	}
}

type extractedFact struct {
	Fact             string  `json:"fact"`
	Confidence       float64 `json:"confidence"`
	Importance       int     `json:"importance"`
	SourceEpisodeIDs []int64 `json:"source_episode_ids"`
}

func importanceScore(imp int) float64 {
	if imp < 1 || imp > 10 {
		return semantic.DefaultImportance
	}
	return float64(imp) / 10.0
}

type extractedBatch struct {
	Facts []extractedFact `json:"facts"`
}

func (d *Distiller) extractBatch(ctx context.Context, llm model.LLM, batch []*episodic.Episode) ([]extractedFact, error) {
	prompt := buildPrompt(batch)
	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: prompt},
		},
		JSONSchema:  []byte(factsJSONSchema),
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("summarizer: %w", err)
	}
	if resp.Text == "" {
		return nil, errors.New("summarizer returned empty response")
	}
	jsonText := extractJSONObject(resp.Text)
	var out extractedBatch
	if err := json.Unmarshal([]byte(jsonText), &out); err != nil {
		return nil, fmt.Errorf("parse summarizer JSON: %w (response: %q)", err, snippet(resp.Text, 200))
	}
	clean := make([]extractedFact, 0, len(out.Facts))
	batchIDs := make(map[int64]bool, len(batch))
	for _, e := range batch {
		batchIDs[e.ID] = true
	}
	for _, f := range out.Facts {
		if f.Fact == "" {
			continue
		}
		if f.Confidence <= 0 {
			f.Confidence = 0.7
		}
		if f.Confidence > 1 {
			f.Confidence = 1
		}
		valid := make([]int64, 0, len(f.SourceEpisodeIDs))
		for _, id := range f.SourceEpisodeIDs {
			if batchIDs[id] {
				valid = append(valid, id)
			}
		}
		f.SourceEpisodeIDs = valid
		clean = append(clean, f)
	}
	return clean, nil
}

func (d *Distiller) persistFacts(ctx context.Context, summarizer model.LLM, summarizerModel string, embedder model.Embedder, embedderID string, facts []extractedFact, threshold float64) (int, int, int, error) {
	if len(facts) == 0 {
		return 0, 0, 0, nil
	}
	texts := make([]string, len(facts))
	for i, f := range facts {
		texts[i] = f.Fact
	}
	vectors, err := embedder.Embed(ctx, texts)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("embed facts: %w", err)
	}
	if len(vectors) != len(facts) {
		return 0, 0, 0, fmt.Errorf("embedder returned %d vectors for %d facts", len(vectors), len(facts))
	}

	var inserted, reaffirmed, superseded int
	for i, f := range facts {
		if err := ctx.Err(); err != nil {
			return inserted, reaffirmed, superseded, err
		}
		existing, err := d.findClosest(ctx, vectors[i])
		if err != nil {
			return inserted, reaffirmed, superseded, err
		}
		if existing != nil && existing.Score >= threshold {
			if err := d.Semantic.Reaffirm(ctx, existing.Fact.ID); err != nil {
				return inserted, reaffirmed, superseded, fmt.Errorf("reaffirm fact %d: %w", existing.Fact.ID, err)
			}
			d.reinforceImportance(ctx, existing.Fact.ID, f.Importance)
			reaffirmed++
			continue
		}
		var supersedeOldID int64
		if existing != nil && existing.Score >= DefaultBorderlineThreshold && summarizer != nil {
			verdict, aerr := d.classifyBorderline(ctx, summarizer, f.Fact, existing.Fact.Fact)
			if aerr != nil {
				memory.BorderlineUndecided.Log(ctx, "fact_id", existing.Fact.ID, "err", aerr)
			} else {
				switch verdict {
				case verdictSame:
					if err := d.Semantic.Reaffirm(ctx, existing.Fact.ID); err != nil {
						return inserted, reaffirmed, superseded, fmt.Errorf("reaffirm fact %d: %w", existing.Fact.ID, err)
					}
					d.reinforceImportance(ctx, existing.Fact.ID, f.Importance)
					reaffirmed++
					continue
				case verdictSupersedes:
					supersedeOldID = existing.Fact.ID
				case verdictDistinct:
				}
			}
		}
		now := time.Now().UTC()
		newID, err := d.Semantic.Insert(ctx, &semantic.Fact{
			AgentID:        d.AgentID,
			Visibility:     semantic.VisibilityPrivate,
			Fact:           f.Fact,
			SourceEpisodes: f.SourceEpisodeIDs,
			SourceRunIDs:   d.sourceRunIDs(ctx, f.SourceEpisodeIDs),
			Confidence:     f.Confidence,
			EmbedderID:     embedderID,
			Embedding:      vectors[i],
			OriginJob:      "distill",
			OriginModel:    summarizerModel,
		})
		if err != nil {
			return inserted, reaffirmed, superseded, fmt.Errorf("insert fact: %w", err)
		}
		newSig := semantic.Signals{FactID: newID, Importance: importanceScore(f.Importance), ConfirmCount: 1}
		if supersedeOldID != 0 {
			newSig.ValidFrom = now
		}
		if serr := d.Semantic.UpsertSignals(ctx, newSig); serr != nil {
			memory.DistillStepFailed.Log(ctx, "step", "seed importance", "fact_id", newID, "err", serr)
		}
		if supersedeOldID != 0 {
			if serr := d.Semantic.SetValidTo(ctx, supersedeOldID, now); serr != nil {
				memory.DistillStepFailed.Log(ctx, "step", "close validity", "fact_id", supersedeOldID, "err", serr)
			}
			if serr := d.Semantic.Supersede(ctx, supersedeOldID, newID); serr != nil {
				memory.DistillStepFailed.Log(ctx, "step", "supersede", "fact_id", supersedeOldID, "by", newID, "err", serr)
			} else {
				superseded++
			}
		}
		inserted++
	}
	return inserted, reaffirmed, superseded, nil
}

func (d *Distiller) sourceRunIDs(ctx context.Context, episodeIDs []int64) []string {
	if d.Episodic == nil || len(episodeIDs) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(episodeIDs))
	for _, id := range episodeIDs {
		ep, err := d.Episodic.Get(ctx, id)
		if err == nil && ep.SourceRunID != "" {
			set[ep.SourceRunID] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

type borderlineVerdict int

const (
	verdictDistinct borderlineVerdict = iota
	verdictSame
	verdictSupersedes
)

const restatementSystemPrompt = `You compare a NEW memory fact to an EXISTING one about a user/project and choose exactly one verdict:
- "same": they express the SAME underlying claim (one may be reworded, or more/less specific).
- "supersedes": NEW CONTRADICTS EXISTING about the same subject and is the newer truth — the world changed (e.g. employer changed, a deadline moved, an endpoint/value/version switched). NEW replaces EXISTING.
- "distinct": they are different claims that merely share vocabulary.

Respond with JSON only: {"verdict": "same" | "supersedes" | "distinct"}.`

const restatementJSONSchema = `{"type":"object","properties":{"verdict":{"type":"string","enum":["same","supersedes","distinct"]}},"required":["verdict"]}`

func (d *Distiller) classifyBorderline(ctx context.Context, llm model.LLM, candidate, existing string) (borderlineVerdict, error) {
	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: restatementSystemPrompt},
			{Role: "user", Content: fmt.Sprintf("EXISTING: %s\nNEW: %s\n\nVerdict for NEW relative to EXISTING?", existing, candidate)},
		},
		JSONSchema:  []byte(restatementJSONSchema),
		Temperature: 0,
	})
	if err != nil {
		return verdictDistinct, fmt.Errorf("summarizer: %w", err)
	}
	if resp.Text == "" {
		return verdictDistinct, errors.New("summarizer returned empty")
	}
	var out struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(extractJSONObject(resp.Text)), &out); err != nil {
		return verdictDistinct, fmt.Errorf("parse adjudication: %w (%q)", err, snippet(resp.Text, 120))
	}
	switch out.Verdict {
	case "same":
		return verdictSame, nil
	case "supersedes":
		return verdictSupersedes, nil
	default:
		return verdictDistinct, nil
	}
}

type closestHit struct {
	Fact  *semantic.Fact
	Score float64
}

func (d *Distiller) findClosest(ctx context.Context, embedding []float32) (*closestHit, error) {
	hits, err := d.Semantic.Search(ctx, semantic.Query{
		AgentIDs:  []string{d.AgentID},
		Embedding: embedding,
		K:         1,
	})
	if err != nil {
		return nil, fmt.Errorf("search semantic: %w", err)
	}
	if len(hits) == 0 {
		return nil, nil
	}
	sim := cosineSim(embedding, hits[0].Fact.Embedding)
	return &closestHit{Fact: hits[0].Fact, Score: sim}, nil
}

func snippet(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func extractJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return strings.TrimSpace(s)
	}
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return s[start:]
}
