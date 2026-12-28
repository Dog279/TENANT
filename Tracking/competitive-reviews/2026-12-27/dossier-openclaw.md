# OpenClaw capability dossier (as of 2026-12-27)

Researcher stance: neutral. Primary evidence is a read-only shallow clone of `openclaw/openclaw` whose working tree is the stable tag **`v2026.12.21`** (commit `65b513ad4`, GitHub release published 2026-12-25 23:17 UTC, marked "Latest"). The clone also holds the previously scored stable `v2026.12.5` (`7dea2a3e6`) and `origin/main` (`8e9ae0b6d`, 2026-12-27). Everything else comes from the GitHub API and the npm registry (read calls, 2026-12-27, 18:48 to 18:55 UTC). Repo paths are relative to the clone root. **Every `path:line` below was read at `v2026.12.21`** unless another ref is named. `CHANGELOG/` is shortened: "`2026.12.6.md:5499`" means `CHANGELOG/2026.12.6.md`, line 5499. Nothing in the clone was run, built or installed. No capability was exercised; "exists" means code or docs at the tag say so.

**Caveat on "what users get": npm moved during this review.** On 2026-12-27 13:53 UTC npm published `2026.12.22`, and npm `latest` now points at it. The git tag `v2026.12.22` exists (`4c846a088`), 292 commits ahead of 12.21, but there was no GitHub release for it at 18:48 UTC. GitHub "Latest" is still 12.21. This report describes **12.21**, the agreed subject. Its 12.22 changelog lists fixes and small changes only; items that matter are marked "12.22". (Sources: `registry.npmjs.org/openclaw` time map and dist-tags; `git/matching-refs/tags/v2026.12.22`; compare API.)

**Caveat on "main vs stable": the gap is small this time.** `main` is 2,137 commits ahead of and 657 behind `v2026.12.21` (compare API). On 2026-12-08 it was 7,128 ahead of the then stable. A feature-sized stable shipped about every three days in this period.

**Caveat on "maturity":** the project's self-rated scorecard (`qa/maturity-scores.yaml`, rendered at `docs/maturity/scorecard.md`) has **not been re-scored**. The file is byte-identical at both stable tags (same git blob `2f2a9b114`), all 50 surfaces say `completed_at: 2026-09-19`, and the last commit to it is 2026-10-08. The numbers are 14 weeks old. The page itself lists coverage as "Unscored" (`docs/maturity/scorecard.md`, "At a glance"). I quote them as "self-rated" and add a short description of my own; that is a description, not a score.

## Snapshot facts (dated)

GitHub figures read 2026-12-27 about 18:48 UTC unless marked.

| Fact | Now | 2026-12-08 | Source |
|---|---|---|---|
| Latest stable | **v2026.12.21** on GitHub (2026-12-25); npm `latest` = 2026.12.22 since today | v2026.12.5 | `gh release list`; npm dist-tags |
| Releases since v2026.12.5 | **34 on GitHub in 19 days: 16 stable** (12.6 to 12.21), **2 extended-stable** (11.33, 11.34), **16 betas**. Also on npm only: 12.22, 11.35, 12.24-beta.2 | 10 in 7 days | `gh release list --json`, npm time map |
| Feature-sized stables | **Six:** 12.6 (12-09; 3,422 PRs), 12.9 (12-11; 1,745 PRs), 12.12 (12-15; 1,278 PRs), 12.15 (12-18; 2,925 PRs), 12.18 (12-22; 3,088 commits over 12.17), 12.21 (12-25; 3,361 commits over 12.20). The other ten are patches of 9 to 239 PRs where a scale is stated | one (12.1) | "Release scale" lines in `CHANGELOG/2026.12.{6..17}.md`; compare API for 12.18 and 12.21, which state no scale |
| Commits between the two stable tags | `v2026.12.21` is **16,535 ahead of and 1,938 behind** `v2026.12.5` (release branches, so "diverged"); 54,255 files changed, +2.88M / -1.72M lines | n/a | compare API; `git diff --shortstat` |
| Extended-stable ("our current equivalent to LTS") | **v2026.11.34** on GitHub (2026-12-21); npm `extended-stable` = 2026.11.35. The line moved from October to November code | v2026.10.35 | release notes of v2026.11.34; npm |
| Beta | v2026.12.24-beta.1 on GitHub; npm `beta` = 2026.12.24-beta.2 | v2026.12.6-beta.3 | same |
| Stars / forks | 396,925 / 83,311 | 395,863 / 83,121 | `gh api repos/openclaw/openclaw` |
| npm downloads | 1,202,405 in the week 2026-12-20 to 12-26 (includes CI and mirrors) | not checked | `api.npmjs.org/downloads/point/last-week/openclaw` |
| Open issues / open PRs | **6,589 / 3,721** | 5,806 / 4,254 | search API |
| Flow since 2026-12-08 (19 days) | Issues 4,957 opened, 4,025 closed. PRs 13,959 opened, 11,262 merged, 3,096 closed unmerged | (7 days) 2,025 / 1,658; 4,542 / 3,637 / 721 | search API |
| Contributors | ~4,025 (anon-inclusive, last page of the paginated API) | ~3,897 | `contributors?anon=1&per_page=1` |
| Size at the tag | 70,376 tracked files; 30,055 non-test TS/TSX files in `src/ extensions/ packages/ ui/`; 24,485 test files | 67,247; 28,766; 23,316 (same script on `v2026.12.5`) | `git ls-tree -r` at each ref |
| Bundled plugin manifests | **187** (189 extension directories). Added: `llmman`, `stencil`. Removed: `openclaw-id-access` | 186 / 188 | `git ls-tree`, diffed |
| Channels | **33** in the generated catalog; 28 manifests declare a channel (one is a QA channel) | 33 / 28 | `docs/channels/index.md`; manifest scan |
| Model providers | **78 manifests** declare a provider (99 provider ids) | 76 / 96 | manifest scan at both tags |
| Bundled skills | 52 | 52 | `git ls-tree` |
| Schema versions (state / agent) | **42 / 48** at 12.21; `main` 43 / 50 | 41 / 43 | `package.json:20-22` at each ref |
| Database | SQLite default; PostgreSQL 16 to 19 supported for five store families | 16 to 18 | `docs/gateway/postgresql.md:15-20` |
| Workflows | 133 | 132 | `.github/workflows` |
| Advisories on the repo | **723, none new** (14 critical, 250 high, 390 medium, 69 low; 39 with a CVE id). Newest still GHSA-pw3x-g8v8-fvj2 (2026-11-19) | 723 | `gh api repos/openclaw/openclaw/security-advisories --paginate` |
| Advisories in GitHub's global database | **776** npm `openclaw` entries (26 critical, 277 high, 397 medium, 76 low). **Seven were published on 2026-12-22** (5 high, 2 medium, all with CVE ids); all concern old versions, fixed in 2026.5.28, 2026.7.1 or 2026.8.1 | 762 (newest 2026-10-21) | `gh api advisories -f ecosystem=npm -f affects=openclaw --paginate` |
| Governance, licence | OpenClaw Foundation (`package.json:32`), MIT | same | `package.json`; GitHub API |
| Side repos | ClawHub 9,605 stars; Windows Hub 2,260 stars, latest v2026.12.16 (2026-12-23) | 9,577; 2,236 | GitHub API |

## Defaults (out of the box, read at `v2026.12.21`)

