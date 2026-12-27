package eval

import (
	"fmt"
	"slices"
	"strings"
)

type TurnStats struct {
	ModelCalls       int `json:"model_calls"`
	ToolCalls        int `json:"tool_calls"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	ToolDefTokens    int `json:"tool_def_tokens"`
	SkillsTokens     int `json:"skills_tokens"`

	ToolCallsByName    map[string]int `json:"tool_calls_by_name,omitempty"`
	ScriptCalls        int            `json:"script_calls"`
	ScriptRefused      int            `json:"script_refused"`
	ScriptSyntaxErrors int            `json:"script_syntax_errors"`
	ScriptErrors       []string       `json:"script_errors,omitempty"`
	EgressBlocked      int            `json:"egress_blocked"`
}

type TaskResult struct {
	TaskID         string                  `json:"task_id"`
	Category       string                  `json:"category"`
	Passed         bool                    `json:"passed"`
	Score          float64                 `json:"score"`
	Failures       []string                `json:"failures,omitempty"`
	ElapsedMS      int64                   `json:"elapsed_ms"`
	JudgeScore     int                     `json:"judge_score,omitempty"`
	JudgeReasoning string                  `json:"judge_reasoning,omitempty"`
	Points         []PointResult           `json:"points,omitempty"`
	Delivered      []string                `json:"delivered,omitempty"`
	Kept           string                  `json:"kept,omitempty"`
	Compared       bool                    `json:"compared,omitempty"`
	RouteMetrics   *RouteClassifierMetrics `json:"route_metrics,omitempty"`
	Stats          *TurnStats              `json:"stats,omitempty"`
	Response       string                  `json:"response,omitempty"`
	Calls          []string                `json:"calls,omitempty"`
	Ungraded       bool                    `json:"ungraded,omitempty"`
	ErrorClass     string                  `json:"error_class,omitempty"`
	Skipped        bool                    `json:"skipped,omitempty"`
	SkipReason     string                  `json:"skip_reason,omitempty"`
	Rollouts       int                     `json:"rollouts,omitempty"`
	RolloutsPassed int                     `json:"rollouts_passed,omitempty"`
}

type RouteClassifierMetrics struct {
	Samples            int     `json:"samples"`
	Attempts           int     `json:"attempts"`
	ParseSuccesses     int     `json:"parse_successes"`
	LabelAgreements    int     `json:"label_agreements"`
	ParseSuccessRate   float64 `json:"parse_success_rate"`
	LabelAgreementRate float64 `json:"label_agreement_rate"`
	P95LatencyMS       float64 `json:"p95_latency_ms"`
}

func ScoreFixture(t *Task) TaskResult {
	res := TaskResult{
		TaskID:   t.ID,
		Category: t.Category,
		Passed:   true,
		Score:    100,
	}

	gate := append(evalGate(t.Expected, fixtureCalls(t.Fixture), t.Fixture.Response), stateGate(t.Expected, t.Fixture.FinalState)...)
	if len(gate) > 0 {
		res.Passed = false
		res.Score = 0
		res.Failures = gate
	}
	return res
}

func stateGate(exp Expected, got []string) []string {
	if len(exp.FinalState) == 0 {
		return nil
	}
	want := slices.Sorted(slices.Values(exp.FinalState))
	have := slices.Sorted(slices.Values(got))
	if slices.Equal(want, have) {
		return nil
	}
	return []string{fmt.Sprintf("final_state: the fixture holds %q, want %q", have, want)}
}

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

type callRecord struct {
	tool   string
	args   string
	result string
}

func evalGate(exp Expected, calls []callRecord, response string) []string {
	var fail []string

	for _, want := range exp.MustCall {
		if !findMatchingCall(want, calls) {
			msg := fmt.Sprintf("must_call: %s with args containing %v", want.Tool, want.ArgsContain)
			if len(want.ResultContains) > 0 {
				msg += fmt.Sprintf(" and a result containing %v", want.ResultContains)
			}
			fail = append(fail, msg+" not found")
		}
	}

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
