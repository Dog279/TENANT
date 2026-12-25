package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/tui"
)

const defaultGoalMaxTurns = 20

type goalControl struct {
	mu sync.Mutex
	ag *agent.Agent

	condition      string
	startedAt      time.Time
	turns          int
	maxTurns       int
	lastJudge      string
	lastEval       time.Time
	met            bool
	gen, judgedGen uint64
	judgedCond     string
	deliver        func(string)

	loopCeiling int
}

func newGoalControl(ag *agent.Agent, loopCeiling int, deliver func(string)) *goalControl {
	return &goalControl{ag: ag, maxTurns: defaultGoalMaxTurns, loopCeiling: loopCeiling, deliver: deliver}
}

func (gc *goalControl) LoopCeiling() int { return gc.loopCeiling }

func goalLoopCeilingFromConfig(lc *launchConfig) int {
	if lc == nil {
		return 0
	}
	return lc.Goal.LoopCeiling
}

func (gc *goalControl) Set(_ context.Context, condition string) (firstPrompt, status string, err error) {
	condition = strings.TrimSpace(condition)
	if condition == "" {
		return "", "", fmt.Errorf("goal needs a condition (e.g. /goal write a unit test for the new feature)")
	}
	gc.mu.Lock()
	defer gc.mu.Unlock()
	gc.gen++
	gc.condition = condition
	gc.startedAt = time.Now()
	gc.turns = 0
	gc.lastJudge = ""
	gc.lastEval = time.Time{}
	gc.met = false
	if gc.maxTurns <= 0 {
		gc.maxTurns = defaultGoalMaxTurns
	}
	firstPrompt = fmt.Sprintf("[Goal — autonomous loop active]\n\nGoal: %s\n\n"+
		"DO ONE THING toward this goal RIGHT NOW. Use tools to ACTUALLY do "+
		"the work — call web_navigate / web_read / wiki_search / write the "+
		"file / draft the document. Produce an ARTIFACT, not a plan.\n\n"+
		"Forbidden: meta-commentary about what you'll do, outlines of next "+
		"steps, sentences starting with 'I should' / 'I will' / 'let me' / "+
		"'first I need to'. The judge evaluates your OUTPUT, not your "+
		"intentions. End your response with the artifact or the concrete "+
		"finding, then stop.", condition)
	status = fmt.Sprintf("🎯 goal set: %s   (auto-continuing up to %d turns; /goal clear to stop)",
		clip(oneLineStr(condition), 80), gc.maxTurns)
	return firstPrompt, status, nil
}

func (gc *goalControl) Active() bool {
	gc.mu.Lock()
	defer gc.mu.Unlock()
	return gc.condition != "" && !gc.met
}

func (gc *goalControl) Show() tui.GoalStatus {
	gc.mu.Lock()
	defer gc.mu.Unlock()
	st := tui.GoalStatus{
		Active:          gc.condition != "",
		Condition:       gc.condition,
		Turns:           gc.turns,
		MaxTurns:        gc.maxTurns,
		LastJudge:       gc.lastJudge,
		LastEval:        gc.lastEval,
		Started:         gc.startedAt,
		Met:             gc.met,
		GoalLoopCeiling: gc.loopCeiling,
	}
	if !st.Started.IsZero() {
		st.ElapsedFmt = time.Since(st.Started).Round(time.Second).String()
	}
	return st
}

func (gc *goalControl) Clear() string {
	gc.mu.Lock()
	defer gc.mu.Unlock()
	if gc.condition == "" {
		return "no goal is active"
	}
	return gc.clearLocked()
}

func (gc *goalControl) clearLocked() string {
	had := gc.condition
	gc.gen++
	gc.condition = ""
	gc.met = false
	gc.lastJudge = ""
	return fmt.Sprintf("🎯 goal cleared: %s", clip(oneLineStr(had), 80))
}

func (gc *goalControl) Judge(ctx context.Context, lastResponse string) (met bool, reason string, atCap bool, err error) {
	met, reason, atCap, err = gc.judge(ctx, lastResponse)
	gc.mu.Lock()
	condition := gc.judgedCond
	gc.mu.Unlock()
	if err == nil && condition != "" && (met || atCap) && gc.deliver != nil {
		gc.deliver(goalOutcome(condition, met, reason, lastResponse))
	}
	return met, reason, atCap, err
}

func goalOutcome(condition string, met bool, reason, last string) string {
	head := "🎯 goal met: " + condition
	if !met {
		head = "🎯 goal hit its turn cap: " + condition + "\nLast judge: " + reason
	}
	if last = strings.TrimSpace(stripStatusToken(last)); last != "" {
		head += "\n\n" + last
	}
	return head
}

