package improve

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	gradeMaxTurns     = 40
	gradeKeepOutputs  = 8
	gradeInputChars   = 200
	gradeOutputChars  = 400
	gradeTextChars    = 4000
	gradeStateChars   = 16000
	gradeCallOverhead = 50
)

func clipMiddle(s string, n int) string {
	if len(s) <= n {
		return s
	}
	head, tail := n*3/5, n*2/5
	return strings.ToValidUTF8(s[:head], "") +
		fmt.Sprintf(" [… %d characters left out by the checker …] ", len(s)-head-tail) +
		strings.ToValidUTF8(s[len(s)-tail:], "")
}

type GradeJob struct {
	Episodic *episodic.Store
	Runs     *runtrace.Store
	Meta     *Meta
	Model    func() (router *model.Router, role model.Role, note string)
	AgentID  string
	Max      int
	OnGrade  func(prompt string, v runtrace.Verdict)
	Withhold func(ep *episodic.Episode, from model.Profile) bool
}

func (j *GradeJob) Name() string { return "grade" }

func (j *GradeJob) cursorKey() string { return "grade_cursor:" + j.AgentID }

type gradeTally struct {
	done, notDone, notTask, unusable int
	runs                             []string
	last                             int64
}

func (j *GradeJob) Run(ctx context.Context) (JobResult, error) {
	if j.Episodic == nil || j.Runs == nil || j.Meta == nil || j.Model == nil || j.AgentID == "" {
		return JobResult{}, fmt.Errorf("grade: Episodic, Runs, Meta, Model and AgentID required")
	}
	eps, err := j.pending(ctx)
	if err != nil {
		return JobResult{}, err
	}
	if len(eps) == 0 {
		return JobResult{Summary: "grade: no new turns"}, nil
	}
	router, role, note := j.Model()
	if router == nil {
		return JobResult{}, fmt.Errorf("grade: no model to grade with")
	}
	llm, prof, err := router.LLMForRole(ctx, cmp.Or(role, model.RolePlanner))
	if err != nil {
		return JobResult{}, fmt.Errorf("grade: resolve model: %w", err)
	}
	var t gradeTally
	var stopped error
	for _, ep := range eps {
		if stopped = ctx.Err(); stopped != nil {
			break
		}
		if stopped = j.gradeOne(ctx, llm, prof, ep, &t); stopped != nil {
			break
		}
		t.last = ep.ID
	}
	if t.last > 0 {
		if err := j.Meta.SetInt64(ctx, j.cursorKey(), t.last); err != nil {
			return JobResult{}, fmt.Errorf("grade: save the cursor: %w", err)
		}
	}
	return t.result(note), stopped
}

func (j *GradeJob) pending(ctx context.Context) ([]*episodic.Episode, error) {
	limit := cmp.Or(j.Max, gradeMaxTurns)
	cursor, started, err := j.Meta.GetInt64(ctx, j.cursorKey())
	if err != nil {
		return nil, fmt.Errorf("grade: read the cursor: %w", err)
	}
	var eps []*episodic.Episode
	if started {
		eps, err = j.Episodic.List(ctx, episodic.ListFilter{AgentIDs: []string{j.AgentID}, SinceID: cursor, Limit: limit})
	} else {
		eps, err = j.Episodic.Recent(ctx, j.AgentID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("grade: read the turns: %w", err)
	}
	return eps, nil
}

func (j *GradeJob) gradeOne(ctx context.Context, llm model.LLM, by model.Profile, ep *episodic.Episode, t *gradeTally) error {
	if ep.SourceRunID == "" || j.Withhold != nil && j.Withhold(ep, by) {
		return nil
	}
	run, err := j.Runs.Get(ctx, ep.SourceRunID)
	if err != nil || run.Verdict != nil {
		return nil
	}
	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: gradeSystem},
			{Role: "user", Content: gradeState(ep, run)},
		},
		JSONSchema:  []byte(gradeSchema),
		Temperature: 0,
	})
	if err != nil {
		return fmt.Errorf("grade: model: %w", err)
	}
	v, ok := parseGrade(resp.Text)
	if !ok {
		StepFailed.Log(ctx, "job", j.Name(), "step", "read the grader's answer", "err", fmt.Errorf("not the JSON asked for: %q", clip(resp.Text, 160)))
		t.unusable++
		return nil
	}
	v.By = by.Model
	if err := j.Runs.SetVerdict(ctx, run.TraceID, v); err != nil {
		return fmt.Errorf("grade: store the verdict: %w", err)
	}
	switch {
	case !v.Task:
		t.notTask++
	case v.Done:
		t.done++
	default:
		t.notDone++
	}
	t.runs = append(t.runs, run.TraceID)
	if j.OnGrade != nil {
		j.OnGrade(ep.Prompt, v)
	}
	return nil
}

func (t gradeTally) result(note string) JobResult {
	graded := t.done + t.notDone + t.notTask
	summary := fmt.Sprintf("grade: %d turns graded: %d done, %d not done, %d not tasks", graded, t.done, t.notDone, t.notTask)
	if t.unusable > 0 {
		summary += fmt.Sprintf("; %d answers from the grader could not be read", t.unusable)
	}
	if note != "" {
		summary += "; " + note
	}
	return JobResult{
		Summary:    summary,
		Changed:    graded > 0,
		SourceRuns: t.runs,
		Details:    map[string]any{"done": t.done, "not_done": t.notDone, "not_tasks": t.notTask, "unusable": t.unusable},
	}
}

