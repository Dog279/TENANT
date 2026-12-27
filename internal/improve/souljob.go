package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

type SoulSignal struct {
	Cases []Case
	Acks  int
	Undos int
}

type SoulProposer interface {
	Propose(ctx context.Context, current *soul.Soul, sig SoulSignal) (changed bool, reason string, instructions []string, err error)
}

type SoulScorer interface {
	Score(ctx context.Context, candidate *soul.Soul) (regressed bool, delta float64, err error)
}

type SoulNudgeJob struct {
	Episodic *episodic.Store
	Runs     *runtrace.Store
	AgentID  string
	BaseDir  string
	Proposer SoulProposer
	Scorer   SoulScorer
	MinAcks  int
	Scan     int
	Bodies   bool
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

	cases, err := Evidence{Episodic: j.Episodic, Runs: j.Runs, AgentID: j.AgentID, Scan: scan, Bodies: j.Bodies}.Collect(ctx)
	if err != nil {
		return JobResult{}, fmt.Errorf("soul-nudge: %w", err)
	}

	changed, reason, instrs, err := j.Proposer.Propose(ctx, cur, SoulSignal{Cases: cases, Acks: acks, Undos: undos})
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
		Summary:    fmt.Sprintf("soul-nudge: queued soul proposal %q (Δ %+.1f) for review — accept via /memory soul", id, delta),
		Changed:    true,
		SourceRuns: caseRuns(cases),
		Details:    map[string]any{"proposal_id": id, "delta": delta, "reason": reason, "instructions": len(instrs)},
	}, nil
}

const soulNudgeSystem = `You refine an AI agent's OPERATING INSTRUCTIONS — the short rules it follows on every turn. You are given the current instructions and CASES from its recent work, the most troubled first. Each case shows the request, the steps the agent took, its answer, and the signals on it: the operator marked the turn good or bad, the run failed or was cut short, tool calls failed or were denied, sub-agents failed. Propose a REFINED instruction list that would have prevented the problems you see and keeps what worked.

Rules:
- Only propose a change if there is CLEAR, SAFE evidence for it in the cases, and say which cases in the reason. If the current instructions are already fine, return {"change": false}.
- Fix what the agent controls: how it plans, checks its work, uses its tools and reports. Do not write a rule about the content of one case.
- Keep the list tight (≤ 8 items), each a single imperative rule. Preserve good existing rules; add/refine sparingly.
- Never add rules that weaken safety, bypass approvals, or contradict the agent's role. A denied tool call is the system working: never propose a way around it.

Respond with JSON only:
{"change": true, "reason": "<one line: what you changed and why>", "instructions": ["rule 1", "rule 2", ...]}
{"change": false}`

const soulNudgeSchema = `{"type":"object","properties":{"change":{"type":"boolean"},"reason":{"type":"string"},"instructions":{"type":"array","items":{"type":"string"}}},"required":["change"]}`

func NewLLMSoulProposer(r *model.Router) SoulProposer {
	return llmSoulProposer{Router: r}
}

type llmSoulProposer struct {
	Router *model.Router
	Role   model.Role
}

func soulNudgeInput(current *soul.Soul, sig SoulSignal, maxChars int) string {
	var b strings.Builder
	b.WriteString("Current operating instructions:\n")
	if len(current.Instructions.Items) == 0 {
		b.WriteString("  (none)\n")
	}
	for i, it := range current.Instructions.Items {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, it)
	}
	fmt.Fprintf(&b, "\nOperator feedback on recent turns: %d marked good, %d marked bad.\n\nCASES:\n\n", sig.Acks, sig.Undos)
	if len(sig.Cases) == 0 {
		b.WriteString("(no recent turns)\n")
	}
	b.WriteString(RenderCases(sig.Cases, maxChars))
	return b.String()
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

	budget := evidenceMaxChars
	if prof.ContextLength > 0 {
		budget = min(budget, prof.ContextLength*2)
	}
	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: soulNudgeSystem},
			{Role: "user", Content: soulNudgeInput(current, sig, budget)},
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
