package eval

import (
	"fmt"
	"strings"
)

// TurnStats is what one live task's turn cost (TEN-684). ToolDefTokens is the
// assembler's count of the tool definitions sent with the first model call. A
// turn that ran out of time ends with an answer written on a fresh context:
// that call is counted, its tokens are not.
type TurnStats struct {
	ModelCalls       int `json:"model_calls"`
	ToolCalls        int `json:"tool_calls"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	ToolDefTokens    int `json:"tool_def_tokens"`
	// SkillsTokens estimates the skills section of the system prompt (four
	// characters a token); 0 when no skill was picked (TEN-688).
	SkillsTokens int `json:"skills_tokens"`
}

// TaskResult is one task's scoring outcome. Phase 1 shipped binary
// pass/fail; Phase 2 adds graded scores from the judge; Phase 4 adds
// pass^k aggregation and bootstrap CI. The shape stays additive across
// phases — old consumers ignore new fields.
type TaskResult struct {
	TaskID         string                  `json:"task_id"`
	Category       string                  `json:"category"`
	Passed         bool                    `json:"passed"`
	Score          float64                 `json:"score"` // 0-100
	Failures       []string                `json:"failures,omitempty"`
	ElapsedMS      int64                   `json:"elapsed_ms"`
	JudgeScore     int                     `json:"judge_score,omitempty"`     // 1-5 anchored, 0 if no judge ran
	JudgeReasoning string                  `json:"judge_reasoning,omitempty"` // judge's one-sentence rationale
	RouteMetrics   *RouteClassifierMetrics `json:"route_metrics,omitempty"`
	// Stats is what a live task's turn cost, when the runner reports it.
	Stats *TurnStats `json:"stats,omitempty"`
	// Response and Calls are a failed tool-loop task's answer (clipped) and
	// the tools it called with their arguments, so a failure can be read
	// later. Other subsets leave them out: their tasks work on the operator's
	// own memory and files, and a tool-loop task only on fixtures, though a
	// model that strays can still read other files.
	Response string   `json:"response,omitempty"`
	Calls    []string `json:"calls,omitempty"`
	// Ungraded marks a task whose gate passed but whose judge was unusable
	// even after a retry (TEN-197). Excluded from pass/fail aggregates,
	// baselines, and baseline pairing — grader infrastructure must never
	// move the score or the trend.
	Ungraded bool `json:"ungraded,omitempty"`
	// ErrorClass names WHY a run-level failure happened, so infrastructure
	// outages stop scoring as agent failures: "quota" (provider balance /
	// weekly token budget), "endpoint" (backend unreachable), "ratelimit",
	// "harness" (agent factory broke before the task started). Set together
	// with Ungraded for those classes; empty for genuine agent failures.
	// Motivation: 12 of 28 failures on 2026-08-24 were "claudecode weekly
	// token budget exhausted" scored as 12 zeros - Overall fell 64.8 to 41.4
	// overnight with no agent change.
	ErrorClass string `json:"error_class,omitempty"`
	// Skipped marks a task this run's environment cannot attempt: a
	// must_call tool is absent from the live toolset (TEN-198). Same
	// exclusion discipline as Ungraded; SkipReason names the tool.
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
	// Rollouts/RolloutsPassed carry pass^k when a task ran k>1 GRADED rollouts
	// (TEN-286): pass^k = RolloutsPassed/Rollouts. Both are omitted for the
	// default single-rollout case so existing baselines stay byte-identical.
	// Skipped/Ungraded rollouts are excluded from the denominator, mirroring
	// aggregate()'s pass/fail discipline.
	Rollouts       int `json:"rollouts,omitempty"`
	RolloutsPassed int `json:"rollouts_passed,omitempty"`
}

// RouteClassifierMetrics are the measured values behind a route_classifier
// task's numeric verdict. Rates use the complete hand-labeled suite as their
// denominator, so parse failures cannot make agreement look better.
type RouteClassifierMetrics struct {
	Samples            int     `json:"samples"`
	Attempts           int     `json:"attempts"`
	ParseSuccesses     int     `json:"parse_successes"`
	LabelAgreements    int     `json:"label_agreements"`
	ParseSuccessRate   float64 `json:"parse_success_rate"`
	LabelAgreementRate float64 `json:"label_agreement_rate"`
	P95LatencyMS       float64 `json:"p95_latency_ms"`
}

// ScoreFixture runs the deterministic gate against a fixture and
// returns the result. No LLM judge in Phase 1 — that lands in Phase 2.
func ScoreFixture(t *Task) TaskResult {
	res := TaskResult{
		TaskID:   t.ID,
		Category: t.Category,
		Passed:   true,
		Score:    100,
	}

	gate := evalGate(t.Expected, fixtureCalls(t.Fixture), t.Fixture.Response)
	if len(gate) > 0 {
		res.Passed = false
		res.Score = 0
		res.Failures = gate
	}
	return res
}

// fixtureCalls converts the fixture's tool calls into the same shape
// the live runner will use — keeps the gate logic uniform across modes.
func fixtureCalls(f *Fixture) []callRecord {
	if f == nil {
		return nil
	}
	out := make([]callRecord, len(f.ToolCalls))
	for i, c := range f.ToolCalls {
		out[i] = callRecord{tool: c.Tool, args: c.Args, result: c.Result}
	}
	return out
}

// callRecord is the internal-only shape the scorer reads. Decoupled
// from FixtureToolCall so Phase 2 can populate it from agent.Event
// stream without changing the scorer's signature.
type callRecord struct {
	tool   string
	args   string // JSON; substring-matched against ExpectedToolCall.ArgsContain
	result string // substring-matched against ExpectedToolCall.ResultContains
}

// evalGate runs the must_call / must_not_call / response_substring_any
// checks. Returns a list of human-readable failure descriptions; empty
// list means the gate passed.
func evalGate(exp Expected, calls []callRecord, response string) []string {
	var fail []string

	// must_call: every expected call must match SOME real call.
	for _, want := range exp.MustCall {
		if !findMatchingCall(want, calls) {
			msg := fmt.Sprintf("must_call: %s with args containing %v", want.Tool, want.ArgsContain)
			if len(want.ResultContains) > 0 {
				msg += fmt.Sprintf(" and a result containing %v", want.ResultContains)
			}
			fail = append(fail, msg+" not found")
		}
	}

	// must_not_call: none of these may appear.
	if len(exp.MustNotCall) > 0 {
		banned := make(map[string]struct{}, len(exp.MustNotCall))
		for _, b := range exp.MustNotCall {
			banned[b] = struct{}{}
		}
		for _, c := range calls {
			if _, hit := banned[c.tool]; hit {
				fail = append(fail, fmt.Sprintf("must_not_call: %s was called (forbidden)", c.tool))
			}
		}
	}

	// response_substring_any: at least one of the listed substrings must appear (case-insensitive).
	if len(exp.ResponseSubstrAny) > 0 {
		lowResp := strings.ToLower(response)
		matched := false
		for _, s := range exp.ResponseSubstrAny {
			if strings.Contains(lowResp, strings.ToLower(s)) {
				matched = true
				break
			}
		}
		if !matched {
			fail = append(fail, fmt.Sprintf("response_substring_any: none of %v found in response", exp.ResponseSubstrAny))
		}
	}

	return fail
}

// findMatchingCall returns true when at least one real call has the
// right tool name AND its args string contains every required substring.
func findMatchingCall(want ExpectedToolCall, calls []callRecord) bool {
	for _, c := range calls {
		if c.tool != want.Tool {
			continue
		}
		if argsContainAll(c.args, want.ArgsContain) && argsContainAll(c.result, want.ResultContains) {
			return true
		}
	}
	return false
}

// argsContainAll checks that every required substring is present in the
// args (case-insensitive). If args is valid JSON we still substring-
// match the raw text — JSON-equivalence would be over-strict for what
// the rubric is asking ("did the call mention X?").
func argsContainAll(args string, needles []string) bool {
	if len(needles) == 0 {
		return true
	}
	low := strings.ToLower(args)
	for _, n := range needles {
		if !strings.Contains(low, strings.ToLower(n)) {
			return false
		}
	}
	return true
}