| Area | What happens with no configuration | Evidence | vs 2026-12-08 |
|---|---|---|---|
| Host command execution | Runs on the host with **no prompt**: `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"`. "An unconfigured node uses the same `full` / `off` baseline as the Gateway" | `src/infra/exec-approvals-config.ts:103-104`; `docs/tools/exec-approvals.md:29-30` | Same |
| Commands refused even in full mode | `exec` rejects commands it cannot inspect reliably (raw control characters in ambiguous text, over 131,072 characters, more than two shell wrappers deep) "in every security mode, including `full`" | `docs/tools/exec.md:177-183`; `2026.12.12.md:4358` | **New (tighter)**, stable from 12.12 |
| Sandbox | **Off**: `mode: agentSandbox?.mode ?? globalSandbox?.mode ?? "off"`; "Sandboxing is off by default" | `src/agents/sandbox/config.ts:247`; `docs/gateway/sandboxing.md:9` | Same |
| File writes outside the workspace | Allowed for host `apply_patch`: `tools.exec.applyPatch.workspaceOnly` "defaults to `false` for host execution" | `docs/tools/apply-patch.md:49`; `docs/gateway/permission-modes.md:54` | Same |
| Network binding | **Loopback** (`const mode = bind ?? "loopback"`). In a container the default becomes `auto`, which docs call "an exposed bind (pair that with auth)". From 12.20 the Gateway "refuses to save a LAN binding with authentication off" | `src/gateway/net.ts:230`, `:259`; `docs/gateway/security/index.md:9`; `2026.12.20.md:26` | Same default, one guard added |
| Unknown senders | "Most chat channels answer an unknown DM sender with a pairing code"; group access is allowlisted. Approving a pairing now grants **DM access only**; `--owner` must be added to make the sender the owner | `docs/gateway/security/index.md:9`; `2026.12.11.md:455` | **Tighter** (12.11) |
| Agent changing its own configuration | Under *inferred* Full Access (which the exec defaults above can produce), "ordinary permitted changes" apply automatically. It "does not supply explicit source or capability consent", so non-ClawHub plugin sources and declared plugin capabilities need the user to have picked Full access for that session, or an approval | `docs/gateway/permission-modes.md:78-93` | **Partly tighter**: on 12-08 inferred and explicit Full Access had the same default |
| Outbound calls nobody asked for | Daily update check **on** (`checkOnStart: true`); update-outcome reports **on**; feature statistics off; Gateway auto-update off; packaged headless nodes auto-update **on** | `docs/gateway/config-runtime.md:200-211`; `docs/gateway/telemetry.md:11-22`, `:309`; `docs/install/updating/automatic-updates.md:16` | Same |
| Memory files after reading web content | `MEMORY.md` and `USER.md` load at session start **whatever wrote them**. The automatic quarantine of files written after the agent read network content **was removed** | `docs/concepts/memory-provenance.md:188-199`; `docs/concepts/memory-architecture.md:40-44`; PR #225963 | **Moved (looser, and more usable)**, first in 12.21 |
| Background model use | **Self-learning `auto`**; **idle summaries on** (chats whose last request had 150,000+ tokens); **prompt-cache keep-warm on** (prompts of 50,000+ tokens); **automation reviews** at most one per agent per day; Active Memory cross-conversation recall "on for personal installs"; Swarm available. **Proactive check created disabled.** **Dreaming no longer exists** | `extensions/skill-workshop/src/config.ts:26`; `docs/concepts/compaction.md:20-24`; `docs/reference/prompt-caching.md:53-79`; `docs/automation/cron-jobs/managing-jobs.md:197-211`; `docs/concepts/active-memory/enabling.md:30-32`; `docs/tools/swarm.md:14`; `docs/gateway/heartbeat.md` ("First setup"); `docs/concepts/memory.md:356-358` | **Moved:** Dreaming gone; idle summaries and automation reviews new |
| Tool surface | Tool Search on when unset; Code Mode `auto` (only for models marked as preferred performers); tool-loop detection on; Deep Research plugin on | `docs/tools/tool-search.md:14-15`; `docs/tools/code-mode.md:19-26`; `docs/tools/loop-detection.md:12`; `docs/tools/deep-research.md:12-13` | Same |
| Agent Templates | On by default; plugin installs through a Template need `--accept-capabilities`, trust warnings need `--acknowledge-clawhub-risk` | `docs/cli/templates.md:25-29`, `:54-56` | Same |
| Plugins | 95 of 187 bundled manifests are `enabledByDefault`. Native plugins "run **in-process** with the Gateway. They are not sandboxed" | manifest scan; `docs/plugins/architecture.md:295`; `SECURITY.md:280` | Same |
| Learned skills | Change **without review** (`auto`), previous version saved, undo afterwards; channel notices off | `extensions/skill-workshop/src/config.ts:26-27`; `docs/tools/self-learning.md:12-30` | Same |
| Access removed or lowered | Removing a member or lowering a person's role **stops their running work** (replies, child agents, commands, running automations). Editing the config or a role definition does not stop running work; it applies from the next message or run | `docs/concepts/multi-user.md:205-251`; `2026.12.6.md:5499` | **Tighter**, stable from 12.6 |
| Audit ledger | **On** (`enabled` default `true`), metadata only | `docs/gateway/config-observability.md:29-42` | Same |
| Kill switches (launch environment only, unset by default) | `OPENCLAW_DISABLE_GATEWAY_LOCAL_TERMINALS`, `OPENCLAW_DISABLE_CRON_HOST_EXECUTION`, and new **`OPENCLAW_DISABLE_NODES`**; Portals can also be turned off on their own | `docs/web/control-ui/panels.md:106`; `docs/automation/cron-jobs/managing-jobs.md:253`; `docs/nodes/index.md:26-31`; `2026.12.21.md` ("Turn off Portals or paired nodes independently") | One added |

**Did the core safety defaults move?** Host exec without a prompt, sandbox off, loopback binding, plugins in-process, self-learning `auto` and telemetry: **no**. This is the fifth review in a row with unchanged exec and sandbox defaults. Around that core several things got tighter (uninspectable commands refused, pairing no longer grants ownership, role changes stop running work, capability consent split from inferred Full Access). One got looser: automatic memory quarantine was withdrawn.

---

## What changed since 2026-12-08

| # | Section | Change | Evidence | Where |
|---|---|---|---|---|
| 1 | Channels | No new channel (33). Many delivery and restart fixes; queued messages survive restarts; live camera video in calls on iOS and Android | `2026.12.19.md:7`; `2026.12.20.md:6-8`; `2026.12.21.md` Highlights | Stable |
| 2 | Tool execution | Approvals bound to the program that really runs; uninspectable commands refused; host memory budget and I/O isolation on Linux documented; foreground commands on saved **SSH machines** | `2026.12.21.md:5`; `2026.12.12.md:4358`; `docs/tools/exec.md:25-45`; `docs/nodes/node-exec.md:59-100` | Stable |
| 3 | Browser and computer | Agent can ask the user to sign in on its tab; passwords and one-time codes masked in snapshot text; desktop viewable from a phone | `2026.12.21.md` Changes; `2026.12.16.md:735`; `docs/nodes/computer-use.md:22-31` | Stable |
| 4 | Memory | **Dreaming removed. Automatic memory quarantine removed**, which ends the #205456 defect class. Knowledge gained mail, Notion and Granola learning, weekly consolidation, bulk import | `docs/concepts/memory.md:356-371`; `docs/concepts/memory-provenance.md:188-199`; `2026.12.6.md:2532`; `2026.12.12.md:2270` | Stable (12.21 for the removals) |
| 5 | Extensibility | llama.cpp and Llama providers bundled; `skills lint`; MCP sign-in from chat; about 40 SDK compatibility entries expire 2026-12-31 | `2026.12.6.md:4157`, `:2773`, `:5092-5098`; `2026.12.21.md:124-168` | Stable |
| 6 | Autonomy | **Automation reviews** offer a script or better instructions; choose session or place of a run; pause a chat's automations together | `docs/automation/cron-jobs/managing-jobs.md:197-215`; `2026.12.6.md:4618`; `2026.12.21.md` Highlights | Stable |
| 7 | Multi-agent and machines | **Systems page** with live load, memory, disk and charts per machine; SSH machines; coordinator agents may start workers for the owner; sandbox-required sessions refused on paired devices. Still no fleet rollout or policy | `docs/web/control-ui/sessions-and-sidebar.md:216-243`; `docs/nodes/node-exec.md:59-100`; `2026.12.15.md:4850`; `2026.12.17.md:856` | Stable |
| 8 | Models | Claude Opus and Sonnet 5.6, GPT-6.3 Astra with Persistent reasoning, Mistral 5 Flash and Nano, Kimi K3.2 Flash; download local models from Settings | `2026.12.18.md:15`; `2026.12.10.md`; `2026.12.16.md:373`; `2026.12.15.md:299` | Stable |
| 9 | Security | No new repo advisory; seven older flaws entered the global database on 12-22. A long list of permission fixes without advisories | see §9 | Stable |
| 10 | Operations | Six feature stables of updater work. **15 of 16 stables still fix update, upgrade or start failures** | see §10 | Stable |
| 11 | Install | llama.cpp bundled, `setup --explain-error`, rewritten Windows page; Windows 11 26H2 start failure reported | `2026.12.6.md` "Guided setup"; `docs/platforms/windows.md`; issue #233754 | Stable |
| 12 | Quality | Open issues +13.5%, open PRs -12.5% in 19 days. State-database corruption reports continue | search API; #207162, #222470 | n/a |
| 13 | Docs | 1,389 files (1,506 before): pages merged, node and platform docs rewritten shorter | `git ls-tree` at both tags | Stable |
| 14 | Self-improvement | Read-only chats can no longer change skills; review guidance reworked; automation reviews add a second loop | `2026.12.13.md:218`; `docs/tools/self-learning.md` (diff) | Stable |

---

## Follow-ups from 2026-12-08

