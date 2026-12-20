# The reach round's bug fixes (TEN-694 to TEN-708), 2026-12-19

Twenty-odd commits on the branch `fix/reach-round-bugs` fix the bugs the reach round found.
This note says what the branch covers, what was checked on it, what the reviewers found, how
the tool-loop eval moved, and what was not verified. Everything here was measured on
2026-12-19. The eval runs are small (3 to 10 runs per cell); nothing here is a statistical
result.

## Scope

- **TEN-708:** a turn that offers fewer tools than are enabled also carries the catalog and
  `tool_search` / `load_tool`, so a tool that ranking left out can be reached on a
  self-hosted model.
- **TEN-695:** one reply's repeated tool calls run once, and a reply runs at most 32 calls.
- **TEN-696:** `tenant eval --out` writes the report when the run starts and after each
  task; and self-hosted servers (vLLM, Ollama, llama.cpp) switch to on-demand tool loading
  above 40 tools, like every other provider.
- **TEN-694:** the `claudecode` provider's tool prompt says a result exists only once Tenant
  returns it.
- **TEN-698:** Tenant remembers the connector tool definitions you accepted, across
  restarts, and holds what differs; only the owner's own connect paths accept a list.
- **TEN-700:** `tenant mcp-memory` files its connector events, and start-up is quiet when no
  container engine runs.
- **TEN-702:** `tenant doctor --fix` changes a file's mode without opening it, so it no
  longer drops a database lock.
- **TEN-703:** every wiki read path checks what the file tools refuse, and opens the file
  through a traversal-safe root.
- **TEN-704:** the file tools refuse the databases plugins keep open, and `/dev`.
- **TEN-705:** a quarantined log book is off limits to the file tools.
- **TEN-706:** `trust_annotations` per local MCP server, and a job says which tools it was
  not offered.

## Checks on the final head

- **Full suite:** 99 packages ok, 0 FAIL, 12 with no test files. Same counts as `main`.
- **Race run,** CI's own form (`go test -race -timeout 60m ./...`, with `-count=1`) over
  every package: 99 ok, 0 FAIL, 0 data races, 12 with no test files.
- **Builds and `go vet`:** clean for macOS, Linux and Windows.
- **`gofmt`, `go mod tidy -diff` and `scripts/lint.sh`:** clean.
- **Smoke eval** on the `echo` backend against its baseline: no regression.
- **Function-length list:** every changed line is lower than on `main`.
- **Docfacts:** the check passes on a clean export of the head.

## Found by CI after the push

- **The Linux race job failed on three tests,** the same three on two runs. Neither failure
  showed on macOS, where the local runs were made.
- **Cause one (TEN-703):** the wiki's read check was installed after the background reindex
  had started. That is a data race, and a window in which a note the secret list refuses
  could be indexed.
- **Cause two (TEN-700):** a failed start-up sweep was treated as "no engine" whenever a
  second probe failed. Under the race detector on Linux the probe failed by timing out, so a
  stalled engine was swallowed.
- **Fixes:** each fix has a test that fails without it on macOS.
- **The Windows job** failed on a different timing-sensitive test in each of three runs (one
  of them on `main`), none in code this branch changes (TEN-712).

## Reviews

Two fresh reviewers (Go, security) read the change, then verified the fixes over three
passes.

Found and fixed:

- The model could get a held connector definition accepted by removing and re-adding the
  server, then by respelling its address (a trailing slash, then a trailing dot on the
  host).
- A wiki read could be raced by swapping a folder for a link.
- The saved record and the live re-list disagreed on a changed read-only mark.
- The notes for calls not run arrived before the results of the calls that ran.
- An explicit negative `lazy_tools_above` was overridden.

Accepted and written down, not fixed:

- A model that re-adds a server under a genuinely different address gets a first connect.
  The approval prompt shows that address.
- A file swapped for a directory during the permission repair (TEN-709).

## Evals

Tool-loop subset, 14 tasks per run.

| Model | Runs | Result |
|---|--:|---|
| Lab model on the lab server | 10 | 10 to 14 passed, mean 11.5 |
| Opus through the `claudecode` provider, before the TEN-694 line | 5 | 13, 13, 13, 14, 14 |
| Opus through the `claudecode` provider, after it | 10 | 14 of 14 in every run |

- **Lab model:** the failures are the model's own arithmetic and missing substrings, on the
  same four tasks. No reply went past the 32-call ceiling.
- **Opus before the TEN-694 line:** `tl-08-fanout-files` answered with no tool call in 2 of
  5 runs.
- **Opus after it:** 0 of 140 task runs without a tool call, and `tl-08-fanout-files` passed
  10 of 10.
- **The repeat check (TEN-695)** fired four times on Opus and never on the lab model. In one
  reply each, 1 of 2, 1 of 6, 3 of 6 and 298 of 299 identical calls were dropped, and the
  tasks still passed. No reply held more than 32 distinct calls.
- **Like for like,** alternating, 3 runs each on the lab model: `main` 10, 11, 11; this
  branch 11, 11, 12.
- **The 13-of-14 figure from 2026-12-16 is no longer a baseline.** The lab server was
  updated since, and the 2026-12-16 build scores 12, 10, 11 on it today.

## On-demand loading on a self-hosted server (TEN-696)

Until this branch the automatic switch to on-demand tool loading was off for self-hosted
servers, after forced loading lost tasks on a lab server on 2026-12-16. It was measured
again on 2026-12-19, on a self-hosted vLLM server, with the tool-loop subset (14 tasks).

- **Capture:** every request and reply was captured through a logging pass-through, for all
  14 tasks.
- **Tools array:** with loading on it stayed at 5 tools (6 on skill tasks). 228 of 330 tool
  calls went to tools described only in a load result, with 0 validation errors and 0 repeat
  loads.
- **The server accepts those calls:** it returns a structured call to a tool that is not in
  the tools array under `auto`, `required` and a named tool choice.
- **Three runs each way:**

| Loading | Passed, per run | Model calls, per run |
|---|---|---|
| on | 13, 13, 10 of 14 | 82, 87, 87 |
| off | 11, 12, 12 of 14 | 78, 72, 74 |

- **Every lost task, in both modes, was the model's own reasoning.**
- **Why a found tool joins only at the next turn:** adding one tool to the array of a
  63k-token request dropped the server's cached tokens from 63,148 to 1,024, and the call
  took 40.5 s instead of under 2 s.
- **Decision:** the owner then turned the automatic switch on for self-hosted servers.
- **Found on the way:** TEN-710, the final answer after the loop ceiling is sent with no
  tools.

## Not verified

- **The Linux path of the permission repair** (TEN-702) was built and vetted for Linux but
  not run: no Linux host was reachable. CI is its first run.
- **The catalog with a trimmed list** (TEN-708) is covered by unit tests only. The eval
  config has no embedder, so ranking never trims there.
- **The streaming path** of the on-demand flow on a self-hosted server: the eval sends
  `stream: false`.
- **The new default itself** is covered by unit tests and the forced-on runs only: the
  eval's default tool list (25 tools) is under the threshold of 40.
- **The ceiling counts** come from the logs and the result files: the eval writes no run
  records.
