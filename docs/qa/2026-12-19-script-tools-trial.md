# The script tools trial (TEN-689), 2026-12-19

The branch `feat/script-tools-trial` adds a trial, off by default: code run by `os_python`
can call some of Tenant's tools (`import tenant; tenant.call(name, **args)`), several per
model step. This note says what the trial is, what was checked, what the reviewers found, what
the tool-loop eval measured with it on and off, and what was not verified. Everything here
was measured on 2026-12-19. The eval cells are three runs each; nothing here is a
statistical result.

## Scope

- **The trial.** `"script_tools": true` in `config.json`, or on a provider for its profile.
  A script may call nine named read-only tools (`os_sysinfo`, `os_read_file`, `os_list_dir`,
  `os_processes`, `wiki_list`, `wiki_links`, `recall`, `memory_history`, `skill_read`), and
  never one that is gated or outbound. A model step's scripts share a budget of 50 calls. A
  script's call never raises an approval prompt, on any surface: it is refused.
- **The eval.** With the key on, the eval offers `os_python` to the planner and runs it only
  in the built-in confined sandbox: no network, writes only in a folder made for the task,
  reads limited to the system folders, the Python install and that folder. Where the sandbox
  is not ready, `os_python` is not offered. In the eval a script may also call the fixture
  tools, which a real install cannot. The report gains `tool_calls_by_name`, `script_calls`,
  `script_refused` and `egress_blocked` per task.

## Reviews

A Go reviewer and a security reviewer, both fresh to the code, read the trial over four
passes and reran their findings after each fix. Fixed on the way:

- A script's call could raise an approval card on a chat relay. Now refused before any prompt.
- "Not gated" was not "read-only": spawn, memory, web and connector tools were reachable.
  Replaced by the named list above.
- A `NaN` argument hung `os_python`; a late thread could take the next request; refusal
  records were unbounded. All three fixed, the records capped at 51 per step.
- The eval ran the model's Python on the host, pre-approved. It now runs only confined.
- The eval's scorer counted script calls that were refused. It counts only calls that ran.
- All eval tasks shared one scratch folder and one Python process. Each task has its own,
  and both go when the task ends.
- The sandbox's read root came from where `python3` sits, which could be the home folder.
  It now comes from the interpreter, and a root that is or contains the home folder means
  `os_python` is not offered.

Accepted and recorded: a thread a script leaves running can call in a later step of the
same turn, held to the same list and budget. Outside the eval a script's refused calls stay
in the tool trace, so the judge sees them as failed calls. The eval's Python has no CPU or
memory cap.

Found on the way, not part of the trial: the built-in macOS sandbox lets confined code list
`/Library` (TEN-711).

## Checks on the final head

- **Full suite:** 99 packages ok, 0 FAIL, 12 with no test files. Same counts as `main`.
- **Race run,** CI's own command (`go test -race -timeout 60m ./...`, with `-count=1`) over
  every package: 99 ok, 0 FAIL, 0 data races, 12 with no test files.
- **Builds and `go vet`:** clean for macOS, Linux and Windows.
- **`gofmt`, `go mod tidy -diff` and `scripts/lint.sh`:** clean.
- **Smoke eval** on the `echo` backend against its baseline: no regression.
- **Function-length list:** only lines going down, against the bug-fix branch and against
  `main`.
- **Privacy scan** of the lines the branch adds: no hits other than the loopback address in
  tests.
- **The last commit** (the runner stops with the task, and the read-root guard fails closed)
  implements the reviewers' last findings. It was checked by its own tests and by this pass,
  and was not read again by the reviewers.

## What the eval measured

Tool-loop subset, 14 tasks a run, three runs each way, alternating off and on, the final
binary. "Script calls" are tool calls made from inside a script.

| | Self-hosted model, off | Self-hosted model, on | Opus, off | Opus, on |
|---|---|---|---|---|
| Tasks passed of 14 | 12, 13, 13 | 14, 12, 13 | 14, 14, 14 | 14, 14, 14 |
| Model calls a run | 74.7 | 72.0 | 67.0 | 63.7 |
| Prompt tokens a run | 958,488 | 424,081 | 735,378 | 633,955 |
| `os_python` calls a run | 0 | 12.0 | 0 | 2.0 |
| Script calls a run | 0 | 64.7 | 0 | 10.0 |
| Script calls refused | 0 | 0 | 0 | 0 |

- **Pass rate did not move** on either model beyond its run-to-run noise.
- **The saving is one task.** On the large-file task the model sums the file in Python
  instead of paging it through its context: 693,534 prompt tokens and 14.3 model calls
  become 63,173 and 5.0 on the self-hosted model; 279,031 and 5.7 become 67,963 and 3.0 on
  Opus.
- **Every other task costs more with the trial on.** The tool's definition adds about 850
  tokens to every model call, and on the self-hosted model a task that uses a script takes
  about one more model call. Over the other 13 tasks that is about 96,000 more prompt tokens
  a run on the self-hosted model.
- **How often a model reaches for a script differs.** The self-hosted model used one in 7 of
  14 tasks; Opus in 2 or 3, and on the fan-out task in 2 of 3 runs.
- No traceback, sandbox refusal or refused script call in any of the twelve runs.

Two earlier comparisons the same day are not counted, because the eval was wrong, and each
is fixed above: the first never offered `os_python`; the second let a script read fixture
files with `open()`, which the gate cannot see, and had nobody to answer the data-flow check.

### The data-flow check and `os_python`

`os_python` is an outbound tool, so code that carries text from a file the agent has read
asks the owner first. The check matches any token of 8 or more characters from the file: a
pasted row, the header line, or one long column name. A path alone, or short names, do not
match. On a real install this means a prompt when the model writes Python that names such a
column after reading the file. In the eval the confined Python cannot reach the network, so
the eval answers that check yes for `os_python` alone and says so in a note; every other
outbound tool is checked as before. The rule itself is unchanged.

## Not verified

- The trial on a real install: the eval's scripts can call fixture tools and run confined,
  a real install's scripts reach the nine named tools and run under the owner's exec profile.
- Linux and Windows: the confined backend the eval needs exists on macOS only, so there the
  eval does not offer `os_python` and measures nothing about the trial.
- Streaming, and any surface other than the eval.
- Whether the saving on the large-file task holds for other large inputs: it is one task.

## What is left to decide

Leave the trial off, turn it on for named profiles, or build the interpreter in. The
numbers above say the trial pays where a task moves a lot of data and costs a little
everywhere else.