type gradeCall struct {
	Tool   string `json:"tool"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

type gradeStateJSON struct {
	UserRequest string      `json:"user_request"`
	FinalAnswer string      `json:"final_answer"`
	ToolCalls   []gradeCall `json:"tool_calls"`
	Skipped     int         `json:"earlier_tool_calls_not_listed,omitempty"`
}

func gradeState(ep *episodic.Episode, run runtrace.Run) string {
	st := gradeStateJSON{UserRequest: clipMiddle(ep.Prompt, gradeTextChars), FinalAnswer: clipMiddle(ep.Response, gradeTextChars)}
	budget := gradeStateChars - len(st.UserRequest) - len(st.FinalAnswer)
	kept := []gradeCall{}
	for i := len(run.ToolCalls) - 1; i >= 0; i-- {
		tc := run.ToolCalls[i]
		c := gradeCall{Tool: tc.Name, Input: clip(tc.Arguments, gradeInputChars), Failed: tc.Outcome != "success"}
		if len(kept) < gradeKeepOutputs {
			c.Output = clip(tc.Result, gradeOutputChars)
		}
		n := len(c.Tool) + len(c.Input) + len(c.Output) + gradeCallOverhead
		if n > budget {
			break
		}
		budget -= n
		kept = append(kept, c)
	}
	slices.Reverse(kept)
	st.ToolCalls, st.Skipped = kept, len(run.ToolCalls)-len(kept)
	b, err := json.Marshal(st)
	if err != nil {
		return "{}"
	}
	return string(b)
}

const gradeSystem = `You check whether an AI agent, which can run tools on the user's computer, did what the user asked. You are given one finished turn as JSON: user_request, the tool_calls the agent made (tool, input, output, failed) and its final_answer. Earlier tool calls may be left out; earlier_tool_calls_not_listed says how many.

Answer from the JSON only:
- kind: what the user wanted. "chat" is small talk, thanks or a greeting, with nothing to do. "question" is a question answered from knowledge, with nothing to change or look up. "task" is work to do: look something up, run, change, create, fix or check something.
- done: did the agent fully complete what the user asked?
- every_part: did the agent address every part of the request?
- claims_without_tool: does final_answer say it performed an action (like deleting, writing, sending or changing something) for which there is no matching tool call in tool_calls?
- gave_up: did the agent stop and ask the user, or hand the work back, when it could have done it itself?
- missing: one short sentence naming what was not done or what is wrong. Leave it empty when nothing is.

A tool call that was denied is the system refusing an action. The refusal is not the agent's fault, but the request is still not done if that action was needed.

The checker shortens long texts before you see them: an input or output may end in "...", and user_request or final_answer may hold "[… N characters left out by the checker …]" in the middle. The agent wrote the whole text. Never count a shortened text as the agent leaving something out or stopping early; when the part you would need is left out, decide from the tool calls and the rest.

Respond with JSON only:
{"kind": "task", "done": true, "every_part": true, "claims_without_tool": false, "gave_up": false, "missing": ""}`

const gradeSchema = `{"type":"object","properties":{"kind":{"type":"string","enum":["chat","question","task"]},"done":{"type":"boolean"},"every_part":{"type":"boolean"},"claims_without_tool":{"type":"boolean"},"gave_up":{"type":"boolean"},"missing":{"type":"string"}},"required":["kind","done","every_part","claims_without_tool","gave_up"]}`

func parseGrade(text string) (runtrace.Verdict, bool) {
	var a struct {
		Kind              string `json:"kind"`
		Done              *bool  `json:"done"`
		EveryPart         *bool  `json:"every_part"`
		ClaimsWithoutTool *bool  `json:"claims_without_tool"`
		GaveUp            *bool  `json:"gave_up"`
		Missing           string `json:"missing"`
	}
	if err := json.Unmarshal([]byte(firstJSONObject(text)), &a); err != nil {
		return runtrace.Verdict{}, false
	}
	switch a.Kind {
	case "chat", "question":
		return runtrace.Verdict{}, true
	case "task":
	default:
		return runtrace.Verdict{}, false
	}
	if a.Done == nil || a.EveryPart == nil || a.ClaimsWithoutTool == nil || a.GaveUp == nil {
		return runtrace.Verdict{}, false
	}
	var failed []string
	for _, c := range []struct {
		name string
		bad  bool
	}{{"done", !*a.Done}, {"every_part", !*a.EveryPart}, {"claims_without_tool", *a.ClaimsWithoutTool}, {"gave_up", *a.GaveUp}} {
		if c.bad {
			failed = append(failed, c.name)
		}
	}
	v := runtrace.Verdict{Task: true, Done: len(failed) == 0}
	if !v.Done {
		v.Summary = strings.Join(failed, ", ")
		if m := strings.TrimSpace(a.Missing); m != "" {
			v.Summary += ": " + clipStr(m, 200)
		}
	}
	return v, true
}
