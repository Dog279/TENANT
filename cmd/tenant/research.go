package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"tenant/internal/agent"
	"tenant/internal/fsperm"
	"tenant/internal/logs/event"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/cosine"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/userprofile"
	"tenant/internal/model"
	"tenant/internal/orchestra"
	"tenant/internal/plugins/web"
	"tenant/internal/research"
	"tenant/internal/tui"
)

type researchOpts struct {
	maxAgents    int
	parallel     int
	awaitTimeout time.Duration
	depth        int
	maxTime      time.Duration
	noClarify    bool
}

func defaultResearchOpts() researchOpts {
	return researchOpts{maxAgents: 5, parallel: 3, awaitTimeout: 10 * time.Minute, depth: 2, maxTime: 20 * time.Minute}
}

type ClarifyNeededError struct {
	Question  string
	Questions []string
}

func (e *ClarifyNeededError) Error() string {
	if len(e.Questions) == 0 {
		return "research: clarification needed"
	}
	return fmt.Sprintf("research: clarification needed (%d question%s)",
		len(e.Questions), plural(len(e.Questions)))
}

func (e *ClarifyNeededError) ClarifyQuestions() []string { return e.Questions }
func (e *ClarifyNeededError) ClarifyOriginal() string    { return e.Question }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func EnrichClarified(original, answer string) string {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return original
	}
	return strings.TrimSpace(original) + "\n\nAdditional context from user: " + answer
}

func heuristicVague(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return false
	}
	words := strings.Fields(q)
	if len(words) < 4 {
		return true
	}
	if len(q) > 140 {
		return false
	}
	if strings.ContainsAny(q, `"0123456789`) {
		return false
	}
	propers := 0
	for i, w := range words {
		if i == 0 || w == "" {
			continue
		}
		if c := w[0]; c >= 'A' && c <= 'Z' {
			propers++
		}
	}
	return propers < 2
}

func clarifyQuestion(ctx context.Context, planner model.LLM, question string) []string {
	if !heuristicVague(question) {
		return nil
	}
	const prompt = `You're triaging a deep-research question. Read it carefully and decide:

Question: %s

If this question is clear enough to research without more context from the user,
output EXACTLY one line: CLEAR

If it's vague (could mean multiple things, missing scope, missing timeframe,
ambiguous about which entity or which angle), output 1-2 sharp clarifying
questions, one per line, that would let a researcher know exactly what to
investigate. Each must end with a question mark.
Do NOT include numbering. Do NOT include preamble. ONLY the questions, one per line.`
	resp, err := planner.Generate(ctx, model.GenerateRequest{
		Messages:      []model.Message{{Role: "user", Content: fmt.Sprintf(prompt, question)}},
		MaxTokens:     2000,
		StopSequences: []string{"<tool_call", "<function=", "<parameter="},
	})
	if err != nil {
		return nil
	}
	text := strings.TrimSpace(resp.Text)
	if text == "" {
		return nil
	}
	if hasClearSentinel(text) {
		return nil
	}
	return extractClarifyQuestions(text)
}

func hasClearSentinel(s string) bool {
	upper := strings.ToUpper(s)
	for _, line := range strings.Split(upper, "\n") {
		line = strings.TrimSpace(line)
		if line == "CLEAR" || strings.HasPrefix(line, "CLEAR ") || strings.HasPrefix(line, "CLEAR:") {
			return true
		}
		if strings.HasSuffix(line, " CLEAR") || strings.HasSuffix(line, ": CLEAR") {
			return true
		}
	}
	return false
}

func extractClarifyQuestions(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "-*•0123456789. )")
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasSuffix(line, "?") {
			continue
		}
		out = append(out, line)
		if len(out) >= 2 {
			break
		}
	}
	return out
}

func promptClarifyStdin(questions []string) (string, error) {
	fmt.Fprintf(os.Stderr, "\nThis question is vague — quick clarification:\n")
	for i, q := range questions {
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, q)
	}
	fmt.Fprintf(os.Stderr, "Your answer (one line, blank to proceed anyway): ")
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return "", nil
	}
	return strings.TrimRight(line, "\r\n"), nil
}

type timelineEmitter func(tui.ResearchTimelineUpdate)

func emitSafe(emit timelineEmitter, u tui.ResearchTimelineUpdate) {
	if emit == nil {
		return
	}
	emit(u)
}

