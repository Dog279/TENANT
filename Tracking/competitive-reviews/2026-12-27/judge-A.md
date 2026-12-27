# Judge A: power-user lens (2026-12-27)

## Organiser's note

**Model.** Claude Opus 5.6 (`claude-opus-5-6`), as the run record shows. On 2026-12-08 this lens ran on Claude Opus 5.5, so the model behind lens A changed between the two runs.

**Isolation.** The judge worked alone. Its card left the shared workspace as soon as it was written, and the organiser read back every one of its 28 tool calls: each touched only the judge's own private folder, the evidence folder, GitHub (read-only calls about the three products) and the code copies. None opened another judge's folder, the organiser's files or an earlier review.

**Arithmetic.** Re-added by the organiser: the weighted sums 619, 841 and 794 are right.

**Referee.** The one cell that went to the referee (OpenClaw, security) was ruled 4, which is this card's own score, so nothing on this card changes.

Everything below this note is the judge's card, unedited.

Model: Claude Opus 5.6 (`claude-opus-5-6`), as my own system prompt states it. Lens: the power user who wants the most capable agent today: breadth, depth and autonomy. Anchored to the 2026-12-08 card for this lens. Same weights.

What was scored, under rule 1, for all three alike:

- **Tenant**: stable `v0.4.2` (2026-12-10). What is only in `v0.4.3-rc.1` to `rc.5` is marked "rc only" and counts for less.
- **OpenClaw**: stable `v2026.12.21`.
- **Hermes**: stable `v1.1.1`.

What I could check: the Tenant folders `tenant-v0.4.2` and `tenant-main`, both rival clones at their tags (read and search only), and `gh` read calls. What I could not: run any product or test, reproduce any fault, watch any real-machine trial, measure token cost, or count users. Faults quoted from a changelog or an issue are marked as read unless I also found them in the source.

## Spot checks

Twenty-four checks, aimed at the claims that move power-user scores.

