# The script tool, stage 2: scripts that write (TEN-716), 2026-12-20

The branch `feat/script-writes` widens `tool_script` (TEN-715, see
`2026-12-19-script-interpreter.md`): a script may now call every tool the model can call
directly, writes and connectors included. This note says what changed, what the owner
decided, what the reviewers found, what the tool-loop eval measured, and what was not
verified. Everything here was measured on 2026-12-20. The eval cells are three runs each;
nothing here is a statistical result.

## What the owner decided

- **Scope: full.** Every tool the model is offered directly, except starting another
  script.
- **Approval: ask per call.** Not one approval for a whole script, and not "only tools a
  rule already allows".
- **Data leaving: the same rule as direct calls.** Only word-for-word text from a tracked
  read triggers the ask. No stricter rule inside a script.

## What changed

One principle, implemented and tested: **a script's call is admitted exactly as the same
call made directly in the same turn would be.**

- **Callable set.** The nine-name list is gone. A script may call any tool in the registry
  that the profile allows, by its name or as `call("name", key=value)`. Never from a
  script: `tool_script` (no nesting), `tool_search` and `load_tool` (the agent loop handles
  them itself), and `ui_render` (its result draws a component mid-turn).
- **Approval.** The four places that refused a script's call now let it through to the
  normal path: the approval broker, the Discord card approver, the iMessage approver and
  the shared confirm. The prompt starts `[from a script]` and shows the arguments that will
  run. Allow rules match the plain call, so an "always" answer covers the same call made
  either way. A denial is the call's error and stops the script. Where nobody can answer,
  the call is refused as a direct call is.
- **Origin.** A script's call carries the origin of its turn. On the operator's own turn
  that includes the exec profile and computer use: a script can make screen actions, each
  still asking through the desktop plugin's own prompt.
- **The mark ends at a new turn.** A helper started from a script's call is not itself
  "from a script": its own calls are unmarked and rendered as any direct call. A script
  the helper runs marks its own calls again.
- **Time.** The 2 minutes count the script's own running time. The clock stops while a
  call, or its approval, is in flight. A call that arrives after the script was stopped is
  not answered.
- **Partial effects.** Nothing is rolled back. A stopped script's error ends with the
  calls that ran, as `write ×3, note ×1`.
- **Results.** A connector tool that declares an output schema gives a script its
  structured content alone, as dicts and lists. Everything else is text. A direct call's
  rendering is unchanged.
- **Records.** Security events 4101 to 4105 carry `caller=script`, and the run record's
  approval `via=script`. The stored detail stays the plain call.
- **The data-flow window.** The window of tracked reads is trimmed to 16 once, when a
  model step starts, and no longer on every read, so nothing a script reads can leave the
  window while its step runs. For direct calls nothing observable changes: their results
  are tracked after the reply's calls have run, and the next step trims as before.
- **Description.** It no longer lists tools: 1,458 characters, from 1,777. It gained one
  sentence: read large files and large results inside the script.
- **Unchanged.** 50 calls a model step, one call at a time, the child process and its
  step and memory limits, off by default behind `script_tools`.

## Reviews

A security reviewer and a Go reviewer, both fresh to the code, read the branch twice and
reran their probes after the fixes. Both ended on "push". Neither found a path where a
script's call runs without the prompt a direct call would get. Fixed on the way:

- **A script could push its own read out of the data-flow window and send it in one
  step:** read a secret, make 16 more reads, send the secret, with no ask. A direct
  sequence needs two steps for the same thing. Fixed by the per-step trim above; the
  reviewer's probe is now blocked.
- **The audit trail did not say a script made the call.** The prompt was marked, the
  records were not. Fixed with the two fields above.
- **A call could run after its script was stopped,** when the time limit or a cancel
  landed just after the script asked. With writes callable this mattered. Fixed in two
  places, each with a deterministic test.
- **The new clock was under-tested.** The Go reviewer broke its restart and its
  deduction, one at a time, and the suite still passed. Two tests now fail under those
  breaks, and a third covers the "calls that ran" line on the time-limit path.
- **A helper inherited the script mark** (found by the author): its own direct calls
  would have been labelled a script's and its connector results reshaped. Fixed by ending
  the mark where a turn starts.
- **The eval offered the record tools on all 17 tasks,** so the first 14 were not like for
  like with earlier runs. Now only on the three tasks that score them.

Accepted and recorded on TEN-716:

- Across two steps the window is as before: 17 reads in one step, a send in the next,
  and the oldest read is no longer tracked. A script is at parity with direct calls here.
- A turn's cancel that lands while a call is being dispatched can still let a write that
  ignores its context finish, as it can for a direct call.
- A script that sends data it has transformed is not caught, the same as when the model
  transforms it. This is the owner's "same rule" decision.
- A loop of gated calls raises a prompt each time unless a rule covers the tool, and the
  per-machine prompt rate limit can deny some.
- The broker's plain log lines do not carry `caller`; the catalogued events and the run
  record do.

## Checks on the final head

On `0cd59a7`, the last commit that changes code. The two commits after it add this note
and the regenerated architecture facts.

- **Full suite:** 100 packages ok, 0 FAIL, 12 with no test files.
- **Race run,** CI's own command (`go test -race -count=1 -timeout 60m ./...`) over every
  package: 100 ok, 0 FAIL, 0 data races, 12 with no test files.
- **`internal/script` alone,** five times over, with and without the race detector: ok.
  No runner process was left behind after the suites.
- **Builds and `go vet`:** clean for macOS, Linux and Windows.
- **`gofmt`, `go mod tidy` and `scripts/lint.sh`:** clean. `go.mod` and `go.sum` are
  unchanged against `main`: no new dependency.