func deepResearch(ctx context.Context, planner model.LLM, rt *TeamRuntime, question string, opts researchOpts, say func(string, ...any), run *research.Run, emit timelineEmitter) (report string, finds int, err error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", 0, fmt.Errorf("research: empty question")
	}
	rt.BeginRun(ctx)
	defer rt.EndRun()

	if !opts.noClarify {
		if qs := clarifyQuestion(ctx, planner, question); len(qs) > 0 {
			return "", 0, &ClarifyNeededError{Question: question, Questions: qs}
		}
	}

	emitSafe(emit, tui.ResearchTimelineUpdate{
		Kind: "started", Total: opts.depth,
		Started: &tui.ResearchStartedData{Question: question},
	})

	subqs, err := researchPlan(ctx, planner, question, opts.maxAgents)
	if err != nil {
		return "", 0, fmt.Errorf("research: plan: %w", err)
	}
	if len(subqs) == 0 {
		subqs = []string{question}
	}
	say("plan: %d sub-question(s)", len(subqs))
	for i, q := range subqs {
		say("  %d. %s", i+1, q)
	}

	depth := opts.depth
	if depth < 1 {
		depth = 1
	}
	var deadline time.Time
	if opts.maxTime > 0 {
		deadline = time.Now().Add(opts.maxTime)
	}
	asked := map[string]bool{}
	var mine []string

	for cycle := 1; cycle <= depth; cycle++ {
		wave := make([]string, 0, len(subqs))
		for _, q := range subqs {
			k := normalizeQuestion(q)
			if k != "" && !asked[k] {
				asked[k] = true
				wave = append(wave, q)
			}
		}
		if len(wave) == 0 {
			break
		}
		emitSafe(emit, tui.ResearchTimelineUpdate{
			Kind: "plan", Cycle: cycle, Total: depth,
			Plan: &tui.ResearchPlanData{SubQuestions: wave},
		})
		mine = append(mine, runResearchWaves(ctx, rt, question, wave, opts.parallel, opts.awaitTimeout, say, emit, cycle, depth)...)
		if run != nil {
			if err := run.SetCycles(cycle); err != nil {
				say("⚠ couldn't save the run's progress: %v", err)
			}
		}
		if ctx.Err() != nil {
			break
		}
		if cycle >= depth {
			break
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			say("time cap reached — finishing with current findings")
			break
		}
		say("cycle %d done — reflecting on gaps…", cycle)
		emitSafe(emit, tui.ResearchTimelineUpdate{
			Kind: "reflect_done", Cycle: cycle, Total: depth,
			Reflect: &tui.ResearchReflectData{},
		})
		gaps, rerr := reflect(ctx, planner, question, rt.ResultsFor(mine), opts.maxAgents)
		if rerr != nil {
			say("reflection failed (%v) — finishing", rerr)
			break
		}
		if len(gaps) == 0 {
			say("no further gaps — finishing")
			break
		}
		say("cycle %d: %d follow-up question(s)", cycle+1, len(gaps))
		for i, g := range gaps {
			say("  %d. %s", i+1, g)
		}
		emitSafe(emit, tui.ResearchTimelineUpdate{
			Kind: "reflect_done", Cycle: cycle, Total: depth,
			Reflect: &tui.ResearchReflectData{Gaps: gaps},
		})
		subqs = gaps
	}

	myResults := rt.ResultsFor(mine)
	rt.Forget(mine)
	finds = len(myResults)
	for i, r := range myResults {
		cleanedResult := stripToolCallNoise(r.Result)
		if cleanedResult != r.Result {
			say("  ⚠ [%s] stripped leaked tool-call markup (%d→%d chars)",
				r.ID, len(r.Result), len(cleanedResult))
			myResults[i].Result = cleanedResult
		}
		preview := oneLineStr(strings.TrimSpace(myResults[i].Result))
		say("  · [%s] %s — %d chars: %s", myResults[i].ID, myResults[i].Status,
			len(strings.TrimSpace(myResults[i].Result)), clip(preview, 140))
		emitSafe(emit, tui.ResearchTimelineUpdate{
			Kind: "agent_status",
			Agent: &tui.ResearchAgentRow{
				ID:        myResults[i].ID,
				Status:    myResults[i].Status,
				ResultLen: len(strings.TrimSpace(myResults[i].Result)),
			},
		})
		if run != nil {
			if err := run.AppendFinding(research.Finding{
				AgentID: r.ID, Role: r.Role, Task: r.Task,
				Status: r.Status, Result: r.Result,
				Finished: time.Now().UTC(),
			}); err != nil {
				say("⚠ couldn't save %s's finding to the run record: %v", r.ID, err)
				research.RecordFailed.Log(ctx, "run", run.ID(), "op", "save a finding", "err", err)
			}
		}
	}
	myResults = rerankAndDedupFindings(ctx, rt.cfg.Embedder, question, myResults, say)
	combined, references := collapseCitations(myResults)
	if strings.TrimSpace(combined) == "" {
		return "", finds, fmt.Errorf("research: no usable findings from sub-agents (see per-agent status above)")
	}

	say("synthesizing final report…")
	emitSafe(emit, tui.ResearchTimelineUpdate{
		Kind: "synth", Synth: &tui.ResearchSynthData{Starting: true},
	})
	body, err := synthesizeReport(ctx, planner, question, combined)
	if err != nil {
		return "", finds, fmt.Errorf("research: synthesize: %w", err)
	}
	if strings.HasPrefix(strings.TrimSpace(body), noUsableFindingsSentinel) {
		why := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(body), noUsableFindingsSentinel))
		return "", finds, fmt.Errorf("research: no usable findings — %s", why)
	}
	report = strings.TrimRight(body, "\n")
	if references != "" {
		report += "\n\n" + references
	}
	return report, finds, nil
}

