package agent

import (
	"context"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/memory/assemble"
	"tenant/internal/orchestra"
)

type EventKind string

const (
	EventTurnStart        EventKind = "turn_start"
	EventTurnEnd          EventKind = "turn_end"
	EventRoute            EventKind = "route"
	EventMemory           EventKind = "memory"
	EventSkills           EventKind = "skills"
	EventToken            EventKind = "token"
	EventAssistant        EventKind = "assistant"
	EventToolCall         EventKind = "tool_call"
	EventToolResult       EventKind = "tool_result"
	EventValidation       EventKind = "validation"
	EventFinal            EventKind = "final"
	EventTruncated        EventKind = "truncated"
	EventStuck            EventKind = "stuck"
	EventError            EventKind = "error"
	EventCompact          EventKind = "compact"
	EventUsage            EventKind = "usage"
	EventThinking         EventKind = "thinking"
	EventThought          EventKind = "thought"
	EventInterject        EventKind = "interject"
	EventJudge            EventKind = "judge"
	EventRetry            EventKind = "retry"
	EventToolCatalog      EventKind = "tool_catalog"
	EventIngest           EventKind = "ingest"
	EventBus              EventKind = "bus"
	EventTeamBudget       EventKind = "team_budget"
	EventApproval         EventKind = "approval"
	EventApprovalPending  EventKind = "approval_pending"
	EventApprovalResolved EventKind = "approval_resolved"
	EventAddon            EventKind = "addon"
)

type ApprovalEvent struct {
	ID       string
	Category string
	Action   string
	Detail   string
	Note     string
	KeptNote string
	Origin   string
	Outcome  string
	Once     bool
}

type Event struct {
	Kind          EventKind
	TraceID       string
	ParentTraceID string
	Duration      time.Duration
	Think, Tools  time.Duration
	Agent         string
	Source        string
	Iter          int
	Text          string
	Tool          string
	Host          string
	ToolCallID    string
	Args          string
	Result        string
	IsErr         bool

	Budget     *assemble.BudgetReport
	TeamBudget *orchestra.BudgetStatus
	Approval   *ApprovalEvent

	PromptTokens     int
	CompletionTokens int
}

func (a *Agent) emit(e Event) {
	if a.cfg.Observer != nil {
		if t := a.turnTrace.Load(); t != nil && e.TraceID == "" {
			e.TraceID = *t
		}
		a.cfg.Observer(e)
	}
}

func (a *Agent) ev(ctx context.Context) context.Context { return event.WithLog(ctx, Turns, a.evlog) }

var Turns = event.NewProvider("turns", "turns")

var TurnRun = Turns.Event(1, event.Info, "Turn", "Turn", "agent", "text", "duration", "think", "tools", "error").Sensitive("text").
	Doc("A turn started (text is the message), or ended: a stop or a fail, with its duration and how much of it went to model calls (think) and tool calls (tools). A sub-agent's turn names the turn that spawned it as related.",
		"A message reached the agent: typed in the TUI or the dashboard, relayed from a channel, or sent by a job or a peer. A turn fails when its model can't be reached, its context can't be assembled, or its tool calls keep failing validation.",
		"None when it stops. When it fails, read its error, then the turn's other events (filter trace:<id>).")

var RouteSeen = Turns.Event(1001, event.Info, "Routing", "route observation", "text").
	Doc("The route classifier's view of the turn's message: the role it would pick, and whether it applied.",
		"Routing is configured (route in config.json); every turn is observed, in shadow or active mode.",
		"None. The route log has the decision's detail.")

var SkillsUsed = Turns.Event(1002, event.Info, "Skills", "skills retrieved", "text").
	Doc("Saved skills matched the message and were added to the turn's prompt (text names them).",
		"The skill library holds recipes close to what was asked.",
		"None. A skill that keeps matching the wrong requests can be edited or deleted with /skills.")

var ToolsRanked = Turns.Event(1003, event.Info, "Tools", "tool surface ranked", "text").
	Doc("Which tools the turn offers the model: all of them, or the top ranked by the message, or a tool hidden by its capability gate.",
		"The tool catalog is large enough for ranking, or a profile gate dropped a tool.",
		"None. If a tool the task needs is missing, check /tools and the profile's capabilities.")

