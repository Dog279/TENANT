# Judge A: power-user lens (2026-12-08)

Model: Claude Opus 5.5 (`claude-opus-5-5`). Lens: the power user who wants the most capable agent today: breadth, depth and autonomy. Anchored to my 2026-12-01 card. Same weights as last time.

What was scored:

- **Tenant**: `main` at `06786d0` (one commit past `v0.4.2-alpha.1`), scored as the release a user gets, per the rubric's section on rule 1 for this run. Features new since `v0.3.0` are not marked down for having been pre-release; they are marked down only where they are off by default (rule 2) or thinly proven on real machines (rule 4, row 12). PR #118 (the Linux Docker Engine sandbox fix) is open and not in what is scored.
- **OpenClaw**: clone of `main` at `1abac1334`; users get stable `v2026.12.5`. I read the tag where it matters.
- **Hermes**: clone of `main` at `0cc9202e`; users get stable `v1.0.0`. I read the tag where it matters.

What I could check: Tenant code and history in the review worktree (read, `git diff`, `git show v0.3.0:`, `git ls-tree`); both rival clones at their stable tags (read and search only); `gh` read calls. What I could not: run any product or test, watch the computer-use or container trials the PR bodies describe, confirm any fleet round across real machines, measure token cost, or count users.

## Spot checks

Eighteen checks, aimed at the claims that move power-user scores.