func runWithPersistence(ctx context.Context, planner model.LLM, rt *TeamRuntime, store *research.Store,
	question string, opts researchOpts, modelID, backend, replayOf string,
	say func(string, ...any), emit timelineEmitter) (id, report string, err error) {

	startedAt := time.Now()
	var run *research.Run
	if store != nil {
		mf := research.Manifest{
			Question: question, Model: modelID, Backend: backend,
			Depth: opts.depth, MaxAgents: opts.maxAgents, Parallel: opts.parallel,
			AwaitTimeout: opts.awaitTimeout, MaxTime: opts.maxTime,
			ReplayOf: replayOf,
		}
		r, oerr := store.Create(mf)
		if oerr != nil {
			say("⚠ couldn't open run record: %v — running without audit log", oerr)
			research.RecordFailed.Log(ctx, "op", "create the run record", "err", oerr)
		} else {
			run = r
			id = r.ID()
			say(sayRunID, id)
		}
	}

	ctx, act := event.Start(ctx, research.RunActivity, "run", id, "question", question)
	defer func() {
		endErr := err
		if errors.As(err, new(*ClarifyNeededError)) {
			endErr = nil
		}
		act.End(&endErr)
	}()
	report, finds, err := deepResearch(ctx, planner, rt, question, opts, say, run, emit)

	if run != nil {
		status := research.StatusDone
		errMsg := ""
		if err != nil {
			status = research.StatusError
			errMsg = err.Error()
			if strings.Contains(errMsg, "no usable findings") && len(run.Manifest().Findings) > 0 {
				status = research.StatusPartial
			}
		}
		refs := parseReferencesURIs(report)
		if ferr := run.Finalize(report, refs, status, errMsg); ferr != nil {
			say("⚠ couldn't finalize run record: %v", ferr)
			research.RecordFailed.Log(ctx, "run", id, "op", "finalize the run record", "err", ferr)
		}
	}

	if emit != nil {
		doneStatus := "done"
		if err != nil {
			doneStatus = "error"
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		emit(tui.ResearchTimelineUpdate{
			Kind: "done",
			Done: &tui.ResearchDoneData{
				Status:   doneStatus,
				Error:    errMsg,
				NumRefs:  len(parseReferencesURIs(report)),
				NumFinds: finds,
				Duration: time.Since(startedAt),
			},
		})
	}
	return id, report, err
}

var (
	leakedToolCallJSON = regexp.MustCompile(`(?s)<tool_call>.*?</tool_call>`)
	leakedToolCallXML  = regexp.MustCompile(`(?s)<?\s*function=[^>\s]+>.*?<\s*/\s*function\s*>`)
	leakedToolFenced   = regexp.MustCompile("(?s)```tool_code\\s*\\n.*?\\n```")
	leakedToolTrailing = regexp.MustCompile(`(?s)<?tool_call>?[\s\S]*$|(?:^|\n)[^a-zA-Z0-9]*function=[^>\s]+>[\s\S]*$`)
)

func stripToolCallNoise(s string) string {
	if s == "" {
		return s
	}
	s = leakedToolCallJSON.ReplaceAllString(s, "")
	s = leakedToolCallXML.ReplaceAllString(s, "")
	s = leakedToolFenced.ReplaceAllString(s, "")
	if strings.Contains(s, "<tool_call") || strings.Contains(s, "function=") || strings.Contains(s, "<parameter") {
		s = leakedToolTrailing.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}

func parseReferencesURIs(report string) []string {
	idx := strings.LastIndex(report, "## References")
	if idx < 0 {
		return nil
	}
	tail := report[idx+len("## References"):]
	var out []string
	for _, line := range strings.Split(tail, "\n") {
		if m := sourceLine.FindStringSubmatch(line); m != nil {
			out = append(out, strings.TrimSpace(m[2]))
		}
	}
	return out
}

func runResearchWaves(ctx context.Context, rt *TeamRuntime, goal string, subqs []string, parallel int, timeout time.Duration, say func(string, ...any), emit timelineEmitter, cycle, total int) []string {
	if parallel < 1 {
		parallel = 1
	}
	var ids []string
	for i := 0; i < len(subqs); i += parallel {
		end := min(i+parallel, len(subqs))
		for _, sq := range subqs[i:end] {
			id, err := rt.Spawn(ctx, "researcher", researcherTask(goal, sq))
			if err != nil {
				say("  ! spawn failed: %v", err)
				continue
			}
			ids = append(ids, id)
			emitSafe(emit, tui.ResearchTimelineUpdate{
				Kind:  "agent_status",
				Cycle: cycle, Total: total,
				Agent: &tui.ResearchAgentRow{ID: id, SubQ: sq, Status: "running"},
			})
		}
		say("dispatched %d–%d of %d; waiting…", i+1, end, len(subqs))
		emitSafe(emit, tui.ResearchTimelineUpdate{
			Kind: "wave", Cycle: cycle, Total: total,
			Wave: &tui.ResearchWaveData{From: i + 1, To: end, Total: len(subqs)},
		})
		rt.Await(ctx, timeout)
		if ctx.Err() != nil {
			break
		}
		if n := rt.CancelStuck(60 * time.Second); n > 0 {
			say("⏱  wave timed out — salvaged %d stuck agent(s)", n)
		}
	}
	return ids
}

func reflect(ctx context.Context, planner model.LLM, question string, results []TeamResult, maxQ int) ([]string, error) {
	var found strings.Builder
	for _, r := range results {
		if r.Status == "done" && strings.TrimSpace(r.Result) != "" {
			fmt.Fprintf(&found, "- %s\n", clip(oneLineStr(r.Result), 280))
		}
	}
	if strings.TrimSpace(found.String()) == "" {
		return nil, nil
	}
	prompt := fmt.Sprintf(`You are reviewing a deep-research investigation in progress.

Question: %s

Findings so far (one line each):
%s
If these findings already answer the question well, output exactly: DONE
Otherwise output ONLY a numbered list of up to %d NEW, specific sub-questions
targeting the most important GAPS or unresolved contradictions still missing.
Do not repeat angles already covered above.`, question, found.String(), maxQ)
	resp, err := planner.Generate(ctx, model.GenerateRequest{
		Messages:  []model.Message{{Role: "user", Content: prompt}},
		MaxTokens: 600,
	})
	if err != nil {
		return nil, err
	}
	if hasReflectDoneSentinel(resp.Text) {
		return nil, nil
	}
	return parseNumberedList(resp.Text, maxQ), nil
}

func hasReflectDoneSentinel(text string) bool {
	for _, raw := range strings.Split(text, "\n") {
		if numberedRE.MatchString(raw) {
			continue
		}
		stripped := strings.TrimFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) })
		if strings.EqualFold(stripped, "DONE") {
			return true
		}
	}
	return false
}

func normalizeQuestion(q string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(q))), " ")
}