var Interjected = Turns.Event(1004, event.Info, "Turn", "operator interjected", "iter", "text").Sensitive("text").
	Doc("The operator sent a message while the turn was running; the agent folded it in.",
		"A message typed mid-turn in the TUI or the dashboard.",
		"None.")

var FinalAnswer = Turns.Event(1005, event.Info, "Turn", "final response", "agent", "iter", "text").Sensitive("text").
	Doc("The turn's answer is ready.",
		"The model answered without calling another tool.",
		"None.")

var StepCache = Turns.Event(1007, event.Info, "Prompt cache", "Step {iter}: {cached_tokens} of {prompt_tokens} prompt tokens came from the model server's cache", "agent", "iter", "prompt_tokens", "cached_tokens").
	Doc("One model call of a turn: how much of its prompt the model server took from its cache instead of reading again (TEN-731). The first step of a turn usually reuses the least. Each later step should reuse nearly the whole prompt of the step before it; one that reuses far less lost the cache, and the server read the prompt again. The claudecode backend is different: each step is a new run of the claude CLI, which is sent the whole conversation again, and the figures can add up several model calls of that run. A low number there is not by itself a sign of a lost cache.",
		"The model's backend reported cached tokens for the call: a vLLM server started with --enable-prompt-tokens-details, another server or provider that sends usage.prompt_tokens_details.cached_tokens, or the claudecode backend. A server that has never reported a count writes no such line. Once a server has reported a count, a reply without one is shown as 0.",
		"None while later steps reuse most of the prompt. When one does not, text near the start of the prompt changed during the turn, or the server dropped its cache: a compaction, the oldest messages leaving the context budget, an old image replaced by a note, another client of the same server, or a server restart.")

var ToolDone = Turns.Event(1101, event.Info, "Tool call", "Tool {tool} finished in {duration}", "agent", "iter", "tool", "duration", "host", "via").
	Doc("A tool call returned. Its arguments and result are in the diagnostic channel (turns 9001 and 9002). host names the fleet machine a fleet_* call worked on; via is script for a call a tool_script script made (TEN-689, TEN-715).",
		"The model called a tool, or a tool_script script did.",
		"None. A tool that is often slow shows here first.")

var Compacted = Turns.Event(1201, event.Info, "Compaction", "working set compacted", "text").
	Doc("The conversation's working set was shortened (text: messages before and after): old tool results elided and older turns summarized.",
		"The working set passed its budget's high-water mark, the context overflowed mid-turn, or the operator ran /compress.",
		"None. Compaction that repeats every turn means the context budget is small for the conversation.")

var ToolRejected = Turns.Event(2001, event.Warning, "Validation", "tool call rejected {tool}", "agent", "iter", "tool", "text").
	Doc("A tool call failed validation before it ran: an unknown tool, arguments that aren't JSON, or a missing or mistyped argument (text). The model gets the error and may retry.",
		"The model called the tool wrongly: common with small local models, or after a tool's schema changed.",
		"None when it recovers. If the turn stops with too many validation failures, try a stronger model for the planner role.")

var ToolRetried = Turns.Event(2002, event.Warning, "Retry", "tool retry {tool}", "agent", "iter", "tool", "text").
	Doc("A tool call failed with a transient error and was retried (text: the attempt and the error).",
		"The tool's service was briefly unreachable, timed out, or rate-limited the request.",
		"None when a retry succeeds. Frequent retries point at the tool's service or the network.")

var Truncated = Turns.Event(2003, event.Warning, "Turn", "loop ceiling hit — forced synthesis", "agent", "text").Sensitive("text").
	Doc("The turn used all its planner iterations, so the agent wrote an answer from what it had gathered (text).",
		"The task needed more steps than plan_loop_ceiling allows.",
		"Raise the ceiling with /ceiling <n> (saved to plan_loop_ceiling in config.json) for long tasks, or use /goal.")

var StuckSynth = Turns.Event(2004, event.Warning, "Turn", "stuck repeating the same tool calls — forced synthesis", "agent", "text").Sensitive("text").
	Doc("The model kept making the same tool calls and getting the same results back, so the agent stopped looping and wrote an answer from what it had gathered (text). This is the repeat guard, not the loop ceiling.",
		"The model was stuck on one call, or it polled something whose output did not change for repeat_guard rounds in a row.",
		"Raising plan_loop_ceiling does not help here. For deliberate wait loops raise the guard with /ceiling repeat <n> (saved to repeat_guard in config.json), or turn it off with /ceiling repeat off.")

