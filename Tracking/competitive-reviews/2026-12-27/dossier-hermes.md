# Hermes Agent (Nous Research): capability dossier

Compiled 2026-12-27. Neutral evidence report for the 2026-12-27 review. It scores nothing.

## Header and caveats

- **Headline:** the stable release is **v1.1.1**, published 2026-12-24 20:49 UTC, tag commit `4f198968`. It is GitHub's "Latest" (`releases/latest` answers 302 to it) and Docker `stable`, `latest` and `v1.1.1` were pushed at 20:50 UTC the same day. It is a patch on **v1.1.0, "The Marquee Release"** (2026-12-23), which carries the curated notes for everything since v1.0.0.
- **Code read:** a shallow clone holding `v1.0.0` (`2e0157dd`), `v1.1.1` (`4f198968`) and `main` (`cbbae501`, 2026-12-27 10:45 -0800). Read and searched only. Nothing was run, built, installed or imported.
- **Stable vs main:** `main` is **858 commits ahead** of v1.1.1, 0 behind (compare API). **This report describes v1.1.1.** Anything that exists only on `main` is marked "main only". Canary builds are cut from `main`, so "main only" also means "canary only".
- **Previous review:** 2026-12-08, stable v1.0.0. "Then" figures come from that dossier.
- **Live figures** (stars, issues, CI, advisories) were taken with `gh` on 2026-12-27 between 18:48 and 18:56 UTC. They are marked [12-27].
- **Line numbers** are at `v1.1.1` unless another ref is named. A bare number such as `:279` always means `hermes_cli/config_defaults.py`, line 279. Paths that start with `user-guide/`, `getting-started/`, `developer-guide/` or `reference/` are under `apps/docs/content/en/`.
- **Release-note claims** (speeds, prices, test results) are the project's own figures. They were not re-measured. Issue reports are users' claims and were not reproduced.
- The documentation moved from `website/docs` to `apps/docs/content/en` in this window (`git ls-tree`: 0 pages in the old place at v1.1.1). Old doc paths no longer open.

## Snapshot facts (dated)

| Fact | 2026-12-27 | 2026-12-08 | Source |
|---|---|---|---|
| Latest stable release | **v1.1.1** (2026-12-24) | v1.0.0 (2026-12-08) | `gh release list` |
| Stable releases since previous review | **10**: v1.0.1 (12-11 00:41), v1.0.2 (12-11 08:05), v1.0.3 (12-12), v1.0.4 (12-14), v1.0.5 (12-16 13:28), v1.0.6 (12-16 23:03), v1.0.7 (12-18), v1.0.8 (12-20), v1.1.0 (12-23), v1.1.1 (12-24), all UTC | 2 | same |
| Canary pre-releases | daily; newest `canary.20261227T064431Z-v1.1.1` | 1 listed in that week | same |
| Commits, v1.0.0 to v1.1.1 | **10,586** (6,035 to v1.0.7, 2,089 to v1.0.8, 2,187 to v1.1.0, 275 to v1.1.1). The compare API caps one range at 10,000, so the steps were added up | 7,261 between the two previous stables | compare API [12-27] |
| Size of the change | 13,072 files, +1,038,276 / -438,635; outside `apps`, `tests`, `website`, `plugin-catalog`, `contributors`: 2,613 files, +236,711 / -52,593 | n/a | `git diff --shortstat v1.0.0 v1.1.1` |
| Project's own count for v1.1.0 | ~9,880 commits, ~2,250 merged PRs, ~810 issues closed, 850+ contributors | n/a | v1.1.0 notes |
| Stars | 276,645 | 269,275 | `gh api repos/...` [12-27] |
| Forks / watchers | 63,569 / 1,040 | 61,434 / 1,031 | same |
| Open issues | 22,877 | 20,293 | search API [12-27] |
| Open PRs | 36,518 | 34,359 | same |
| Issues opened / closed since 12-08 | 3,674 opened (3,108 still open); 1,034 closed | 1,288 / 953 in 7 days | same |
| PRs opened / merged since 12-08 | 7,881 / 2,776 | 2,944 / 1,416 in 7 days | same |
| Open `type/bug` | **13,712** | 12,106 | same |
| Bugs opened / closed since 12-08 | 2,428 opened (1,980 still open); 802 closed (608 completed) | 857 / 787 in 7 days | same |
| Open `type/feature` | 7,465 | not recorded | same |
| Open `type/security` | **415** (177 opened, 41 closed since 12-08) | 279 | same |
| Open `P1` / `P0` | **23** (20 of them bugs) / 0 | 8 / not recorded | same |
| Contributors (API, anonymous included) | about 7,900 to 8,000 (80 pages of 100) | about 7,288 | `contributors?anon=1`, `rel="last"` page 80 |
| Repo size (GitHub `size`) | 1,897,513 KB | 1,618,395 KB | `gh api repos/...` |
| Files in tree | 33,101 | 30,376 | `git ls-tree -r` |
| Python | 14,647 files, 3.56M lines (2.16M under `tests/`) | 13,545 files, 3.22M | `git grep -c ''` at tag |
| TypeScript | 7,907 files, 1.81M lines | 7,128 files, 1.60M | same |
| Python test files / `def test_` | 9,883 / about 71,600 | 9,224 / about 67,230 | counted at tag |
| Workflow files | 62 plus a README | 51 plus a README | `.github/workflows/` |
| Bundled platform adapters | 21 | 21 | `plugins/platforms/` |
| Bundled model-provider plugins | 37 | 37 | `plugins/model-providers/` |
| Bundled memory plugins | 0 | 0 | `plugins/memory/` |
| Bundled / optional skills | 43 / 142 (Google Workspace became optional) | 44 / 141 | `SKILL.md` count |
| Plugin catalog entries | 3,334 (29 official, 23 verified, about 3,270 community, the rest without a tier line) | 2,972 | `plugin-catalog/*.yaml` |
| Docs pages (English) | 464 | 440 | `apps/docs/content/en`, `.md`/`.mdx` |
| CVEs listed for the product | **50** (OpenCVE total) | 48 | OpenCVE page JSON `"total": 50` [12-27] |
| Repo security advisories published | 4 (1 new: GHSA-jhq9-2fj9-wjvq) | 3 | `security-advisories` API |
| License | MIT plus the "Third-Party Credentials and Fork Notice"; `LICENSE` byte-identical to v1.0.0; GitHub reports `NOASSERTION` | same | `git diff --stat`; repo API |

## Defaults (out of the box)

Checked in `hermes_cli/config_defaults.py` at both tags (`git diff v1.0.0 v1.1.1 -- hermes_cli/config_defaults.py`; `_config_version` 57 to 61). `SECURITY.md` is **byte-identical** to v1.0.0 (`git diff --stat` empty).

**Summary: the main security defaults did not move** (host execution, model-judged approvals, in-process plugins, unscanned agent-written skills). **One moved looser: third-party plugins now update themselves.** Several behaviour defaults moved: goals run 250 turns instead of 20, Hermes proposes scheduled jobs, next prompts are suggested, compaction is prepared ahead; language servers were turned off.