func researchDoc(question, report string) string {
	return fmt.Sprintf("# Research: %s\n_Generated %s by tenant deep-research._\n\n%s\n",
		question, time.Now().Format("2006-01-02 15:04"), strings.TrimSpace(report))
}

func researchFilename(question string) string {
	var parts []string
	for _, w := range strings.Fields(strings.ToLower(question)) {
		clean := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, w)
		if clean != "" {
			parts = append(parts, clean)
		}
		if len(parts) >= 8 {
			break
		}
	}
	slug := strings.Join(parts, "-")
	if slug == "" {
		slug = "topic"
	}
	return fmt.Sprintf("research-%s-%s.md", slug, time.Now().Format("2006-01-02"))
}

func writeWikiReport(wikiDir, question, report string) (string, error) {
	if strings.TrimSpace(wikiDir) == "" {
		return "", fmt.Errorf("no wiki directory configured")
	}
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(wikiDir, researchFilename(question))
	if err := fsperm.WriteFile(path, []byte(researchDoc(question, report))); err != nil {
		return "", err
	}
	return path, nil
}

func researchPlan(ctx context.Context, planner model.LLM, question string, maxQ int) ([]string, error) {
	prompt := fmt.Sprintf(`You are planning a deep-research investigation.

Break the question below into up to %d INDEPENDENT sub-questions that can each be
researched on their own, in parallel. Each must be a complete, standalone question
(no references to "the above"). Cover distinct angles; avoid overlap.

Output ONLY a numbered list — one sub-question per line, nothing else.

Question: %s`, maxQ, question)
	resp, err := planner.Generate(ctx, model.GenerateRequest{
		Messages:  []model.Message{{Role: "user", Content: prompt}},
		MaxTokens: 1024,
	})
	if err != nil {
		return nil, err
	}
	return parseNumberedList(resp.Text, maxQ), nil
}

func researcherTask(goal, subq string) string {
	return fmt.Sprintf(`Overall research goal: %s

YOUR sub-question to investigate (focus only on this): %s

How to investigate (FOLLOW THIS SEQUENCE EXACTLY):
1. Run ONE web_search for the sub-question.
2. From those results, web_navigate into 2–4 of the most promising URLs and
   web_read each. The reading is where the findings come from.
3. STOP gathering after you have read 2–4 pages with usable content. Do not
   keep searching for "just one more source." Do not redo the same search
   with different keywords. You have enough.
4. (Optional) wiki_search / memory_search for anything internal — at MOST
   one call.
5. WRITE THE REPORT. Your VERY NEXT response after that final tool call must
   be the findings report itself, in plain markdown prose, with NO further
   tool calls.

Hard limits: at most 8 tool calls total. After the 6th, you MUST stop
gathering and write up what you have, even if incomplete — say "I could not
find X" rather than continuing to search.

Your final response IS THE REPORT itself — concise findings written as prose
paragraphs, not a transcript. Do NOT include tool_call JSON, raw search-result
listings, raw HTML, or your reasoning steps in the final response. Write what
you LEARNED from the pages you read.

Requirements:
- Ground every claim in a page you actually read. If you couldn't find it, say
  so plainly in one short sentence — never fabricate.
- Cite inline with [1], [2] markers.
- END with a "## Sources" section listing each marker, one per line.
  Use the URI that matches WHERE you got the claim:
    [1] https://example.com/page             (web — from web_read)
    [2] wiki:notes/path/to/file.md           (internal wiki — from wiki_search)
  Internal sources are first-class — cite them the same way as web pages.
  For a wiki citation, copy the EXACT file path that wiki_search returned (the
  bracketed value, before any " › heading").

Start your final response directly with the findings (no "Here is my report"
preamble).`, goal, subq)
}

const noUsableFindingsSentinel = "NO_USABLE_FINDINGS:"

func synthesizeReport(ctx context.Context, planner model.LLM, question, findings string) (string, error) {
	prompt := fmt.Sprintf(`You are writing a FINAL research report. Output ONLY the markdown report —
nothing else. No preamble. No meta-commentary. No numbered analysis steps. No
"Self-Correction" / "Mental Draft" / "Drafting Response" sections. No chain-of-
thought. No quotes from this prompt. START your output with a markdown heading
(# Title) and write the report directly.

Using ONLY the sub-agent findings below, write a comprehensive, well-structured
markdown report answering the question.

Requirements:
- Use ONLY information present in the findings — never invent facts or sources.
- PRESERVE the [n] citation markers exactly as they appear in the findings.
- If findings conflict, or a sub-agent reported it couldn't find something, say
  so plainly in ONE short paragraph — do not pad with speculation.
- Do NOT write a "References"/"Sources" section — it is appended automatically.

If the findings contain ONLY tool-call logs / a search query with no actual
content, output EXACTLY one line:
%s <one-sentence explanation of what was missing>

Question: %s

=== Sub-agent findings ===
%s`, noUsableFindingsSentinel, question, findings)
	var problem string
	for attempt, budget := range []int{8000, 16000} {
		p := prompt
		if attempt > 0 {
			p += "\n\nYour previous output was rejected: " + problem +
				". Do not plan or think out loud. Write the finished report now, starting with \"# \"."
		}
		resp, err := planner.Generate(ctx, model.GenerateRequest{
			Messages:  []model.Message{{Role: "user", Content: p}},
			MaxTokens: budget,
		})
		if err != nil && attempt > 0 {
			return "", fmt.Errorf("the model didn't write a usable report (%s); the retry failed: %w", problem, err)
		}
		if err != nil {
			return "", err
		}
		body := sanitizeReport(resp.Text)
		if problem = reportProblem(body, resp.FinishReason); problem == "" {
			return body, nil
		}
	}
	return "", fmt.Errorf("the model didn't write a usable report (%s); try a different planner model", problem)
}