var RunRecordFailed = Turns.Event(2101, event.Warning, "Run record", "Could not {op} the run record of turn {trace_id}: {err}", "op", "trace_id", "err").
	Doc("The turn ran, but its record in runs.db was not written, so /runs and the dashboard won't show it (or show it unfinished).",
		"runs.db could not be written: the disk is full, the file is locked or damaged.",
		"Check free space and the data directory's permissions; tenant doctor checks runs.db.")

var EmbedFailed = Turns.Event(2102, event.Warning, "Retrieval", "Query embedding failed; the turn goes on without retrieval: {err}", "agent", "err").
	Doc("The message could not be embedded, so the turn runs without recalled memories, episodes or skills.",
		"The embedder role's model (often Ollama) is down, unreachable or not loaded.",
		"Check the embedder's backend (tenant doctor, the model log).")

var RoutedRoleUnavailable = Turns.Event(2103, event.Warning, "Routing", "Routed role {role} unavailable; using the planner: {err}", "agent", "role", "err").
	Doc("Active routing picked a role for the turn, but that role's model could not be resolved in time, so the turn runs on the planner.",
		"The role's backend is down or slow, or the route timeout (route.timeout_ms) is shorter than its warm-up.",
		"Check the role's backend in the model log, or raise route.timeout_ms.")

var EmptyFinal = Turns.Event(2104, event.Warning, "Turn", "The model gave an empty answer after {tools_called} tool calls; forcing a synthesis", "agent", "iter", "tools_called").
	Doc("The model stopped calling tools but wrote nothing, so the agent asked it again, with tools off, to answer from what it gathered.",
		"A thinking model's whole reply was a reasoning block, or the model gave up.",
		"None when the synthesis answers. If it happens often, try another planner model.")

var Oscillating = Turns.Event(2105, event.Warning, "Turn", "The same tool calls repeated {identical_runs} times; forcing a synthesis", "agent", "iter", "identical_runs").
	Doc("The model kept making the same tool calls, so the turn stopped looping and answered from what it had.",
		"A model locked onto one call that keeps returning the same result. A call whose result (or error text) changes each time counts as progress and runs to plan_loop_ceiling instead.",
		"Look at the repeated call's result in the turn's tool events. For a deliberate wait loop raise /ceiling repeat <n>; otherwise a stronger planner usually avoids it.")

var CompactFailed = Turns.Event(2106, event.Warning, "Compaction", "Working-set compaction failed at {stage}: {err}", "agent", "stage", "err").
	Doc("The working set could not be compacted, so the conversation stays long and the next turns may overflow the context.",
		"The compressor's model failed or timed out (stage summary), or eliding old tool results failed (stage microcompaction).",
		"Check the compressor's backend in the model log; /clear starts a fresh working set.")

var ToolHidden = Turns.Event(2107, event.Warning, "Tools", "Tool {tool} hidden: the active profile has no capability entry for gate {gate}", "tool", "gate", "profile").
	Doc("A tool was not offered to the model because its capability gate is unknown to the active profile. Written once per gate.",
		"The profile has no capabilities entry for the gate, and no built-in rule covers it.",
		"Add the gate to the profile's capabilities (allow or deny) so the choice is deliberate.")

var StreamRetry = Turns.Event(2108, event.Warning, "Retry", "Planner stream dropped; retrying on a fresh connection (attempt {attempt}): {err}", "agent", "iter", "attempt", "err").
	Doc("The planner's streamed reply broke off mid-way, so the call was sent again on a new connection.",
		"The backend recycled the connection (a GOAWAY or a reset), restarted, or the network dropped.",
		"None when the retry succeeds. Repeated drops point at the backend or a proxy in front of it.")

var RecordNotSaved = Turns.Event(2109, event.Warning, "Memory", "The turn's {record} was not saved: {err}", "agent", "record", "episode", "err").
	Doc("Part of the turn's memory was not written: an archive event (the transcript), its episode, or the episode's route tags.",
		"The memory store's database could not be written: the disk is full, or the file is locked or damaged.",
		"Check free space and the data directory; tenant doctor checks the stores.")