| # | Product | Claim | What I did | Held? |
|---|---|---|---|---|
| 1 | Tenant | Telegram is not in stable | Listed `internal/plugins` in both folders: `telegram` is on `main` only. | **Held** |
| 2 | Tenant | Webhook and skill scripts are not in stable | `v0.4.2:internal/dashboard/cron.go` has only the page's own `POST /cron/run`; `main` adds `POST /api/cron/{id}/run` (`:89`). `skill_script` appears in no Go file at `v0.4.2`. | **Held** |
| 3 | Tenant | No OpenRouter or Gemini preset in stable | Searched `internal/config/providers.go`: no match at `v0.4.2`; presets at `main:160-170`. | **Held** |
| 4 | Tenant | In stable, the Claude Code backend leaves the CLI its own tools | `v0.4.2:claudecode.go`: the arguments carry no tool limit; `main` adds `--tools`, `--strict-mcp-config`, `--setting-sources ""`. PR #18: 4 and 2 of 13 tasks passed before, 12 to 13 after, and at least 55,000 extra tokens a call. | **Held** (eval figures are the owner's) |
| 5 | Tenant | With computer use on, a strict vLLM server refuses every turn | `v0.4.2:desktop/dispatch.go`, `schema()`: a nil list is marshalled, so `desktop_look` sends `"required": null`. `main:70-72` sends an empty list. PR #35 quotes the server's 400. | **Held** |
| 6 | Tenant | The model does not see a fleet machine's screen in stable | `v0.4.2:internal/fleet/gate.go`, `unsent()`: "the link to its master carries text only, so the model has not seen them". | **Held. It shows my 2026-12-08 card was wrong** to credit working screens on fleet machines. |
| 7 | Tenant | Improvement jobs read the oldest turns in stable | `v0.4.2:improve/skilljob.go:86` lists with a limit; `episodic/list.go` orders `id ASC` before that limit. | **Held** |
| 8 | Tenant | Memory jobs depend on `guided_json` in stable | `v0.4.2:backend/vllm/vllm.go:88` has the field; the changelog entry says servers that refuse it fail distillation and consolidation. | **Held** as to the field; the failure is read, not reproduced |
| 9 | Tenant | `cron_add` changes the schedule unasked in stable | `v0.4.2:plugins/cron/dispatch.go`: `add` goes straight to the manager with no approval call, although the comments say it needs one. | **Held** as far as the code I read |
| 10 | Tenant | A fleet command over 8,192 bytes is cut before the approver sees it | `v0.4.2:fleet/link.go:123` (`maxDetailLen = 8 << 10`), used by `cut(...)` in `client.go:756` and `manager.go:1070`. | **Held** as to the cut |
| 11 | Tenant | A fleet acceptance record is in stable | Read `v0.4.2:docs/qa/2026-12-09-fleet-acceptance-lab.md`: three real machines, eleven steps, a broken build rolled back by the machine. The record itself calls it "fifteen minutes ... not a soak". | **Held** |
| 12 | Tenant | No PTY; a 16-step limit per turn in stable | No `pty` in either `go.mod`; `v0.4.2:config.go:771`, `DefaultPlanCeiling = 16`. | **Held** |
| 13 | Tenant | The improvement loop is rc only and off | `improveloop.go`, `jobimprove.go`, `jobwatch.go` exist on `main` only. `main:improvectl.go:146-168` registers the loop only with a cadence above zero. PR #36: 18 loops, one kept change reported. | **Held** |
| 14 | Tenant | 35 merged PRs, 0 reviewed; all release runs green; CI 30 of 35 | `gh pr list`, `gh run list`: 35 and 0; seven of seven release runs passed; 30 passed, 5 failed. | **Held** |
| 15 | OpenClaw | Exec `full` / `off`; sandbox off | `exec-approvals-config.ts:103-104`; `sandbox/config.ts:247`. | **Held** |
| 16 | OpenClaw | Dreaming and memory quarantine removed, with only PR numbers in the notes | `docs/concepts/memory.md:356-371`; `memory-provenance.md:188-199`; a search of `CHANGELOG/2026.12.21.md` for either word finds nothing, only `:383` and `:442`. At `v2026.12.5` Dreaming was on by default. | **Held** |
| 17 | OpenClaw | Automation reviews offer a script or better instructions | `managing-jobs.md:197-215`: one per agent per day, nothing applied without the user. | **Held** |
| 18 | OpenClaw | Node exec is synchronous; SSH machines run foreground commands only | `docs/tools/exec.md:11`; `docs/nodes/node-exec.md:59-100`. SSH machines are not in the 12.5 docs. | **Held** |
| 19 | OpenClaw | Computer use off on Windows and Linux until enabled | `extensions/cua-computer/index.ts:101-106`; docs call that plugin "optional, experimental". Batches of up to 64 steps. | **Held** |
| 20 | Hermes | `browser_exec` now passes an approval gate; it still runs on the host | `tools/browser_use_cli.py:1045-1070`; `approval/gate.py:1888-1898`; #157913 closed. | **Held** |
| 21 | Hermes | Batched computer use, new since `v1.0.0`; on three systems | `tools/computer_use/tool.py:91` (16 steps); no match at `v1.0.0`. `computer_use` is not in `_DEFAULT_OFF_TOOLSETS` (`tools/toolsets.py:755`). | **Held, and stronger than the report says**: it is not in the default-off list. |
| 22 | Hermes | `hermes machines` is new; saved SSH machines are tool targets | `machines_cmd.py` is absent at `v1.0.0`. `tools/user_device/machines.py` binds a task to the machine over the ssh backend. "Update all instances" is in `desktop.md`. | **Held** |
| 23 | Hermes | Goals 250 turns, no step cap, proactive jobs on, plugins self-update | `config_defaults.py:1342, 1297, 1737, 1658`. A webhook can also start a cron job (`features/cron.md:22`). | **Held** |
| 24 | Hermes | Release quality and backlog got worse | `gh`: waiver notes on v1.0.2, v1.0.8 and v1.1.0, none on v1.1.1; 13,712 open bugs; 23 open P1s; 2,429 bugs opened and 803 closed since 12-08; #171143, #176344, #174809, #176104 open; PR #165396 (the `sed` gap) open. | **Held** |

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels/surfaces | 4 | 10 | 9 | Tenant: stable still has only Discord and iMessage as chat channels, plus TUI, dashboard and MCP server; Telegram and `deliver` are rc only, with no record of a run against the real service. OpenClaw: 33 channels, phone calls, meetings, native phone and watch apps; live camera in calls. Hermes: 21 core adapters plus catalog ones, live voice on four engines, apps now on both phone stores. |
| 2 | Tool execution | 7 | 9 | 9 | Tenant: background jobs, `os_python` and the container sandbox are now in stable, and the container works on native Linux Docker; still no PTY, one-line stdin, and 16 steps a turn by default. `tool_script` and no step limit are rc only. OpenClaw: PTY, durable background services, Code Mode, resource budgets on Linux. Hermes: PTY, process registry, persistent kernel, seven backends, saved SSH machines as targets. |
| 3 | Browser and computer use | 6 | 9 | 9 | Tenant: eight desktop tools on macOS and Windows in stable, with real-machine records; but off by default, no Linux, blind on fleet machines, and it breaks every turn on a strict vLLM server; the browser has no point clicks, full-page capture or takeover. OpenClaw: real-profile attach, handoff, sign-in requests, desktop shown on a phone; computer use experimental on Windows and Linux. Hermes: the approval bypass is fixed, 16-step batches, Bot Screen with takeover also for Docker and SSH, password-manager sign-in, computer use on three systems. |
| 4 | Memory and personalization | 7 | 9 | 6 | Tenant: rich tiers, background upkeep, fleet memory; but in stable the upkeep fails on servers that refuse `guided_json`, improvement jobs read the oldest turns, and a cleared conversation can return through compaction; no vector index or bundled embedder. OpenClaw: Active Memory, indexed keyword and vector search, standing intents, a much wider Knowledge vault; the hidden-memory defect is gone, and so is default Dreaming. Hermes: two tiny files plus full-text search; compaction prepared ahead; no bundled provider. |
| 5 | Extensibility | 6 | 9 | 9 | Tenant: MCP client and server, versioned skills, 15 built-in plugins; skill scripts and held connector tools are rc only; no hub. OpenClaw: 187 manifests, ClawHub, Templates, MCP sign-in from chat; SDK churn due 12-31. Hermes: 3,334 pinned catalog entries, a beta SDK with offline tests, MCP set up from chat, a revocation list; skills.sh and ClawHub dropped as sources. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant: cron, `/goal`, log-alert triggers, services; in stable no webhook, all prompt jobs share one conversation, delivery to Discord only. Webhook, per-job powers and jobs on machines are rc only. OpenClaw: webhook, mail, MCP-event, exit, stream and condition triggers, plus automation reviews. Hermes: 250-turn goals, suggested jobs, up to 6 hours of network-loss wait, Kanban, webhook-started jobs; still fewer trigger types. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | Tenant: the fleet now has a real acceptance record in stable (three machines, update, rollback, enrolment); helpers without worktrees or default limits; long commands are cut before the approver and link timing faults remain in stable. OpenClaw: Swarm of 32 by default, sessions on paired devices, SSH machines, live machine charts; node exec still synchronous and no pushed rollout. Hermes: 10 parallel children, durable subagents, `hermes machines`, "Update all instances"; one level deep and no staged rollout. |
| 8 | Model flexibility and local LLMs | 7 | 9 | 9 | Tenant: strong local tool-call handling, routing and fallback; but stable has no OpenRouter, Gemini, Bedrock, Vertex or Azure preset, and its Claude Code backend passed 2 to 4 of 13 tool tasks. OpenClaw: 78 provider manifests, managed llama.cpp in the package, model pulls from Settings. Hermes: 37 core providers plus Google, managed llama.cpp, native audio and video input, per-job models. |
| 9 | Security and safe defaults | 6 | 4 | 4 | Tenant: approvals ask on local surfaces, signed updates, the first machine-checked rules and a working Linux container in stable; but about ten known faults are fixed only in release candidates (unasked schedule changes, CLI tools outside approvals, cut fleet commands), and exec is on the host. OpenClaw: exec `full`/`off`, sandbox off, many permission fixes, memory quarantine dropped. Hermes: local backend, model-judged approvals, plugins that now update themselves in-process, an open P1 worm path and an unfixed approval-gate CVE. |
| 10 | Observability and ops | 8 | 8 | 7 | Tenant: documented event log, alerts, traces, an updater proven on real Mac, Windows and Linux machines, seven of seven release smoke runs green; no metrics export. OpenClaw: OTel, Prometheus, audit ledger on, live machine charts; but 15 of 16 stables fix update or start failures and state-database corruption is still reported. Hermes: OTLP export, update receipts, refusal before a bad update, disk reserve; hidden token totals, open update faults. |
| 11 | Install/setup UX and cross-platform | 6 | 8 | 8 | Tenant: one static binary, one-liners, setup wizard, services; no Homebrew, image, packages or notarisation; Linux service is a user unit. OpenClaw: one-liners, apps on every system, Docker, Nix, Store Gateway; open start failure on Windows 11 26H2. Hermes: one-liners, signed packages, both phone stores, Docker; open P1s on macOS and AppImage desktop updates. |
| 12 | Engineering quality and reliability | 7 | 4 | 4 | Tenant: stable features now have real-machine records, no direct pushes, all release runs green, container and proof CI; against that, 0 of 35 PRs reviewed, a 47,000-line merge in 72 minutes, known faults left in stable, all code comments removed. OpenClaw: 15 of 16 stables fix updates or starts, corruption reports, open issues +13.5%, removals not named in the notes. Hermes: six of ten stables over failed runs with waivers, two regressions shipped, open bugs +13%, open P1s 8 to 23. |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | Tenant: versioned docs, contributing guide and issue forms now exist; still 0 stars, 0 issues, no outside user, and the README describes rc features as if installed. OpenClaw: about 397k stars, 1,389 doc files. Hermes: about 277k stars, 464 doc pages, a full 1.1 note. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant: stable has only unmeasured skill proposals that wait for the user, fed by the oldest turns; the measured loop is rc.5 only, one day old, off by default, one kept gain reported. OpenClaw: self-learning on with versioned undo, now also automation reviews. Hermes: background skill and memory review on, curator, ledger with rollback. Neither rival measures whether a skill helps. |