| Item (2026-12-08) | Status now | Evidence |
|---|---|---|
| **Memory files hidden as "untrusted" (#205456, #210881)** | **Resolved in stable by removing the mechanism.** 12.6 first shipped an edit-to-restore fix. PR #225963 (merged 2026-12-17) then retired automatic quarantine. `docs/concepts/memory-provenance.md` at `v2026.12.20` still has the quarantine section; at 12.21 it says "Eligible files now return to session context automatically". Both issues are still marked open. The cost: a protection against web content planting lasting memory is gone (see §4, §9) | `2026.12.6.md:2670`; PR #225963; `src/memory/memory-artifact-provenance-deprecated.ts:40-46` ("memory files are not quarantined") |
| **Updater defects** (5 of 5 December stables) | **Continues.** 15 of the 16 stables since then fix a blocked, failed or misreported update, upgrade or start (all but 12.10, a 9-PR model fix). Design thread #204775 is open, 111 comments, last updated 2026-12-05 | §10 |
| **Backlog rising** | **Issues still rising, PRs now falling.** Issues 5,806 to 6,589 (+783, +13.5% in 19 days). PRs 4,254 to 3,721 (-533) | search API |
| Revocation only at run start (12.1) | **Reversed in stable** for people whose access is removed or lowered (12.6; extended in 12.20 and 12.21). An automation run already started keeps its admitted permissions after a *device* is revoked or a channel owner removed | `2026.12.6.md:5499`, `:5511`; `2026.12.20.md:25`; `2026.12.21.md:47` |
| SQLite WAL replaced under a live Gateway (#207162) | **Closed 2026-12-25 as fixed, but new reports exist.** A user reported the lock lost again on 12.20 (comment, 2026-12-27; their install has local timeout edits). #222470 (open) has two same-day-after-update corruption reports on 12.16. #232689 (open) says extended-stable 11.34 never got the fix. A separate Docker Desktop for Mac corruption (#229992, on 12.17) is closed as fixed | issue bodies and comments |
| Heartbeat migration conflict (#200224) | Open, 21 comments. 12.8 and 12.9 fixed updates failing on retired heartbeat settings | `2026.12.8.md:59`; `2026.12.9.md:552` |
| Prompt caches breaking within a session (#202001, #198373) | Both open | issue API |
| Local Gemma automation loops (#213239, #213262) | Both open. 12.16 says agents are less likely to add unwanted conditions to reminders, "especially with llama.cpp" | `2026.12.16.md:708` |
| claude-cli run never closing (#202518); memory flush failing (#212774); Google AI Ultra sign-in (#210913) | Closed 2026-12-11, 12-10, 12-10 | issue API |
| Update reports #210520, #215977 / #211486, #212026, #213334 | First two closed; last three open | issue API |
| WhatsApp on 9.5 (#210701); Telegram voice auth store (#209745) | Both open | issue API |
| Node exec cannot run in the background | **Unchanged:** "Remote `host=node` execution is synchronous and never creates a `process` session" | `docs/tools/exec.md:11`, `:120` |
| No fleet management | **Unchanged.** `openclaw fleet` "has been removed". A `fleet-rollout` skill is listed as roadmap only ("not bundled skills or promises") | `docs/install/updating.md:500-502`; `docs/tools/custodian-skills.md` ("Roadmap catalog"); `ls custodian-skills` shows four others |
| ClawHub malware history | No campaign dated 2026-12-08 or later found (WebSearch 2026-12-27). Results are February to June 2026 | third-party search |
| Prewarm frequency and switch (was unverified) | **Answered.** One prewarm shortly before the provider cache expires, stops after 12 hours or at a cost budget; `agents.defaults.promptCacheKeepWarm: false` turns it off | `docs/reference/prompt-caching.md:53-79` |

---

## 1. Messaging channels / surfaces

- **What exists (stable 12.21):** the generated catalog lists 33 channels (`docs/channels/index.md`, "Supported channels"): A2A, Buzz, ClickClack, Discord, Feishu, Google Chat, iMessage, IRC, LINE, Matrix, Mattermost, Microsoft Teams, Nextcloud Talk, Nostr, QQ bot, Raft, Reef, Signal, Slack, SMS, Synology Chat, Telegram, Tlon, Twitch, WebChat, WhatsApp, X, Zalo, Zalo personal, and four external plugins (WeChat, WeCom, Yuanbao, Zalo ClawBot). Telegram, A2A, Reef and X are bundled and WebChat is in core. The rest are "official plugins" that install with one command or during onboarding.
- **Voice and meetings:** Voice Call (Plivo, Telnyx, Twilio) with outbound calls, multi-turn talk, full-duplex realtime voice and inbound allowlists (`docs/plugins/voice-call.md:11-17`). Meeting plugins: Google Meet, Teams, Zoom, Slack huddles, FaceTime (`extensions/`). All need setup and accounts.
- **Apps:** iOS, Android (Google Play plus a signed APK on selected releases, `docs/platforms/android.md:12`), macOS, Windows Hub, Linux Quick Chat, Apple Watch and Wear OS act as chat surfaces; most also act as device nodes. There is also a web Control UI and a terminal UI.
- **Behaviour:** threads, reactions, approvals and questions as chat cards, progress cards, steering a running reply, per-room tool rules, and notifications by chat app DM or browser push (`2026.12.6.md:2381-2387`).
- **New since 2026-12-08:**
  - Split replies stay pending if a channel confirms only some parts, and are not resent (`2026.12.11.md:127`). Queued messages survive a restart and reach recipients in order (`2026.12.19.md:7`).
  - One rejected Telegram attachment no longer blocks the rest (`2026.12.20.md:8`).
  - Slack shortcuts, buttons and modals now respect a channel's user list (`2026.12.8.md:358`). WhatsApp group members outside the allowlist can no longer approve commands by reaction (`2026.12.7.md:487`). Telegram and Feishu "no longer treat forwarded text as commands from the sender" (`2026.12.18.md`, Fixes).
  - Live camera video during voice conversations on iOS, Android and Gemini Duplex browser calls (`2026.12.21.md`, Highlights).
  - Beta only (12.24-beta.1): one-time link to connect a Telegram account to a new bot.
- **Weak or missing:** the long tail is self-rated Alpha. Sender and role checks are still being corrected channel by channel. Open: #232621 (A2A task loses its final answer, 15 comments), #231110 (Android stays disconnected for hours after a short Gateway restart, 14 comments), #210701, #209745. Self-rated Voice Call and watchOS are "Experimental" (41% quality).
- **Maturity:** self-rated Discord M4 Stable (quality 73, completeness 87); Telegram, Slack, WhatsApp, iMessage M3 Beta. My description: mature for the main five or six, functional for the long tail.
- **Evidence:** catalog and docs at the tag; changelogs; issue API.

## 2. Tool execution: shell, files, code, background processes

- **What exists (stable 12.21):**
  - `exec` with pseudo-terminal, `yieldMs`, `background` and `awaitResults`, plus the `process` tool (`docs/tools/exec.md:47-100`). Hosts: `auto`, `sandbox`, `gateway`, `node`.
  - **Durable background services** that survive a Gateway restart on Linux with systemd 250+ or macOS in a logged-in session. Elsewhere, including Windows, sandbox and nodes, they run as ordinary background processes "with no error" (`:71-74`).
  - After a restart, "the agent continues your request from saved results and reports unknown outcomes without replaying commands" (`:23`).
  - On Linux, a shared RAM and swap budget for Gateway-hosted commands with automatic cancellation, and an I/O ceiling that protects the Gateway database (`:25-45`). On by default.
  - `read`, `write`, `edit`, `apply_patch`; managed Git worktrees; a Git wrapper for shared clones.
  - **Code Mode:** the model writes a JavaScript program that calls the hidden tool catalog. Default executor is Node; `SECURITY.md:163` calls its module guards "programming constraints, not containment against hostile JavaScript". A QuickJS executor is the isolated option.
  - **Tool Search** defers schemas so large catalogs do not fill the prompt (`docs/tools/tool-search.md:11-18`).
  - Sandbox backends (off by default): Docker, Podman, SSH, OpenShell, Crabbox, and MXC on Windows. Cloud workers.
  - `deep_research` with quote-checked citations (on by default); `autoreview` (opt-in); tool-loop detection (on).
- **Approvals:** modes `deny`, `allowlist`, `ask`, `auto`, `full`. `auto` runs allowlist matches and sends eligible misses to a model reviewer; docs recommend it for coding agents (`docs/tools/permission-modes.md:20-23`, `:47`). It is not the default. Approved commands bind every resolved executable and re-check it before launch (`docs/tools/exec-approvals.md:61-63`).
- **New since 2026-12-08:**
  - 12.12: a gap "that could let a shell command run without required approval" closed; commands that cannot be inspected are refused in every mode (`2026.12.12.md:4358`). Approving a program no longer approves it through `npx` or `pnpm exec` (`:4378`).
  - 12.17: allowlists on macOS and Linux could approve the wrong executable when a filename held two backslashes (`2026.12.17.md:906`).
  - 12.20: assignments and arithmetic loops need approval instead of passing the allowlist (`2026.12.20.md:17`). 12.21: "Shell approvals stay tied to the program that runs" (`2026.12.21.md:5`).
  - Steering interrupts eligible waits, "but not for commands running on remote devices" (`2026.12.9.md`, introduction).
- **Weak or missing:** permissive defaults (no prompt, no sandbox). Node exec cannot run in the background and SSH machines support foreground commands only. Open bugs: #221824 (heredoc corrupts long UTF-8 lines on macOS), #223931 (`approvals set` accepts invalid JSON; a typo can wipe an allowlist or fall back to `full`), #222374 (command text said to be rewritten by secret redaction; the project's bot found the report unproven and asked for a retry on 12.11).
- **Maturity:** self-rated Beta (75 / 79). My description: very feature-dense, with active hardening of the approval parser.
- **Evidence:** code and docs at the tag; changelogs; issues.

## 3. Browser automation / computer use

- **What exists (stable 12.21):**
  - A **dedicated, agent-only Chrome, Brave, Edge or Chromium profile**, separate from the personal one (`docs/tools/browser.md:11-15`). Tabs, clicks, typing, drags, snapshots, screenshots, PDFs, downloads, questions over page text.
  - Attach to the user's signed-in Chrome through the `user` profile (Chrome DevTools MCP) or an extension relay; remote CDP and hosted browsers; a sandboxed browser; opt-in Lightpanda and Kitesurf engines (`docs/tools/browser/lightweight.md:12-22`).
  - **Browser handoff:** a panel where a person signs in or solves a CAPTCHA. "**Take control** pauses agent input" (`docs/tools/browser.md:44`). Works for browsers on the Gateway host, not for node-routed ones (`docs/tools/browser/profiles.md:213-214`).
  - An SSRF policy for browser targets (`docs/tools/browser/configuration.md`, "SSRF policy").
  - **Computer use:** one `computer` tool for the Gateway's desktop or a paired node's desktop. macOS uses Peekaboo by default or CUA; Windows and Linux use the optional, experimental `cua-computer` plugin (`docs/nodes/computer-use.md:11-16`). Accessibility trees, window targeting, batches of up to 64 steps, recording and replay with CUA.
  - Cloud sessions use their own desktop. Taking control pauses ordinary agent input (`:18-20`).
- **On by default?** Browser plugin: yes. Computer use on macOS: "Allow Computer Control" defaults on, but the user must grant Accessibility and Screen Recording. On Windows and Linux: off until the plugin is enabled (`:52-53`, `:136`). The plugin manifest says `enabledByDefault`, but the code registers no provider off macOS unless `enabled` is explicitly `true` (`extensions/cua-computer/index.ts:101-106`).
- **New since 2026-12-08 (stable):**
  - The agent can ask the user to sign in on the tab it is using; its tabs start muted (`2026.12.21.md`, Changes).
  - Detected passwords, one-time codes and payment details are masked in snapshot text; "Screenshot pixels and link destinations can still reveal them" (`2026.12.16.md:735`).
  - The Chrome relay can no longer open extension settings to widen which tabs it reaches (`2026.12.16.md:729`). Snapshots no longer return text from frames blocked by policy (`2026.12.6.md:5689`).
  - A task desktop can be shown on a phone, view-only until the user takes control (`docs/nodes/computer-use.md:22-31`).
  - Native dropdowns work in the remote panel on macOS (`2026.12.6.md:4883`); clearer crashed-tab errors (`:4863`).
- **Weak or missing:** no per-action prompt: the driver "runs in unrestricted mode with its own approvals bypassed" (`docs/nodes/computer-use.md:120`). Windows Hub "does not currently implement `computer.act`" (`:142`). The Windows and Linux provider controls only the primary display and lacks hold-key and held-modifier actions (`:161`). KDE Wayland refuses some foreground input (`:229`). Attaching to a real browser is a wide blast radius.
- **Maturity:** self-rated under "Browser automation, exec, and sandbox tools", Beta. My description: browser is mature; computer use is good on macOS and experimental on Windows and Linux.
- **Evidence:** docs at the tag; changelogs; not exercised.

## 4. Memory & personalization

- **What exists (stable 12.21):**
  - Plain Markdown in the agent workspace: `USER.md` (preferences), `MEMORY.md` (long-term facts), daily notes. "There is no hidden state" (`docs/concepts/memory.md:9-26`). `USER.md` and `MEMORY.md` load at session start within a size budget.
  - **Memory Core** (default): files plus one SQLite index with keyword and vector search. Alternatives: LanceDB, Honcho, Memory Wiki, PostgreSQL search.
  - **Active Memory:** a retrieval pass before private replies that can recall other private chats of the same agent. On for personal installs; any DM isolation turns it off (`docs/concepts/active-memory/enabling.md:30-40`). Groups are neither source nor destination.
  - **Standing intents** (things to raise when a trigger fires) and per-person `users/<id>/USER.md` on shared Gateways.
  - **Knowledge** (bundled, off until chosen as the memory provider): a linked vault of people, projects, decisions and claims. "Every saved claim and relationship keeps its supporting source excerpt", with Git checkpoints, history-preserving corrections, timelines and an explorer (`docs/plugins/knowledge.md:11-51`). Scribes learn from chats, meetings, Slack, mail and Notion.
  - **Import** of memory from Codex, Claude Code and Hermes, with preview, conflict marks and backup (`docs/concepts/memory.md:62-91`).
  - **Forgetting:** `openclaw memory forget` removes tracked entries derived from chosen sessions (`docs/concepts/memory-provenance.md:12`).
  - Indexed *session* content still carries an origin class (owner, agent, untrusted, system), "never defaulted to `owner`" (`docs/concepts/memory-architecture.md:73-91`).
  - Pre-compaction memory flush; compaction now writes a nine-section task checkpoint with exact quotes (`2026.12.9.md:1204`).
- **Two removals, both first in stable 12.21:**
  1. **Dreaming is gone.** This was the default-on background job that promoted daily notes into `MEMORY.md`. PR #222218 gives the reason: "In one active workspace, 2,974 candidate appearances over 30 nights produced no recorded promotion. That is one workspace, not a general estimate." User files stay. Nothing replaces it: "It does not install a replacement plugin" (`docs/concepts/memory.md:367`). Long-term memory now changes when the agent writes it in a turn or flush, or when the user asks (`:53`).
  2. **Automatic memory quarantine is gone.** Before, a memory file written after the agent read web content was kept out of automatic context. PR #225963: "The maintainer explicitly approved retiring automatic per-file quarantine … under the existing trusted-operator security model … The original finding is defense-in-depth." The docs now say "workspace files do not have an additional automatic quarantine gate" (`docs/concepts/memory-architecture.md:40-44`). This fixes a defect that hid users' own files. It also means text planted by a web page, if the agent saves it, loads in later sessions.
  - **Neither removal is described in the 12.21 changelog's Highlights, Changes or Fixes.** They appear only as bare PR numbers (`2026.12.21.md:383`, `:442`). The docs give the wrong boundary for Dreaming: they say it is removed "after stable `2026.12.15`", but `docs/concepts/dreaming.md` is still present at the 12.16 to 12.20 tags (contents API).
- **Other changes:** short-word and Chinese-term search fixes (`2026.12.19.md:10`); LanceDB no longer saves when the agent lacks permission (`2026.12.18.md`, Fixes); bulk import into Knowledge (`2026.12.18.md:5`); weekly Knowledge consolidation once an administrator connects (`2026.12.18.md`, Changes).
- **Weak or missing:** no automatic consolidation in the default provider any more. Several overlapping stores compete for one memory slot, and Knowledge "doesn't support automatic recall from past private chats" (`docs/plugins/knowledge.md:57-58`). #233131 (open) reports worse natural-language search ranking since 9.9.
- **Maturity:** self-rated Beta (75 / 76). My description: broad and inspectable. Simpler than on 12-08, with less automatic protection against memory poisoning.
- **Evidence:** docs and code at the tag; PR bodies; contents API at seven tags.

## 5. Extensibility: skills, plugins, MCP, registry

- **What exists (stable 12.21):** 52 bundled skills; 187 bundled plugin manifests, 95 enabled by default (mostly model providers). A plugin SDK with tools, hooks, channels, providers, custom UI and context engines. Lobster workflows. Plugin bundles in Claude and Cursor format.
- **MCP:** client for stdio and Streamable HTTP servers; OAuth sign-in from chat; MCP Apps; MCP events as automation triggers; MCP Relay (off by default); OpenClaw as an MCP server. `openclaw mcp` changes apply to a running Gateway. Small tool sets go straight to the agent with full schemas (`2026.12.6.md:5102`).
- **Coding agents:** Codex, Claude CLI, Gemini CLI, Antigravity, OpenCode, Muse and others through native harnesses or ACP. They can use permitted OpenClaw tools (`2026.12.15.md:4433-4441`).
- **ClawHub** registry for skills, plugins and Templates, with scan status shown. **Agent Templates** package instructions, files, skills, plugins, MCP servers and automations (`docs/cli/templates.md:12-16`). Adding one is one-way: there are "no Template status, update, remove, or export commands" (`:20-21`).
- **New since 2026-12-08 (stable):** llama.cpp and Llama providers ship in the box (`2026.12.6.md:4157`); `openclaw skills lint` and broken-link flags (`:2773`, `:2785`); per-tool permissions honoured by Codex, Copilot and remote workers (`2026.12.18.md`, Changes); trusted tool policies re-checked when a plugin changes a tool's input (`2026.12.14.md:363`); ClawHub install checks that it got the requested release (`2026.12.18.md`, Fixes).
- **Weak or missing:**
  - Plugins are not isolated and are "trusted code" (`SECURITY.md:280`). A malicious plugin the operator installed is out of scope (`SECURITY.md:157`).
  - All plugin APIs are labelled experimental (`docs/concepts/experimental-features.md:17`). The 12.21 changelog lists about 40 SDK compatibility entries that reach their removal date on **2026-12-31** and go in the first January stable (`2026.12.21.md:124-168`). OpenShell plugin versions 12.18 to 12.20 break on the 12.21 host (`2026.12.21.md`, Changes).
  - #232066 (closed): an update reported plain success although a plugin failed to load on the new release.
  - Beta only (12.24-beta.1): the agent shows an install card for review "instead of installing it on your behalf". So in 12.21 the agent may still install on the user's behalf within its permissions.
- **ClawHub malware:** history is 341 malicious skills (Koi, ClawHavoc) and later finds by Unit 42, February to June 2026. ClawHub has since added VirusTotal and its own scanning (third-party). No dated incident since 2026-12-08 found. Registry size not verified.
- **Maturity:** self-rated Plugins Beta (72 / 79), ClawHub Alpha (58 / 62). My description: one of the broadest plugin systems of its kind, with high API churn.
- **Evidence:** manifest scan; docs; changelogs; WebSearch.

## 6. Autonomy & scheduling

- **What exists (stable 12.21):**
  - **Automations** with schedule kinds `at`, `every`, `cron`, `on-exit` (when a watched command ends) and `stream` (lines from a long-lived command) (`docs/automation/cron-jobs/schedules.md:14-22`).
  - Triggers: webhooks, Gmail, IMAP with a sender-gated reader, MCP events, condition checks.
  - Payloads: agent turn, command or script. Script jobs use no model.
  - `activeHours`, `idleOnly`, skip-if-empty scratch, stagger, time zones, missed-run catch-up for recurring jobs (on by default, `cron.skipMissedJobs: false`) (`docs/automation/cron-jobs/managing-jobs.md:234-242`).
  - Delivery to any channel or webhook, failure alerts, run history, retries, per-job tool limits.
  - Goals, standing orders, standing intents, hooks, Lobster multi-step flows. Advisor is off by default.
  - **Proactive check:** one job, created disabled; every 30 minutes once enabled (`docs/gateway/heartbeat.md`, "First setup").
- **New since 2026-12-08 (stable):**
  - **Automation reviews** (12.18). Once a day per agent, after a successful run of a recurring job with at least five runs, a hidden background review may offer "**Run this automation as a script?**" with estimated tokens saved, or "**Improve this automation's instructions?**". "Nothing changes until the user applies an offer" (PR #224876; `managing-jobs.md:197-215`). On by default. I found no dedicated off switch in the docs.
  - Run in the main session, a fresh session, a named conversation, or fresh with recent messages (`2026.12.6.md:4618`).
  - Pause a chat's automations in one click; a broken check can ask its original conversation for help (`2026.12.21.md`).
  - "Stopped automations stay stopped, and interrupted or timed-out runs no longer repeat writes they already reported" (`2026.12.21-beta.1.md`, Highlights; that line is quoted from the beta file, the work is in the 12.21 line).
  - A person's lowered role or removal stops or blocks their automations (`2026.12.21.md:47`).
- **Weak or missing:** #200224 still open. Local Gemma automation bugs #213239 and #213262 open. #231900 (open): history hides that a timed-out run was waiting for a command approval. 12.22 fixes recurring jobs skipping runs that fall due while the Gateway starts, and one-time reminders treating the time as UTC, so **both defects are in 12.21**.
- **Maturity:** self-rated Beta (72 / 79). My description: mature and unusually rich in trigger types.
- **Evidence:** docs at the tag; changelogs; `CHANGELOG/2026.12.22.md:10`, `:21` at `v2026.12.22` (contents API).

## 7. Multi-agent / subagents (including managing other machines)

- **On one Gateway (stable 12.21):**
  - Several isolated agents with their own workspace, memory, channels and permissions.
  - **Sub-agents** in separate sessions, optional forked context, nesting, cheaper models for helpers, parallel limits (default 5 children per agent, 8 at once) (`docs/tools/subagents.md:26-46`; `docs/tools/swarm.md:290-293`).
  - **Swarm**, on by default: a Code Mode script fans out many helpers, up to 32 at once by default (`docs/tools/swarm.md:12-14`, `:293`).
  - Coding agents over ACP; A2A for external agents; **Reef** for end-to-end-encrypted messages between agents of different people.
  - Shared Gateways with people, roles, invites and guest approvals. This is inside one trust boundary: "not a hostile multi-tenant security boundary" (`docs/gateway/security/index.md:17-26`).
- **Other machines: nodes.** A node is a companion device (macOS, iOS, watchOS, Android, or headless) that exposes commands to one Gateway. Nodes are "**peripherals**, not gateways" (`docs/nodes/index.md:13`, `:22`).
  - **Pairing** takes two approvals: the device, then its command surface (`docs/nodes/pairing-and-status.md:11-47`). A command runs only if the node declares it, its surface is approved and the Gateway's platform allowlist includes it (`docs/nodes/command-policy.md:13-24`).
  - **Exec approvals are per node host**, managed from the Gateway (`docs/nodes/node-exec.md:13-21`). An unconfigured node uses `full` / `off`.
  - **Node exec is synchronous.** For background work, a node can opt in to host full OpenClaw sessions (`nodeHost.workerRuns.enabled`, `docs/nodes/session-hosting.md:11-21`), optionally isolated with Landlock on Linux (`2026.12.6.md:5605`) or containers.
  - **New: Systems page** (12.18). "Totals across online machines, fleet load, one card per machine", plus charts for load, memory, disk and network over up to six hours, and a screen viewer (`docs/web/control-ui/sessions-and-sidebar.md:216-243`). Nodes report stats every 60 seconds.
  - **New: SSH machines** (12.21). A saved host needs no OpenClaw install: foreground commands only, verified host key, per-agent allow list `allowMachines` (`docs/nodes/node-exec.md`, "SSH machines"). SSH machines report no live measurements.
  - **New: chats run on a paired device or cloud worker** from the picker (`2026.12.21.md:8`).
  - **Upgrades:** packaged headless nodes update themselves: hourly check, activate only when idle, at least 12 hours apart, fall back if the new runtime does not reconnect (`docs/install/updating/automatic-updates.md:14-42`). Releases needing a migration are deferred (`:57-64`). Otherwise the docs say to run `openclaw update` on the node itself (`docs/nodes/session-hosting.md:43-47`).
  - `OPENCLAW_DISABLE_NODES=1` refuses all nodes.
- **What is missing across machines:** no pushing of updates, settings or policy from one Gateway to others, no groups or staged rollout, no view of several Gateways as managed units. The experimental `openclaw fleet` was removed on 2026-10-08 (PR #165825) and is not back (`docs/install/updating.md:500-502`). "Fleet" in current docs means agents on one Gateway, or Crabbox leases. The `fleet-rollout` skill is roadmap only.
- **New for collaboration:** an administrator may name one trusted, unsandboxed agent that can start workers on the owner's behalf (`2026.12.15.md:4850`). Agents can ask a question in another eligible chat (`2026.12.18.md`, Highlights). Many fixes for lost or repeated helper results in 12.11 to 12.21.
- **Weak or missing:** open #232621 (A2A) and #232188 (chat looks finished while a sub-agent works). 12.22 still fixes sub-agents not resuming or delivering after a restart.
- **Maturity:** self-rated "Agent Runtime" Beta (78 / 79). My description: strong on one Gateway. Across machines it now has good monitoring and remote execution, but no central management.
- **Evidence:** node and multi-agent docs at the tag; changelogs; PR #165825.

## 8. Model flexibility

- **What exists (stable 12.21):** 78 manifests declare a model provider (99 provider ids): OpenAI, Anthropic, Google, Vertex, Bedrock, Azure Foundry, xAI, Mistral, DeepSeek, Qwen, Kimi, MiniMax, Z.AI, OpenRouter, LiteLLM, ClawRouter, any OpenAI-compatible server, and many more. Subscription sign-in for ChatGPT, Claude, Google AI Ultra, GitHub Copilot and others. Failover with cooldowns, per-agent and per-task models, a utility model for small jobs, Decision models, reasoning levels, media generation and speech.
- **Local models:** `docs/gateway/local-models.md:23-34` lists ds4, LiteLLM, Llama app, llama.cpp, llmman, LM Studio, MLX, vLLM, SGLang and Ollama; oMLX, Apple Foundation Models and ONNX are also present.
  - **Managed llama.cpp:** hardware-aware model choice, verified downloads and an OpenClaw-managed server, offered during onboarding. The provider now ships in the package (`2026.12.6.md:4157`).
  - **New: pull a model from Settings** for Ollama or llmman, with progress (`2026.12.15.md:299`).
  - Node-local inference: delegate a short task to Ollama on a paired machine (`docs/providers/ollama/node-local-inference.md:11-16`).
  - Compacts and retries when a local server reports a smaller window (`2026.12.6.md:4173`). A two-step tool smoke test for judging a local model (`:4149`).
- **New since 2026-12-08 (stable):** Claude Opus 5.6 as default for new Anthropic setups, with Sonnet 5.6 (`2026.12.18.md:15`); GPT-6.3 Astra with `/think persistent` (`2026.12.10.md`); Mistral 5 Flash and Nano (`2026.12.16.md:373`); Kimi K3.2 Flash and GPT-6.2 Cyber (`2026.12.19.md:18-19`); MiniMax-M4 (`2026.12.21.md:34`); fallback when a model goes silent mid-reply (`2026.12.19.md:9`); retry at the time a usage limit resets (`2026.12.15.md`, Highlights).
- **Weak or missing:** prompt-cache issues #202001 and #198373 still open; both hit OpenAI-compatible routes. #211199 (observer calls fail on local models) open. Idle summaries and keep-warm do not apply to local models (`docs/concepts/compaction.md:22`). #228360 (open): Claude CLI returns HTTP 400 on 12.15 and 12.16. Local providers are self-rated Alpha.
- **Maturity:** self-rated OpenAI Beta (74 / 79), Anthropic Beta (71 / 78), local providers Alpha (61 / 68). My description: very wide for hosted models; local support is broad and much easier to set up than before, but less proven.
- **Evidence:** manifest scan; docs; changelogs; issues.

## 9. Security

- **Model:** one trusted operator boundary per Gateway. `SECURITY.md:146-149`: "Exec behavior is host-first by default … This is expected in OpenClaw's one-user trusted-operator model." Prompt injection without a boundary bypass is out of scope (`SECURITY.md:93`). No paid bug bounty (`SECURITY.md:34`).
- **Defaults:** see the table above. No prompt and no sandbox for commands; loopback binding with auth; unknown senders get a pairing code; plugins in-process; skills learned without review.
- **What is available but not on:** sandboxing (several backends), exec `allowlist`, `ask` and `auto` modes, session permission modes `read-only`, `guarded`, `workspace` and `full`, per-agent default modes, hardened baseline configs, a secret egress proxy ("default-off", `docs/tools/exec.md:173`), Landlock isolation for node workers, SecretRefs and 1Password or Vault storage, strict inline-code checks.
- **On by default:** `openclaw security audit` ships as a command; metadata audit ledger; sign-in rate limits; log and diagnostic redaction; SSRF protection on web tools; identity re-checks on approved commands; workspace `.env` files may not set sensitive variables.
- **Advisories:** 723 on the repository, none new since 2026-11-19. GitHub's global database gained seven OpenClaw entries on 2026-12-22, five high: CVE-2026-59261 (workspace dotenv could override provider credentials; fixed 2026.5.28), CVE-2026-100597 (OpenShell path race), CVE-2026-100580 (cron command payloads), CVE-2026-100579 (spoofed requester provenance) (these three fixed 2026.7.1), CVE-2026-100570 (code execution during Gmail setup; fixed 2026.8.1); plus two medium. **None affects a December version.** The rest of the 762-to-776 difference (seven entries) I did not trace.
- **Permission fixes in the period, without a repo advisory (sample; all stable):**
  - Scheduled scripts from non-owners could use owner-only tools (`2026.12.6.md:5583`). A mention's display name could inject command syntax in six channels (`:5587`).
  - Named roles could read or change workspace files and memory of other agents (`2026.12.7.md:491`). Bot messages could borrow the owner's tool permissions (`:507`). Senders denied `read` could load host files through media tools (`:503`).
  - Agents could use an administrator's remembered approval to give a restricted chat Full access or turn off its sandbox (`2026.12.11.md:463`).
  - A shell command could run without required approval (`2026.12.12.md:4358`). Sandbox preparation ran repository-controlled Git filters on the host (`:4382`, `:4390`).
  - A delegated agent could widen automatic approvals by editing the agent list by position (`2026.12.13.md:439`).
  - A writable sandbox workspace could choose commands that ran on the host during worktree setup (`2026.12.14.md:319`). Codex auto-approved tools of any local MCP server named `openclaw` (`:367`).
  - Sandbox-required sessions could start on paired devices (`2026.12.17.md:856`). Restricted Gateway callers could reach a tool blocked for the active model (`2026.12.16.md:867`).
- **Hardening added:** pairing grants DM access only (`2026.12.11.md:455`); no LAN bind without auth (`2026.12.20.md:26`); setup codes need `operator.admin` (`2026.12.8.md:362`); reusable tokens refused in media URLs (`:354`); operators can disable permanent command approvals (`2026.12.18.md:17`); role reductions stop running work (`2026.12.6.md:5499`); secrets masked in approval cards (`2026.12.17.md:894`); tar 8 and TLS pins for tool URLs (`2026.12.9.md:2805`).
- **Loosened:** automatic memory quarantine retired (§4). The PR calls the original protection "defense-in-depth". Content still counts as untrusted within a turn and in indexed sessions; the files themselves are no longer gated.
- **Node.js:** `SECURITY.md` strongly recommends Node 24.24.0+ or 26.15.1+ because of CVE-2026-143945 (`JSON.parse` memory corruption). Older compatible versions still start with a warning.
- **Press:** no measurement or incident dated 2026-12-08 or later found (WebSearch 2026-12-27). Heise has described the project as getting security updates several times a week (undated in my results).
- **Open:** #233445, Microsoft Defender flags the 12.21 npm tarball as a trojan, "possible false positive" (reported 2026-12-26, 3 comments).
- **Weak or missing:** permissive defaults; no plugin isolation; a steady stream of authorization fixes in every release shows a large permission surface still being closed; most are not published as advisories, so advisory counts understate fix volume.
- **Maturity:** self-rated Beta (72 / 79). My description: extensive, well documented and quickly patched controls, with defaults that favour capability.
- **Evidence:** code and docs at the tag; both advisory APIs; changelogs; issues.

## 10. Observability & ops

- **What exists (stable 12.21):**
  - Control UI with sessions, usage and cost, logs, health, approvals, Systems page, update history, Workboard, dashboards.
  - `openclaw doctor` (lint, repair, migrations), `status`, `health`, `gateway status --deep`, `security audit`.
  - **Audit ledger on by default**, metadata only (`docs/gateway/config-observability.md:29-42`). OpenTelemetry and Prometheus plugins (off until configured).
  - Backups: Git, SQLite, full and PostgreSQL, scheduled and offsite, with verify and restore. Full backups contain model sign-ins unredacted (`2026.12.12.md:4479`).
  - Updates: atomic package swap, pre-switch trial, automatic rollback, `update status`, `update repair`, `update restore`, four channels, and dry-run preview.
  - PostgreSQL 16 to 19 as an alternative store. No active-active Gateways; in-place update qualification on PostgreSQL is "pending" (`docs/gateway/postgresql.md:22-44`).
- **New since 2026-12-08 (stable):** the updater confirms startup before committing and restores the previous package on failure for root-run Linux updates (`2026.12.7.md:62`); a chat message states whether an update finished, failed or rolled back (`2026.12.13.md:62`); a rolled-back upgrade keeps the chat files needed for a retry (`2026.12.19.md:5`); compatibility check before switching to extended-stable (`2026.12.20.md:5`); state on NFS (`2026.12.19.md:11`); memory gauges (`2026.12.12.md:1650`).
- **Update reliability, outcome:** **15 of the 16 stables since 12.5 fix a blocked, failed or misreported update, upgrade or start.** One example each:

| Stable | Example (line in that release's changelog) |
|---|---|
| 12.6 | First packaged updates from 2026.9.2 failed Doctor maintenance (`:1526`); updating from 12.1 or 12.2 could miss bundled files (`:1638`) |
| 12.7 | SQLite 3.55 rejected healthy databases, "which prevented the Gateway from starting" (`:54`); root-run Linux updates reported success while the Gateway crashed (`:62`) |
| 12.8 | Linux npm upgrades failing in Doctor (`:55`); Windows Startup-folder installs failing to update (`:85`) |
| 12.9 | Interrupted pnpm updates losing the installed version; chat updates rolling back on retired heartbeat settings (`:552`) |
| 12.10 | None (9 PRs, model fixes) |
| 12.11 | Updates leaving the Gateway stopped on Windows (`:66`); updates rolling back after session repair (`:88`) |
| 12.12 | Startup errors blocking `openclaw update` on older Node 22 builds (`:1378`); PostgreSQL updates rolling back (`:1430`) |
| 12.13 | Updates failing verification while the new Gateway did startup maintenance (`:100`) |
| 12.14 | Startup crashes on Gateways with several agents (`:80`); update rehearsals stopping on a duplicate snapshot (`:72`) |
| 12.15 | Bun package updates failing (`:1331`) |
| 12.16 | Linux system service updates stuck at a startup check (`:216`); updates failing because of npm settings (`:200`) |
| 12.17 | Linux updates failing on protected systemd files; installs on 12.4 to 12.15 "still need one manual package update" (`:132`) |
| 12.18 | Gateway not restarting on Linux after a hostname change (`:90`). Weakest case of the fifteen: a start fix, not an update fix |
| 12.19 | Rolled-back upgrade discarding chat archives (`:5`); Git updates failing intermittently (`:94`) |
| 12.20 | Package updates waiting for a Gateway that is not there on node-only machines (`:70`) |
| 12.21 | On Windows, a CLI warning prevented a successful update from refreshing the service (`:102`) |

- **User reports:** 365 of the 4,957 issues opened since 2026-12-08 have "update" in the title (7.4%; 8% last period; includes other uses of the word). 76 issues titled "Update failure:" (the built-in report) were opened in the period; 261 such are open. Open examples: #229141 (10.10 to 12.16 rolls back although the named fix is included), #231772 (update stops a foreground Gateway and never restarts it after Node was removed), #234150 (12.21 `update repair` or doctor hangs; reported today).
- **State-database durability:** #222470 (open) describes a corrupted state database and "8,190 restarts" over 35 hours with no automatic recovery. Two more users report the same failure on 12.16 the day they updated; one traced a possible trigger to their own backup script opening the database read-write. See Follow-ups for #207162 and #232689.
- **Other weak points:** schema moved from 41/43 to 42/48 in 19 days. Rolling back across a schema change needs a restored backup (`2026.12.6.md:1518-1522`).
- **Maturity:** self-rated Gateway Stable (80 / 88), CLI Stable (83 / 90), Observability Beta (75 / 79). My description: rich tooling and clear investment; upgrades and state durability remain the recurring trouble spots.
- **Evidence:** changelogs at the tag; issue search.

## 11. Install/setup UX & cross-platform

- **What exists (stable 12.21):**
  - One-line installers (`curl … | bash`, `iwr … | iex`) that install Node if needed and start onboarding (`docs/install/index.md:45-64`). Also npm, pnpm, Bun, Git source, standalone builds, Docker, Podman, Kubernetes, Nix, Ansible and about 15 hosting guides (`docs/install/`).
  - **macOS:** signed menu bar app that can provision the Gateway. **Linux:** systemd service plus companion app. **Raspberry Pi, Jetson, ChromeOS** guides.
  - **Windows:** Windows Hub (no admin rights), with a native Gateway from Microsoft Store when Windows supports it, a private WSL distro, or a connection to an existing Gateway (`docs/platforms/windows.md:16-50`). Windows Server has no native Gateway through the Hub (`:49`). A PowerShell CLI install also exists. The Tauri desktop app's stable Windows downloads are "paused" (`docs/install/index.md:37-41`).
  - Migration guides and importers for Claude and Hermes setups.
  - Requires Node 24.16+ or 26.1+ (`package.json:2645`). Building from source needs more than 4 GiB of RAM (`docs/install/index.md:17-25`).
- **Endpoints (2026-12-27 18:49 UTC, HEAD only):** `install.sh` 200, 252,193 bytes; `install.ps1` 200, 109,527 bytes; both last modified 2026-12-27 13:30. Not downloaded.
- **New since 2026-12-08 (stable):** `openclaw setup --explain-error` gives offline help for setup errors (`2026.12.6.md`, "Guided setup"); one picker for sign-ins, API keys and local models on macOS (same place); model checks can be retried with another model (same place); Docker setup reports a Gateway only after its health check passes (`2026.12.20.md:66`); local models can be tested before saving (`2026.12.15.md:3601`).
- **Weak or missing:** pipe-to-shell is the headline path. Node is a prerequisite with its own upgrade problems. **#233754 (open, 2026-12-27): the Gateway fails to start on Windows 11 26H2 build 26300**, five comments. The update path (§10) is the main cost of ownership. Native Windows is self-rated Alpha (58 / 66) and the Windows app Experimental (19 / 21), both stale.
- **Maturity:** self-rated macOS and Linux hosts Stable, WSL2 Beta. My description: polished on macOS and Linux, workable on Windows with more reported problems.
- **Evidence:** docs at the tag; HTTP HEAD; issue API.

## 12. Engineering quality & reliability

- **Inputs:** 24,485 test files, 133 workflows, 32 `AGENTS.md` files at the tag. Each release body links CI evidence, npm preflight and validation runs, an integrity hash and the release commit (release v2026.12.21, "Release verification").
- **Release cadence:** 16 stables in 17 days (12-09 to 12-25), six of them feature-sized. Features reach stable about three to five days after their first beta (12.21-beta.1 on 12-22, stable on 12-25).
- **Regressions and hotfixes:**
  - Every feature stable was followed by one to three patches within days.
  - 76 issues opened since 2026-12-08 carry the template's "Regression (worked before, now fails)" text, about 4 a day (about 5 last period). 185 such issues are open (182 on 12-08). Text search, so approximate.
  - 12.12's switch to idle summaries by default, 12.18's model defaults and 12.21's memory removals changed behaviour in quick succession.
- **Time to fix (sample):** Docker Desktop corruption #229992 closed the same day (fix on `main`, later release). FTS schema error #216472 closed in two days and shipped in 12.7. Google Ultra sign-in #210913 fixed within the period. Slow: #200224, #202001 and #198373 still open after weeks.
- **Backlog:** issues up 13.5% (4,957 opened, 4,025 closed); PRs down 12.5%.
- **CI on `main`:** of the latest 100 `CI` workflow runs on `main` created since 2026-12-20: 70 succeeded, 6 failed, 13 cancelled, 7 needing action, 4 running. So 70 of 76 decided runs (92%) were green (58 of 62, 94%, last time).
- **Review practice:**
  - 11,262 PRs merged in 19 days, about 590 a day.
  - **GitHub search finds 0 merged PRs with an approving review and 11,212 with no review** (`review:approved`, `review:none`).
  - Review happens another way: automated reviewers (ClawSweeper, Codex) and local "autoreview" passes described in PR text. `CONTRIBUTING.md:129` strongly encourages local autoreview. PR #225963, for example, lists five autoreview passes.
  - I cannot tell how often a second person reads a change. A handful of maintainers account for most credited PRs in the 12.18 contribution record.
  - Only 7 merged PRs since 12-08 have "revert" in the title.
- **Concerns:** speed (16,535 commits between the two reviewed stables); user-visible removals not named in release notes (§4); state-database corruption reports; the maturity scorecard is 14 weeks stale with coverage "Unscored".
- **Counterpoint:** PR descriptions are detailed and evidence-led, reported breakages are often fixed within days, and root causes are pursued (for example the SQLite lock and mount-type fixes).
- **Evidence:** search and Actions APIs; release bodies; PR text.

## 13. Docs & community

- **Docs:** 1,389 files under `docs/` at the tag (1,331 Markdown). 117 fewer than at 12.5, because pages were merged and shortened (for example node docs +1,206 / -2,300 lines). Task-focused index pages, "Read it when" tables, troubleshooting pages, a threat model mapped to MITRE ATLAS, and translations including Chinese. Detailed enough to answer the questions in this report without reading code.
- **Release notes:** 12.6 to 12.17 have long formatted notes (12.6: 6,684 lines). From 12.18 the format is shorter: Highlights, Changes, Fixes, then a bare list of PR numbers. Easier to read, but gaps appear: the two memory removals are not described.
- **Errors found:** the Dreaming removal boundary is wrong (§4).
- **Community:** 396.9k stars (+1,062 in 19 days), 83.3k forks, about 4,025 contributors, 217 to 226 credited contributors in the largest releases, 4,957 issues opened in 19 days. 1.2 million npm downloads in a week. ClawHub registry; Foundation governance.
- **Press:** no independent review of a December version found.
- **My description:** very large, well-kept docs and the largest community signals in this data set for the product.
- **Evidence:** clone counts; GitHub and npm APIs; WebSearch.

## 14. Self-improvement / learning loop

- **What exists (stable 12.21):** the bundled **Skill Workshop**, on by default in `auto` mode (`extensions/skill-workshop/src/config.ts:26`; `docs/tools/self-learning.md:12-14`):
  - **In the turn:** the agent patches a learned skill that misled it, and saves a lesson after hard work.
  - **Background review:** after 10 model iterations in a session, once the agent has been idle for 30 seconds. It forks the conversation, may use only `skill_workshop`, makes at most one change, and "most reviews change nothing" (`:32-50`, `:83-102`).
  - **Unused-skill cleanup** after 30 days, and a daily **skill diet** that shrinks one oversized skill.
  - **`/learn`** and "Learn from history" on request.
  - Modes: `off`, `propose` (drafts to approve, up to 50 waiting), `auto`.
  - **Undo:** every change saves the previous version. Undo from the chat, `/learn undo`, the History tab or the CLI (`docs/tools/skill-workshop.md:69-113`).
- **Second loop, new in stable 12.18: automation reviews** (§6). Uses run history to propose a script or better instructions. The user applies it; nothing changes on its own. Shows estimated tokens saved.
- **Changes to the first loop since 2026-12-08:** read-only chats can no longer change skills (`2026.12.13.md:218`); reviewers keep decision rules, not only procedures, and stop merging skills just because they overlap (diff of `docs/tools/self-learning.md`; `2026.12.15.md:2480`); cleanup no longer archives a skill edited recently (`2026.12.6.md:2715`); undoing an old review no longer touches a newer skill of the same name (`:2719`).
- **What was removed:** Dreaming, the background loop for memory (§4).
- **Weak or missing:** in `auto`, a change applies before a person sees it, and channel notices are off by default, so people who use only a chat app may not notice. I found **no measurement of whether a learned skill helps**: no scoring, A/B comparison or test gate in the docs. Cron, sub-agent and hook runs do not feed the review (`docs/tools/self-learning.md:52-61`). Counts are lost on restart (`:63-64`).
- **Maturity:** not rated separately by the project. My description: works end to end with good undo; unmeasured.
- **Evidence:** code and docs at the tag; changelogs.

---

## Token and background cost (what spends tokens with nobody asking)

| Item | Default | Limit or switch |
|---|---|---|
| Self-learning review | On | One per 10 iterations at most; `mode: "off"` or `"propose"` |
| Skill diet | On in `auto` | Once a day |
| Prompt-cache keep-warm | On | Prompts of 50,000+ tokens; stops after 12 hours or at under half the cost of one cache rewrite; `promptCacheKeepWarm: false` |
| **Idle summary (new; on from 12.12)** | On | Last request 150,000+ tokens. "This can cost money even if you never return" (`2026.12.12.md:2262`). It was added as "off-by-default" in 12.9 (`2026.12.9.md:1208`) and switched on in 12.12; `compaction.idle: false` |
| **Automation review (new; 12.18)** | On | One per agent per day |
| Active Memory recall | On for personal installs | Per eligible private reply |
| Proactive check | Created disabled | Every 30 minutes once enabled |
| Dreaming | **Removed** (12.21) | n/a |
| Knowledge weekly consolidation | Only when Knowledge is chosen | Weekly; can be paused |

No measurement of total background cost from users or press was found.

## Stars and users

- 396,925 stars, 83,311 forks, about 4,025 contributors (GitHub API, 2026-12-27). +1,062 stars in 19 days, about 56 a day (48 a day last period).
- npm: 1,202,405 downloads in the week to 2026-12-26. This counts automated installs and says little about active users.
- Use signals: 4,957 issues in 19 days, with field reports from Linux servers, WSL2, Docker on Mac, Debian on ARM and Windows 11. No active-install count is published.

## Honest summary

**Strongest 3**
1. **Breadth that ships in stable.** 33 channels, phone and voice, native apps on six platforms, browser with human handoff, computer use, 78 provider plugins, managed local models, MCP in all directions, sub-agents, and very rich automations. The gap between `main` and stable is now small.
2. **Reach across devices.** Phones, watches, desktops, headless nodes, SSH machines and cloud workers under one agent, with a live Systems page, self-updating nodes and per-node approvals.
3. **Pace and response.** About 590 merged PRs a day, fixes often within days, six feature stables in 17 days, an extended-stable line, and evidence links with each release.

**Weakest 3**
1. **Permissive defaults in a large permission surface.** Commands run on the host without a prompt or sandbox, plugins run in-process, and learned skills apply unreviewed. Every release closes more authorization gaps, mostly without advisories. Automatic memory quarantine was dropped.
2. **Upgrades and state durability.** 15 of 16 stables fix update or start failures. State-database corruption reports continue on December versions, and the fix is reported missing from extended-stable 11.34.
3. **Churn.** 16,535 commits and five agent-schema steps between two reviews; a default-on feature removed without a line in the release notes; about 40 plugin SDK entries expiring on 2026-12-31; open issues up 13.5%.

## Unique strengths (candidates)

Checked only against the 2026-12-08 Tenant and Hermes reports, which may be out of date. The judges decide. "Default" means on out of the box; "option" needs setup.

1. **Native mobile and wearable apps as device nodes** (iOS, Android, Apple Watch, Wear OS). *Option.*
2. **Extended-stable channel** with backports. *Option.* (See #232689 for a gap.)
3. **PostgreSQL as a supported store** (16 to 19). *Option.*
4. **Telephony and meeting plugins**, now with live camera video in calls. *Option.*
5. **Nodes that update themselves when idle and fall back.** *Default* for packaged headless nodes.
6. **Agent Templates** shared through a registry. *Default* (available).
7. **Knowledge vault** with source excerpts, Git checkpoints and scribes for chats, mail, Slack, Notion and meetings. *Option.*
8. **Automation reviews** that offer to replace a model-run job with a script. *Default* from 12.18.
9. **Published maturity scorecard** (stale since 2026-09-19). *Default.*

Not unique, per those reports: managing several machines from one place (Tenant has Fleet; OpenClaw monitors and runs commands but does not manage), per-machine exec approvals, learned-skill rollback, human takeover of an agent's browser or desktop.

## What I could not verify

- Any runtime behaviour. Nothing was installed or run.
- Whether inferred Full Access really triggers on a fresh install (docs only).
- Whether automation reviews have a dedicated off switch (none found in the docs).
- The seven remaining new entries in the global advisory database (762 to 776 is 14; seven are dated 2026-12-22; the others may be back-dated or newly reviewed).
- Whether the SQLite lock problem is fully fixed at 12.21. One report of a repeat is on 12.20, from an install with small local edits.
- Whether #232689 (missing backport) is fixed in 11.35, which is on npm without a GitHub release.
- How much human review merged PRs get.
- ClawHub totals and current malware rate. Absence of reports is not absence of incidents.
- Token cost of background features for a typical user.
- Whether the Defender detection (#233445) is a false positive.
- Contents of 12.22 beyond its changelog. It became npm `latest` during this review.

## Corrections to the 2026-12-08 report

- **Changelog line numbers for 12.1 to 12.5 did not exist at the tag.** At `v2026.12.5`, `CHANGELOG/2026.12.1.md` has 870 lines; the report cited lines such as 7712, 8871 and 8883. Those came from a later copy. Spot checks of 12.2, 12.3 and 12.5 line numbers fail the same way. The quoted facts themselves hold in the expanded file now in the tree (for example the Proactive check at `2026.12.1.md:7719` and revocation at `:8878`).
- **Non-test file count.** It gave 29,493 TS/TSX files at `v2026.12.5`; my script gives 28,766 at the same tag. The method differs (I also exclude `.spec`, `.e2e` and test-helper files). Compare like with like using the snapshot table.
- **Idle prewarms** were listed as unverified. They are documented, with limits and a switch (`docs/reference/prompt-caching.md:53-79`).
- **Inferred and explicit Full Access** were correctly described as equal then. They no longer are.
- No other factual error found in the items I re-checked (advisory counts, manifest, provider and channel counts at `v2026.12.5` reproduce exactly: 186, 94 enabled, 76 and 96, 33).

## Sources

Primary:
- Clone at `D:\tenant-review\2026-12-27\code\openclaw`: `v2026.12.21` (`65b513ad40242d1357f02104f3d2a30d1681f6d6`), `v2026.12.5` (`7dea2a3e6a26f18ffb892546843155b42ca26fb5`), `origin/main` (`8e9ae0b6d234b808b374e4c23c185fa37a06400b`)
- Files at 12.15 to 12.20 and 12.22 through the contents API (`docs/concepts/dreaming.md`, `docs/concepts/memory-provenance.md`, `CHANGELOG/2026.12.22.md`)
- Releases: https://github.com/openclaw/openclaw/releases (v2026.12.6 to v2026.12.21, v2026.11.33, v2026.11.34, v2026.12.24-beta.1)
- Advisories: `gh api repos/openclaw/openclaw/security-advisories --paginate` (723); `gh api advisories -f ecosystem=npm -f affects=openclaw --paginate` (776), including GHSA-4pqj-3c56-5fqq, GHSA-crg9-c62w-j2p5, GHSA-q9j5-4xr6-xqqw, GHSA-8xxh-v4vc-qvm4, GHSA-4wvr-f35r-f8w4, GHSA-72p2-79fg-pvph, GHSA-5mrc-77hj-xjxv
- Pull requests read: #165825, #222218, #224876, #225963
- Issues read or status-checked: #198373, #200224, #202001, #202518, #204775, #205456, #207162, #209745, #210520, #210701, #210881, #210913, #211199, #211486, #212026, #212774, #213239, #213262, #213334, #215977, #216472, #219387, #221824, #222374, #222470, #223931, #228360, #229141, #229992, #231110, #231772, #231900, #232066, #232188, #232621, #232689, #233131, #233445, #233754, #234150
- npm: https://registry.npmjs.org/openclaw, https://api.npmjs.org/downloads/point/last-week/openclaw; https://openclaw.ai/install.sh and install.ps1 (HEAD)

Third-party (none adds a finding dated after 2026-12-08):
- https://unit42.paloaltonetworks.com/openclaw-ai-supply-chain-risk/
- https://heise.de/-11213707
- https://www.kaspersky.com/blog/openclaw-vulnerabilities-exposed/55263/
- Koi/ClawHavoc coverage: https://dev.to/tiamatenity/openclaw-skill-malware-audit-341-malicious-skills-infecting-clawhub-cfk

Notes: the repository carries `AGENTS.md` files addressed to coding agents. They were treated as data and not followed. No text aimed at a reviewing agent was found in the files read.