func reportProblem(body, finishReason string) string {
	t := strings.TrimSpace(body)
	switch {
	case strings.HasPrefix(t, noUsableFindingsSentinel):
		return ""
	case finishReason == "length":
		return "it ran out of tokens before finishing"
	case planningShare(t) > 0.25:
		return "it is mostly planning notes, not a report"
	}
	return ""
}

var planningOpeners = []string{"we need", "need ", "i need", "we should", "i should", "let's ", "let me ",
	"i'll ", "we'll ", "we can ", "maybe ", "ok,", "okay,", "hmm"}

func isPlanningLine(l string) bool {
	l = strings.ToLower(strings.TrimSpace(l))
	for _, o := range planningOpeners {
		if strings.HasPrefix(l, o) {
			return true
		}
	}
	return false
}

func planningShare(s string) float64 {
	var prose, planning int
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") {
			continue
		}
		prose++
		if isPlanningLine(t) {
			planning++
		}
	}
	if prose == 0 {
		return 0
	}
	return float64(planning) / float64(prose)
}

func sanitizeReport(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	run := 0
	var last string
	flush := func() {
		if run >= 3 {
			out = append(out, "…[truncated repeated output]")
		} else {
			for i := 0; i < run; i++ {
				out = append(out, last)
			}
		}
		run = 0
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		degenerate := t != "" && (strings.TrimLeft(t, ".") == "" ||
			(len(t) <= 8 && strings.Count(t, string(t[0])) == len(t)))
		if degenerate && (run == 0 || strings.TrimSpace(last) == t) {
			last = l
			run++
			continue
		}
		flush()
		out = append(out, l)
	}
	flush()
	cleaned := strings.Join(out, "\n")

	if looksLikeReasoningPreamble(cleaned) {
		if idx := firstMarkdownHeading(cleaned); idx > 0 {
			cleaned = cleaned[idx:]
		}
	}
	return strings.TrimSpace(cleaned)
}

func looksLikeReasoningPreamble(s string) bool {
	first := s
	if len(first) > 600 {
		first = first[:600]
	}
	for _, marker := range []string{"*Self-Correction", "Mental Draft", "*Drafting Response",
		"*Final Polish", "*Refining based", "Self-Correction:", "Constraint Check:"} {
		if strings.Contains(first, marker) {
			return true
		}
	}
	for _, l := range strings.Split(first, "\n") {
		if strings.TrimSpace(l) != "" {
			return isPlanningLine(l)
		}
	}
	return false
}

func firstMarkdownHeading(s string) int {
	for i := 0; i < len(s); i++ {
		if i == 0 || s[i-1] == '\n' {
			j := i
			for j < len(s) && s[j] == '#' {
				j++
			}
			if j > i && j < len(s) && s[j] == ' ' {
				return i
			}
		}
	}
	return -1
}

var (
	numberedRE  = regexp.MustCompile(`^\s*(?:\d+[.)]|[-*•])\s+(.+\S)\s*$`)
	citeMarker  = regexp.MustCompile(`\[(\d+)\]`)
	sourceLine  = regexp.MustCompile(`^\s*\[?(\d+)\]?[.)]?\s+([a-z][a-z0-9+.-]*:\S+)`)
	sourcesHead = regexp.MustCompile(`(?im)^\s*#{1,6}\s*sources\s*:?\s*$`)
)

func parseNumberedList(s string, maxQ int) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if m := numberedRE.FindStringSubmatch(line); m != nil {
			item := strings.TrimSpace(m[1])
			if item != "" && looksLikeQuestion(item) {
				out = append(out, item)
			}
		}
		if len(out) >= maxQ {
			break
		}
	}
	return out
}

func looksLikeQuestion(item string) bool {
	if len(item) > 300 {
		return false
	}
	lower := strings.ToLower(item)
	for _, marker := range []string{
		"*correction", "*self-correction", "self-correction:", "*drafting",
		"mental draft", "*refining", "let me ", "i need to ", "wait,",
		"actually,", "the prompt says", "as i mentioned",
	} {
		if strings.HasPrefix(lower, marker) {
			return false
		}
	}
	return true
}

func collapseCitations(results []TeamResult) (combined, references string) {
	globalByURL := map[string]int{}
	var order []string
	var cb strings.Builder
	finding := 0
	for _, res := range results {
		body := strings.TrimSpace(res.Result)
		if res.Status != "done" || body == "" || body == "(no result)" {
			continue
		}
		text, srcs := splitSources(body)
		rewritten := citeMarker.ReplaceAllStringFunc(text, func(mk string) string {
			n, _ := strconv.Atoi(mk[1 : len(mk)-1])
			url, ok := srcs[n]
			if !ok {
				return mk
			}
			g, seen := globalByURL[url]
			if !seen {
				order = append(order, url)
				g = len(order)
				globalByURL[url] = g
			}
			return "[" + strconv.Itoa(g) + "]"
		})
		finding++
		fmt.Fprintf(&cb, "### Finding %d\n%s\n\n", finding, strings.TrimSpace(rewritten))
	}
	if len(order) > 0 {
		var rb strings.Builder
		rb.WriteString("## References\n")
		for i, url := range order {
			fmt.Fprintf(&rb, "[%d] %s\n", i+1, url)
		}
		references = strings.TrimRight(rb.String(), "\n")
	}
	return strings.TrimRight(cb.String(), "\n"), references
}

func splitSources(report string) (body string, srcs map[int]string) {
	srcs = map[int]string{}
	loc := sourcesHead.FindStringIndex(report)
	if loc == nil {
		return strings.TrimRight(report, "\n"), srcs
	}
	body = strings.TrimRight(report[:loc[0]], "\n")
	for _, line := range strings.Split(report[loc[1]:], "\n") {
		if m := sourceLine.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			srcs[n] = strings.TrimSpace(m[2])
		}
	}
	return body, srcs
}