## Changes from the 2026-12-08 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 3 | Browser and computer use | Tenant | 7 | 6 | The old score was too high. I credited the fleet screen as working but unrun. The stable code says the link carries text only and the model never sees the picture. The stable tools also make a strict vLLM server refuse every turn, which hits the local-model users this product is for. The new real-machine records keep it at 6. Both fixes are rc only. |
| 3 | Browser and computer use | Hermes | 8 | 9 | The open P1 approval bypass is fixed in stable, computer use batches 16 steps, Bot Screen with takeover now covers Docker and SSH sandboxes, and the Mac needs no separate driver. With vault sign-in and three systems, it is level with OpenClaw, whose Windows and Linux computer use is still optional and experimental. |
| 4 | Memory and personalization | Tenant | 8 | 7 | The 8 rested on background upkeep that works by itself. New evidence shows that upkeep in stable fails on some model servers, improvement jobs read the oldest turns, and cleared conversations can come back. All fixed in rc only. |
| 8 | Model flexibility | Tenant | 8 | 7 | The Claude Code backend, a main route for subscription users, passed 2 to 4 of 13 tool tasks as shipped in stable. The presets I asked for (OpenRouter, Gemini) are rc only, while both rivals widened. |
| 9 | Security and safe defaults | Tenant | 7 | 6 | The Linux container fix and the first proofs are real gains in stable. But about ten faults now known in `v0.4.2` go to the core claim that everything asks, and there is no back-patch. |
| 12 | Engineering quality and reliability | Hermes | 5 | 4 | Last time it held at 5 because bug inflow had slowed to 1.1 per closed bug. It is now about 3 to 1, open P1s went from 8 to 23, six of ten stables went out over failed runs, and two shipped regressions. |

