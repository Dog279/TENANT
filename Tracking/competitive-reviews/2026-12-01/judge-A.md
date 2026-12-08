# Judge A: power-user lens (2026-12-01)

Model: Claude Opus 5.5 (`claude-opus-5-5`). Lens: the power user who wants the most capable agent today: breadth, depth and autonomy. Anchored to my 2026-11-13 card, with the two referee rulings as starting points (Tenant row 11 from 4, Hermes row 12 from 5). Same weights as last time.

What was scored:

- **Tenant**: `main` at `a8d96a09` (= `v0.4.0-beta.2`). Users get `v0.3.0` (GitHub "Latest", 2026-12-01). The 8 commits after `v0.3.0` (remove-and-wipe, project-key signature check) are in betas only and count for less.
- **OpenClaw**: clone of `main` at `cca9b94b7`; users get stable `v2026.11.13`.
- **Hermes**: clone of `main` at `d29f6663`; users get stable `v0.23.5`. Where `main` and the tag differ (adapters, memory plugins, Chromium pin) I scored the tag.

What I could check: Tenant code in the worktree (read, `git log`, `git diff`, Grep); both rival clones (read and search only, nothing run); `gh api` reads and `curl -sI` header checks; the organiser's endpoint file. What I could not: run any product, run tests, watch a fleet on real machines, measure token costs, or confirm user counts.

## Spot checks

Fourteen checks, aimed at the claims that move power-user scores.

