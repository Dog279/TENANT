# The script tool (TEN-715), 2026-12-19

The branch `feat/script-interpreter` replaces the script tools trial (TEN-689,
`tenant.call` inside `os_python`) with a built-in interpreter: the tool `tool_script` runs
a Starlark script that can call some of Tenant's read-only tools, several per model step.
It is off by default, behind the same key as the trial. This note says what was built, what
was checked, what the reviewers found, what the tool-loop eval measured, and what was not
verified. Everything here was measured on 2026-12-19 and 2026-12-20. The eval cells are
three runs each; nothing here is a statistical result.

## Scope

- **The tool.** `"script_tools": true` in `config.json`, or on a provider for its profile,
  offers `tool_script`. The language is Starlark (`go.starlark.net`, the one new Go module,
  approved by the owner for this ticket), with `while`, recursion and sets on, and the
  `json` and `math` modules. A script calls a tool as a function with named arguments. It
  may call the same nine named read-only tools as the trial (`os_sysinfo`, `os_read_file`,
  `os_list_dir`, `os_processes`, `wiki_list`, `wiki_links`, `recall`, `memory_history`,
  `skill_read`), never one that is gated or outbound, and a script cannot start another
  script. A model step's scripts share a budget of 50 calls. A script's call never raises an
  approval prompt: it is refused. `tool_script` itself needs no approval: it has no file
  access, no network and no process of its own to start.
- **Where it runs.** Each script runs in a child process: Tenant starts its own binary
  again with one argument, with an empty environment, under the same process protection as
  any other child, and talks to it in JSON lines. A script that hangs, crashes or grows is
  stopped with its process, and Tenant itself is not touched. Starting the child takes about
  25 ms.
- **Limits.** Two minutes of wall time; 500 million Starlark steps; 256 KiB of code; 256 KiB
  of printed output; 64 KiB of encoded arguments a call, checked in the child and again in
  Tenant; 1 GB allocated in total. The child never collects garbage, so memory is not freed
  while a script runs, and a watchdog stops it once it has allocated 1 GB. A runner stopped
  by a limit or a crash logs the warning `turns/2113`.
- **Results.** A tool that declares its result shape comes back as dicts and lists. None of
  the nine does, so all nine return text, and the script calls `json.decode(text)` when the
  text holds JSON. The description lists each callable tool with `-> text` or its shape.
- **The Python route is gone.** `tenant.call`, the eval's confined `os_python` and its
  `eval-work` folder are removed; `os_python` is as it was before the trial.
- **The eval.** With the key on, `tenant eval` offers `tool_script` on every operating
  system, with no sandbox to set up. In the eval a script may also call the fixture tools.
  Each task's report gains `script_syntax_errors` and `script_errors` (the text of each
  failed `tool_script` call), beside the trial's `tool_calls_by_name`, `script_calls` and
  `script_refused`.

## Reviews

A Go reviewer and a security reviewer, both fresh to the code, read the branch over three
passes and reran their probes after each fix. Both ended on "push". Fixed on the way:

- **Arguments could fill Tenant's memory.** A script passing 15 MiB of arguments on each of
  its 50 calls left 1.5 GB in the main process. Arguments are now capped at 64 KiB a call on
  both sides; the same probe leaves 5 MiB.
- **The memory watchdog was wrong twice.** The first counted garbage against a 512 MB
  limit and stopped scripts that held far less. The second confirmed with a collection, and
  a collection has to pause the process: behind a multi-gigabyte copy the watchdog stalled,
  and a script reached about 3 GB. The third and final design has no collection and one
  rule, the total allocated. The reviewers' and the author's probes, five runs each on the
  real child, peak between 135 MiB and 1,144 MiB and are all stopped, on one CPU as well.
- **A script's reads took too many places in the data-flow window.** Eight reads from one
  script pushed an earlier direct read out of the 16 places the check keeps. A result now
  takes one place, and one read again moves to the newest place.
- **A result that happened to be JSON changed type.** Results were decoded whenever they
  parsed, so a file's content decided whether the script got text or a dict. Replaced by the
  declared-shape rule above.
- **The cap was counted two ways.** Go's JSON encoder escaped `<`, `>` and `&` on one side
  only, so the same arguments could pass the child and be refused by Tenant.
- Smaller: a script's call is never treated as the owner's; the profile gate, not the
  config key alone, decides whether a script may call tools; on Linux the child is the
  running image, so an update on disk cannot swap it mid-turn.

Tried and taken out again: tracking what a script printed as if it were the files it read.
It made outbound calls that quote a script's derived output prompt, or fail where nobody
can answer, which a direct read of the same file does not do. Text a script read is still
tracked when it comes back as read; text a script transformed is not, the same as when the
model transforms it itself.

Accepted and recorded on TEN-715:

- Stack memory is not counted by the watchdog. A script that recurses about 90,000 deep and
  then builds a large string can reach about 1.4 GB and finish.
- The 1 GB total stops a very long loop of plain arithmetic (100 million iterations, after
  about 3 seconds; one million is fine), and a long report built by adding to one string
  (at about 400 KB of output). The error says why and what to do instead.
- A deeply nested `json.decode` crashes the runner. It is contained and logged as a crash.
- A watchdog stop that lands during a tool call can be logged as a crash, not as memory.
- A stop by a limit loses what the script had printed.
- A tool that ignores cancellation can hold a script past two minutes, as it can a direct
  call.