Cells I looked at hard and held:

- **Tenant #1 (4)**: Telegram with approval buttons is what I asked for, but it is rc only and has no record of a real run. It would count in full in a stable release.
- **Tenant #2 (7)**: last time I scored these features from `main`; they are now in stable and the Linux container works. PTY is still missing, and the 16-step limit offsets the gain.
- **Tenant #6 (6)**: the webhook is rc only. The shared conversation between jobs is a real stable fault, but the rc work keeps this from falling.
- **Tenant #7 (7)**: the acceptance record closes a gap I named. The faults fixed in rc.1 and rc.3, and rivals who now handle SSH machines, keep it from 8.
- **Tenant #12 (7)**: better proof and no direct pushes pull up; known faults left in stable, very large fast merges and no review pull down.
- **Tenant #14 (5)**: the best-designed measurement of the three, but rc.5 only, off and a day old.
- **OpenClaw #4 (9)**: losing Dreaming costs a default feature, but the defect that hid users' memory files is gone and Knowledge grew.
- **OpenClaw #7 (8) and Hermes #7 (8)**: both gained on other machines. Neither has enrolment with per-machine ceilings or staged rollouts, and OpenClaw's node exec is still synchronous.
- **OpenClaw #12 (4)**: the same update pattern as last time, and still fast repair. Not worse enough for 3.
- **Hermes #6 (8)**: longer goals and network-loss waiting are strong, but trigger types are fewer than OpenClaw's and no spend limit is on.
- **Hermes #9 (4)**: one bypass closed and per-tool rules added; self-updating in-process plugins and the open worm path cancel it out.

## Overall

