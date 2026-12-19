package improve

import (
	"context"
	"fmt"

	"tenant/internal/memory/distill"
)

type DistillJob struct {
	Distiller *distill.Distiller
	Meta      *Meta

	AgentID string
}

func NewDistillJob(d *distill.Distiller, m *Meta, agentID string) *DistillJob {
	return &DistillJob{Distiller: d, Meta: m, AgentID: agentID}
}

func (j *DistillJob) Name() string { return "distill" }

func (j *DistillJob) cursorKey() string {
	return "distill_cursor:" + j.AgentID
}

func (j *DistillJob) Run(ctx context.Context) (JobResult, error) {
	if j.Distiller == nil {
		return JobResult{}, fmt.Errorf("distilljob: nil Distiller")
	}
	if j.Meta == nil {
		return JobResult{}, fmt.Errorf("distilljob: nil Meta")
	}

	cursor, _, err := j.Meta.GetInt64(ctx, j.cursorKey())
	if err != nil {
		return JobResult{}, fmt.Errorf("distilljob: read cursor: %w", err)
	}

	res, err := j.Distiller.Run(ctx, cursor)
	if err != nil {
		return JobResult{
			Summary: fmt.Sprintf("distill failed at cursor %d: %v", cursor, err),
		}, err
	}

	if res.LastEpisodeID > cursor {
		if setErr := j.Meta.SetInt64(ctx, j.cursorKey(), res.LastEpisodeID); setErr != nil {
			return JobResult{
				Summary: fmt.Sprintf("distilled %d episodes but failed to persist cursor: %v",
					res.EpisodesProcessed, setErr),
			}, setErr
		}
	}

	changed := res.FactsInserted > 0 || res.FactsReaffirmed > 0
	summary := fmt.Sprintf(
		"processed %d episodes, %d facts (%d new, %d reaffirmed), %d batch errors; cursor %d → %d",
		res.EpisodesProcessed, res.FactsExtracted, res.FactsInserted, res.FactsReaffirmed,
		len(res.BatchErrors), cursor, res.LastEpisodeID,
	)
	return JobResult{
		Summary:    summary,
		Changed:    changed,
		SourceRuns: res.SourceRunIDs,
		Details: map[string]any{
			"episodes_processed": res.EpisodesProcessed,
			"facts_extracted":    res.FactsExtracted,
			"facts_inserted":     res.FactsInserted,
			"facts_reaffirmed":   res.FactsReaffirmed,
			"batch_errors":       len(res.BatchErrors),
			"cursor_from":        cursor,
			"cursor_to":          res.LastEpisodeID,
		},
	}, nil
}