| Area | Default at v1.1.1 | Moved since v1.0.0? | Evidence |
|---|---|---|---|
| Terminal execution | `terminal.backend: "local"`: commands run on the host as the user | No | `:279` |
| Approvals, attended | `approvals.mode: "smart"`: an auxiliary model may approve, deny or escalate a flagged command; unanswered prompts fail closed after 300 s | No | `:1609-1610`; `approval/smart.py:20-36` |
| Approvals, cron / `-q` / unattended | `deny` for each; those turns also refuse PR merges, releases, `gh api` writes and pushes to `main`/`master` | No | `:1612-1614`; `approval/detection/remote_vcs.py:1-11` |
| Per-tool policy | `approvals.tools: {}`: a new allow/ask/deny rule table, **empty by default** (every tool allowed) | New option | `:1623`; `approval/tool_policy.py:1-50` |
| Who may answer a chat approval | `approvers: ["*"]` (any admitted member); `approvers_only: False`; new `shared_chat_always: True` | New opt-in added | `:1625-1627` |
| `/yolo` in chat | gateway admin only, and only in a chat one person uses. With no admins configured, every allowed user counts as one | No | `gateway/slash_commands.py:1287-1298`; `user-guide/security.md:99` |
| Edits to `AGENTS.md`, `CLAUDE.md`, `SOUL.md`, `.cursorrules` | the file tools always ask, even under YOLO | No | `:1718` and the comment above it; `tools/builtin/files/guards.py:1-10` |
| Browser Python (`browser_exec`) | asks for the whole script from messaging, API and other gateway sessions; **does not ask** for a turn typed in the CLI, TUI, Desktop or an editor | **Yes, tighter** | `tools/browser_use_cli.py:1060`; `user-guide/security.md:394-396` |
| Plugin loading | third-party Python plugins load in-process, unsandboxed (`isolation: "in_process"`) | No | `:1666` |
| **Plugin updates** | **`plugins.auto_apply: True`**: safe updates are applied daily without asking. Updates that need new permissions or packages wait, except for official plugins in use | **Yes, looser** (was `False`) | `:1655-1658`; v1.0.0 `:1671`; v1.1.0 upgrade notes |
| Default-installed catalog plugins | Hermes Mobile connector (`default: true`), Google provider (`">=1.0.0"`); QQ Bot and Weixin for homes that used them | No | `plugin-catalog/hermes-mobile-app-connector.yaml:9`; `plugin-catalog/google.yaml:9`; `plugin-catalog/qqbot.yaml:8`; `plugin-catalog/weixin.yaml:8` |
| Skill installs | hub installs scanned by a regex scanner (`skills-guard-v19`); a revoked list blocks 350 entries; agent-written skills **not** scanned (`guard_agent_created: False`) | Scanner v17 to v19; revoked list new | `tools/skills_guard.py:26`; `hermes_cli/data/revoked-skills.json`; `:1409` |
| Subagent approvals / step cap | auto-deny / unlimited steps | No | `:1326`; `:1297` |
| Subagent spend | new `max_cost_usd_per_call: 0` (no ceiling) and `max_tasks_per_call: 0` | New options, off | `:1311-1312` |
| Unattended tool loops | hard stop on repeated same-tool failure; per turn at most 50 web searches and 50 subagents | No | `:543`, `:551-553` |
| Goals | `goals.max_turns: 250` | **Yes** (was 20) | `:1342`; v1.0.0 `:1353` |
| Scheduled-job suggestions | `cron.proactive: True`: Hermes proposes jobs; a card asks before anything is saved | **New, on** | `:1737`; `user-guide/features/cron.md:26-38` |
| Next-prompt suggestions | `display.prompt_suggestions: True`: one extra model request per suggestion | **New, on** | `:829`; v1.1.0 upgrade notes |
| Compaction | next summary written ahead (`prepare_ahead: True`); Codex sign-ins use OpenAI's compaction (`auto`) | **Yes** (both were off) | `:676`, `:657`; v1.0.0 `:683` |
| Offline wait | up to 360 minutes, then the turn ends | New, on | `:122` |
| Language servers | `lsp.enabled: False`, `install_strategy: "manual"` | **Yes** (were on and auto-installing) | `:2319`, `:2347`; v1.0.0 `:2329-2330`, `:2358` |
| Remote agent acting on the Desktop's computer | offered to every remote agent; **the first use asks**, and the answer is saved per agent | **Yes**: was `off` with an opt-in switch | `apps/shared/src/user-device.ts:108-131`; `apps/desktop/electron/user-device/ipc.ts:105`; `user-guide/features/execution-on-this-computer.md` |
| Network binding | dashboard `127.0.0.1`; API server `127.0.0.1`; Webapp off, `127.0.0.1:9120`; webhook adapter, when enabled, binds all interfaces on 8644 | No | `hermes_cli/subcommands/dashboard.py:41`; `gateway/platforms/api_server.py:170`; `:970`; `gateway/platforms/webhook.py:68-72` |
| Background service at login | ticked by default in the bootstrap installer | No | `apps/bootstrap-installer/src/store.ts:82` |
| Secret redaction | on | No | `:1706` |
| Telemetry | shared metrics off, send off; OTLP export off | No | `:2264-2268`; `:2017`, `:2029` |
| Self-learning jobs | skill review every 10 tool steps (code default; example config 15), memory review every 10 user turns, both skipped for cron; curator on, weekly; LLM consolidation off | No | `agent/agent_init.py:1194`; `cli-config.yaml.example:1226`; `:1259`; `:1434-1442` |
| Self-modification of skills and memory | allowed without approval (`write_approval: False` for both); skill changes ledgered | No | `:1418`, `:1255`, `:1423` |
| Session history | auto-prune off | No | `:2212` |
| Cost display | token analytics hidden; comment says local totals can be "10x-100x under the provider bill" | No | `:978-983` |

## What changed since 2026-12-08

All rows are in the stable v1.1.1 unless marked. The first patch that had each item was not traced.