- `/tools` lists `tool_script` as enabled when the key is off.
- A script that calls a tool the profile hides is told to call it directly.

## Checks on the final head

On `61f8001`, the last commit that changes code. The two commits after it add this note
and the regenerated architecture facts.

- **Full suite:** 100 packages ok, 0 FAIL, 12 with no test files.
- **Race run,** CI's own command (`go test -race -count=1 -timeout 60m ./...`) over every
  package: 100 ok, 0 FAIL, 0 data races, 12 with no test files.
- **`internal/script` alone,** five times over, with and without the race detector: ok.
  No runner process was left behind after the suites.
- **Builds and `go vet`:** clean for macOS, Linux and Windows.
- **`gofmt`, `go mod tidy` (no change to `go.mod` or `go.sum`) and `scripts/lint.sh`:**
  clean. An earlier head failed lint on one test helper's result order; fixed.
- **Function-length list:** one line changed against `main`, and it went down.
- **Comment rule:** no comment lines in the 33 `.go` files the branch changes.
- **Privacy scan** of the 1,576 lines the branch adds: no hits.
- **Dependencies:** `go.mod` gains one line, `go.starlark.net`. Eight of its packages are
  compiled in; their only import outside the standard library is `golang.org/x/sys`,
  which Tenant already had. `govulncheck` on the binary reports nothing in it.

## What the eval measured

Tool-loop subset, 14 tasks a run, three runs a cell. "Off" is the branch's first binary
with the key off. "On" is the final binary for the self-hosted model; for Opus it is the
commit before it, which lacks one clause of the description (how to zero-pad), and one
more run on the final binary agreed with it (14 of 14, 46 model calls, 415,200 prompt
tokens, no failed `tool_script` call). The trial's column is from its own note
(`2026-12-19-script-tools-trial.md`), measured the same day against its own off runs.
"Script calls" are tool calls made from inside a script.

| | Self-hosted model, off | Self-hosted model, on | Opus, off | Opus, on |
|---|---|---|---|---|
| Tasks passed of 14 | 13, 13, 13 | 14, 14, 14 | 14, 14, 14 | 14, 14, 14 |
| Model calls a run | 76.0 | 67.0 | 66.7 | 46.7 |
| Prompt tokens a run | 611,050 | 403,123 | 732,884 | 421,052 |
| `tool_script` calls a run | 0 | 9.3 | 0 | 17.3 |
| Script calls a run | 0 | 45.7 | 0 | 88.0 |
| Script calls refused | 0 | 0 | 0 | 0 |
| Scripts that were not valid Starlark, three runs | 0 | 1 | 0 | 0 |
| Failed `tool_script` calls, three runs | 0 | 7 | 0 | 4 |

Against the trial on the same tasks: Opus with the Python route on used 633,955 prompt
tokens and 63.7 model calls a run; the self-hosted model 424,081 and 72.0, passing 14, 12
and 13.

- **Opus: 43% fewer prompt tokens and 30% fewer model calls, every task passing.** It used a
  script in 10 of 14 tasks in every run; with the Python route it used one in 2 or 3. The
  large-file task went from 279,031 prompt tokens to about 27,000, in 3 model calls.
- **The self-hosted model passes a task it failed.** With the key off it failed the
  large-file task in all three runs: it read the file in pieces and never reached the answer.
  With the key on it passed that task in every run. Prompt tokens fall 34%, nearly all of it
  that one task, and it used a script in 3 to 7 of the 14 tasks a run.
- **The tool's definition costs about 1,070 tokens on every model call** (3,046 tokens of
  tool definitions off, 4,112 on).
- **No limit was hit** and no `turns/2113` was logged in any run.

### Why scripts failed

A failed `tool_script` call costs a model step. Every task with a failed call still passed.
The description was changed twice on what the failures showed, and the table counts failed
calls over three runs before and after.

| | Self-hosted model | Opus |
|---|---|---|
| Before: all failed calls | 12 | 11 |
| Before: a width or precision in `%` (`"%.2f" % x`, `"%05d" % n`) | 5 | 8 |
| Before: a text result used as a list or dict | 7 | 3 |
| After: all failed calls | 7 | 4 |
| After: a width or precision in `%` | 0 | 0 |
| After: a text result used unparsed | 4 | 4 |
| After: other (a list index out of range twice, one script that was not valid Starlark) | 3 | 0 |

- Starlark's `%` and `format()` take no width or precision. The description now says so and
  gives the way round for rounding and for padding.
- The text rule is the cost of a result's type not depending on its content. The eval's
  fixture tools return JSON as text, which is where a model skips `json.decode`; the nine
  tools a real install's script can call mostly return plain listings. Showing `-> text` on
  each tool's line cut these from 7 to 4 on the self-hosted model.

## Not verified

- The tool on a real install: the eval's scripts can call fixture tools, a real install's
  scripts reach the nine named tools. A user test is filed for it.
- Linux and Windows beyond builds, `go vet` and CI: the child process, its limits and the
  watchdog's peaks were measured on macOS.
- Streaming, and any surface other than the eval and the agent's tests.
- Whether the saving holds for other workloads: 14 tasks, and on the self-hosted model
  nearly all of the saving is the large-file task.
- The last change to the description and the memory error was not read again by the
  reviewers. It changes text only.