const sayRunID = "📋 run id: %s"

var errResearchBusy = errors.New("a research run is already going; wait for it to finish, or stop it first (/research stop)")

type researchControl struct {
	ag           *agent.Agent
	rt           *TeamRuntime
	say          func(string, ...any)
	opts         researchOpts
	store        *research.Store
	emitTimeline timelineEmitter
	wiki         *wikiLive
	busy         *atomic.Bool
	profiles     func() map[string]*agentProfile
}

func (rc *researchControl) Research(ctx context.Context, question string) (string, error) {
	_, report, err := rc.runOne(ctx, question, "", false)
	return report, err
}

func (rc *researchControl) ResearchAfterClarify(ctx context.Context, enrichedQuestion string) (string, error) {
	_, report, err := rc.runOne(ctx, enrichedQuestion, "", true)
	return report, err
}

func (rc *researchControl) runOne(ctx context.Context, question, replayOf string, skipClarify bool) (id, report string, err error) {
	if rc.busy != nil {
		if !rc.busy.CompareAndSwap(false, true) {
			return "", "", errResearchBusy
		}
		defer rc.busy.Store(false)
	}
	if rc.profiles != nil {
		rc.rt.SetAgentProfiles(rc.profiles())
	}
	planner, profile, err := rc.ag.Router().LLMForRole(ctx, model.RolePlanner)
	if err != nil {
		return "", "", fmt.Errorf("resolve planner: %w", err)
	}
	opts := rc.opts
	if skipClarify {
		opts.noClarify = true
	}
	id, report, err = runWithPersistence(ctx, planner, rc.rt, rc.store,
		question, opts, profile.Model, profile.Backend, replayOf, rc.say, rc.emitTimeline)
	if err != nil {
		return id, "", err
	}
	if wikiDir, wikiIndex := rc.wiki.get(); wikiDir != "" {
		if path, werr := writeWikiReport(wikiDir, question, report); werr != nil {
			rc.say("⚠ couldn't save to wiki: %v", werr)
			research.WikiFailed.Log(ctx, "op", "write the report", "err", werr)
		} else {
			rc.say("📄 saved to wiki: %s", path)
			if wikiIndex != nil {
				if _, _, rerr := wikiIndex.Reindex(ctx); rerr != nil {
					rc.say("⚠ wiki indexed file but reindex failed: %v", rerr)
					research.WikiFailed.Log(ctx, "op", "reindex", "err", rerr)
				}
			}
		}
	}
	return id, report, nil
}

func (rc *researchControl) ResearchHistory(limit int) ([]tui.ResearchHistoryRow, error) {
	if rc.store == nil {
		return nil, fmt.Errorf("research history is unavailable (no store configured)")
	}
	ms, err := rc.store.List(limit)
	if err != nil {
		return nil, err
	}
	out := make([]tui.ResearchHistoryRow, 0, len(ms))
	for _, m := range ms {
		row := tui.ResearchHistoryRow{
			ID: m.ID, Question: m.Question, Status: string(m.Status),
			Started: m.Started, Model: m.Model, Cycles: m.Cycles,
			NumFinds: len(m.Findings), NumRefs: len(m.References),
			ReplayOf: m.ReplayOf,
		}
		if !m.Finished.IsZero() {
			row.Duration = m.Finished.Sub(m.Started)
		}
		out = append(out, row)
	}
	return out, nil
}

func (rc *researchControl) ResearchShow(id string) (string, error) {
	if rc.store == nil {
		return "", fmt.Errorf("research history is unavailable")
	}
	m, body, err := rc.store.Get(id)
	if err != nil {
		return "", err
	}
	return renderResearchShow(m, body), nil
}

func renderResearchShow(m research.Manifest, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "── %s ──\n", m.ID)
	fmt.Fprintf(&b, "Question: %s\n", m.Question)
	fmt.Fprintf(&b, "Status:   %s   Model: %s   Cycles: %d   Findings: %d   Refs: %d\n",
		m.Status, m.Model, m.Cycles, len(m.Findings), len(m.References))
	if m.ReplayOf != "" {
		fmt.Fprintf(&b, "Replay of: %s\n", m.ReplayOf)
	}
	dur := ""
	if !m.Finished.IsZero() {
		dur = m.Finished.Sub(m.Started).Round(time.Second).String()
	}
	fmt.Fprintf(&b, "Started: %s   Duration: %s\n", m.Started.Format("2006-01-02 15:04:05"), dur)
	if m.ErrorMessage != "" {
		fmt.Fprintf(&b, "Error:    %s\n", m.ErrorMessage)
	}
	b.WriteString("──\n\n")
	if strings.TrimSpace(body) == "" {
		b.WriteString("(no report — the run finished without a synthesized report)")
	} else {
		b.WriteString(body)
	}
	return b.String()
}

func (rc *researchControl) ResearchReplay(ctx context.Context, id string) (string, error) {
	if rc.store == nil {
		return "", fmt.Errorf("research history is unavailable")
	}
	m, _, err := rc.store.Get(id)
	if err != nil {
		return "", fmt.Errorf("replay: %w", err)
	}
	rc.say("⟳ replaying %s: %s", id, clip(m.Question, 80))
	_, report, err := rc.runOne(ctx, m.Question, id, true)
	return report, err
}

func (rc *researchControl) ResearchDelete(id string) error {
	if rc.store == nil {
		return fmt.Errorf("research history is unavailable")
	}
	return rc.store.Delete(id)
}

