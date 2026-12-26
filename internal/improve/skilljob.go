package improve

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
)

type SkillInductionJob struct {
	Episodic *episodic.Store
	Skills   *skills.Store
	Embedder model.Embedder
	AgentID  string
	MinOccur int
	Scan     int

	AutoAccept   func() string
	TrustMinAcks int
	TrustWindow  int
	HoldForCheck bool
	BeforeLive   func(context.Context) error
}

func (j *SkillInductionJob) beforeLive(ctx context.Context) error {
	if j.BeforeLive == nil {
		return nil
	}
	return j.BeforeLive(ctx)
}

func (j *SkillInductionJob) embed(ctx context.Context, text string) []float32 {
	if j.Embedder == nil {
		return nil
	}
	v, err := j.Embedder.Embed(ctx, []string{text})
	if err != nil || len(v) != 1 {
		return nil
	}
	return v[0]
}

func (j *SkillInductionJob) AutoAcceptOK(ctx context.Context) bool {
	ok, _ := j.autoAcceptOK(ctx)
	return ok
}

func (j *SkillInductionJob) autoAcceptOK(ctx context.Context) (bool, string) {
	if j.HoldForCheck {
		return false, "checked first"
	}
	mode := "off"
	if j.AutoAccept != nil {
		mode = strings.ToLower(strings.TrimSpace(j.AutoAccept()))
	}
	switch mode {
	case "on":
		return true, mode
	case "trusted":
		minAcks := j.TrustMinAcks
		if minAcks <= 0 {
			minAcks = 5
		}
		win := j.TrustWindow
		if win <= 0 {
			win = 20
		}
		acks, undos, err := j.Episodic.FeedbackStats(ctx, j.AgentID, win)
		return err == nil && undos == 0 && acks >= minAcks, mode
	default:
		return false, "off"
	}
}

func (j *SkillInductionJob) Name() string { return "skill-induction" }

func (j *SkillInductionJob) Run(ctx context.Context) (JobResult, error) {
	if j.Episodic == nil || j.Skills == nil {
		return JobResult{}, fmt.Errorf("skilljob: Episodic and Skills required")
	}
	min := j.MinOccur
	if min <= 0 {
		min = 3
	}
	scan := j.Scan
	if scan <= 0 {
		scan = 300
	}
	eps, err := j.Episodic.Recent(ctx, j.AgentID, scan)
	if err != nil {
		return JobResult{}, fmt.Errorf("skilljob: recent episodes: %w", err)
	}

	type group struct {
		count   int
		tools   []string
		example string
		runIDs  map[string]struct{}
	}
	sigs := map[string]*group{}
	for _, e := range eps {
		if e.Outcome == episodic.OutcomeError || len(e.ToolCalls) < 2 {
			continue
		}
		names := make([]string, 0, len(e.ToolCalls))
		for _, tc := range e.ToolCalls {
			names = append(names, tc.Name)
		}
		sig := strings.Join(names, " → ")
		g := sigs[sig]
		if g == nil {
			g = &group{tools: names, example: e.Prompt, runIDs: map[string]struct{}{}}
			sigs[sig] = g
		}
		g.count++
		if e.SourceRunID != "" {
			g.runIDs[e.SourceRunID] = struct{}{}
		}
	}

	existing := map[string]bool{}
	if cur, err := j.Skills.List(ctx, skills.ListFilter{AgentID: j.AgentID, IncludeDisabled: true}); err == nil {
		for _, sk := range cur {
			existing[sk.Name] = true
		}
	}

	autoAccept, mode := j.autoAcceptOK(ctx)
	status, enabled, source := skills.StatusProposed, false, "induction"
	if autoAccept {
		status, enabled, source = skills.StatusLive, true, "auto-accept"
	}

	proposed, accepted := 0, 0
	var sourceRuns []string
	for sig, g := range sigs {
		if g.count < min {
			continue
		}
		name := "auto: " + sig
		if existing[name] {
			continue
		}
		desc := fmt.Sprintf("Recurring approach (seen %d×) for tasks like: %q", g.count, clipStr(g.example, 80))
		recipe := "Follow these tools in order: " + strings.Join(g.tools, " → ")
		sourceRunIDs := make([]string, 0, len(g.runIDs))
		for id := range g.runIDs {
			sourceRunIDs = append(sourceRunIDs, id)
		}
		sort.Strings(sourceRunIDs)
		if autoAccept && accepted == 0 {
			if err := j.beforeLive(ctx); err != nil {
				return JobResult{}, fmt.Errorf("skilljob: nothing went live: %w", err)
			}
		}
		if _, err := j.Skills.UpsertWithSource(ctx, &skills.Skill{
			AgentID: j.AgentID, Name: name, Description: desc, Recipe: recipe,
			Status: status, Enabled: enabled, Embedding: j.embed(ctx, name+": "+desc), SourceRunIDs: sourceRunIDs,
		}, source); err == nil {
			sourceRuns = append(sourceRuns, sourceRunIDs...)
			if autoAccept {
				accepted++
			} else {
				proposed++
			}
		}
	}
	var summary string
	if autoAccept {
		summary = fmt.Sprintf("scanned %d episode(s), AUTO-ACCEPTED %d new skill(s) (mode=%s) — live now", len(eps), accepted, mode)
	} else {
		summary = fmt.Sprintf("scanned %d episode(s), proposed %d new skill(s) for review", len(eps), proposed)
	}
	sort.Strings(sourceRuns)
	return JobResult{
		Summary:    summary,
		Changed:    proposed+accepted > 0,
		SourceRuns: slices.Compact(sourceRuns),
		Details:    map[string]any{"scanned": len(eps), "proposed": proposed, "auto_accepted": accepted, "auto_accept_mode": mode},
	}, nil
}

func clipStr(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
