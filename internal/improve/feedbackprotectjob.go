package improve

import (
	"context"
	"fmt"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
)

type FeedbackProtectionJob struct {
	Semantic *semantic.Store
	Episodic *episodic.Store
	AgentID  string
	MaxFacts int
}

const defaultFeedbackProtectMaxFacts = 2000

func (j *FeedbackProtectionJob) Name() string { return "feedback-protect" }

func (j *FeedbackProtectionJob) Run(ctx context.Context) (JobResult, error) {
	if j.Semantic == nil || j.Episodic == nil {
		return JobResult{}, fmt.Errorf("feedback-protect: nil store")
	}
	if j.AgentID == "" {
		return JobResult{}, fmt.Errorf("feedback-protect: empty AgentID")
	}

	ackedIDs, err := j.Episodic.AckedEpisodeIDs(ctx, j.AgentID)
	if err != nil {
		return JobResult{}, fmt.Errorf("feedback-protect: acked ids: %w", err)
	}
	if len(ackedIDs) == 0 {
		return JobResult{Summary: "feedback-protect: no acked episodes"}, nil
	}
	acked := make(map[int64]bool, len(ackedIDs))
	for _, id := range ackedIDs {
		acked[id] = true
	}

	limit := j.MaxFacts
	if limit <= 0 {
		limit = defaultFeedbackProtectMaxFacts
	}
	facts, err := j.Semantic.List(ctx, semantic.ListFilter{AgentIDs: []string{j.AgentID}, Limit: limit})
	if err != nil {
		return JobResult{}, fmt.Errorf("feedback-protect: list facts: %w", err)
	}

	var candidateIDs []int64
	candidate := map[int64]bool{}
	for _, f := range facts {
		for _, ep := range f.SourceEpisodes {
			if acked[ep] {
				candidateIDs = append(candidateIDs, f.ID)
				candidate[f.ID] = true
				break
			}
		}
	}
	if len(candidateIDs) == 0 {
		return JobResult{Summary: "feedback-protect: no facts sourced from acked turns"}, nil
	}

	sigs, err := j.Semantic.SignalsBatch(ctx, candidateIDs)
	if err != nil {
		return JobResult{}, fmt.Errorf("feedback-protect: signals: %w", err)
	}
	promoted := 0
	for _, id := range candidateIDs {
		if sigs[id].Protected {
			continue
		}
		if serr := j.Semantic.SetProtected(ctx, id, true); serr != nil {
			StepFailed.Log(ctx, "job", j.Name(), "step", "protect", "fact_id", id, "err", serr)
			continue
		}
		promoted++
	}

	return JobResult{
		Changed: promoted > 0,
		Summary: fmt.Sprintf("feedback-protect: promoted %d fact(s) from %d acked turn(s)", promoted, len(ackedIDs)),
		Details: map[string]any{
			"promoted":       promoted,
			"acked_episodes": len(ackedIDs),
			"candidates":     len(candidateIDs),
		},
	}, nil
}