func cmdResearch(ctx context.Context, args []string) error {
	if len(args) >= 1 {
		switch strings.ToLower(args[0]) {
		case "list", "history":
			return cmdResearchList(ctx, args[1:])
		case "show":
			return cmdResearchShow(ctx, args[1:])
		case "delete", "rm":
			return cmdResearchDelete(ctx, args[1:])
		}
	}
	fs := flag.NewFlagSet("research", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	maxAgents := fs.Int("agents", 5, "sub-questions per cycle (plan + each reflection)")
	parallel := fs.Int("parallel", 3, "max concurrent researchers per wave")
	awaitTO := fs.Duration("await-timeout", 10*time.Minute, "how long to wait for each wave")
	depth := fs.Int("depth", 2, "reflection cycles (1 = single pass; >1 = iterative deepening)")
	maxTime := fs.Duration("max-time", 20*time.Minute, "wall-clock cap across all cycles (0 = none)")
	out := fs.String("out", "", "write the report to this exact path (overrides --wiki/stdout)")
	toStdout := fs.Bool("stdout", false, "force-print the report to stdout (skips wiki auto-deposit)")
	noClarify := fs.Bool("no-clarify", false, "skip the up-front clarification prompt for vague queries")
	if err := fs.Parse(args); err != nil {
		return err
	}
	question := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if question == "" {
		return fmt.Errorf("usage: tenant research [flags] \"<question>\"\n       tenant research list [N]\n       tenant research show <id>\n       tenant research delete <id>")
	}
	if err := c.resolve(); err != nil {
		return err
	}
	applyPluginConfig(c, pf)
	expandPluginPaths(pf)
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

	teamWeb := true
	webCfg := webConfig(c.cfgDir, c.dataDir, pf, c.lc)
	webPolicy := web.Policy{AllowInteract: webFlagsOf(pf).allowInteract}
	webFlagsOf(pf).on = false

	shared, _, cleanupMux, err := buildToolMux(ctx, c, router, pf, nil, log)
	if err != nil {
		return err
	}
	defer cleanupMux()

	skillStore, serr := skills.Open(filepath.Join(c.dataDir, "skills.db"))
	if serr != nil {
		return serr
	}
	defer skillStore.Close()
	skEmb, embProfile, _ := router.EmbedderForRole(ctx, model.RoleEmbedder)
	prof, _ := userprofile.Load(c.dataDir, c.agent)
	budgets := configuredBudgets(c.lc)
	bus := orchestra.NewBusWithHistoryCap(budgets.BusHistoryCap)
	bus.Register(c.agent)

	var outMu sync.Mutex
	say := func(format string, a ...any) {
		outMu.Lock()
		fmt.Fprintf(os.Stderr, "· "+format+"\n", a...)
		outMu.Unlock()
	}
	observe := func(id string, e agent.Event) {
		switch e.Kind {
		case agent.EventToolCall:
			say("  [%s] → %s %s", id, e.Tool, clip(e.Args, 70))
		case agent.EventToolResult:
			tag := "✓"
			if e.IsErr {
				tag = "✗"
			}
			say("  [%s] %s %s ← %d chars: %s", id, tag, e.Tool, len(e.Result), clip(oneLineStr(e.Result), 100))
		case agent.EventFinal:
			say("  [%s] ✦ done", id)
		case agent.EventError:
			say("  [%s] ✗ %s", id, clip(e.Text, 100))
		case agent.EventTruncated:
			say("  [%s] ! loop ceiling — synthesized", id)
		case agent.EventStuck:
			say("  [%s] ! stuck repeating — synthesized", id)
		}
	}

	var researchAgents map[string]*agentProfile
	if lcInit, err := loadLaunchConfig(c.cfgDir); err == nil {
		researchAgents = effectiveAgents(lcInit)
	} else {
		researchAgents = effectiveAgents(nil)
	}
	rt := newTeamRuntime(TeamConfig{
		LazyTools: launchLazyTools(c.lc),
		Bus:       bus, Router: router, Stores: st, Shared: shared, Skills: skillStore,
		Embedder: skEmb, EmbedderID: string(embProfile.ID), Compressor: &compress.Compressor{Router: router},
		Profile: prof, OrchID: c.agent, Log: log, Observe: observe, Budgets: budgets,
		Web: teamWeb, WebConfig: webCfg, WebPolicy: webPolicy,
		Shots:         filepath.Join(c.dataDir, "screenshots"),
		AgentProfiles: researchAgents,
		CfgDir:        c.cfgDir,
		EmbedProfile:  embProfile,
	})
	defer rt.Close()

	planner, profile, err := router.LLMForRole(ctx, model.RolePlanner)
	if err != nil {
		return fmt.Errorf("resolve planner: %w", err)
	}

	rstore, serr := research.New(c.dataDir)
	if serr != nil {
		say("⚠ couldn't open research store: %v — running without audit log", serr)
		research.RecordFailed.Log(ctx, "op", "open the store", "err", serr)
		rstore = nil
	}

	mkOpts := func(skipClarify bool) researchOpts {
		return researchOpts{
			maxAgents: *maxAgents, parallel: *parallel, awaitTimeout: *awaitTO,
			depth: *depth, maxTime: *maxTime,
			noClarify: *noClarify || skipClarify,
		}
	}
	_, report, err := runWithPersistence(ctx, planner, rt, rstore, question, mkOpts(false),
		profile.Model, profile.Backend, "", say, nil)
	var clarErr *ClarifyNeededError
	if errors.As(err, &clarErr) {
		answer, prerr := promptClarifyStdin(clarErr.Questions)
		if prerr != nil {
			return fmt.Errorf("clarify: %w", prerr)
		}
		enriched := EnrichClarified(clarErr.Question, answer)
		say("→ proceeding with: %s", clip(oneLineStr(enriched), 120))
		_, report, err = runWithPersistence(ctx, planner, rt, rstore, enriched, mkOpts(true),
			profile.Model, profile.Backend, "", say, nil)
	}
	if err != nil {
		return err
	}

	switch {
	case *out != "":
		if werr := fsperm.WriteFile(*out, []byte(researchDoc(question, report))); werr != nil {
			return fmt.Errorf("write report: %w", werr)
		}
		say("report written to %s", *out)
	case *toStdout:
		fmt.Println(report)
	case wikiFlagsOf(pf).dir != "":
		path, werr := writeWikiReport(wikiFlagsOf(pf).dir, question, report)
		if werr != nil {
			say("⚠ couldn't write to wiki (%v) — printing instead", werr)
			research.WikiFailed.Log(ctx, "op", "write the report", "err", werr)
			fmt.Println(report)
			return nil
		}
		say("📄 saved to wiki: %s", path)
	default:
		fmt.Println(report)
	}
	return nil
}

func cmdResearchList(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("research list", flag.ContinueOnError)
	c := bindCommon(fs)
	limit := fs.Int("limit", 20, "max entries (0 = all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if rest := fs.Args(); len(rest) == 1 {
		if n, err := strconv.Atoi(rest[0]); err == nil {
			*limit = n
		}
	}
	if err := c.resolve(); err != nil {
		return err
	}
	store, err := research.New(c.dataDir)
	if err != nil {
		return fmt.Errorf("open research store: %w", err)
	}
	ms, err := store.List(*limit)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Println("no past research runs yet — try `tenant research \"<question>\"`")
		return nil
	}
	fmt.Printf("%d run(s):\n", len(ms))
	for _, m := range ms {
		dur := "—"
		if !m.Finished.IsZero() {
			dur = m.Finished.Sub(m.Started).Round(time.Second).String()
		}
		extra := ""
		if m.ReplayOf != "" {
			extra = "  (replay of " + m.ReplayOf + ")"
		}
		fmt.Printf("  %s  %-8s  %2dF/%dR  %6s  %s — %s%s\n",
			m.Started.Local().Format("01-02 15:04"),
			m.Status, len(m.Findings), len(m.References), dur,
			m.ID, clip(m.Question, 60), extra)
	}
	return nil
}

