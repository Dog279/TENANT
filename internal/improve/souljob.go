package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

type SoulSignal struct {
	Episodes []*episodic.Episode
	Acks     int
	Undos    int
}

type SoulProposer interface {
	Propose(ctx context.Context, current *soul.Soul, sig SoulSignal) (changed bool, reason string, instructions []string, err error)
}

type SoulScorer interface {
	Score(ctx context.Context, candidate *soul.Soul) (regressed bool, delta float64, err error)
}

type SoulNudgeJob struct {
	Episodic *episodic.Store
	AgentID  string
	BaseDir  string
	Proposer SoulProposer
	Scorer   SoulScorer
	MinAcks  int
	Scan     int
}

func (j *SoulNudgeJob) Name() string { return "soul-nudge" }

func (j *SoulNudgeJob) Run(ctx context.Context) (JobResult, error) {
	if j.Episodic == nil || j.Proposer == nil {
		return JobResult{}, fmt.Errorf("soul-nudge: Episodic and Proposer required")
	}
	if j.AgentID == "" || j.BaseDir == "" {
		return JobResult{}, fmt.Errorf("soul-nudge: AgentID and BaseDir required")
	}
	minAcks := j.MinAcks
	if minAcks <= 0 {
		minAcks = 3
	}
	scan := j.Scan
	if scan <= 0 {
		scan = 100
	}

	acks, undos, err := j.Episodic.FeedbackStats(ctx, j.AgentID, scan)
	if err != nil {
		return JobResult{}, fmt.Errorf("soul-nudge: feedback stats: %w", err)
	}
	if acks < minAcks {
		return JobResult{Summary: fmt.Sprintf("soul-nudge: insufficient signal (%d/%d acks) — skip", acks, minAcks)}, nil
	}

	cur, err := soul.Load(j.BaseDir, j.AgentID)
	if err != nil {
		return JobResult{Summary: "soul-nudge: no soul to refine yet"}, nil
	}

	eps, err := j.Episodic.List(ctx, episodic.ListFilter{AgentIDs: []string{j.AgentID}, Limit: scan})
	if err != nil {
		return JobResult{}, fmt.Errorf("soul-nudge: list episodes: %w", err)
	}

	changed, reason, instrs, err := j.Proposer.Propose(ctx, cur, SoulSignal{Episodes: eps, Acks: acks, Undos: undos})
	if err != nil {
		return JobResult{Summary: "soul-nudge: propose failed: " + err.Error()}, err
	}
	if !changed || len(instrs) == 0 {
		return JobResult{Summary: "soul-nudge: no worthwhile change proposed"}, nil
	}

	cand := *cur
	cand.Instructions = soul.Instructions{Items: append([]string(nil), instrs...)}

	if j.Scorer == nil {
		return JobResult{Summary: "soul-nudge: no fitness scorer (model offline) — not proposing"}, nil
	}
	regressed, delta, serr := j.Scorer.Score(ctx, &cand)
	if serr != nil {
		SoulScoreFailed.Log(ctx, "err", serr)
		return JobResult{Summary: "soul-nudge: scoring unavailable — not proposing (" + serr.Error() + ")"}, nil
	}
	if regressed {
		return JobResult{
			Summary: fmt.Sprintf("soul-nudge: candidate regressed (Δ %+.1f) — discarded", delta),
			Details: map[string]any{"regressed": true, "delta": delta},
		}, nil
	}

	id, perr := soul.ProposeEdit(j.BaseDir, j.AgentID, reason, &cand)
	if perr != nil {
		return JobResult{Summary: "soul-nudge: propose-edit failed: " + perr.Error()}, perr
	}
	return JobResult{
		Summary: fmt.Sprintf("soul-nudge: queued soul proposal %q (Δ %+.1f) for review — accept via /memory soul", id, delta),
		Changed: true,
		Details: map[string]any{"proposal_id": id, "delta": delta, "reason": reason, "instructions": len(instrs)},
	}, nil
}