var TurnRefused = Turns.Event(2201, event.Warning, "Turn gate", "Turn from {source} refused: {err}", "source", "err").
	Doc("A message was not run because the shared agent's turn queue had no room for it.",
		"The queue is full, or this surface has used its share of it: turns are arriving faster than the agent finishes them.",
		"Wait for the running turns to finish. A queue that stays full means a stuck turn (see the dashboard's status) or too many jobs at once.")

var TurnError = Turns.Event(3001, event.Error, "Turn", "turn error", "agent", "iter", "text").
	Doc("The turn hit an error (text): a planner call failed, the context overflowed, or its forced synthesis failed. Some are recovered from: an overflow is compacted and retried.",
		"The model's backend failed or refused the request, or the conversation outgrew the model's context.",
		"Read the error; the model log usually has the backend's side. A turn that ends on it also has a turn fail (turns 1).")

var ToolFailed = Turns.Event(3101, event.Error, "Tool call", "Tool {tool} failed after {duration}", "agent", "iter", "tool", "duration", "error", "host", "via").
	Doc("A tool call returned an error, or was stopped before it ran (the data-flow check blocked it, for example), and then its duration is 0. The model gets the error and usually tries something else; the result is in the diagnostic channel (turns 9003), and error holds a failure outside the tool itself. host names the fleet machine a fleet_* call worked on; via is script for a call a tool_script script made (TEN-689, TEN-715).",
		"The tool refused its arguments, its service failed, or the tool is broken.",
		"None when the turn recovers. A tool that fails every time needs its configuration or its service checked.")

var RoutePanicked = Turns.Event(3102, event.Error, "Routing", "Route {hook} panicked; {fallback}", "agent", "hook", "fallback", "panic", "stack").
	Doc("The route classifier's code panicked. The turn went on without it.",
		"A bug in the route classifier or its policy.",
		"Report it with the stack; turn routing off (route in config.json) until it is fixed.")

var ImageDropped = Turns.Event(2110, event.Warning, "Images", "An image from {tool} was not attached: {err}", "agent", "tool", "err").
	Doc("A tool handed the model an image, but it couldn't be saved, so the model got the tool's text result without it (TEN-493).",
		"The image was too large, not a supported format (HEIC off macOS), or the data directory couldn't be written.",
		"None for a one-off. If it repeats, check free space and permissions on the data directory's attachments folder.")

var ToolPanicked = Turns.Event(3103, event.Critical, "Tool call", "Tool {tool} panicked: {panic}", "tool", "panic", "stack").
	Doc("A tool's code panicked. Only that call failed: the model got an error result and the turn went on.",
		"A bug in the tool or its plugin.",
		"Report it with the stack, and disable the tool (/disable) if it keeps happening.")

var ToolCallArgs = Turns.Event(9001, event.Info, "Tool call", "tool call {tool}", "agent", "iter", "tool", "args").Sensitive("args").Diagnostic().
	Doc("A tool call about to run, with its arguments.",
		"The model called a tool.",
		"None.")

var ToolResultBody = Turns.Event(9002, event.Info, "Tool call", "tool result {tool}", "agent", "iter", "tool", "duration", "result").Sensitive("result").Diagnostic().
	Doc("A tool call's result, as the model got it (before the result cap).",
		"A tool call returned.",
		"None.")

var ToolFailedBody = Turns.Event(9003, event.Error, "Tool call", "tool result {tool} failed", "agent", "iter", "tool", "duration", "result").Sensitive("result").Diagnostic().
	Doc("A failed tool call's result: the error the model got.",
		"A tool call returned an error.",
		"See turns 3101.")

var Judged = Turns.Event(1006, event.Info, "Judge", "judge checked an answer", "agent", "iter", "text").
	Doc("The judge in the loop checked a task's answer (TEN-510): done, or sent back to the planner with a nudge (text: the verdict and the failing checks' scores).",
		"The judge loop is on and triage called the prompt a task.",
		"None. A turn sent back repeatedly for the same check suggests the planner can't do that part; read the turn's tool events.")