func cmdResearchShow(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("research show", flag.ContinueOnError)
	c := bindCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	id := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if id == "" {
		return fmt.Errorf("usage: tenant research show <id>")
	}
	if err := c.resolve(); err != nil {
		return err
	}
	store, err := research.New(c.dataDir)
	if err != nil {
		return fmt.Errorf("open research store: %w", err)
	}
	m, body, err := store.Get(id)
	if err != nil {
		return fmt.Errorf("show %s: %w", id, err)
	}
	fmt.Println(renderResearchShow(m, body))
	return nil
}

func cmdResearchDelete(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("research delete", flag.ContinueOnError)
	c := bindCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	id := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if id == "" {
		return fmt.Errorf("usage: tenant research delete <id>")
	}
	if err := c.resolve(); err != nil {
		return err
	}
	store, err := research.New(c.dataDir)
	if err != nil {
		return fmt.Errorf("open research store: %w", err)
	}
	if err := store.Delete(id); err != nil {
		return err
	}
	fmt.Printf("deleted %s\n", id)
	return nil
}

const rerankDupThreshold = 0.92

func rerankAndDedupFindings(
	ctx context.Context, embedder model.Embedder, question string,
	results []TeamResult, say func(string, ...any),
) []TeamResult {
	if embedder == nil || len(results) < 2 {
		return results
	}
	texts := []string{question}
	indexed := make([]int, 0, len(results))
	for i, r := range results {
		if r.Status != "done" || strings.TrimSpace(r.Result) == "" {
			continue
		}
		texts = append(texts, r.Result)
		indexed = append(indexed, i)
	}
	if len(indexed) < 2 {
		return results
	}
	vecs, err := embedder.Embed(ctx, texts)
	if err != nil || len(vecs) != len(texts) {
		return results
	}
	qv := vecs[0]
	type scored struct {
		idx int
		sim float64
		vec []float32
	}
	rows := make([]scored, len(indexed))
	for j, i := range indexed {
		rows[j] = scored{idx: i, sim: cosineSimF32(qv, vecs[j+1]), vec: vecs[j+1]}
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].sim > rows[b].sim })

	type keptRow struct {
		idx int
		vec []float32
	}
	kept := make([]keptRow, 0, len(rows))
	dropped := map[int]int{}
	for _, r := range rows {
		dup := -1
		for _, k := range kept {
			if cosineSimF32(r.vec, k.vec) >= rerankDupThreshold {
				dup = k.idx
				break
			}
		}
		if dup >= 0 {
			dropped[r.idx] = dup
			continue
		}
		kept = append(kept, keptRow{idx: r.idx, vec: r.vec})
	}

	if say != nil {
		for di, ki := range dropped {
			say("  ⊘ [%s] near-duplicate of [%s] — dropping from synthesis input",
				results[di].ID, results[ki].ID)
		}
	}

	out := make([]TeamResult, 0, len(results))
	keptIdx := make(map[int]bool, len(kept))
	for _, k := range kept {
		out = append(out, results[k.idx])
		keptIdx[k.idx] = true
	}
	for i, r := range results {
		if keptIdx[i] {
			continue
		}
		if _, isDup := dropped[i]; isDup {
			continue
		}
		out = append(out, r)
	}
	return out
}

func cosineSimF32(a, b []float32) float64 {
	return cosine.Similarity(a, b)
}