const soulNudgeSystem = `You refine an AI agent's OPERATING INSTRUCTIONS — the short rules it follows on every turn. You are given the current instructions and a sample of recent turns labelled with the operator's feedback (✓ = they were happy, ✗ = they were not). Propose a REFINED instruction list that better matches what earns ✓ and avoids what earns ✗.

Rules:
- Only propose a change if there is CLEAR, SAFE evidence for it. If the current instructions are already fine, return {"change": false}.
- Keep the list tight (≤ 8 items), each a single imperative rule. Preserve good existing rules; add/refine sparingly.
- Never add rules that weaken safety, bypass approvals, or contradict the agent's role.

Respond with JSON only:
{"change": true, "reason": "<one line: what you changed and why>", "instructions": ["rule 1", "rule 2", ...]}
{"change": false}`

const soulNudgeSchema = `{"type":"object","properties":{"change":{"type":"boolean"},"reason":{"type":"string"},"instructions":{"type":"array","items":{"type":"string"}}},"required":["change"]}`

func NewLLMSoulProposer(r *model.Router) SoulProposer {
	return llmSoulProposer{Router: r}
}

type llmSoulProposer struct {
	Router     *model.Router
	Role       model.Role
	MaxSamples int
}

func (p llmSoulProposer) Propose(ctx context.Context, current *soul.Soul, sig SoulSignal) (bool, string, []string, error) {
	if p.Router == nil {
		return false, "", nil, fmt.Errorf("soul-nudge: nil Router")
	}
	role := p.Role
	if role == "" {
		role = model.RoleSummarizer
	}
	llm, prof, err := p.Router.LLMForRole(ctx, role)
	if err != nil {
		return false, "", nil, fmt.Errorf("soul-nudge: resolve model: %w", err)
	}

	maxN := p.MaxSamples
	if maxN <= 0 {
		maxN = 16
	}
	var b strings.Builder
	b.WriteString("Current operating instructions:\n")
	if len(current.Instructions.Items) == 0 {
		b.WriteString("  (none)\n")
	}
	for i, it := range current.Instructions.Items {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, it)
	}
	b.WriteString("\nRecent turns with feedback (most recent last):\n")
	shown := 0
	for _, e := range sig.Episodes {
		if e.UserFeedback == "" {
			continue
		}
		mark := "✓"
		if e.UserFeedback == episodic.FeedbackUndo {
			mark = "✗"
		}
		fmt.Fprintf(&b, "  %s %s\n", mark, clip(strings.Join(strings.Fields(e.Prompt), " "), 100))
		shown++
		if shown >= maxN {
			break
		}
	}
	if shown == 0 {
		b.WriteString("  (no labelled turns)\n")
	}

	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: soulNudgeSystem},
			{Role: "user", Content: b.String()},
		},
		JSONSchema:  []byte(soulNudgeSchema),
		Temperature: 0.2,
	})
	if err != nil {
		return false, "", nil, fmt.Errorf("soul-nudge: model: %w", err)
	}
	if strings.TrimSpace(resp.Text) == "" {
		return false, "", nil, fmt.Errorf("soul-nudge: empty model response")
	}
	var out struct {
		Change       bool     `json:"change"`
		Reason       string   `json:"reason"`
		Instructions []string `json:"instructions"`
	}
	if jerr := json.Unmarshal([]byte(firstJSONObject(resp.Text)), &out); jerr != nil {
		return false, "", nil, fmt.Errorf("soul-nudge: parse: %w (%q)", jerr, clip(resp.Text, 160))
	}
	if !out.Change {
		return false, "", nil, nil
	}
	clean := make([]string, 0, len(out.Instructions))
	for _, it := range out.Instructions {
		if s := strings.TrimSpace(it); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return false, "", nil, nil
	}
	reason := strings.TrimSpace(out.Reason)
	if reason == "" {
		reason = "refined operating instructions from recent feedback"
	}
	if prof.Model != "" {
		reason = fmt.Sprintf("%s [proposed by %s]", reason, prof.Model)
	}
	return true, reason, clean, nil
}
