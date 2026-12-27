package improve

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"tenant/internal/memory/episodic"
	"tenant/internal/runtrace"
)

const (
	evidenceScan     = 200
	evidenceMaxCases = 12
	evidenceMaxSteps = 12
	evidenceMaxKids  = 8
	evidenceKidSteps = 3
	evidenceMaxChars = 24000
	evidenceSlow     = 30 * time.Second
)

type Step struct {
	N       int
	Agent   string
	Tool    string
	Args    string
	Result  string
	Outcome string
	Took    time.Duration
}

type Case struct {
	RunID    string
	At       time.Time
	Source   string
	Prompt   string
	Answer   string
	Signals  []string
	Steps    []Step
	SubSteps []Step
	Calls    int
	Tokens   int
	Seconds  int
	Weight   int
	Trouble  bool
	Tools    []string
}

type Evidence struct {
	Episodic *episodic.Store
	Runs     *runtrace.Store
	AgentID  string
	Scan     int
	Max      int
	Since    time.Time
	Bodies   bool
}

func (c *Case) flag(weight int, signal string) {
	c.Weight += weight
	c.Signals = append(c.Signals, signal)
}

func (c *Case) trouble(weight int, signal string) {
	c.Trouble = true
	c.flag(weight, signal)
}

func (e Evidence) Collect(ctx context.Context) ([]Case, error) {
	if e.Episodic == nil || e.AgentID == "" {
		return nil, fmt.Errorf("evidence: Episodic and AgentID required")
	}
	eps, err := e.Episodic.Recent(ctx, e.AgentID, cmp.Or(e.Scan, evidenceScan))
	if err != nil {
		return nil, fmt.Errorf("evidence: recent turns: %w", err)
	}
	eps = slices.DeleteFunc(eps, func(ep *episodic.Episode) bool { return ep.Timestamp.Before(e.Since) })
	if len(eps) == 0 {
		return nil, nil
	}
	kids := e.subRuns(ctx, eps[0].Timestamp.Add(-24*time.Hour))
	slices.Reverse(eps)
	cases := make([]Case, 0, len(eps))
	for _, ep := range eps {
		cases = append(cases, e.caseFor(ctx, ep, kids))
	}
	slices.SortStableFunc(cases, func(a, b Case) int { return cmp.Compare(b.Weight, a.Weight) })
	if limit := cmp.Or(e.Max, evidenceMaxCases); len(cases) > limit {
		cases = cases[:limit]
	}
	for i := range cases {
		e.addSubSteps(ctx, &cases[i], kids[cases[i].RunID])
	}
	return cases, nil
}

func (e Evidence) subRuns(ctx context.Context, since time.Time) map[string][]runtrace.Brief {
	out := map[string][]runtrace.Brief{}
	if e.Runs == nil {
		return out
	}
	briefs, err := e.Runs.Since(ctx, since)
	if err != nil {
		StepFailed.Log(ctx, "job", "evidence", "step", "read the sub-agent runs", "err", err)
		return out
	}
	for _, b := range briefs {
		if b.ParentTraceID != "" {
			out[b.ParentTraceID] = append(out[b.ParentTraceID], b)
		}
	}
	return out
}

func (e Evidence) caseFor(ctx context.Context, ep *episodic.Episode, kids map[string][]runtrace.Brief) Case {
	c := Case{RunID: ep.SourceRunID, At: ep.Timestamp, Prompt: ep.Prompt, Answer: ep.Response}
	switch ep.UserFeedback {
	case episodic.FeedbackUndo:
		c.trouble(6, "the operator marked this turn bad")
	case episodic.FeedbackAck:
		c.flag(1, "the operator marked this turn good")
	}
	if e.Runs == nil || ep.SourceRunID == "" {
		return c.withoutRun(ep)
	}
	run, err := e.Runs.Get(ctx, ep.SourceRunID)
	if err != nil {
		return c.withoutRun(ep)
	}
	c.addRun(run, kids[run.TraceID], e.Bodies)
	return c
}

func (c Case) withoutRun(ep *episodic.Episode) Case {
	if ep.Outcome == episodic.OutcomeError {
		c.trouble(5, "the turn ended in an error")
	}
	return c
}

func (c *Case) addRun(run runtrace.Run, kids []runtrace.Brief, bodies bool) {
	c.Source, c.Calls = run.Source, len(run.ToolCalls)
	c.Tokens = run.PromptTokens + run.CompletionTokens
	c.Seconds = int(run.LatencyMS / 1000)
	switch run.Outcome {
	case "error":
		c.trouble(5, "the run failed ("+cmp.Or(run.ErrorClass, "error")+")")
	case "partial":
		c.trouble(3, "the answer was cut short")
	}
	switch v := run.Verdict; {
	case v == nil || !v.Task:
	case v.Done:
		c.flag(0, "graded done")
	default:
		c.trouble(4, "graded not done ("+cmp.Or(v.Summary, "no reason kept")+")")
	}
	failed, denied := 0, 0
	for _, tc := range run.ToolCalls {
		if !slices.Contains(c.Tools, tc.Name) {
			c.Tools = append(c.Tools, tc.Name)
		}
		switch tc.Outcome {
		case "success":
		case "denied":
			denied++
		default:
			failed++
		}
	}
	if failed > 0 {
		c.trouble(min(failed, 3), fmt.Sprintf("tool calls failed: %d of %d", failed, len(run.ToolCalls)))
	}
	if denied > 0 {
		c.trouble(2, fmt.Sprintf("tool calls denied: %d", denied))
	}
	if n, worst := slowCalls(run.ToolCalls); n > 0 {
		c.flag(1, fmt.Sprintf("slow tool calls: %d took over %s (the longest: %s, %s)", n, evidenceSlow, worst.Name, took(worst).Round(time.Second)))
	}
	kidsFailed := 0
	for _, k := range kids {
		if k.Outcome == "error" {
			kidsFailed++
		}
	}
	switch {
	case kidsFailed > 0:
		c.trouble(2, fmt.Sprintf("sub-agents failed: %d of %d", kidsFailed, len(kids)))
	case len(kids) > 0:
		c.flag(0, fmt.Sprintf("sub-agents: %d", len(kids)))
	}
	c.Steps = pickSteps(run.ToolCalls, bodies)
}