func (gc *goalControl) judge(ctx context.Context, lastResponse string) (met bool, reason string, atCap bool, err error) {
	gc.mu.Lock()
	condition := gc.condition
	turns := gc.turns
	max := gc.maxTurns
	gen := gc.gen
	gc.judgedGen, gc.judgedCond = gen, condition
	gc.mu.Unlock()
	if condition == "" {
		return true, "", false, nil
	}

	if turns >= max {
		gc.mu.Lock()
		gc.lastJudge = fmt.Sprintf("turn cap reached (%d) — stopping", max)
		gc.lastEval = time.Now()
		gc.mu.Unlock()
		return false, "turn cap reached", true, nil
	}

	planner, _, perr := gc.ag.Router().LLMForRole(ctx, model.RolePlanner)
	if perr != nil {
		return false, "", false, fmt.Errorf("goal judge: resolve planner: %w", perr)
	}

	prompt := fmt.Sprintf(`You are a goal-completion judge. Decide whether the agent has met its objective.

GOAL: %s

AGENT'S LATEST RESPONSE:
%s

Decision rules:
- MET requires an ARTIFACT or CONCRETE FINDING in this response, not a plan.
  • A drafted document / written file / code / cited research result counts.
  • An outline of what the agent WILL do does NOT count.
  • Sentences like "I should...", "let me...", "I'll draft...", "first I need to..."
    are planning, not delivery — return NOT_MET.
- If the agent has clearly delivered the requested artifact / answered the
  question / completed the task, output EXACTLY one line: MET
- Otherwise output: NOT_MET: <one-line reason that names the specific missing
  artifact or step — be concrete so the agent can act on it>

Output ONLY the decision line. No preamble. No surrounding text.`, condition, clip(lastResponse, 4000))

	resp, gerr := planner.Generate(ctx, model.GenerateRequest{
		Messages:      []model.Message{{Role: "user", Content: prompt}},
		MaxTokens:     2000,
		StopSequences: []string{"<tool_call", "<function="},
	})
	gc.mu.Lock()
	defer gc.mu.Unlock()
	if gc.gen != gen {
		return false, "", false, nil
	}
	if gerr != nil {
		return false, "", false, fmt.Errorf("goal judge: %w", gerr)
	}
	met, reason = parseJudgeVerdict(strings.TrimSpace(resp.Text))
	gc.lastEval = time.Now()
	gc.turns = turns + 1
	if met {
		gc.met = true
		gc.lastJudge = "goal achieved"
		return true, "", false, nil
	}
	gc.lastJudge = reason
	if turns+1 >= max {
		return false, reason, true, nil
	}
	return false, reason, false, nil
}

func parseJudgeVerdict(text string) (met bool, reason string) {
	if strings.TrimSpace(text) == "" {
		return false, "judge returned empty response"
	}
	upper := strings.ToUpper(text)

	for _, line := range strings.Split(upper, "\n") {
		l := strings.TrimSpace(line)
		if l == "MET" {
			return true, ""
		}
		if strings.HasPrefix(l, "MET ") || strings.HasPrefix(l, "MET:") || strings.HasPrefix(l, "MET.") {
			return true, ""
		}
		if strings.HasSuffix(l, " MET") && !strings.Contains(l, "NOT") {
			return true, ""
		}
	}

	if r := extractNotMetReason(text); r != "" {
		return false, r
	}

	for _, marker := range []string{
		"not met", "not yet met", "not yet accomplished", "not complete",
		"incomplete", "still missing", "still needs", "still pending",
		"didn't", "did not", "hasn't", "has not", "needs to",
		"requires more", "missing the", "missing a",
	} {
		if strings.Contains(strings.ToLower(text), marker) {
			return false, firstUsefulSentence(text)
		}
	}

	for _, marker := range []string{
		"goal met", "goal is met", "goal has been met",
		"goal accomplished", "goal has been accomplished", "goal is accomplished",
		"goal achieved", "goal has been achieved", "goal is achieved",
		"goal complete", "goal is complete", "goal has been completed",
		"fully complete", "fully accomplished", "fully achieved",
		"task complete", "task accomplished", "task achieved",
		"objective met", "objective achieved", "objective accomplished",
	} {
		i := strings.Index(strings.ToLower(text), marker)
		if i < 0 {
			continue
		}
		start := i - 30
		if start < 0 {
			start = 0
		}
		window := strings.ToLower(text[start:i])
		if strings.Contains(window, "not ") || strings.Contains(window, "n't ") ||
			strings.Contains(window, "isn") || strings.Contains(window, "hasn") {
			continue
		}
		return true, ""
	}

	preview := firstUsefulSentence(text)
	if preview == "" {
		preview = clip(oneLineStr(text), 200)
	}
	if preview == "" {
		preview = "judge response was unparseable"
	}
	return false, preview
}

