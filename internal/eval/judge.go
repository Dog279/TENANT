package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tenant/internal/model"
)

type Rubric struct {
	Criterion string         `yaml:"criterion"`
	Anchors   map[int]string `yaml:"anchors,omitempty"`
}

type JudgeResult struct {
	Score     int    `json:"score"`
	Reasoning string `json:"reasoning"`
}

type Grader interface {
	Grade(ctx context.Context, t *Task, response string, calls []FixtureToolCall) (JudgeResult, error)
}

const JudgePrompt = `You are grading an agent's response against an anchored rubric.

TASK PROMPT TO THE AGENT:
{{TASK_PROMPT}}

AGENT RESPONSE TO GRADE:
{{RESPONSE}}

TOOL CALLS THE AGENT MADE (for context):
{{TOOL_CALLS}}

RUBRIC CRITERION:
{{CRITERION}}

ANCHORED REFERENCE SCORES:
{{ANCHORS}}

INSTRUCTIONS:
- Return a single integer score from 1 to 5 inclusive, matching the closest anchor.
- Penalize answers that pad without adding information from the tool results. Brevity matching the tool output's information content is preferred.
- Output strictly JSON: {"score": <1-5>, "reasoning": "<one sentence>"}
- Do not include markdown fences, prefixes, or commentary outside the JSON.`

type LLMJudge struct {
	LLM     model.LLM
	Profile model.Profile
}

const judgeMaxTokens = 4096

func (j *LLMJudge) Grade(ctx context.Context, t *Task, response string, calls []FixtureToolCall) (JudgeResult, error) {
	var jr JudgeResult
	err := j.ask(ctx, renderJudgePrompt(t, response, calls), func(resp *model.GenerateResponse) (perr error) {
		jr, perr = parseJudgeOutput(resp.Text)
		return perr
	})
	if err != nil {
		return JudgeResult{}, err
	}
	return jr, nil
}

func (j *LLMJudge) ask(ctx context.Context, prompt string, parse func(*model.GenerateResponse) error) error {
	if j.LLM == nil {
		return fmt.Errorf("judge: nil LLM")
	}
	req := model.GenerateRequest{
		Messages:    []model.Message{{Role: "user", Content: prompt}},
		MaxTokens:   judgeMaxTokens,
		Temperature: 0,
	}
	transientUsed, genericRetried := 0, false
	for {
		resp, err := j.LLM.Generate(ctx, req)
		if err != nil {
			err = fmt.Errorf("judge: LLM call: %w", err)
			if isTransientJudgeErr(err) {
				if transientUsed >= judgeTransientRetries || ctx.Err() != nil {
					return err
				}
				transientUsed++
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(judgeRetryBackoff(transientUsed)):
				}
				continue
			}
		} else {
			if err = parse(resp); err == nil {
				return nil
			}
			req.MaxTokens = judgeMaxTokens * 2
		}
		if genericRetried || ctx.Err() != nil {
			return err
		}
		genericRetried = true
	}
}

const judgeTransientRetries = 3

func isTransientJudgeErr(err error) bool {
	if errors.Is(err, model.ErrEndpointDown) || errors.Is(err, model.ErrRateLimited) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "connection reset") || strings.Contains(s, "goaway") ||
		strings.Contains(s, "broken pipe") || strings.Contains(s, "unexpected eof")
}

func judgeRetryBackoff(attempt int) time.Duration {
	return time.Duration(attempt) * 500 * time.Millisecond
}

func renderJudgePrompt(t *Task, response string, calls []FixtureToolCall) string {
	rubric := Rubric{}
	if t.Expected.Rubric != nil {
		rubric = *t.Expected.Rubric
	}
	out := JudgePrompt
	out = strings.ReplaceAll(out, "{{TASK_PROMPT}}", t.Prompt)
	out = strings.ReplaceAll(out, "{{RESPONSE}}", response)
	out = strings.ReplaceAll(out, "{{TOOL_CALLS}}", renderCalls(calls))
	out = strings.ReplaceAll(out, "{{CRITERION}}", rubric.Criterion)
	out = strings.ReplaceAll(out, "{{ANCHORS}}", renderAnchors(rubric.Anchors))
	return out
}

func renderCalls(calls []FixtureToolCall) string {
	if len(calls) == 0 {
		return "(none)"
	}
	var b strings.Builder
	for _, c := range calls {
		fmt.Fprintf(&b, "- %s %s\n", c.Tool, c.Args)
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderAnchors(anchors map[int]string) string {
	if len(anchors) == 0 {
		return "(no anchors; use 1=poor, 3=acceptable, 5=ideal as defaults)"
	}
	keys := []int{1, 2, 3, 4, 5}
	var b strings.Builder
	for _, k := range keys {
		if v, ok := anchors[k]; ok {
			fmt.Fprintf(&b, "  %d: %s\n", k, v)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

var jsonObjectRe = regexp.MustCompile(`(?s)\{.*?\}`)

func parseJudgeOutput(raw string) (JudgeResult, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return JudgeResult{}, fmt.Errorf("judge: empty output (thinking models can burn the whole token budget before emitting text)")
	}
	var jr JudgeResult
	if err := json.Unmarshal([]byte(cleaned), &jr); err == nil {
		return clampScore(jr), nil
	}
	if m := jsonObjectRe.FindString(cleaned); m != "" {
		if err := json.Unmarshal([]byte(m), &jr); err == nil {
			return clampScore(jr), nil
		}
	}
	if n, ok := scrapeScore(cleaned); ok {
		return clampScore(JudgeResult{Score: n, Reasoning: trunc(cleaned, 200)}), nil
	}
	return JudgeResult{}, fmt.Errorf("judge: output unparseable: %q", trunc(raw, 100))
}

func clampScore(jr JudgeResult) JudgeResult {
	if jr.Score < 0 {
		jr.Score = 0
	}
	if jr.Score > 5 {
		jr.Score = 5
	}
	return jr
}

var scoreRe = regexp.MustCompile(`"?score"?\s*[:=]\s*(\d)`)

func scrapeScore(s string) (int, bool) {
	m := scoreRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