Weights (sum 100, unchanged, no adjustment step): Channels 9, Tool execution 12, Browser/computer use 10, Memory 8, Extensibility 9, Autonomy 9, Multi-agent 8, Model flexibility 8, Security 5, Observability 5, Install 3, Engineering 4, Docs/community 3, Self-improvement 7.

Weighted sums (score x weight, rows 1 to 14 in order):

- **Tenant:** 36 + 84 + 60 + 56 + 54 + 54 + 56 + 56 + 30 + 40 + 18 + 28 + 12 + 35 = 619
- **OpenClaw:** 90 + 108 + 90 + 72 + 81 + 81 + 64 + 72 + 20 + 40 + 24 + 16 + 27 + 56 = 841
- **Hermes:** 81 + 108 + 90 + 48 + 81 + 72 + 64 + 72 + 20 + 35 + 24 + 16 + 27 + 56 = 794

Re-added from the last card: Tenant 650 - 10 (row 3) - 8 (row 4) - 8 (row 8) - 5 (row 9) = 619. OpenClaw 841, no change. Hermes 788 + 10 (row 3) - 4 (row 12) = 794.

| Product | Overall (/10) | 2026-12-08 card | Change |
|---|---|---|---|
| OpenClaw | **8.41** | 8.41 | 0.00 |
| Hermes | **7.94** | 7.88 | +0.06 |
| Tenant | **6.19** | 6.50 | -0.31 |

The order is unchanged. Tenant's fall does not mean the product got worse. Three causes: faults that were already there are now known, one of my old credits was wrong, and the fixes and new features sit in release candidates. All four Tenant cells that fell have fixes in `v0.4.3-rc.5`.

## Wins over the rest

**Tenant** (ranked by weight under my lens):

1. **One agent running many machines with enrolment, a ceiling each machine keeps for itself, and signed staged updates that roll back.** Now with a three-machine record. Hermes has "Update all instances" and SSH targets, and OpenClaw has self-updating nodes, but neither report shows per-machine ceilings or staged rollouts pushed from one place. Stable; active once a fleet is set up. Likely lead: short, 1 to 3 months; both rivals moved this way in this period.
2. **An improvement loop that keeps a change only after repeated runs on the user's own tasks, with held-back points.** Neither rival measures whether a learned skill helps. Pre-release only (rc.5), off by default, one reported gain. Likely lead: medium, 3 to 6 months, if it ships and shows more gains.
3. **Computer use that asks per action by default and refuses terminals.** OpenClaw's driver runs with its own approvals bypassed; Hermes's gate is model-judged. Stable, but the feature is an option. Likely lead: medium. Moderate weight for a power user.
4. **Approvals that ask on local surfaces, with private-data tracking.** Default, stable, with the holes listed in row 9. Likely lead: long; low weight here.
5. **Update path smoke-tested on three systems at every release.** Seven of seven green, while OpenClaw fixed update or start faults in 15 of 16 stables and Hermes has three open P1s on desktop updates. Default. Likely lead: medium.
6. **Container jobs that end when Tenant's heartbeat stops; post-quantum pinned transport; process memory protection; machine-checked rules.** Stable; the first needs a container profile, the transport a fleet. Likely lead: long; little weight here.

**OpenClaw:**

- **Reach**: 33 channels, telephony, meetings, native phone and watch nodes (`docs/channels/index.md`). Stable; channels and nodes need setup.
- **Trigger variety and automation reviews**: exit, stream, mail, MCP-event and condition triggers, and offers to turn a job into a script (`schedules.md`, `managing-jobs.md:197-215`). Reviews are a default.
- **Memory breadth**: Active Memory on for personal installs, and the Knowledge vault with source excerpts. Default and option.

**Hermes:**