func firstUsefulSentence(text string) string {
	sentences := splitSentencesGoal(text)
	for _, s := range sentences {
		s = strings.TrimSpace(s)
		if len(s) < 12 {
			continue
		}
		lc := strings.ToLower(s)
		skip := false
		for _, opener := range []string{
			"let me ", "looking at", "i need to", "first,", "let's ",
			"to determine", "okay,", "alright,",
		} {
			if strings.HasPrefix(lc, opener) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		return clip(s, 280)
	}
	return clip(oneLineStr(text), 200)
}

func splitSentencesGoal(text string) []string {
	flat := strings.ReplaceAll(text, "\n", " ")
	var out []string
	start := 0
	for i, r := range flat {
		if r == '.' || r == '!' || r == '?' {
			out = append(out, flat[start:i+1])
			start = i + 1
		}
	}
	if start < len(flat) {
		out = append(out, flat[start:])
	}
	return out
}

func extractNotMetReason(text string) string {
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		uc := strings.ToUpper(l)
		for _, marker := range []string{"NOT_MET", "NOTMET", "NOT MET"} {
			idx := strings.Index(uc, marker)
			if idx < 0 {
				continue
			}
			rest := l[idx+len(marker):]
			rest = strings.TrimLeft(rest, " :-")
			rest = strings.TrimSpace(rest)
			if rest != "" {
				return rest
			}
			break
		}
	}
	return ""
}

func (gc *goalControl) Continue(reason string) string {
	gc.mu.Lock()
	cleared := gc.condition == "" || gc.gen != gc.judgedGen
	gc.mu.Unlock()
	if cleared {
		return ""
	}
	if strings.TrimSpace(reason) == "" {
		return "[Goal — keep going]\n\nDO the next thing toward the goal NOW. Use tools to produce real output. Forbidden: meta-commentary, outlines, 'I should' / 'I will' / 'let me' sentences. End with the artifact."
	}
	return fmt.Sprintf("[Goal — judge: %s]\n\nAddress that gap with ACTION, not narration. Use tools to actually do the work. Produce the artifact (file written, document drafted, finding cited). The judge evaluates what you DID this turn, not what you planned. No meta-commentary.",
		strings.TrimSpace(reason))
}

func cmdGoal(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("goal", flag.ContinueOnError)
	c := bindCommon(fs)
	maxTurns := fs.Int("max-turns", defaultGoalMaxTurns, "max agent turns before the loop bails out (safety cap)")
	verbose := fs.Bool("verbose", false, "show the judge's verdict + auto-continue prompts between turns")
	if err := fs.Parse(args); err != nil {
		return err
	}
	condition := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if condition == "" {
		return fmt.Errorf("usage: tenant goal [--max-turns N] [--verbose] \"<condition>\"")
	}
	if err := c.resolve(); err != nil {
		return err
	}
	log := newLogger()
	router, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	defer closeStores()

	ag, err := agent.New(agent.Config{
		LazyTools:  launchLazyTools(c.lc),
		AgentID:    c.agent,
		Router:     router,
		Soul:       st.soul,
		Working:    working.New(),
		Archive:    st.archive,
		Origin:     archive.OriginOperator,
		Episodic:   st.episodic,
		Semantic:   st.semantic,
		Runs:       st.runs,
		Tools:      agent.NewStaticRegistry(),
		Dispatcher: noopDispatcher{},
		Logger:     log,
	})
	if err != nil {
		return err
	}
	gc := newGoalControl(ag, goalLoopCeilingFromConfig(c.lc), nil)
	gc.maxTurns = *maxTurns

	firstPrompt, status, err := gc.Set(ctx, condition)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, status)
	prompt := firstPrompt

	for {
		res, terr := ag.Turn(ctx, agent.TurnRequest{UserQuery: prompt, LoopCeiling: gc.LoopCeiling(), NoJudge: true})
		if terr != nil {
			return fmt.Errorf("turn %d: %w", gc.Show().Turns+1, terr)
		}
		response := ""
		if res != nil {
			response = res.Response
		}
		fmt.Println(response)

		met, reason, atCap, jerr := gc.Judge(ctx, response)
		if jerr != nil {
			return fmt.Errorf("judge failed: %w — stopping (last response above)", jerr)
		}
		if met {
			fmt.Fprintln(os.Stderr, "\n🎯 ✦ goal met — autonomous loop complete.")
			return nil
		}
		if atCap {
			fmt.Fprintf(os.Stderr, "\n🎯 ⚠ goal hit turn cap (%d) — stopping. Last judge: %s\n", gc.maxTurns, reason)
			return fmt.Errorf("goal: turn cap reached")
		}
		if *verbose {
			fmt.Fprintf(os.Stderr, "\n--- judge: %s --- continuing ---\n", reason)
		}
		prompt = gc.Continue(reason)
	}
}