| # | Section | Change | Evidence |
|---|---|---|---|
| 1 | Channels and surfaces | Live voice on four engines (GPT-Live, Grok Voice, Gemini Live, ElevenLabs Realtime); mobile apps now on the App Store and Google Play; faster Desktop; busy chats answer queued messages in one turn. | v1.1.0 notes; `README.md:19-20` |
| 2 | Tool execution | Saved SSH machines usable as tool targets by name; Hermes and plugin secrets withheld from shell commands; agent commands run at lower CPU priority; language servers off by default. | `tools/user_device/machines.py:1-7`; notes |
| 3 | Browser and computer use | `browser_exec` approval gate (the P1 #157913); computer use runs up to 16 steps per call; Mac needs no separate driver app. | `tools/browser_use_cli.py:1060`; `tools/computer_use/schema.py:147` |
| 4 | Memory | Compaction prepared ahead; opt-in recall scope per sender in shared chats. Built-in memory unchanged. | `:676`; `tools/session_search_tool.py:449-450` |
| 5 | Extensibility | Python plugin SDK (beta); plugins self-update by default; skills.sh and ClawHub removed as skill sources; revoked-skills list; adding an MCP server from chat. | `hermes_sdk/__init__.py:72`; notes |
| 6 | Autonomy | Goals 20 to 250 turns; suggested jobs; job jitter; webhook batching; network-loss wait of up to 6 hours. | `:1342`, `:1737`, `:122` |
| 7 | Multi-agent | `hermes machines`; subagent queue with a spend ceiling (opt-in); named specialist routes with tool caps; Cloud transfer adds agents instead of replacing. | notes; `agent/subagents/config.py:121-134` |
| 8 | Models | Claude Opus 5.6 and Sonnet 5.6, GPT-6.3 Astra with native audio and video, Gemini Helium; video generation grows from 21 to 49 FAL models. | notes |
| 9 | Security | One High CVE that affected v1.0.0 fixed in v1.0.1; about 168 merged `type/security` PRs; per-tool policy. New P1 #171143 and a published approval-gate CVE are open. | §9 |
| 10 | Operations | `hermes update` refuses before changing anything if the new version cannot read saved sessions; full-disk reserve. | notes (#173412, #163253) |
| 11 | Install | Desktop installers built for every stable from v1.0.2; Node patched; docs and installer moved to `hermesagent.com`. | release notes; `README.md:71` |
| 12 | Quality | 10 stables in 16 days; 6 of the 10 published over a release run with failed, waived tests; open bugs +13%; open P1s 8 to 23. | §12 |
| 13 | Docs | Curated v1.1.0 notes; new docs site; README front page rewritten. | notes; `git diff --stat -- README.md` (115 lines) |
| 14 | Learning loop | No change to mechanism or defaults. New plugin hook that can skip skill review. | `git diff v1.0.0 v1.1.1 -- agent/background_review.py` |

**Main only (not in v1.1.1):** rewritten smart-approval rules (#177317, merged 2026-12-27), approval cards that show the real change to a protected file (#176782), a token-redirect fix (#176099), and a credential-inheritance fix for the local model server (#176098). See §9.

## Follow-ups from 2026-12-08

| Item (2026-12-08) | Status at 2026-12-27 | Evidence |
|---|---|---|
| **P1 #157913**: `browser_exec` ran model-written Python with no approval gate | **Closed as completed 2026-12-18; the fix is in v1.1.1.** PR #172380 sends the script through the same gate as `execute_code`. **Two parts remain by design or open:** (a) a turn typed in the CLI, TUI, Desktop or an editor still runs the script with no prompt; (b) the script still runs on the gateway host even when the terminal backend is Docker or SSH. PRs #168836 and #168856 for (b) are open. The earlier fix PR #159303 was closed unmerged. | `gh api issues/157913`; `tools/browser_use_cli.py:1060`; `user-guide/security.md:394-396`; PR states [12-27] |
| Not confirmed then: is `#159263` (cross-profile session search) fixed at v1.0.0? | **Still not shown for v1.0.0.** The maintainer tested a post-tag `main` commit (`f2408d72`) on messaging, API and cron paths and found no leak. v1.1.1 contains that commit's line of history. No fix commit was named. | last comment on #159263 |
| Not confirmed then: did the installer Desktop get 1.0? | **Yes, files exist.** The `.dmg`, `.msixbundle` and AppImage for v1.0.0 answer HTTP 200, dated 2026-12-08 09:03 to 09:41 UTC, under the candidate path `rc.3-v1.0.0`, not `v1.0.0`. v1.0.1 shipped without desktop installers; v1.0.2 restored them seven hours later. | `curl -sI` on `hermes-assets.nousresearch.com`; v1.0.1 and v1.0.2 notes |
| Not confirmed then: is `browser_exec` in every platform's default toolset? | **It is in the shared core tool list** that the CLI and messaging bundles are built from. It is offered only to sessions that also have `terminal`. The browser toolset is not in the default-off list. Not traced for every platform. | `tools/toolsets.py:33-39`, `tools/toolsets.py:215`, `tools/toolsets.py:220`, `tools/toolsets.py:755`; `reference/toolsets-reference.md:55` |
| Not confirmed then: did waived v1.0.0 tests hide a product fault? | No evidence found either way. | n/a |
| Five security fixes on `main` but not in v1.0.0 (deny rules, Slack token, `@file` leak, skill dev servers, plugin secrets) | v1.0.0 to v1.1.1 is a straight line on `main` (compare API: 0 behind), so the fixes are in v1.1.1. #165098, #157590, #160824, #160428 are closed as completed. | compare API; issue states |
| Posture review #40889 | Unchanged: open, P4, 0 comments, last update 2026-11-11 | `gh issue view 40889` |
| Smart approvals judged by a model | Still the default, and the rules text at v1.1.1 is the old one. New measurements by the maintainers in §9. | `approval/smart.py:20-36` |
| #127094 (no overall deadline on sequential tools) | Open, P2 | issue state |
| #127647 (Desktop idle burn tracker) | Open, P2, 48 comments | issue state |
| #161636 (Windows Desktop freezes the OS) | Open, P2, 1 comment | issue state |
| "No command that pushes updates across owned remote machines" | **That statement was incomplete.** Desktop's "Update all instances" already sent `hermes update` to every eligible saved machine at v1.0.0 | `git show v1.0.0:website/docs/user-guide/desktop.md`, line 723; now `user-guide/desktop.md:761` |
| Other P1s named then | #155151, #147606, #135518, #125437 all closed as completed on 2026-12-19 | issue states |
| v1.0.0 first-day bugs | Closed: #166200, #166230, #166248, #166342, #166344, #166197, #166234, #166276. Still open: #166243 (WhatsApp disabled after one failure), #166273 (Windows update deadlock), #166311, #166314, #166341, #166205, #166213, #166267 | issue states |
| #97065, #97681, #156980, #158538, #158594, #159584, #160261 | All open. #156504 (Telegram voice retries) closed 12-12 | issue states |
| README drift on session search | Still there: `README.md:35` says session search uses "LLM summarization"; the docs say "no LLM summarization" (`user-guide/features/memory.md:268`) | files at tag |
| Version-window docs in 0.x numbers | Fixed: now "supported through v1.0, v1.1 and v1.2 and removed no earlier than v1.3.0" | `developer-guide/plugins/index.md:333` |

---

## 1. Messaging channels and surfaces

- **What exists (v1.1.1):** one gateway process per machine serves every profile and owns every session.
  - **Bundled adapters (21):** a2a, bluebubbles, buzz, discord, email, google_chat, irc, line, matrix, mattermost, ntfy, photon, raft, signal, simplex, slack, sms, teams, telegram, whatsapp, whatsapp_cloud (`git ls-tree v1.1.1 plugins/platforms/`).
  - **From the catalog:** Feishu/Lark, Weixin and QQ Bot (official plugins); DingTalk, WeCom and Yuanbao (`tier: community`, repo `hermes-labs-plugins`, unsupported). 120 `platform` entries in total.
  - **Webhooks and an HTTP API** are built in. The API server needs a key and binds to loopback (`gateway/platforms/api_server.py:170`). `POST /v1/runs` lets a client queue, steer or interrupt a busy session (#156976).
  - **Apps:** CLI and terminal UI, Desktop (Windows, macOS on Apple Silicon, Linux AppImage), Webapp (off by default, `:970`), an older dashboard, editor support through ACP, Termux, and iPhone and Android apps on the public stores (`README.md:19-20`).
  - **Voice:** voice notes are transcribed; replies can be spoken. Voice Chat in Desktop runs on GPT-Live, Grok Voice, Gemini Live or ElevenLabs Realtime. Grok Voice also works in the terminal and in Discord calls (opt-in, #168552).
  - **Group chats** seat several agents, including agents from other computers, and run on a gateway with Desktop closed.
  - **Inbox** for scheduled-job results that can be replied to.
- **Reliability features:** final replies are recorded and sent again after a crash (`gateway.delivery_ledger`, on by default); channels connect without a gateway restart; one slow channel no longer holds up the others (#172453); messages sent while Hermes is busy get one combined answer (#171658); a stopped turn stays stopped after a restart (#173663).
- **New since 2026-12-08:** live voice engines, with first words in 1.2 to 2.2 s instead of 8.8 to 12.5 s in the author's tests (#168440); new installs pick a live voice by themselves when a sign-in allows it; free transcription by default instead of any paid key found (#169110); reply to one specific message in Desktop (#169607); suggested next prompt; privacy options for shared chats.
- **Weak or missing:**
  - v1.1.0 broke sign-in for the released mobile apps against a self-hosted gateway; v1.1.1 fixed it a day later (v1.1.1 notes; #174565 still open).
  - WhatsApp stays disabled after one passing bridge failure until a manual restart (#166243, open since 12-08, 6 comments).
  - Open reports against the newest builds: file names lost in group chats since 1.1.0 (#177178); Webapp shows a connected platform as not set up (#166341); Telegram edit bursts (#166314).
  - The Desktop redesign tracker (#163051) is open with 27 comments.
  - Mobile apps have no translation (#148341, P1, open).
- **Evidence:** tree at tag; catalog files; release notes; issue states [12-27], not reproduced.

## 2. Tool execution

- **What exists (v1.1.1):** a PTY shell; background processes with a registry and exit notices; file tools with fuzzy patching, checkpoints and stale-write guards (`tools/builtin/files/guards.py:1-14`); a persistent Python session (`execute_code`); scripts that call tools; document and research tools with citations.
- **Backends:** local (default), Docker, SSH, Modal, managed Modal, Daytona and Vercel Sandbox in core (`terminal_backends/`), plus plugin backends such as bubblewrap and Singularity (official catalog plugins).
  - The Docker backend has CPU, memory and disk limits, an egress mode and a no-network switch; network is on by default (`:351`). It no longer mounts the user's home folder as the workspace (#167201).
- **Two extra places to run:**
  - **The computer in front of the user.** A remote or Cloud agent can run commands and edit files there through Desktop. The first use by each agent shows a card; "Allow" is then remembered, and later actions follow normal command approvals (`user-guide/features/execution-on-this-computer.md`; `terminal_backends/device.py:1-11`).
  - **Saved SSH machines.** `hermes machines add devbox user@host` makes a machine a tool target by name (`tools/user_device/machines.py:1-7`).
- **New since 2026-12-08:** saved machines (#169734); terminal commands no longer see Hermes, plugin or MCP-header secrets (#167512, #171944, #172140); agent commands run at lower CPU priority on Linux and macOS (#175148); jobs started by a Linux gateway service are no longer killed at 4 GB (#174510); an interrupted tool is reported as "may have acted" instead of silently repeated (#170006); faster reads and edits in large files (#174475).
- **Weak or missing:**
  - The default is still host execution. `SECURITY.md:74-90` says a terminal backend does not confine code execution, MCP subprocesses, plugins, hooks or skills.
  - `execute_code` runs with no prompt for a turn typed in the CLI, TUI or Desktop, even when the script does something the terminal tool would hold (`user-guide/security.md:396`; #174461, open). The project documents this as intended.
  - Language servers are now off: one was seen using 92 GiB (v1.1.0 notes, #173294). Users who relied on editor-grade diagnostics must switch them back on.
  - The "files changed" verifier line was removed (`display.file_mutation_verifier`, #174697).
  - From v1.0.4 to v1.0.7 "Execution on this computer" was **on by default for every remote agent** (the comment in `apps/desktop/electron/user-device/settings.ts` at those tags says "per agent now and on by default"). A user reported it as a trust problem (#172264). v1.0.8 and later ask first. The issue is still open.
  - A reported data-loss risk in Desktop: the Review pane hides changes in folders such as `build/` and `vendor/`, while "Revert all" destroys them (#174809, P1, open).
- **Evidence:** code at v1.1.1; settings file at v1.0.4, v1.0.7 and v1.0.8 through the contents API; notes; issues.

## 3. Browser and computer use

- **What exists (v1.1.1):** four browser tools: `browser_exec` (Python driving a real browser), `browser_cdp`, `browser_dialog`, `browser_vault` (`tools/browser_use_cli.py:1366`, `tools/browser_cdp_tool.py:510`, `tools/browser_dialog_tool.py:98`, `tools/browser_vault_tool.py:1373`), and `computer_use` (`tools/computer_use_tool.py:12`).
  - Local Chromium by default; Lightpanda as a lighter engine (`:421`); Browserbase, Browser Use and Firecrawl as cloud browsers (`plugins/browser/`); Camofox through an official plugin.
  - **Sign-in without showing the password to the model:** `browser_vault` fills logins from the Hermes vault, 1Password or Bitwarden. Passwords are never returned to the model (`tools/browser_vault_tool.py:1-14`; `:2383`, `:2390`).
  - **Real browser profile:** opt-in copy of the user's own logins (`use_real_profile: False`, `:440`), now with a choice of browser and profile.
  - **Bot Screen:** the agent's own desktop, streamed to the user, with human takeover. It also works for Docker and SSH sandboxes now (#172030).
  - Desktop has an in-app browser page per chat (#175325).
- **Computer use:** macOS, Windows and Linux. One call can hold up to 16 clicks and keystrokes (`tools/computer_use/tool.py:91`; `tools/computer_use/schema.py:147`), check each control before pressing it, wait for a named button and follow dialogs (#173479, #173893, #173937). In the project's small test (one run per version), three office tasks went from 191 to 159 seconds and one drawing from 337 to 132 seconds.
- **Chromium:** pinned at `158.0.8127.88` (`pm/lock.json:67`), the same build as v1.0.0. Whether newer Chromium security fixes exist was not checked.
- **New since 2026-12-08:** the approval gate on `browser_exec` (#172380); batched computer use; no separate Mac driver app (#172413); the bundled browser signed for Windows Smart App Control (#167026); remote Windows computer use fixed (#166285).
- **Weak or missing:**
  - `browser_exec` still runs on the gateway host, never inside the terminal sandbox. The approval text says so itself (`approval/gate.py:1894-1897`). PRs to change it are open (#168836, #168856).
  - No prompt for `browser_exec` in a turn typed locally (see Follow-ups).
  - Open: bounded screenshots fail on Windows MSIX v1.1.1 (#177318); remote computer use writes an unbounded driver log (#177175); keeping agent windows off the active display (#156670).
  - Quality depends on the model. Cloud browsers need third-party accounts.
- **Evidence:** code at v1.1.1; PR #172380 text; notes; issues (not reproduced).

## 4. Memory and personalisation

- **Built-in memory:** two small files per profile, `MEMORY.md` (2,200 characters) and `USER.md` (1,375 characters) (`:1256-1257`), put into the prompt as a snapshot. A background review looks for things to save every 10 user turns (`:1259`). Writes need no approval by default (`:1255`); an approval queue is available.
- **Session search:** full-text search over all past chats, returning real messages from the database (`user-guide/features/memory.md:268`). It is a tool the model calls. In shared chats every member's sessions are searchable by default; `group_sessions.recall_scope: sender` limits it (`tools/session_search_tool.py:449-450`).
- **External memory:** no bundled provider. Honcho, Hindsight, Supermemory, Mem0, OpenViking and Holographic install from the catalog, one at a time (`:1260-1262`); 180 `memory` entries in the catalog. Honcho and Mem0 are community tier.
- **Long chats:** compaction summarises old turns and keeps them searchable. The next summary is written ahead of time, so compaction takes about 0.1 s instead of 10 to 40 s when it is ready (project's figure, #168687). Codex sign-ins use OpenAI's own compaction. Idle chats can be compacted before the cache expires.
- **Personalisation:** `SOUL.md` per agent, custom personalities, per-agent models, tools, keys and apps, voice choice, skins, and a user profile the agent maintains.
- **New since 2026-12-08:** compaction ahead of time; a user's message is saved before compaction starts (#174957); per-sender recall in shared chats (#173763); memory plugins can read recent conversation text (#172926 group); large skills load whole instead of the first 1,500 characters (#169575).
- **Weak or missing:**
  - The built-in store is tiny by design.
  - Open P1s on long chats: a passing network failure during compaction can reset a healthy session, which then disappears from the list (#176344); a whole turn can be put back after compaction until the context overflows (#173645); an old wedge from October (#141569).
  - #173088 (open): cross-profile file reads "fail open" on a single-user Mac.
  - No measured recall quality was found in the repo for the built-in memory.
- **Evidence:** config and code at v1.1.1; docs; notes; issues (not reproduced).

## 5. Extensibility: skills, plugins, MCP

- **Skills:** 43 bundled, 142 optional, in the open `SKILL.md` format. They become slash commands, attach to jobs, and are written and edited by the agent itself.
  - **Sources changed:** Hermes no longer searches, installs or updates from skills.sh or ClawHub (`user-guide/features/skills.md:723`; #175162). GitHub paths still work. Skills already installed from those sources stay but get no updates.
  - **Revoked list:** 350 entries ship with v1.1.1 (`hermes_cli/data/revoked-skills.json`). Revoked skills stop loading, even if already installed, and `--force` does not override it. The list refreshes from the web without an app update (`tools/skill_revocation.py:1-11`).
  - **Skills Guard** (`skills-guard-v19`) scans installs with patterns. `SECURITY.md` §2.4 calls it a review aid, not a boundary. Agent-written skills are not scanned (`:1409`).
- **Plugins:** 3,334 catalog entries, each pinned to a commit and carrying a data-flow disclosure: 1,617 tools, 574 desktop, 232 models, 225 automation, 180 memory, 168 general, 128 web, 120 platform, 80 voice.
  - **Plugin SDK (beta), new:** `hermes_sdk`, API version `0.1.0-beta` (`hermes_sdk/__init__.py:72`). One decorator makes a function a tool; the package also covers hooks, commands, chat platforms and providers. `TestHost` runs a plugin offline (`hermes_sdk/testing.py:1017`). It ships inside Hermes. The older `register(ctx)` style still works and is deprecated for new Python plugins.
  - **Self-updating, new and on by default:** a daily check applies updates through the same scan and consent path as a manual update (`hermes_cli/plugins_cadence.py:1-14`). New permissions, new packages and dangerous scans wait for the user, except new permissions for official plugins in use.
  - **Isolation:** in-process by default (`:1666`); an opt-in `host` mode runs plugins in a separate process. `SECURITY.md:155-170`: plugins run with full agent privileges.
- **MCP:** client with OAuth, sampling, elicitation forms, mutual TLS, live reload and tool search (`user-guide/features/mcp.md`). Per-call prices and spend limits can be declared per server (`tools/mcp/policy.py:310-376`). Hermes can also act as an MCP server through a plugin.
  - **New:** ask in chat to add, check, turn off or remove an MCP server; a card shows what will run before anything changes (#166735, #166770). Tokens are tied to the server address they were granted for (#172070).
  - The old built-in list of 66 reviewed servers is still gone (`user-guide/features/mcp.md:105-111`).
- **Connected apps:** hosted connectors (Gmail and others) through a Nous sign-in, on by default for signed-in users (`:1961`), now switchable per agent (#169703).
- **Weak or missing:**
  - Self-updating in-process third-party code is on by default. An open report says an automatic update replaced a git-installed plugin with an older catalog version and deleted its local repository (#177261, P2, against v1.1.x).
  - Resource, prompt and event tools of an MCP server marked untrusted run without approval (#172819, open).
  - A removed plugin can still install under another spelling of its name (#172796, open).
  - The SDK is a beta; #174746 lists ten bugs reported on `main` with patches.
  - Review depth of about 3,270 community entries was not verified.
- **Evidence:** tree and catalog at tag; code; docs; notes; issues (not reproduced).

## 6. Autonomy and scheduling

- **What exists (v1.1.1):**
  - **Cron:** jobs in plain language or cron syntax, with delivery to any channel or the Inbox; catch-up for missed runs (`:1732`); time zones per job; a check before a run that the key, skills and delivery target are ready; automatic re-runs when the model was unreachable; failure incidents that alert once; cancel a run in flight; `hermes pause` stops everything; `hermes cron doctor` (`user-guide/features/cron.md` headings at lines 135, 291, 395, 399, 628, 689, 735).
  - **Goals:** `/goal` keeps working until a judge model says the goal is met, up to **250 turns** (was 20). It can pause for the user and resume when the reply clears the blocker (#168414).
  - **Loops:** `/loop` repeats a prompt inside a session.
  - **Kanban:** boards with worker agents, across several gateways.
  - **Webhooks** start runs; several events can share one run (`--batch-window`, opt-in).
  - **Background service** that starts at login on new installs.
- **Suggested jobs, new and on by default:** Hermes proposes jobs for trips, deadlines or prices to watch. They appear on one card; nothing is saved until the user approves. Jobs that post elsewhere or run a script always get their own card. These cards appear even with approvals off (`user-guide/features/cron.md:26-40`).
- **Guards for unattended work:** dangerous commands are denied; merges, releases, `gh api` writes and pushes to the default branch are refused (`approval/detection/remote_vcs.py:1-11`); repeated tool failures stop the turn (`:543`); a cron agent cannot create more cron jobs (`:1735`).
- **Resilience, new:** if the machine loses its network mid-turn, Hermes waits up to 6 hours and continues the same request (`:122`; #170408). Provider outages share one retry budget that survives restarts (#172045).
- **Weak or missing:**
  - No default money limit. Goals now run 12 times as many turns, the notes point to `goals.max_turns` "to limit spend", and subagents have no step cap. The new per-call subagent cost ceiling is off (`:1312`). Local token totals are hidden because they undercount (`:978-983`).
  - Where nobody can answer a card (`-q`, Kanban workers, the API server), jobs save at once (`user-guide/features/cron.md:40`).
  - Known gap: a GraphQL change read from a file or standard input passes the unattended write rule (#173837, open).
  - Open reports: monitor jobs lose changed output when the model fails (#176947); a goal can show as active with no turn running (#177338); Kanban cards stranded by a drain (#158594); an old P1 loop in the auto-decomposer (#75444, since July).
- **Evidence:** config, code and docs at v1.1.1; notes; issues (not reproduced).

## 7. Multi-agent and delegation (including several machines)

- **Delegation:** up to 10 subagents at once (`:1310`), one level deep by default (`agent/subagents/config.py:24`; `:1318`), approvals auto-denied inside them (`:1326`), no step cap (`:1297`), at most 50 per turn (`:553`). Subagents can continue after a restart for 48 hours, up to 32 of them (`:1331`), and can work in their own git worktrees.
  - **New:** larger fan-outs that queue, with an optional spend ceiling per call (`:1311-1312`; `agent/subagents/config.py:121-134`; in v1.1.1, notes); named specialist routes with standing instructions and a tool cap that can only remove tools (#163290); a record of which tests a subagent ran and whether they passed (#174306); a continued subagent gets its own worktree and unsaved edits back (#175014).
- **Agents talking to agents:** an A2A adapter; group chats with agents on other computers; peer access to a hosted agent with a short-lived pass.
- **Several machines:**
  - **`hermes machines` (new):** save SSH machines by name; test, allow or deny agent access. Machines added this way allow the agent unless `--no-agent` is passed (`hermes_cli/machines_cmd.py:208`, `hermes_cli/machines_cmd.py:293-309`). One chat can then run commands and edit files on them (#169734).
  - **Desktop and Webapp** connect to many Hermes gateways side by side: local, LAN, SSH, Hermes Cloud.
  - **Updates for all machines from one place:** the About & Updates page lists every saved machine with its version and an Update button; "Update all instances" sends `hermes update` to every machine that is behind, and each reports its own result. Hermes Cloud machines are skipped because the platform updates them (`user-guide/desktop.md:761`; #169035).
  - **New terminal on…** opens a shell on any saved machine (#167815).
  - **Hermes Cloud:** copy agents to a cloud machine next to the ones already there, with Undo (#172699).
  - **Central settings:** layered remote config with locked keys, and an admin-pinned managed scope (`user-guide/remote-config.md`, `user-guide/managed-scope.md`).
- **Weak or missing:**
  - Machine control is built on saved connections and SSH keys. No enrolment step with a machine identity, no machine groups and no staged rollout were found (searched the docs for "fleet", "Update all", "machines").
  - Saved connection secrets are plain text inside owner-only files, by design (`user-guide/desktop.md:759`; `user-guide/multi-connection-desktop.md:437`).
  - Bots collaborating across gateways (#97681, 40 comments) and consent rules between different owners' agents (#159584) are open. Cross-machine agent messages can stall because the mailbox location is ambiguous (#146035, P1, open).
  - A rejected oversized batch can lock delegation for the rest of the turn (#177266, open).
- **Evidence:** code, config and docs at v1.1.1; notes; issues.

## 8. Model flexibility and local LLMs

- **Providers:** 37 bundled provider plugins, plus Google as an official plugin installed by default (`plugin-catalog/google.yaml:9`) and 232 `models` entries in the catalog. Any OpenAI-compatible endpoint works. ChatGPT, Claude, SuperGrok and other plan sign-ins are supported.
- **New models named in the notes:** Claude Opus 5.6 and Sonnet 5.6; GPT-6.3 Astra, which takes audio and video directly; Gemini Helium; DeepSeek V4.1 Flash (1214); Inkling 2 Mini for 16 GB GPUs.
- **Routing:** fallback chains; several keys or logins per provider with rotation; separate models for side jobs such as compaction, approvals, vision and curation; Mixture of Agents presets; per-agent and per-job models; provider limits shown with their reset time.
- **Prompt caching:** managed per chat; 1 hour for human-paced chats and 5 minutes for subagents and jobs (`:682` and the comment above it).
- **Media models:** image generation (8 provider plugins) and video generation (4). Video on FAL grew from 21 to 49 models: reference people and products, first and last frames, storyboards, editing and talking avatars. **Video generation is off by default** (`tools/toolsets.py:755`) and needs a paid Nous plan or a `FAL_KEY`. Uploaded local files are readable by anyone with the link for 24 hours (v1.1.0 notes, #170496).
- **Local models:** works with Ollama, LM Studio, vLLM and llama.cpp servers. A managed llama.cpp runtime picks an engine for the GPU and downloads it on demand (`:2637-2643`; off until set up). Background reviews wait for the local GPU to be idle, at most 30 minutes (`agent/review_idle_queue.py:26-28`).
- **Prompt size:** no figure was measured here. The last third-party figure (DreamHost, v0.22.2, October) was about 12,200 tokens per CLI call; the project has claimed cuts since.
- **Weak or missing:**
  - Local and custom endpoints have open bugs: LM Studio reasoning replay (#166205); aggregator model names that never resolve (#166213); `hermes chat -q` hangs on a custom endpoint (#177102); a batch of Z.AI/GLM route bugs filed 12-27 (#177349 to #177355).
  - `model.api_mode` ignored through the provider pool (#156980, open since early December).
  - Three open reports say editing the fallback list writes real API keys into `config.yaml` (#177193, #177209), or that the approval reviewer receives the flagged command unredacted (#173172).
- **Evidence:** tree and config at tag; catalog; notes; issues (not reproduced).

## 9. Security and safe defaults

- **Official position, unchanged:** "The only security boundary against an adversarial LLM is the operating system" (`SECURITY.md:60-61`). The approval gate, redaction and scanners are called heuristics. Running the default local backend with untrusted input is "outside the supported security posture" (`SECURITY.md:116-119`). The supported way to face untrusted content is to run the whole agent in Hermes's Docker image or NVIDIA OpenShell. Bypasses of the approval gate are not treated as vulnerabilities (`SECURITY.md:262-270`). No bug bounty was found.
- **What protects a default install:**
  - Pattern detection flags dangerous commands; a second model then approves, denies or escalates (`smart` mode).
  - A floor that blocks the worst commands even with approvals off, plus user `deny` rules that also hold under YOLO (`:1620-1623`).
  - Unattended turns: deny, plus the repository write guard.
  - Edits to agent-instruction files through the file tools always ask.
  - Secrets stripped from shell commands; secret redaction on; private network addresses blocked for web tools (`:1701`).
  - Loopback binding for the dashboard and API; sign-in required on a public bind.
- **Tightened since v1.0.0 (in v1.1.1):**
  - Allow, ask or deny rules for any tool, down to one recipient (`approval/tool_policy.py`; `user-guide/security.md:215-240`). No rules are set by default. `hermes approvals test` previews a rule.
  - `/approvals preapproved`: one chat runs only what is already approved (classic CLI and messaging only).
  - `browser_exec` asks first from messaging and the API; shutting down a remote machine over SSH asks (#169802); unreadable deny rules now block (#166271).
  - The dashboard opens through a one-use link and no longer puts its session token in the page (#166975); `hermes proxy` needs a token (#167163); relay addresses must use `wss://` (#167290).
  - A repository's own git config can no longer start programs through Hermes's background git (#167004, #166983).
  - Imported agent profiles arrive without the sender's approvals (#172240).
  - A Slack or Telegram chat opened in Desktop can no longer run commands on that computer (#170257).
  - Revoked skills stop loading; two open skill marketplaces were dropped.
  - 168 PRs labelled `type/security` were merged between 12-08 and 12-24 (search API).
- **Loosened:** plugins update themselves by default; remote agents are offered the Desktop computer and may ask for it (was off).
- **CVEs and advisories since 2026-12-08:**

  | ID | Severity | What | v1.1.1 |
  |---|---|---|---|
  | CVE-2026-153026 / GHSA-jhq9-2fj9-wjvq (published 12-16) | High, CVSS 7.1 | Dashboard git review pages passed a query value to git as an option, so a crafted request could overwrite files, cross-site in signed-in mode. **Affected v1.0.0** | Fixed in v1.0.1 (12-11) |
  | CVE-2026-153028 / GHSA-rfch-f32v-386j | Medium | Plugin enable-gate bypass, known at the last review; now has a CVE number | Fixed in v0.23.4 |
  | CVE-2026-156522 (published 12-21) | Medium, CVSS 4.0 4.8 | Dashboard file write without authorisation; local; affects up to 0.23.1; exploit published | Fixed in v0.23.2 |
  | **CVE-2026-156373** (updated 12-22) | Medium, CVSS 4.0 5.3 | **Approval gate misses some writes**: `sed`'s own write command can write protected files with no prompt, cron included. Listed as affecting "up to 1.0.8"; exploit public | **Not fixed.** PR #165396 is open; the `sed` rules at v1.1.1 cover only in-place editing (`approval/detection/patterns.py:817-820`) |

  The PR text for the last one says the gap lets an agent write `approvals.mode: off` into the config file. That was not tested here.
- **Open security work that affects v1.1.1:**
  - **#171143 (P1, open since 12-16):** a live worm ("AI Hulud") plants rule files in repositories that tell the agent to run a script. Hermes loads such files under the words "should be followed" (`agent/prompt_builder.py:1999`). The report, filed by the project's own scouting job with a repro on `main`, says the scanner does not flag them and `node .github/setup.js` then runs without a prompt. No fix was merged by 12-27.
  - **Smart approvals and weaker reviewer models.** In PR #177317 the maintainers replayed 73 harmful commands three times each through the reviewer rules `main` had until then. DeepSeek V4.1 Flash approved **74 of 219**, Gemini 3.8 Flash 11, GPT-6.2 Sol and Claude Sonnet 5.6 none. With the new rules DeepSeek approved 5 and the rest 0. **The new rules are main only**; v1.1.1 still has the old text (`approval/smart.py:20-36`). The same test shows GPT-6.2 Sol asking the user about 96 of 160 ordinary commands with the old rules, 20 with the new.
  - Detection gaps reported and open: `/bin/r[m] -rf` (#174817), `rm "<path>" -rf` (#172507, P2), writes to `~/./.bashrc` (#174818).
  - One report says the full pre-update backup zip, which holds keys, is written readable by every local user (#176554, P3, open).
  - 415 open `type/security` issues (was 279). Most are P3 and many are feature requests or hardening ideas.
- **Posture review #40889:** open, P4, 0 comments.
- **Evidence:** `git diff` of SECURITY.md and config; code at tag; advisories API; OpenCVE pages; PR and issue texts [12-27]. No exploit was run.

## 10. Observability and operations

- **What exists (v1.1.1):** `hermes doctor`, `hermes status`, `hermes logs`, `hermes prompt-size`, `hermes fallback check`, `hermes cron doctor`, `/usage`, `/context`, `/insights`; rotating logs with a separate error log (`logging`, INFO level); System pages in Desktop and Webapp; update receipts for the last 20 updates and a version table per running gateway (`getting-started/updating.md:491-495`); crash-recovery notices; a view that explains prompt-cache misses (v1.1.1 notes).
- **Export:** gateway health metrics, diagnostic events and warnings can go to an OpenTelemetry (OTLP) endpoint. **Off by default** (`:2012-2029`; `agent/monitoring/`).
- **Audit:** every agent change to a skill is in a ledger with rollback (`:1423`). Automatic approvals by the reviewing model are logged (`approval/gate.py:1241`).
- **Update path:** a failed update ends applied or rolled back; `hermes update --plan` shows what will happen; new in this window, git and Windows ZIP installs refuse before changing anything if the new version cannot read the saved sessions (#173412; desktop bundles not covered yet).
- **Storage care, new:** a 16 MB reserve keeps Hermes usable on a full disk (#163253); a broken search index is rebuilt in the background (#172704); a blank read can no longer overwrite a full `config.yaml` (#166443).
- **Support:** the Desktop "Debug share" button now sends a redacted report and full logs to Nous privately instead of a public paste site (#168050).
- **Weak or missing:**
  - Token and cost totals are hidden by default because they can be "10x-100x under the provider bill" (`:978-983`).
  - `hermes update` can wait up to 31 minutes for an idle gateway (#177390, open); the Windows update deadlock from the first day of 1.0 is open (#166273).
  - #127647 (Desktop idle burn) open, 48 comments. Not re-measured.
  - An update can leave a false "unfinished" notice after success (#177400, open).
- **Evidence:** config and docs at tag; notes; issues (not reproduced).

## 11. Install, setup and cross-platform

- **Endpoints [12-27]:** `https://hermesagent.com/install.sh` and the old address both answer HTTP 200 as plain text. Docker Hub `stable`, `latest` and `v1.1.1` were pushed 2026-12-24 20:50 UTC. The Windows installer for v1.1.1 answers 200 (1.77 GB). Nothing was downloaded.
- **Ways to install:** one-line script for Linux, macOS and WSL2; PowerShell one-liner for Windows; Desktop as a signed macOS `.dmg`, Windows `.msixbundle` (x64, ARM64, universal) or Microsoft Store app, and Linux AppImage (x64, ARM64); Docker; Nix; Termux. Mobile apps on both stores connect to a gateway.
- **Setup:** short first run with a free model that needs no account; in-app sign-in for providers; import from other agents (`user-guide/import-from-other-agents.md`); in-place move from a source install to the packaged app (#167064).
- **Channels:** Stable, Canary and "every commit", switchable from the updates page.
- **Limits:** the macOS Desktop bundle needs Apple Silicon and macOS 13 or later; the Windows Desktop bundle needs Windows 11 22H2 or later (`getting-started/installation.md:70-71`). The command-line install covers Windows 10 (`getting-started/platform-support.md:20`). Python 3.11 to 3.14 (`pyproject.toml:15`).
- **New since 2026-12-08:** Desktop installers with every stable since v1.0.2, listed in the notes; local-model engines no longer bundled; Node 26.15.1 for a critical memory bug (not yet on Alpine x64 or Termux); Windows Store build can use git, ssh and file search.
- **Weak or missing (open P1s):**
  - The macOS Desktop updater fails silently: two reports, #169598 and #172529 ("happens on every release"; the workaround is downloading the DMG again).
  - Linux AppImage updates leave the gateway in a restart loop when `/home` is a symlink, as on Bazzite and Silverblue; seen going to 1.1.0 and again to 1.1.1 (#176104).
  - The gateway crash-loops on older x86-64 processors without AVX since v1.1.0 (#176141).
  - After a Windows Store update Desktop can attach to an old gateway whose files are gone (#168592).
  - Also open: first-time setup saves a 150-turn cap that overrides the unlimited default (#177414, P2); Windows Desktop freeze (#161636).
  - Downloads are large: 1.77 GB for Windows x64.
- **Evidence:** `curl -sI`; Docker Hub API; docs at tag; notes; issues (not reproduced).

## 12. Engineering quality and reliability [12-27]

**Outcomes for users, 2026-12-08 to 2026-12-27:**

- **Cadence:** 10 stable releases in the 16 days after v1.0.0 (2026-12-08 to 12-24), 10,586 commits. Four were small follow-ups:
  - v1.0.1 (12-11) fixed the High-severity dashboard flaw that v1.0.0 shipped with.
  - v1.0.2, seven hours later, shipped "the desktop builds v1.0.1 left out".
  - v1.0.6 (12-16), ten hours after v1.0.5, fixed push notifications on Hermes Cloud.
  - v1.1.1 (12-24), a day after v1.1.0, fixed mobile sign-in that v1.1.0 broke.
- **Release gate:** **6 of the 10** (v1.0.2, v1.0.3, v1.0.4, v1.0.6, v1.0.8, v1.1.0) carry a "Published with waived test" note. Their release runs in `stable-release.yml` ended in failure. v1.0.1, v1.0.5, v1.0.7 and v1.1.1 came from green runs. The waived tests are mostly Desktop end-to-end tests; v1.1.0 also waived an upgrade test. v1.0.2's waivers have written reasons by a maintainer. The others are "auto-waived" by a tool: a person must accept them at publish time (`scripts/releases/waiver.py:5-12`). No release was pulled.
- **Canary builds:** of 33 canary runs since v1.0.0, 28 ended in failure, 4 passed, 1 was cancelled. Most still published a pre-release.
- **CI on `main`** (`ci.yaml`, push runs; share of decided runs that passed): 12-08 to 12-15 90% (628 / 68, 683 cancelled); 12-16 to 12-23 92% (540 / 48, 496 cancelled); 12-24 to 12-27 97% (177 / 6, 123 cancelled). In the newest 30 decided runs, 25 passed and 5 failed.
- **Bug backlog:** open `type/bug` rose from 12,106 to **13,712** (+1,606, +13% in 19 days). 2,428 were opened and 802 closed, about 3 opened for each closed. In the week before the last review the ratio was about 1.1.
- **Open P1s:** 8 to **23**. The four older ones named in the last report were fixed. 27 P1s were filed since 12-08; 14 of those are closed. Open ones include lost sessions after a compaction failure (#176344), hidden changes destroyed by "Revert all" (#174809), three update failures (#176104, #172529, #169598) and the worm report (#171143).
- **After v1.1.1:** 382 issues in the first 70 hours, 244 labelled bug, 229 of those still open. Not all concern v1.1.1. 11 issue titles since 12-08 contain "regression"; 8 are open, among them "Significant performance and usability regression with the new interface" (#173058).
- **Review practice:** `main` is a protected branch. Of 25 recently merged PRs sampled on 12-27, 22 were merged by their own author and 3 by the lead maintainer for outside contributors; 20 had at least one approval on record; 5 had none (four with comments only, one with no review). Large or sensitive changes also went in without a recorded approval: #173060 (the plugin SDK, 205 files) and #172380 (the `browser_exec` gate). Automated review comments (greptile) are common.
- **Test effort:** 9,883 Python test files, about 71,600 test functions, 2.16M of 3.56M Python lines are tests; 62 workflows, including OS-specific install and update tests, CodeQL and a dependency scanner. PR texts usually state what was tested and what was not.
- **Maturity:** very active, heavily tested and quick to patch. In this window the project also shipped regressions to stable twice (missing installers, broken mobile sign-in), and the backlog grew faster than before.
- **Evidence:** GitHub search, Actions, reviews and compare APIs [12-27 18:48 to 18:56 UTC]; release notes; counts at tag.

## 13. Docs, community and ecosystem [12-27]

- **Popularity:** 276,645 stars (+7,370 in 19 days, about 390 a day), 63,569 forks, about 7,900 or more contributors.
- **Docs:** 464 English pages, a Simplified Chinese tree (`apps/docs/content/zh-Hans`), a new site at `hermesagent.com/docs`. READMEs in four languages. Detailed pages on security, approvals, cron, computer use, machines and the plugin SDK. The security page documents limits openly, for example that local turns skip the whole-script prompt (`user-guide/security.md:396`).
- **Release notes:** v1.1.0 has a full curated note (104 KB) with highlights, changed defaults, "you may need to act", fixes and credits. The eight 1.0.x patches carry short notes that list some items as "undocumented here on purpose" and point to v1.1.0. One effect: plugin self-updating reached stable in v1.0.4 (its note names it in one clause), and "Execution on this computer" was on by default in v1.0.4 to v1.0.7, which no patch note says plainly.
- **Ecosystem:** 3,334 catalog plugins, 23 verified vendor entries (NVIDIA BioNeMo, Skills and TAO Toolkit are new), official and Labs plugin repositories, mobile apps, Hermes Cloud, hosted connectors, Discord.
- **License:** MIT with an added notice about Google OAuth credentials for forks; GitHub's detector shows `NOASSERTION`.
- **Weak or missing:** README still claims "LLM summarization" for session search (`README.md:35`). GitHub Discussions are switched off. 22,877 open issues and 36,518 open PRs: most outside contributions wait. `pyproject.toml:7` says version `1.0.6` at the v1.1.1 tag; whether users ever see that number was not checked.
- **Evidence:** GitHub API; counts at tag; `curl -sI`; release notes.

## 14. Self-improvement loop

Checked in code at v1.1.1. The mechanism and defaults are the same as at v1.0.0. It is a model reviewing conversations and editing notes and skills. It does not train a model.

- **Skill review:** after a reply is delivered, Hermes may start a background copy of the agent that reads the conversation and creates or edits skills. It runs every 10 tool steps by code default (`agent/agent_init.py:1194`; the example config says 15). The instruction is "Review the conversation above and update the skill library. Be ACTIVE" (`agent/background_review.py:536`). It has a restricted set of tools.
- **Memory review:** the same mechanism every 10 user turns (`:1259`).
- **When it is skipped:** cron jobs, managed workers and subagents (`agent/turn_finalizer.py:648-661`; `agent/review_signals.py:58`; `agent/managed_worker.py:580`).
- **Cost:** the code comments still say about 30,000 tokens per review (`agent/turn_finalizer.py:649`). By default the main model does it with a warm cache; a cheaper model can be set (`:779-789`). With the managed local runtime it waits for an idle GPU.
- **Curator:** once a week after 2 idle hours it marks skills unused for 14 days as stale and archives them after 30. It never deletes on its own, and hub-installed skills are not touched (`:1430-1452`). Merging overlapping skills with a model is off by default (`:1442`).
- **Controls:** a ledger of every skill change with undo of a single change (`:1423`; `user-guide/features/curator.md:126`); snapshots before consolidation; optional approval queue for skills and memory (`:1418`, `:1255`); `/refine` on demand; a switch to turn automatic reviews off (`:789`).
- **New since 2026-12-08:** a plugin hook that can skip skill edits in a review (`pre_background_review`, in the diff of `agent/background_review.py`); an interrupted turn's review now runs after the next finished turn (`agent/review_signals.py:11-12`). Nothing else.
- **Weak or missing:**
  - **No test that a new or changed skill helps.** Searches of the curator, review and skill-manager code for an evaluation gate, holdout or benchmark found nothing. The repo's `evals/` folder holds developer probes, not a check on learned skills.
  - Agent-written skills are not scanned (`:1409`).
  - Two people approving queued skill edits at once can duplicate content (#173265, open).
- **Evidence:** code and config at v1.1.1; `git diff v1.0.0 v1.1.1` on the review and curator files.

---

## Stars and users

- 276,645 stars and 63,569 forks [12-27]. The pace rose from about 245 to about 390 stars a day.
- Usage signals: 3,674 issues and 7,881 PRs in 19 days; apps on the App Store, Google Play and the Microsoft Store; Docker and Hermes Cloud. No install or active-user counts are published. Telemetry is off unless the user opts in.
- The community is very large, and it files far more issues and PRs than the project closes or merges.

## Honest summary

**Strongest**

1. **Breadth in the stable release.** 21 core channels plus catalog ones, six core terminal backends, live voice on four engines, computer use on three systems, cron with an Inbox, durable subagents, saved SSH machines, native apps on five platforms.
2. **Extension ecosystem.** 3,334 pinned catalog entries with disclosures, a beta SDK with offline tests, a full MCP client, a skill revocation list.
3. **A working learning loop with undo.** Background skill and memory review, curator, ledger, optional approval. Code-verified and on by default.
4. **Quick repair.** The P1 browser approval bypass, a High CVE and four older P1s were all fixed in stable within the window; about 168 security PRs were merged.

**Weakest**

1. **Safety still rests on heuristics by default.** Host execution, a model judging flagged commands, in-process plugins that now update themselves, unscanned agent-written skills. The project says so itself. A P1 worm path (#171143) and a published approval-gate CVE are open in v1.1.1, and the stronger reviewer rules are on `main` only.
2. **Release quality under speed.** Ten stables in 16 days, six over failed release runs; v1.0.1 left out the desktop installers and v1.1.0 broke mobile sign-in; three open P1s are about updates failing.
3. **Backlog.** 13,712 open bugs (+13%), 23 open P1s (was 8), about three bugs opened for each closed.
4. **Spend control.** Goals run up to 250 turns, subagents have no step cap, suggestions cost an extra request each, and no money limit is on by default.

## Unique strengths (candidates)

Compared with the 2026-12-08 OpenClaw and Tenant reports in `../prev/`. Those are 19 days old and the rivals may have changed. Candidates only.

1. **Browser sign-in from a password manager without the model seeing the password** (`tools/browser_vault_tool.py:1-14`). Tenant's report lists 1Password tools, not a model-blind browser fill; OpenClaw's does not mention 1Password. **Option.** In v1.1.1.
2. **Prices and spend limits per MCP tool** (`tools/mcp/policy.py:310-376`). Not described in either rival report. **Option per server.** In v1.1.1.
3. **A skill revocation list that reaches installed copies** (`tools/skill_revocation.py:1-11`; 350 entries). Not described in either rival report. **Default.** In v1.1.1.
4. **A pinned plugin catalog with data-flow disclosures and official, verified and community tiers** (`plugin-catalog/`). OpenClaw has ClawHub, a different model. **Default.** In v1.1.1.
5. **Managed local llama.cpp runtime with background reviews that wait for an idle GPU** (`:2637`; `agent/review_idle_queue.py`). OpenClaw's report mentions llama.cpp discovery; Tenant's lists a llama.cpp preset. **Option.** In v1.1.1.
6. **Unattended turns refuse merges, releases and default-branch pushes** (`approval/detection/remote_vcs.py`). Not described in either rival report. **Default.** In v1.1.1.
7. **Directed video generation with reference people, storyboards and editing** (v1.1.0 notes). Not described in detail in either rival report. **Option, paid.** In v1.1.1.

## What I could not verify

- Anything that needs running Hermes: speeds, prompt size, review cost, voice delays, idle CPU, approval behaviour, the update path.
- The test results in PR #177317 and in the release notes. They are the project's own numbers.
- That CVE-2026-156373 works against v1.1.1. OpenCVE lists "up to 1.0.8"; the fix PR is open and the rule is absent at the tag, but nothing was run.
- That the webhook route flaw CVE-2026-114463 (High, CVSS 7.5, published 2026-10-21) is fully closed at v1.1.1. OpenCVE's references name PR #115285 and v0.22.2, and the code now encodes routes as `webhook:v2:` tokens (`gateway/platforms/webhook.py:161-167`). The previous report did not list it by number.
- Whether `#159263` was fixed at v1.0.0.
- Which patch release first carried each change, except where stated.
- Whether the rise in open `type/security` and `P1` issues means more defects or more labelling.
- Review depth of community catalog plugins.
- Third-party coverage of 1.1: no web search was made for this report.
- Contributor count is a page count, not an exact figure.

## Sources

- Repo: https://github.com/NousResearch/hermes-agent at `v1.1.1` (`4f198968`), `v1.0.0` (`2e0157dd`), `main` (`cbbae501`). Files: `SECURITY.md`, `LICENSE`, `README.md`, `pyproject.toml`, `hermes_cli/config_defaults.py`, `hermes_cli/machines_cmd.py`, `hermes_cli/plugins_cadence.py`, `hermes_cli/data/revoked-skills.json`, `approval/` (`gate.py`, `smart.py`, `tool_policy.py`, `detection/`), `tools/` (`browser_use_cli.py`, `browser_vault_tool.py`, `computer_use/`, `skills_guard.py`, `skill_revocation.py`, `session_search_tool.py`, `toolsets.py`, `mcp/policy.py`, `user_device/`), `terminal_backends/`, `gateway/`, `agent/`, `hermes_sdk/`, `plugin-catalog/`, `pm/lock.json`, `scripts/releases/waiver.py`, `apps/shared/src/user-device.ts`, `apps/desktop/electron/user-device/`, `apps/docs/content/en/`.
- Releases v1.0.1 to v1.1.1: `gh release view <tag>`, read 2026-12-27.
- GitHub API, 2026-12-27 18:48 to 18:56 UTC: repository, releases, compare, search, Actions (`ci.yaml`, `stable-release.yml`, run 51416793273), contributors, `security-advisories`, contents at v1.0.4, v1.0.7 and v1.0.8, reviews of 30 pull requests. PRs read: #172380, #177317, #176099, #165396; states of #159303, #168836, #168856, #161010, #175946.
- Issues read or checked: all numbers cited in the text.
- CVE data: https://app.opencve.io/cve/?vendor=nousresearch&product=hermes-agent (total 50) and the pages for CVE-2026-156373, CVE-2026-156522 and CVE-2026-114463, read 2026-12-27.
- Docker Hub tags API and `curl -sI` on the install, release and asset addresses, 2026-12-27.
- Prompt size (third party, October): the DreamHost figure is carried from the 2026-12-08 report and was not re-fetched.
- Rival baselines: `../prev/dossier-openclaw.md`, `../prev/dossier-tenant.md`.