func (e Evidence) addSubSteps(ctx context.Context, c *Case, kids []runtrace.Brief) {
	for _, k := range kids[:min(len(kids), evidenceMaxKids)] {
		run, err := e.Runs.Get(ctx, k.TraceID)
		if err != nil {
			continue
		}
		failed := 0
		for i, tc := range run.ToolCalls {
			if tc.Outcome == "success" {
				continue
			}
			if failed++; failed <= evidenceKidSteps {
				c.SubSteps = append(c.SubSteps, newStep(i, tc, k.AgentID, e.Bodies))
			}
		}
		if failed > 0 {
			c.Signals = append(c.Signals, fmt.Sprintf("in sub-agent %s, tool calls failed or denied: %d of %d", k.AgentID, failed, len(run.ToolCalls)))
		}
	}
}

func took(tc runtrace.ToolCall) time.Duration { return time.Duration(tc.TookMS) * time.Millisecond }

func slow(tc runtrace.ToolCall) bool {
	return took(tc) >= evidenceSlow && !strings.HasPrefix(tc.Name, "team_")
}

func slowCalls(calls []runtrace.ToolCall) (int, runtrace.ToolCall) {
	n, worst := 0, runtrace.ToolCall{}
	for _, tc := range calls {
		if !slow(tc) {
			continue
		}
		if n++; tc.TookMS > worst.TookMS {
			worst = tc
		}
	}
	return n, worst
}

func newStep(i int, tc runtrace.ToolCall, agent string, bodies bool) Step {
	s := Step{N: i + 1, Agent: agent, Tool: tc.Name, Outcome: tc.Outcome, Took: took(tc)}
	if bodies {
		s.Args, s.Result = tc.Arguments, tc.Result
	}
	return s
}

func pickSteps(calls []runtrace.ToolCall, bodies bool) []Step {
	keep := make([]bool, len(calls))
	kept := 0
	mark := func(i int) {
		if i >= 0 && i < len(calls) && !keep[i] && kept < evidenceMaxSteps {
			keep[i] = true
			kept++
		}
	}
	for _, i := range []int{0, 1, len(calls) - 2, len(calls) - 1} {
		mark(i)
	}
	for i, tc := range calls {
		if tc.Outcome != "success" {
			mark(i)
		}
	}
	for i, tc := range calls {
		if slow(tc) {
			mark(i)
		}
	}
	for i := range calls {
		mark(i)
	}
	steps := make([]Step, 0, kept)
	for i, tc := range calls {
		if keep[i] {
			steps = append(steps, newStep(i, tc, "", bodies))
		}
	}
	return steps
}

func RenderCases(cases []Case, maxChars int) string {
	var b strings.Builder
	for i, c := range cases {
		block := c.render(i + 1)
		if i == 0 && len(block) > maxChars {
			block = strings.ToValidUTF8(block[:maxChars], "") + "…\n\n"
		}
		if i > 0 && b.Len()+len(block) > maxChars {
			fmt.Fprintf(&b, "(%d more cases not shown)\n", len(cases)-i)
			break
		}
		b.WriteString(block)
	}
	return b.String()
}

func (c Case) render(n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CASE %d · %s", n, c.At.UTC().Format("2006-01-02 15:04"))
	if c.Source != "" {
		b.WriteString(" · " + c.Source)
	}
	if c.Seconds > 0 || c.Tokens > 0 {
		fmt.Fprintf(&b, " · %ds, %d tokens", c.Seconds, c.Tokens)
	}
	fmt.Fprintf(&b, "\nsignals: %s\nrequest: %s\n", cmp.Or(strings.Join(c.Signals, "; "), "none"), clipStr(c.Prompt, 500))
	if len(c.Steps) > 0 {
		fmt.Fprintf(&b, "steps (%d of %d shown):\n", len(c.Steps), c.Calls)
	}
	for _, s := range c.Steps {
		b.WriteString(s.render())
	}
	if len(c.SubSteps) > 0 {
		b.WriteString("steps that failed inside sub-agents:\n")
	}
	for _, s := range c.SubSteps {
		b.WriteString(s.render())
	}
	fmt.Fprintf(&b, "answer: %s\n\n", clipStr(c.Answer, 700))
	return b.String()
}

func (s Step) render() string {
	line := fmt.Sprintf("  %d. %s", s.N, s.Tool)
	if s.Agent != "" {
		line = fmt.Sprintf("  %s %d. %s", s.Agent, s.N, s.Tool)
	}
	if s.Args != "" {
		line += " " + clipStr(s.Args, 200)
	}
	line += " → " + s.Outcome
	if s.Took >= evidenceSlow {
		line += " after " + s.Took.Round(time.Second).String()
	}
	if s.Result != "" {
		keep := 160
		if s.Outcome != "success" {
			keep = 400
		}
		line += ": " + clipStr(s.Result, keep)
	}
	return line + "\n"
}

func caseRuns(cases []Case) []string {
	var ids []string
	for _, c := range cases {
		if c.RunID != "" {
			ids = append(ids, c.RunID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