- **Function-length list:** no line went up; two went down, and `Agent.Turn` keeps its
  line under its new name.
- **Comment rule:** no comment lines in the 31 `.go` files the branch changes.
- **Privacy scan** of the 1,128 lines the branch adds: no hits.
- **Mutation checks** by the Go reviewer and the author: the clock's restart, its
  deduction, the stopped-script check and the "calls that ran" line each have a test that
  fails when the code is broken.

## What the eval measured

Tool-loop subset, now 17 tasks: the 14 from before and three that write to an in-memory
record store and are scored by its final state (a fan-out of 12 writes, a
read-transform-write of 10, and a create that fails once midway). Off and on alternate,
one run at a time.

**Opus, the final binary, three runs each way.**

| | Off | On |
|---|---|---|
| Tasks passed of 17 | 17, 17, 17 | 17, 17, 17 |
| Model calls a run | 78.3 | 60.3 |
| Prompt tokens a run | 821,503 | 509,604 |
| `tool_script` calls a run | 0 | 22.7 |
| Script calls a run | 0 | 127.3 |
| Tasks that used a script | 0 | 13, 13, 14 |
| Failed `tool_script` calls, three runs | 0 | 4 |

- **38% fewer prompt tokens and 23% fewer model calls, every task passing.**
- **The first 14 tasks are level with stage 1:** 417,251 prompt tokens and 49.3 model calls
  a run, against 421,052 and 46.7 on the stage 1 binary. Widening the tool cost nothing
  there.
- **A script made the writes in all nine "on" runs of the three write tasks.** They are
  small tasks and save little: the fan-out costs about the same either way, the
  read-transform-write saves a model call in two runs of three, and the fail-midway task
  costs one more model call in two runs of three, because the script stops on the failed
  create and a second script finishes the rest.
- **The fail-midway task behaved as designed.** The error named the two creates that had
  run, and the model created only what was missing.
- **Of the 4 failed calls,** 3 are that task's built-in failure and 1 is a text result
  looped over as a list.
- **The tool's definition costs about 770 tokens on every model call** (3,046 tokens of
  tool definitions off, 3,812 on), down from about 1,070 in stage 1.
- No limit hit, no `turns/2113`.

**One regression found and fixed on the way.** On the first build the large-file task cost
68,000 to 99,000 prompt tokens where stage 1 cost 27,000: with the list of callable tools
gone from the description, the model made one direct read of the file before scripting.
One sentence in the description (read large files and large results inside the script)
brought it back to 26,000 to 34,000, every read inside a script.

**The self-hosted model of the earlier rounds, the first build only, two runs each way.**
The model's server stopped answering during the first run of the final set and the model
was then replaced on that server, so the final binary was never measured on it. These
runs predate the description sentence above and offered the two record tools on every
task.

| | Off | On |
|---|---|---|
| Tasks passed of 17 | 16, 16 | 17, 17 |
| Model calls a run | 84.5 | 76.5 |
| Prompt tokens a run | 507,338 | 424,638 |
| `tool_script` calls a run | 0 | 9.0 |
| Script calls a run | 0 | 50.5 |
| Failed `tool_script` calls, two runs | 0 | 2 |

- It failed the large-file task in both off runs and passed it in both on runs, as in
  stage 1.
- It passed the three write tasks every time, on and off. With the key on it wrote from a
  script on the read-transform-write task in both runs, on the fail-midway task in one of
  two, and on the fan-out in neither: it made the 12 creates directly.

**A second self-hosted model, the final binary, three runs each way.** A Mistral preview
model on a different serving engine took the first one's place on the same server. Its
numbers are a new baseline and do not line up with the table above. A first attempt was
discarded: the server was being restarted on its own side and most tasks went ungraded.
The set below ran once the server held, with every task graded and no run repeated.

| | Off | On |
|---|---|---|
| Tasks passed of 17 | 17, 16, 16 | 17, 17, 17 |
| Model calls a run | 87.3 | 81.0 |
| Prompt tokens a run | 605,051 | 453,438 |
| Completion tokens a run | 27,675 | 12,297 |
| `tool_script` calls a run | 0 | 8.3 |
| Script calls a run | 0 | 64.3 |
| Tasks that used a script | 0 | 4, 6, 5 |
| Failed `tool_script` calls, three runs | 0 | 3 |

- **25% fewer prompt tokens, 7% fewer model calls, and less than half the completion
  tokens.** An off run took about 13 minutes of wall time and an on run 4 to 5.
- **Nearly all of it is the large-file task.** Off, it cost 251,000 to 320,000 prompt
  tokens and failed in two runs of three. On, it cost 47,000 to 111,000 and passed every
  time, the reads made inside scripts.
- **It reaches for a script far less than Opus:** 4 to 6 tasks of 17, against 13 or 14.
- **On the write tasks it wrote from a script in four of nine runs:** the fan-out and the
  read-transform-write in two runs of three each, the fail-midway task never. All nine
  passed, and the direct writes passed too.
- **All 3 failed calls are a text result used as a list or a dict.** No syntax error, no
  format error, no limit hit, no `turns/2113`.

## Not verified

- A real install: approvals from a script on the terminal, the dashboard, a Discord card
  and iMessage were exercised by tests with fake approvers, not by hand. A user test is
  to be filed when this lands.
- Computer use from a script: covered by the origin test, not run against a screen.
- Connector tools from a script against a real server: the structured-result path is
  tested with a fake server.
- Linux and Windows beyond builds, `go vet` and CI.
- The final binary on the self-hosted model of the earlier rounds: it is no longer served.
- Whether the write tasks' results hold for real write workloads: three small tasks.