| # | Product | Claim | What I did | Held? |
|---|---|---|---|---|
| 1 | Tenant | `desktop` plugin with 8 tools and coordinate clicks; not in `v0.3.0` | `internal/plugins/desktop/dispatch.go:21-28` names the eight tools; `desktop_click` and `desktop_scroll` take `picture`, `x`, `y` (`:137-148`). `git ls-tree v0.3.0 internal/plugins/` has no `desktop`. | **Held** |
| 2 | Tenant | Computer use off by default; not built on Linux | `internal/config/config.go:76-83`: `Desktop bool`, "Off unless true", above the approvals. `driver_other.go:1-13`: `Built = false` on anything but darwin and windows amd64/arm64. | **Held** |
| 3 | Tenant | `os_python` keeps state between calls | `internal/plugins/osys/pyrun.go:35-38`: default 60 s, max 10 min, and `pyIdle = 30 * time.Minute` ("an unused runner ends after this"). | **Held, with a limit the report does not state**: state is lost after 30 minutes unused. |
| 4 | Tenant | Still no PTY | `grep -i pty go.mod`: no match. | **Held** |
| 5 | Tenant | Container background jobs with a heartbeat supervisor | `internal/sandbox/container_job.go:28-36`: beat every 30 s, 3 misses end the container, plus a host-side death watch. | **Held** |
| 6 | Tenant | Channels, cron, skills, learning loop, sub-agents, presets and browser unchanged | `git diff --stat v0.3.0 HEAD -- internal/plugins/discord internal/plugins/imessage internal/cron internal/skillpkg internal/improve internal/orchestra internal/config/providers.go internal/plugins/web`: empty. | **Held**: none of these moved since the last full release. |
| 7 | Tenant | No webhook or file trigger | `git grep -i "webhook\|fsnotify"` in non-test `internal/cron` and `cmd/tenant`: no hits. | **Held** |
| 8 | Tenant | Real-machine proof for computer use; fleet screen path unrun | `CHANGELOG.md:264-300`: four Windows trials and a macOS two-app trial described; "that path has not been run on a real machine yet" for the root child. `gh pr view 118`: OPEN. `gh release list`: newest is `v0.4.2-alpha.1`, pre-release. | **Held** |
| 9 | OpenClaw | Host exec `full`/`off`, sandbox off at the tag | `git show v2026.12.5:src/infra/exec-approvals-config.ts:94-95` and `src/agents/sandbox/config.ts:220`. | **Held** |
| 10 | OpenClaw | Node exec synchronous; headless nodes self-update | `docs/tools/exec.md:11` and `docs/install/updating/automatic-updates.md:14-20` at the tag. | **Held.** This corrects my 2026-12-01 card, which said OpenClaw node upgrades are manual. What stays true: the Gateway does not push staged rollouts. |
| 11 | OpenClaw | Agent Templates on by default | `docs/cli/templates.md:25` at the tag: "available by default, with no Labs ... switch". | **Held** |
| 12 | OpenClaw | One `computer` tool on gateway and paired nodes | `docs/nodes/computer-use.md:11` at the tag. | **Held** |
| 13 | Hermes | 21 bundled adapters at `v1.0.0` | `git ls-tree v1.0.0 plugins/platforms/`: 21, including telegram, slack, whatsapp, signal, matrix, email, sms, teams. | **Held** |
| 14 | Hermes | Defaults: local backend, smart approvals, in-process plugins, no subagent step cap | `v1.0.0:hermes_cli/config_defaults.py` lines 286, 1620, 1677, 1308. | **Held** |
| 15 | Hermes | `browser_exec` runs Python with only a URL check (P1 #157913) | `v1.0.0:tools/browser_use_cli.py:785-799`: hosted refusal and `_code_url_verdict`, no approval call before running. | **Held** |
| 16 | Hermes | In-tree MCP catalog deleted | `git ls-tree v1.0.0 optional-mcps`: 0 entries. | **Held** |
| 17 | Hermes | PTY, persistent kernel, new `device` backend | `terminal_tool.py:1622, 1635` (`pty`, local backend only); `tools/code_kernel.py:1-12`; `terminal_backends/device.py:1-11` at the tag. | **Held** |
| 18 | Hermes | Computer use (cua) and its approvals | `tools/computer_use_tool.py`: "macOS, Windows, Linux"; `tools/computer_use/tool.py:30-61`: every action goes through the shared approval gate, with hard blocks (logout and the like) before it. | **Held, and it weakens a Tenant claim**: Hermes also gates computer-use actions. The difference is that Hermes's default gate is `smart` (a model may approve), where Tenant always asks. |

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels/surfaces | 4 | 10 | 9 | Tenant: still Discord, iMessage, TUI, dashboard (new Overview), MCP server; channel code unchanged since `v0.3.0`. OpenClaw: 33 channels plus Voice Call and native mobile and watch nodes, in stable. Hermes: 21 core adapters at `v1.0.0` plus official catalog plugins for the six that left core, voice, Desktop, mobile connector. |
| 2 | Tool execution | 7 | 9 | 9 | Tenant: new `os_python` persistent runner (30-min idle limit), background jobs that end with Tenant and now run inside the container sandbox; live-run on Windows 11 with Docker Desktop and a real model (PRs #113, #114, #116). Still no PTY, one-line stdin, no JS runner; Linux container broken until #118; macOS job path never run. OpenClaw: PTY, background, durable commands, Code Mode no longer experimental. Hermes: PTY, process registry, persistent kernel, six backends plus new `device` backend. |
| 3 | Browser and computer use | 7 | 9 | 8 | Tenant: new desktop computer use, eight tools with coordinate actions on macOS and Windows, also on fleet machines through `fleet_call`; four Windows trials with a self-hosted model and a macOS trial recorded. Off until the operator's switch, no Linux build, browser itself still locator-only with no full-page view or takeover, fleet screen path unrun. OpenClaw: real-profile attach, remote CDP, handoff, `computer` on gateway and nodes. Hermes: `browser_exec`, CDP, vault sign-in, cua on three OSes, Bot Screen takeover; Chromium KEV fixed in stable. |
| 4 | Memory and personalization | 8 | 9 | 6 | Tenant: unchanged except a token-count cache; still brute-force vector scan and a separate embedder. OpenClaw: Active Memory, Dreaming, Knowledge (new Slack scribe); the memory-trust defect #205456 is in every December stable. Hermes: small built-ins plus FTS; no bundled memory plugin in stable now. |
| 5 | Extensibility | 6 | 9 | 9 | Tenant: `desktop` plugin and 1Password `desktop_setup`; skills and MCP code unchanged, skill scripts listed not run, no hub. OpenClaw: 186 manifests, ClawHub, Templates on by default, live MCP add. Hermes: about 2,970 catalog entries, MCP with prices and a live picker; the 66-entry in-tree MCP catalog was deleted. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant: cron engine unchanged; Windows service now restarts after a failed start; no webhook, mail or file trigger, delivery to Discord only. OpenClaw: automations with webhook, mail, MCP-event and condition triggers, concurrency up to 16. Hermes: cron to any channel or Inbox, Kanban, `/loop --forever`, unattended VCS guard. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | Tenant: fleet hardened (revoke races, ProgramData sealing, secret paths) and gained computer use on fleet machines (unrun on a real second machine); sub-agents unchanged, no per-agent worktree, no default limits; still no fleet acceptance record. OpenClaw: swarm, isolated agents, nodes with exec, computer use, browser proxy, MCP and hosted worker sessions; headless nodes self-update. Hermes: 10 parallel children with worktrees, durable subagents, now no step cap; Cloud machines, remote agent acting on the Desktop's computer (opt-in). |
| 8 | Model flexibility and local LLMs | 8 | 9 | 9 | Tenant: presets unchanged; two small backend fixes. OpenClaw: 76 provider manifests, GPT-6.2, Gemini 4 Neon, warm cache compaction. Hermes: 37 core providers plus Google by default, managed llama.cpp, cache controller. |
| 9 | Security and safe defaults | 7 | 4 | 4 | Tenant: approvals ask on every surface, new `computer` category that asks, ProgramData hole closed, signature check built in; but host exec stays the default, no working Linux container sandbox in what is scored, the sign-in key now opens the screen, and a security fix was pushed with no PR. OpenClaw: exec `full`/`off`, sandbox off, revocation now applies only to new runs. Hermes: local backend, smart approvals, in-process plugins, open P1 `browser_exec` bypass in 1.0. |
| 10 | Observability and ops | 8 | 8 | 7 | Tenant: update events logged, fleet log fuller, "Not scored" eval alert, service start failures reported, release smoke green on all six releases; still no metrics or trace export. OpenClaw: OTel, Prometheus, audit ledger on, rebuilt updater, but 5 of 5 December stables fix update or start failures. Hermes: idle-CPU and mutex P1s fixed in 1.0, all-or-nothing updates; day-one Windows update-lock deadlock. |
| 11 | Install/setup UX and cross-platform | 6 | 8 | 8 | Tenant: one-liners, setup now asks about LAN access, hardening scripts; still no Homebrew, Docker image, notarisation, system Linux service; computer use not on Linux. OpenClaw: one-liners, apps, native Windows Gateway path in stable docs. Hermes: one-liners, Store and signed packages, Docker on day one; start-at-login default. |
| 12 | Engineering quality and reliability | 7 | 4 | 5 | Tenant: CI green on three OSes at `06786d0`, tests grew with code; but the release scored is built from features 1 to 3 days old proven on the owner's lab only, 0 of 11 PRs reviewed plus 5 direct pushes (one a security fix), 2 of 13 `main` CI runs red, a local test that fails without admin rights, and the Linux sandbox fix still unmerged. OpenClaw: every December stable fixes update failures, memory-trust defect in all of them, backlog still rising at about the same weekly rate. Hermes: v0.23.6 crash-loop, 1.0 published over a failed RC with waived tests, but CI 97% green and bug inflow slowed to 1.1 times outflow. |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | Tenant: Latest and Pre-release docs copies now separate; still 0 stars, 0 issues, no outside users or CONTRIBUTING. OpenClaw: about 396k stars, 1,506 doc files at the tag. Hermes: about 269k stars, about 7.3k contributors, 440 doc pages. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant: unchanged for a fourth run (`internal/improve` and `internal/skillpkg` empty diff since `v0.3.0`). OpenClaw: self-learning on in `auto` with versioned undo. Hermes: background skill and memory review, curator, mutation ledger with rollback; no evaluation gate. |

## Changes from the 2026-12-01 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 2 | Tool execution | Tenant | 6 | 7 | Two of the three gaps I named last time closed in the scored release: a persistent code runner (`pyrun.go`) and background jobs inside the sandbox (`container_job.go`, heartbeat supervisor). Both were run live on Windows 11 with a real model and Docker Desktop. Not 8: no PTY and one-line stdin (the gap I said mattered most), the runner forgets after 30 minutes idle, the Linux Docker Engine path does not work without the unmerged #118, and interactive surfaces run on the host anyway. |
| 3 | Browser and computer use | Tenant | 5 | 7 | Both changes I asked for landed: coordinate actions on screenshots and desktop control, on macOS and Windows, and through `fleet_call` on fleet machines. Four recorded Windows trials (one of 200 steps) and a macOS trial are real-machine proof beyond tests. Not 8: off until the operator's switch (rule 2), no Linux, the browser plugin is byte-identical (no coordinate clicks, full-page view or takeover), and the fleet screen path has never run. |
| 12 | Engineering quality and reliability | Tenant | 8 | 7 | The rubric charges how well new features are proven to this row, and the release scored is `main` with features that first appeared in alphas 1 to 3 days ago, tried only in the owner's lab. Process also slipped: 5 commits straight to `main`, including a security fix and the commit being released; zero reviews; one alpha cut from a red commit; a test that depends on admin rights. Still ahead of both rivals on outcomes. |
| 12 | Engineering quality and reliability | OpenClaw | 5 | 4 | Last card: "Another run like this and it should be 4." This was that run. All five December stables fixed update or start failures, a defect that hides users' memory files is in every one of them with the fix only in beta, and open issues rose about 5.9% in a week (the same weekly pace as before). Response stays fast, which keeps it off 3. |

Cells I looked at hard and held:

- **Tenant #7 (7)**: computer use on fleet machines is new, but unrun on a real second machine; sub-agents unchanged; no acceptance record. No case for 8, and the fleet core still earns 7.
- **Tenant #9 (7)**: the `computer` category, the ProgramData fix and the built-in signature check are real; the dashboard key now reaching the screen, no working Linux container sandbox and a security fix with no PR pull the other way.
- **Tenant #10 (8)**: more logging and a green release smoke on all six releases; still no metrics export, and the new Update progress bar was only tested against a simulated run.
- **Tenant #11 (6)**: setup and hardening scripts help; no package manager, image or notarisation, and the platform skew grew (computer use not on Linux).
- **Tenant #6 (6)**: Windows service restart is a partial watchdog on one OS. No new trigger.
- **OpenClaw #7 (8)**: the self-updating headless nodes I had missed strengthen it a little; node exec still has no background jobs and nothing pushes staged rollouts. Held.
- **Hermes #1 (9)**: stable now bundles 21, not 26, but the main channels a power user needs are all in core and three of the six departures install automatically as official plugins.
- **Hermes #10 (7)**: the idle-CPU P1 that held it at 7 is fixed in 1.0, but a day-one Windows update deadlock and the open Desktop idle tracker keep it there.
- **Hermes #12 (5)**: published over a failed RC with waived tests and shipped a crash-loop in v0.23.6; but CI is 97% green and bug inflow slowed sharply. Held, unlike OpenClaw.

## Overall

Weights (sum 100, unchanged): Channels 9, Tool execution 12, Browser/computer use 10, Memory 8, Extensibility 9, Autonomy 9, Multi-agent 8, Model flexibility 8, Security 5, Observability 5, Install 3, Engineering 4, Docs/community 3, Self-improvement 7.

Weighted sums (score x weight, rows 1 to 14 in order):

- **Tenant:** 36 + 84 + 70 + 64 + 54 + 54 + 56 + 64 + 35 + 40 + 18 + 28 + 12 + 35 = 650
- **OpenClaw:** 90 + 108 + 90 + 72 + 81 + 81 + 64 + 72 + 20 + 40 + 24 + 16 + 27 + 56 = 841
- **Hermes:** 81 + 108 + 80 + 48 + 81 + 72 + 64 + 72 + 20 + 35 + 24 + 20 + 27 + 56 = 788

Re-added: Tenant 622 + 12 (row 2) + 20 (row 3) - 4 (row 12) = 650. OpenClaw 845 - 4 (row 12) = 841. Hermes unchanged at 788.

| Product | Overall (/10) | 2026-12-01 card | Change |
|---|---|---|---|
| OpenClaw | **8.41** | 8.45 | -0.04 |
| Hermes | **7.88** | 7.88 | 0.00 |
| Tenant | **6.50** | 6.22 | +0.28 |

The order is unchanged. Tenant's gap to OpenClaw went from 2.23 to 1.91, its biggest one-run gain under this lens, and for the first time it came from heavy-weight rows (tool execution and computer use) rather than operations. About 0.1 of it depends on the rubric's ruling that `main` counts as the release.

## Wins over the rest

**Tenant** (ranked by weight under my lens):

1. **One agent operating many machines with a ceiling on each, pushed verified rollouts, and now each machine's screen.** `fleet_exec` with background jobs, file edit and verified copy, `fleet_call` to any remote tool (now including `desktop_*`), rollouts 1 to 8 at a time with rollback, per-machine memory. Correction to my last card: OpenClaw headless nodes do update themselves, but the Gateway does not push or stage them, and node exec is still synchronous. Hermes has no master-to-machines control beyond the ssh backend and the new opt-in device backend. Default once a fleet is set up; fleet screen use is an option and unrun. Likely lead: short to medium, 1 to 3 months.
2. **Computer use that always asks, per action, and is refused from relays, cron and into terminals.** `computer` category asks by default even under the `full` preset; cards name the target window. Hermes gates computer use too, but through `smart` approvals where a model may approve; OpenClaw's exec defaults ask nothing. Option (off by default). Likely lead: medium; it is a design choice the rivals have not made. Moderate weight for a power user, who mostly wants the capability.
3. **Background jobs that cannot outlive the agent, in a container with a dead-man heartbeat.** No rival describes it. Option (needs a container profile; broken on Linux Docker Engine until #118). Likely lead: medium, but it is worth little to most power users.
4. **Approvals on by default on every surface, with information-flow tracking.** Default. Long lead, low weight here.
5. **Update path smoke-tested on three OSes every release.** Green on all six releases this period; OpenClaw fixed update failures in all five of its stables. Default. Short lead.
6. **Post-quantum pinned transport and process memory protection, both on.** Default. Long lead, little weight here.

**OpenClaw:** reach. 33 channels plus telephony and meeting plugins, native mobile and watch nodes, the `computer` tool on gateway and nodes, and Agent Templates on by default (`docs/channels/index.md`; `docs/nodes/computer-use.md`; `docs/cli/templates.md:25`). Default in stable.

**Hermes:** execution depth and browser sign-in. PTY, process registry, session-persistent code kernel, six core backends plus the device backend, per-subagent worktrees, and password-manager sign-in in the browser without the model seeing the password (`tools/code_kernel.py`; `terminal_backends/`; `tools/browser_vault_tool.py`). Defaults for the kernel and PTY; options for backends and vault.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 4 | 10 (OpenClaw) | 6 | Telegram, Slack, WhatsApp, Signal, Matrix, email, voice, mobile | Ship Telegram and Slack adapters with the same approval relay as Discord |
| 2 | Tool execution | 7 | 9 (both) | 2 | PTY and full stdin; JS runner; durable runner state | A PTY mode for `os_exec`/`fleet_exec` with full stdin writes |
| 3 | Browser and computer use | 7 | 9 (OpenClaw) | 2 | Linux desktop driver; browser coordinate clicks and full-page capture; human takeover; proof of the fleet screen path | Coordinate clicks and full-page capture in `web_*`, plus one recorded fleet computer-use run |
| 4 | Memory | 8 | 9 (OpenClaw) | 1 | Indexed vector search, built-in embedder, background consolidation like Dreaming | Bundle a local embedder so vectors work with no extra endpoint |
| 5 | Extensibility | 6 | 9 (both) | 3 | Running bundled skill scripts, a way to install community skills | Run the scripts that skills bundle, behind the existing approvals |
| 6 | Autonomy | 6 | 9 (OpenClaw) | 3 | Webhook, mail and file triggers; delivery beyond Discord | An authenticated webhook trigger for cron jobs |
| 7 | Multi-agent | 7 | 8 (both) | 1 | Per-sub-agent worktree or sandbox; default run limits; a fleet acceptance record | A git worktree per sub-agent in team runs |
| 8 | Model flexibility | 8 | 9 (both) | 1 | First-class Gemini, OpenRouter, Bedrock, Vertex, Azure | Presets for OpenRouter and Gemini |
| 11 | Install | 6 | 8 (both) | 2 | Homebrew, Docker image, notarisation, packages; Linux system service | A Homebrew tap and a Docker image from goreleaser |
| 13 | Docs and community | 4 | 9 (both) | 5 | Users, stars, contributors, contributing guide | Contributing guide, issue templates and a first outside user |
| 14 | Self-improvement | 5 | 8 (both) | 3 | An autonomous loop that writes and revises skills, with undo | Background skill review that proposes and applies changes with versioned undo |

The three highest-leverage gaps (weight times distance):

1. **Channels (9 x 6 = 54).** Unmoved for four runs and now the largest deficit by far. Telegram and Slack first, reusing the Discord relay's approval switches.
2. **Extensibility (9 x 3 = 27) and Autonomy (9 x 3 = 27), tied.** Running skill scripts behind approvals, and a webhook trigger for cron, are each small next to what shipped this week, and each is worth a point.
3. **Tool execution (12 x 2 = 24).** A PTY with full stdin is the last big hole; the background-process plumbing now exists in both host and container paths to build on. (Self-improvement, 7 x 3 = 21, is next.)

## Where I am least sure

1. **Tenant #3 (7).** A two-point move for a feature that is off by default, 3 to 7 days old, absent on Linux, and proven by the owner's own trials. A judge stricter on rule 2 and rule 4 would give 6. I gave 7 because a power user turns the switch on in one command, and the recorded Windows trials are real runs with a real model.
2. **OpenClaw #12 (4).** I moved it to honour last card's stated threshold. The counter-case: the updater rework targets root causes, the backlog's weekly pace did not rise, and CI on `main` is 58 of 62 green. 5 is defensible.
3. **Tenant #12 (7).** Scoring `main` as the release puts alpha-age features into it, which is what moved this cell. If the owner's lab trials are taken as adequate proof for a single-user product, 8 holds; if the unmerged Linux sandbox fix and direct pushes are weighed harder, 6 is in reach.

## Found along the way

- `os_python`'s state ends after 30 minutes without use (`pyrun.go:35`, `pyIdle`); the Tenant report says only that it "keeps variables between calls".
- Tenant report, unique strength 3: "neither rival dossier describes a default per-action approval" for computer use. Hermes's `computer_use` does route every action through its shared approval gate with hard blocks first (`tools/computer_use/tool.py:30-61` at `v1.0.0`); the real difference is that its default gate is model-judged.
- My 2026-12-01 card said OpenClaw node upgrades are manual. Packaged headless nodes self-update by default (`docs/install/updating/automatic-updates.md:16`); corrected above.
- At the time of my check `gh release list` still shows `v0.4.2-alpha.1` as the newest tag and `v0.3.0` as Latest, so until the owner cuts the release the documented one-liner installs `v0.3.0`, not what was scored.
- No file I read in any repository addressed instructions to a reviewer.