var JudgeNotConfirmed = Turns.Event(2005, event.Warning, "Judge", "judge could not confirm an answer", "agent", "iter", "text").
	Doc("The answer went out with a 'judge: not confirmed' note (TEN-510); text says why: the rounds were used up, an action was blocked (so it wasn't sent back to ask again), or the loop forced the answer.",
		"The planner couldn't finish part of the ask, the operator or a safety setting refused an action, or the judge misread a finished answer.",
		"Read the answer and its tool events. If the judge is wrong for a kind of prompt, say so in the prompt, or turn the loop off with /judge off.")

var ReplyCallsTrimmed = Turns.Event(2112, event.Warning, "Tool call", "One reply asked for {calls} tool calls; {repeats} repeats and {over} past the ceiling of {limit} were answered without running", "agent", "iter", "calls", "repeats", "over", "limit").
	Doc("A single model reply held calls identical to an earlier one in that reply (same tool, same arguments), or more calls than the ceiling (32, or max_parallel_tools if higher). Each repeat ran once; every call not run got a one-line note as its result (TEN-695).",
		"The model looped inside one reply, emitting the same call over and over, or fanned out far wider than a task needs.",
		"None when the turn goes on. If it repeats, look at the reply in the turn's tool events; a stronger planner usually avoids it.")

var FinalAnswerRetry = Turns.Event(2114, event.Warning, "Turn", "The final-answer request gave no answer; asking once more without the tool list: {err}", "agent", "err").
	Doc("A turn was made to answer from what it had, with its tool list kept and tool choice none so the server's prompt cache still applies. The server refused that request, or its reply made a tool call (alone or after a sentence) or was empty, so it was sent once more without the tools (TEN-710). A server that is down, rate limited or out of balance is not asked again.",
		"The server refuses or ignores tool choice none, or the prompt was too long.",
		"None when the turn answers. If every forced answer does this, the server does not take tool choice none, and each one costs one more request.")

var ScriptRunnerStopped = Turns.Event(2113, event.Warning, "Tool call", "A tool_script runner stopped on its {reason} after {duration}", "reason", "duration", "error").
	Doc("The child process that runs one tool_script script ended before the script finished (TEN-715): reason is the time limit (2 minutes of the script's own running time, not counting approvals or tool calls), the memory limit (1 GB allocated in total; the runner frees nothing while a script runs, so a script that builds many large values reaches it even if it keeps little), the step limit (500 million Starlark steps, as in a loop that never ends), an oversized line (a line over 4 MiB from the runner) or a crash; error holds what the runner wrote to its error stream. The model got an error as the tool's result.",
		"The script ran a loop that never ends (the step limit, usually within seconds), did slow work or waited on a slow tool past the time limit, allocated more than 1 GB in total (one large value, or many in a loop), or the runner crashed (a recursion too deep for its stack, or a bug).",
		"None when it is rare: the model sees the error and can try a smaller script. A crash that repeats is a bug; the error field says where.")

var JudgeUnavailable = Turns.Event(2111, event.Warning, "Judge", "judge unavailable; answers go out unchecked", "agent", "text").
	Doc("A judge call failed, so the turn's answer went out without a check (TEN-510); judging pauses for a minute. Logged once per outage, not every turn.",
		"The judge server is down, unreachable, erroring, or answered in a shape it shouldn't.",
		"Check the judge server (/judge shows it). Answers keep flowing unchecked until it is back.")

var SessionReopened = Turns.Event(1302, event.Info, "Session", "Session {session} reopened with {messages} messages",
	"agent", "session", "was", "messages", "tokens", "skipped", "repaired", "dropped", "clipped", "compacted").
	Doc("A past session was read back from the archive into the agent, and the next message continues it. was is the session the agent left. tokens is a rough size (4 bytes per token). skipped counts archive lines that could not be read, repaired counts tool calls that had no result and were given an interrupted one, dropped counts tool results whose call was missing, clipped counts the oldest messages left out by the size cap, and compacted says the session was summarized as it opened.",
		"The operator reopened the session in the dashboard's Chat.",
		"None. Approvals given for the rest of a session were dropped, so those actions ask again.")

var SessionReopenFailed = Turns.Event(2302, event.Warning, "Session", "Session {session} could not be reopened: {err}", "agent", "session", "err").
	Doc("A past session could not be read back from the archive. The agent kept the conversation it had.",
		"The session's archive file could not be read, or it holds a line longer than 4 MiB.",
		"Check the file under archive/<month>/ in the data directory and the directory's permissions.")