| # | Product | Claim | What I did | Held? |
|---|---|---|---|---|
| 1 | Tenant | Fleet gives the master 11 `fleet_*` tools | Read `cmd/tenant/fleettools.go:104-140`. `fleet_exec` has `workdir`, `timeout` (max 600 s), and `background: true`; a command still running at timeout moves to the background. `fleet_process` lists, logs, waits, kills and writes one stdin line. `fleet_call` calls **any** tool the machine serves (its browser, SQL, local MCP servers), listed by `fleet_tools`. `fleet_copy` checks SHA-256 after copying. | **Held**, and the report undersold one point: through `fleet_call` the master can drive a remote machine's browser and MCP servers, not only its shell. |
| 2 | Tenant | Still no PTY, no code runner | `go.mod` has no pty module. `fleet_exec` says "There is no terminal: pass non-interactive flags". | **Held** |
| 3 | Tenant | Learning loop byte-identical | `git diff --stat 8b9bbf7 HEAD -- internal/improve internal/skillpkg internal/memory/skills internal/eval baselines` is empty. | **Held** |
| 4 | Tenant | Browser unchanged, locator-only | `internal/plugins/web` diff is 15 lines; `web_click` still takes "visible text or a CSS selector" (`dispatch.go:126`). No coordinate or desktop tool. | **Held** |
| 5 | Tenant | Install one-liner now works for outsiders | `curl -sI -L .../releases/latest/download/install.sh`: 302 to `v0.3.0`, then 200. `gh repo view`: PUBLIC, 0 stars. `gh release list`: `v0.3.0` is Latest. Organiser's file agrees (16 assets incl. both scripts). | **Held** |
| 6 | Tenant | No Telegram, Slack or other new channel | `git grep -il "telegram\|slack"` in non-test Go: only `logs/logbook.go`, `logs/scrub.go`, `toolmux/mux.go`. | **Held** |
| 7 | OpenClaw | "Still no fleet management" (§7) | Read `docs/nodes/index.md`, `node-exec.md`, `command-policy.md`, `pairing-and-status.md`, `computer-use.md`. Paired nodes run `system.run`, `computer.act`, `screen.snapshot`, `browser.proxy`, node-hosted MCP tools and skills, file transfers and whole hosted sessions. Exec approvals and allowlists are **per node host**, and each node's command surface needs operator approval. The docs describe "staged fleet upgrades" (Gateway first, then each node, by hand). | **Misleading.** True that the removed "fleet management" feature is not back, but OpenClaw has broad multi-machine control. One point found in Tenant's favour: `docs/tools/exec.md:11` says `host=node` exec is synchronous and "never creates a `process` session", so no background jobs on a node. |
| 8 | OpenClaw | Exec has PTY, background, durable | `docs/tools/exec.md:11, 23, 100, 118`: `pty` parameter, background via `process`, durable commands that survive Gateway restarts on Linux. | **Held** |
| 9 | OpenClaw | 33 channels plus voice | `docs/channels/index.md`: 33 channel entries plus Voice Call (34 list lines). | **Held** |
| 10 | OpenClaw | Heartbeat retired into automations | `docs/gateway/heartbeat.md:12-16`: monitors become ordinary automation jobs; Doctor migrates. No capability lost; a migration bug is open. | **Held** |
| 11 | Hermes | PTY, process registry, persistent code kernel | `tools/terminal_tool.py:1744, 1811, 1845` (`pty` arg); `tools/process_registry*.py` (stdin, wait policy, handoff); `tools/code_kernel.py:1-15` (session-persistent Python kernels, state survives calls); `tools/computer_use/` (cua backend). | **Held** |
| 12 | Hermes | 26 adapters in stable, 21 on `main` | `ls plugins/platforms` in clone: 21. `gh api contents/plugins/platforms?ref=v0.23.5`: 26. | **Held** |
| 13 | Hermes | Multi-machine features (§7, unique #6) | Read `website/docs/user-guide/multi-connection-desktop.md`: Desktop connects to many gateways at once, each a separate agent. Agent-side remote reach is the `ssh` terminal backend. | **Held, with a framing caution**: this is a client viewing many agents, not one agent acting across many machines. It is weaker than Tenant's fleet or OpenClaw's nodes for that job. |
| 14 | Hermes | Background review costs ~30K tokens and is skipped for cron | `agent/turn_finalizer.py:634-646`: review forks after delivery, skipped when `skip_background_review` (cron), comment says "~30K tokens / event". | **Held** |

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels/surfaces | 4 | 10 | 9 | Tenant: still Discord, iMessage, TUI and dashboard; the dashboard was restyled and gained Update and Fleet pages, but no new channel or voice. OpenClaw: 33 channels plus Voice Call and native mobile nodes, all in stable. Hermes: 26 adapters in stable v0.23.5 (21 in core on `main`, the rest moving to the catalog), voice, Desktop, Group Chats. |
| 2 | Tool execution | 6 | 9 | 9 | Tenant: same local tools; the new `fleet_exec` and `fleet_process` give background jobs on other machines, but still no PTY, no code runner, one-line stdin. OpenClaw: PTY, background, durable commands now in stable, Code Mode. Hermes: PTY, process registry, persistent code kernel, six core backends. |
| 3 | Browser and computer use | 5 | 9 | 8 | Tenant: no change; screenshots reach the model but clicks are by text or CSS only, no desktop control (a fleet machine's browser can now be driven through `fleet_call`, same limits). OpenClaw: real-profile attach, remote CDP, `computer` tool on gateway and nodes, new human handoff in stable. Hermes: `browser_exec` + CDP, vault sign-in, cua computer use, Bot Screen; stable still ships a Chromium build missing a KEV fix. |
| 4 | Memory and personalization | 8 | 9 | 6 | Tenant: core memory unchanged; adds encrypted per-machine fleet memory and fixes the embedder hang; still a brute-force vector scan and a separate embedder. OpenClaw: Active Memory and dreaming on, Knowledge vault now in stable (opt-in); a provenance change hid some users' memory files. Hermes: 2,200 / 1,375-char built-ins plus FTS; depth still from plugins, and `main` drops the last bundled memory plugins. |
| 5 | Extensibility | 6 | 9 | 9 | Tenant: a first-party 1Password plugin; MCP client and skills code unchanged; no hub, bundled skill scripts not run. OpenClaw: 186 manifests, ClawHub, MCP relay and events, plugin subagents. Hermes: 44 + 141 skills, catalog grew to about 2,700 pinned entries in stable, MCP with spend limits. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant: cron can now reach chosen fleet machines and `serve` restarts itself after updates; still no webhook, file or heartbeat trigger, delivery to Discord only. OpenClaw: automations with webhook, mail and MCP-event triggers, heartbeat folded into automations, condition checks. Hermes: cron delivering anywhere with missed-run policy and self-healing re-runs, Kanban, curator. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | Tenant: Fleet is a real new capability in `v0.3.0`: one agent runs commands (with background), edits files and calls any tool on enrolled machines, pushes verified updates in rollouts, keeps per-machine approvals and memory; in-process sub-agents unchanged, no per-agent workspace, limits off. OpenClaw: swarm on, isolated agents, nodes with exec, computer use, browser proxy, MCP and hosted sessions (node exec is synchronous only). Hermes: 10 parallel children with worktrees, durable subagents (new), MoA; multi-machine is Desktop viewing many gateways plus the ssh backend. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 9 | Tenant: no change; vision with a local probe, fallback chain, about 10 presets, no first-class Gemini, OpenRouter, Bedrock, Vertex or Azure. OpenClaw: 76 provider plugins, new frontier models. Hermes: 38 providers, managed llama.cpp runtime, cache controller. |
| 9 | Security and safe defaults | 7 | 4 | 4 | Tenant: approvals ask everywhere, process memory protection on, post-quantum fleet transport; but a read-only bypass shipped in two release candidates, host exec is still the default, and fleet enrollment loosened. OpenClaw: sandbox off, exec full with no ask, one new high advisory on the delegation path. Hermes: local backend, LLM-judged approvals, in-process plugins, one new high CVE and a KEV-missing Chromium in stable. |
| 10 | Observability and ops | 8 | 8 | 7 | Tenant: the update path is now smoke-tested on three OSes every release, plus an Update page, fleet log and live fleet update status; still no metrics or trace export, and the update path had field defects this period. OpenClaw: OTel and Prometheus, audit ledger on, reworked update engine, but 9 of 10 stable releases fixed update failures. Hermes: doctor, status, prompt-size, update receipts; idle-burn P1 is open. |
| 11 | Install/setup UX and cross-platform | 6 | 8 | 8 | Tenant: repo public, the documented one-liner resolves to `v0.3.0` and answers 200, release smoke installs, services and updates on three OSes; still no Homebrew, Docker image, notarisation or packages. OpenClaw: one-liners, onboarding, apps, native Windows Gateway now possible; Windows updates still fail often. Hermes: one-liners, one-question first run, signed desktop and Store packages, Docker; Desktop installer stalled since 2026-11-20. |
| 12 | Engineering quality and reliability | 8 | 5 | 5 | Tenant: three-OS CI required on `main`, tests grew faster than code, 52 fuzz targets; against 20 tags in 18 days, a security bypass and several update defects found in the field, and no PR reviews. OpenClaw: backlog reversed (+15% issues), one updater defect shipped across three stable releases. Hermes: four clean stable patches, CI back to about 91% green, open bugs up 5.7% (slower than before). |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | Tenant: public repo, 56-page versioned docs site whose commands now work, 1,106-line fleet runbook; still 0 stars, 0 issues, no outside users. OpenClaw: about 395k stars, Foundation, 1,515 doc files. Hermes: about 268k stars, about 7k contributors, 438 doc pages. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant: no change for a third run; skill induction human-gated, SoulNudge and reflection off, no outcome scoring. OpenClaw: self-learning on in `auto` with versioned undo, `propose` mode now in stable. Hermes: background skill and memory review every 10 iterations plus curator and a mutation ledger with rollback; no evaluation gate. |

## Changes from the 2026-11-13 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 7 | Multi-agent and delegation | Tenant | 6 | 7 | Fleet shipped in a full release (`v0.2.0` core, `v0.3.0` current). Verified in `fleettools.go`: remote exec with background jobs, file edit and copy, any remote tool via `fleet_call`, rollouts with rollback. The rubric counts managing other machines here. Only one point: OpenClaw nodes already cover much of this, Tenant's own sub-agents did not change, and real-machine evidence is thin. |
| 11 | Install/setup UX and cross-platform | Tenant | 4 (referee) | 6 | The referee named the fix: a public repo and a full release carrying the scripts. Both happened and I checked them (302 to `v0.3.0`, then 200). Release smoke runs green on three OSes. Not 7: no Homebrew, Docker or notarisation, and this period's update defects. (My own last card said 6; the change against that is 0.) |
| 13 | Docs, community and ecosystem | Tenant | 3 | 4 | My reason for 3 was that the docs described a product outsiders could not get. That is fixed: the repo is public and the site's install commands work. Community is still zero, so it stays in the "major gaps" band. |
| 12 | Engineering quality and reliability | Hermes | 4 | 5 | Referee ruling, held on new evidence: no mis-built release this period, CI about 91% green since 2026-11-23, bug growth slowed to 5.7%. Not 6: the backlog still rises. |

Cells I looked at hard and held:

- **Tenant #2 (6)**: background exec on fleet machines adds reach, not depth. PTY, a code runner and multi-line stdin are still missing, on the heaviest row.
- **Tenant #10 (8)**: last run's blocker (update never run against a published release) is gone, but there is still no metrics or trace export, and `tenant update` on an rc once installed 0.2.0 and the Update button failed out of the box. Not yet leader class.
- **Tenant #9 (7)**: process protection and CNSA transport are real, but a read-only bypass shipped in two release candidates and code-only fleet enrollment is a looser default. They roughly cancel.
- **Tenant #12 (8)**: the test base grew, but 20 tags in 18 days, retired "rc" labels because builds broke, and 0 of 36 PRs reviewed. Still clearly ahead of both rivals on outcomes, so held.
- **OpenClaw #12 (5)**: the backlog reversed and an updater defect lived in three stable releases. I came close to 4, but the last card's 5 already counted update breakage, and response to outages stayed fast.
- **OpenClaw #7 (8)**: nodes are broad (exec, computer use, browser proxy, MCP, hosted sessions) but node exec has no background jobs and there is no pushed, staged update. Held.
- **Hermes #1 (9)**: `main` drops five adapters from core, but stable v0.23.5 still has all 26 and three of the five stay official in the catalog. Scored stable.
- **Hermes #7 (8)**: durable subagents are new; the multi-machine story is weaker than the dossier's unique-strength list suggests. Net held.

## Overall

Weights (sum 100, unchanged): Channels 9, Tool execution 12, Browser/computer use 10, Memory 8, Extensibility 9, Autonomy 9, Multi-agent 8, Model flexibility 8, Security 5, Observability 5, Install 3, Engineering 4, Docs/community 3, Self-improvement 7.

Weighted sums (score x weight, rows 1 to 14 in order):

- **Tenant:** 36 + 72 + 50 + 64 + 54 + 54 + 56 + 64 + 35 + 40 + 18 + 32 + 12 + 35 = 622
- **OpenClaw:** 90 + 108 + 90 + 72 + 81 + 81 + 64 + 72 + 20 + 40 + 24 + 20 + 27 + 56 = 845
- **Hermes:** 81 + 108 + 80 + 48 + 81 + 72 + 64 + 72 + 20 + 35 + 24 + 20 + 27 + 56 = 788

| Product | Overall (/10) | 2026-11-13 card | Change |
|---|---|---|---|
| OpenClaw | **8.45** | 8.45 | 0.00 |
| Hermes | **7.88** | 7.84 | +0.04 (all from the referee's row-12 ruling) |
| Tenant | **6.22** | 6.11 | +0.11 (+0.17 against the ruling-adjusted start of 6.05) |

The order is unchanged. Tenant's gap to OpenClaw went from 2.34 to 2.23. Almost all of Tenant's work this period went into fleet, transport, updates and the dashboard, which carry little weight under this lens.

## Wins over the rest

**Tenant** (ranked by weight under my lens):

1. **One agent operating many machines with full tool reach and managed updates.** `fleet_exec` with background jobs, `fleet_process`, file edit and verified copy, `fleet_call` to any remote tool, rollouts 1 to 8 at a time with verify and rollback, per-machine memory (`cmd/tenant/fleettools.go:104-140`). OpenClaw's node exec is synchronous with no process sessions and its node upgrades are manual; Hermes has no agent-side multi-machine control beyond the ssh backend. Default once a fleet is set up; in `v0.3.0`. Likely lead: short to medium, about 1 to 3 months; OpenClaw already has most of the pieces.
2. **Approvals on by default on every surface, with information-flow tracking** (`internal/approval/broker.go:123-125`). Both rivals run host commands without a human by default. Default; in `v0.3.0`. Likely lead: long, because the rivals chose capability-first defaults on purpose. Low weight under my lens.
3. **An update path smoke-tested on three OSes every release, with stages and self-restart.** OpenClaw fixed update failures in 9 of 10 stable releases. Default; in `v0.3.0`. Likely lead: short; OpenClaw is reworking its engine.
4. **Post-quantum pinned transport between machines and process memory protection, both on.** Neither rival has either. Default; in `v0.3.0`. Likely lead: long, but worth little to a power user.

**OpenClaw:** reach. 33 channels plus telephony and native mobile and watch nodes, and the `computer` tool on gateway and paired nodes (`docs/channels/index.md`; `docs/nodes/computer-use.md`). Default in stable.

**Hermes:** execution depth. A session-persistent code kernel next to PTY, a full process registry and six core backends including cloud sandboxes (`tools/code_kernel.py`; `terminal_backends/`), plus per-subagent worktrees and browser sign-in through a password manager. Defaults for the kernel and PTY; options for backends and vault.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 4 | 10 (OpenClaw) | 6 | Telegram, Slack, WhatsApp, Signal, Matrix, email, voice, mobile | Ship Telegram and Slack adapters with the same approval relay as Discord |
| 2 | Tool execution | 6 | 9 (both) | 3 | PTY, persistent code runner, multi-line stdin, background inside the sandbox | Add a PTY mode to `os_exec`/`fleet_exec` with full stdin writes |
| 3 | Browser and computer use | 5 | 9 (OpenClaw) | 4 | Coordinate clicks tied to the screenshot, full-page views, desktop control | Coordinate click and type actions on the screenshot the model already sees |
| 4 | Memory | 8 | 9 (OpenClaw) | 1 | Indexed vector search, built-in embedder, background consolidation like dreaming | Bundle a local embedder so vectors work with no extra endpoint |
| 5 | Extensibility | 6 | 9 (both) | 3 | Running bundled skill scripts, a way to install community skills | Run the scripts that skills bundle, behind the existing approvals |
| 6 | Autonomy | 6 | 9 (OpenClaw) | 3 | Webhook, mail and file triggers; delivery beyond Discord | An authenticated webhook trigger for cron jobs |
| 7 | Multi-agent | 7 | 8 (both) | 1 | Per-sub-agent worktree or sandbox; default run limits | A git worktree per sub-agent in team runs |
| 8 | Model flexibility | 8 | 9 (both) | 1 | First-class Gemini, OpenRouter, Bedrock, Vertex, Azure | Presets for OpenRouter and Gemini |
| 11 | Install | 6 | 8 (both) | 2 | Homebrew, Docker image, notarisation, packages; Linux service stops at logout | A Homebrew tap and a Docker image from goreleaser |
| 13 | Docs and community | 4 | 9 (both) | 5 | Users, stars, contributors, contributing guide | Contributing guide, issue templates and a first outside user |
| 14 | Self-improvement | 5 | 8 (both) | 3 | An autonomous loop that writes and revises skills, with undo | Background skill review that proposes and applies changes with versioned undo |

The three highest-leverage gaps (weight times distance):

1. **Channels (9 x 6 = 54).** Build Telegram and Slack first, reusing the Discord relay's approval switches. This is the largest deficit and has not moved in three runs.
2. **Browser and computer use (10 x 4 = 40).** The model already sees screenshots. Add coordinate actions and full-page capture, then a desktop `computer` tool. Fleet makes this worth more: the same tool on a fleet machine would rival OpenClaw's node computer use.
3. **Tool execution (12 x 3 = 36).** Add a PTY with full stdin and a persistent code runner, and let background jobs run inside the container sandbox. Fleet already has the background-process plumbing to reuse.

## Where I am least sure

1. **Tenant #7 (7).** Fleet's code is broad and well tested, but the repo has no acceptance record of how many machines it has run on, or for how long. If it is only the owner's few machines, 6 is defensible; if OpenClaw's nodes are judged equal, 7 is generous on the sub-agent side.
2. **OpenClaw #12 (5).** The backlog reversed and an updater defect shipped in three stable releases. Another run like this and it should be 4. I held it because the last card already counted update breakage.
3. **Tenant #10 (8).** The update path is now the most proven of the three, which argues for 9; the lack of metrics export and this period's update defects argue for 8. A reasonable judge could go either way.
