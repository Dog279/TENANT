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
- **TEN-696 (`--out`):** `tenant eval --out` writes the report when the run starts and after
  each task.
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

- **Full suite**, on the head before the last two small commits: 99 packages ok, 0 FAIL, 12
  with no test files. Same counts as `main`.
- **Race run** on the agent, mcpremote, toolmux, fsperm, wiki, osys, logs and eval packages:
  16 ok, 0 data races.
- **Builds and `go vet`:** clean for macOS, Linux and Windows.
- **`gofmt`, `go mod tidy -diff` and `scripts/lint.sh`:** clean.
- **Smoke eval** on the `echo` backend against its baseline: 5 of 5, no regression.
- **Docfacts:** the check passes on a clean export of the head.
- **Covered by package-level reruns only:** the two later commits (a trailing dot on a
  host is the same server, in `mcpremote`; the TEN-694 prompt line, in the `claudecode`
  backend). The packages they touch, `archtest`, the agent and the model packages were
  rerun and pass, and the `mcpremote` race run passes; the whole suite was not run again.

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

## Not verified

- **The Linux path of the permission repair** (TEN-702) was built and vetted for Linux but
  not run: no Linux host was reachable. CI is its first run.
- **The catalog with a trimmed list** (TEN-708) is covered by unit tests only. The eval
  config has no embedder, so ranking never trims there.
- **The ceiling counts** come from the logs and the result files: the eval writes no run
  records.