- **Browser sign-in without the model seeing the password** (`tools/browser_vault_tool.py`). Option.
- **Computer use offered on three systems with batches and a takeover screen** (`tools/toolsets.py:748-755`). Not in the default-off list; the screen needs setup.
- **Staying power**: 250-turn goals and up to 6 hours of waiting out a lost network (`config_defaults.py:1342`, `:122`). Default.
- **A large pinned catalog with a revocation list that reaches installed skills.** Default.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 4 | 10 (OpenClaw) | 6 | Telegram in stable; Slack, WhatsApp, Signal, Matrix, email, voice, mobile | Ship Telegram and `deliver` in a stable release, with one recorded run on the real service |
| 2 | Tool execution | 7 | 9 (both) | 2 | PTY and full stdin; no step limit in stable; tool scripts | A PTY mode for `os_exec` with full stdin |
| 3 | Browser and computer use | 6 | 9 (both) | 3 | Working fleet screens and strict-server support in stable; Linux; point clicks, full-page capture and takeover in the browser | Release the two rc fixes, with one recorded fleet screen run |
| 4 | Memory | 7 | 9 (OpenClaw) | 2 | Upkeep that works on every server; vector index; bundled embedder | Release the rc memory fixes |
| 5 | Extensibility | 6 | 9 (both) | 3 | Skill scripts in stable; a way to find and install community skills | Release skill scripts and held connector tools |
| 6 | Autonomy | 6 | 9 (OpenClaw) | 3 | Webhook, mail, file and event triggers; clean runs; wider delivery | Release the webhook and clean-conversation runs |
| 7 | Multi-agent | 7 | 8 (both) | 1 | A worktree per helper, default limits, the fleet fixes in stable | A git worktree per helper in team runs, plus the rc fleet fixes |
| 8 | Model flexibility | 7 | 9 (both) | 2 | Working Claude Code backend, OpenRouter, Gemini in stable; Bedrock, Vertex, Azure | Release the backend fix and the two presets |
| 11 | Install | 6 | 8 (both) | 2 | Homebrew, Docker image, packages, notarisation, Linux system service | A Homebrew tap and a Docker image |
| 13 | Docs and community | 4 | 9 (both) | 5 | Users, outside contributors, outside review | A first group of outside users, and a README that matches the stable release |
| 14 | Self-improvement | 5 | 8 (both) | 3 | A loop in stable that works without setup and learns from recent work | Release the loop with a simple guided start, and publish run records |

Tenant leads or ties on rows 9, 10 and 12.

The three highest-leverage gaps (weight times distance):

1. **Channels (9 x 6 = 54).** Still the largest. The first step is built and waits in a release candidate. Slack is next.
2. **Browser and computer use (10 x 3 = 30).** Releasing the fixes is worth one point. Browser takeover, point clicks and a Linux driver are the rest.
3. **Extensibility and Autonomy, tied (9 x 3 = 27 each).** Skill scripts and the webhook are built. Self-improvement (7 x 3 = 21) and tool execution (12 x 2 = 24) follow; the PTY is the one large hole with no code yet.

One action cuts across all of these: a stable `v0.4.3`. It touches rows 1, 3, 4, 5, 6, 8, 9 and 14.

## Where I am least sure

1. **Tenant #4 (7).** I moved it for faults, not for missing features. Some hit only certain servers, and the fixes are in a release candidate. A judge who weighs design over faults would hold 8.
2. **Hermes #3 (9).** The step batches and the takeover screen are read from code and docs, not seen working. A locally typed turn still gets no prompt for `browser_exec`, and it runs on the host. 8 is defensible.
3. **Tenant #9 (6).** Most of the ten faults rest on Tenant's own changelog, which is unusually open. The rivals publish less about theirs. Holding 7 would be fair to that openness; I scored what a stable user runs.

## Found along the way

- **My 2026-12-08 card was wrong on fleet screens.** It counted desktop control "on fleet machines through `fleet_call`" as present but unrun. In `v0.4.2` the picture never leaves the machine (`internal/fleet/gate.go`, `unsent()`).
- **My 2026-12-08 card listed Hermes worktrees for parallel children without saying they are an option.** `delegation.worktree_isolation` is off by default (`agent/subagents/config.py:191-195`). The new Hermes report says children "can" use them, which is right.
- **OpenClaw report, "New: Systems page (12.18)":** the Systems workspace was already documented at `v2026.12.5` (`docs/web/control-ui/sessions-and-sidebar.md:376`) and in the 9.5 notes. The new part is the Command center overview, which the 12.5 web docs do not mention, not the page.
- **Hermes report, scheduled jobs:** "nothing is saved until the user approves" holds for jobs Hermes suggests. A job the user asked for that only messages them can be saved after a check by the approval model, with no card (`features/cron.md`, tier table).
- **Hermes report, learning loop, "Nothing else":** the diff of `agent/background_review.py` also adds images, audio and video as evidence for `/refine`. It does not change the score.
- **Hermes report, 168 merged security PRs:** my search for 12-08 to 12-24 gave 178. The cause may be the date boundaries or later labelling.
- **Tenant source at `v0.4.2`:** comments in `plugins/cron/dispatch.go` and `cronmgr.go` say `cron_add` needs the operator's approval. The dispatcher code does not ask, as the changelog admits.
- I found no error in the audit note. No file I read addressed instructions to a reviewer.
