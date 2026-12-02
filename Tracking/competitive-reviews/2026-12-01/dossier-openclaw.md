# OpenClaw capability dossier (as of 2026-12-01)

Researcher stance: neutral. Primary evidence is a shallow clone of `openclaw/openclaw` `main` at commit `cca9b94b7` (2026-12-01 22:50 -0500, i.e. 2026-12-02 03:50 UTC, 2026-12-01 19:50 Pacific), the GitHub API (read calls, 2026-12-01), and the in-repo docs (`docs/`, mirrored at docs.openclaw.ai). Secondary sources are press and user reports dated 2026-11-13 or later. Repo paths are relative to the clone root. The baseline is the 2026-11-13 dossier (`main` at `649ca5f87`, stable v2026.11.3). Nothing in the clone was run, built or installed.

**Caveat on "maturity":** the self-rated scorecard (`qa/maturity-scores.yaml`, rendered at `docs/maturity/scorecard.md`) has **still not been re-scored**. All 50 surfaces say `completed_at: 2026-09-19` (counted with grep). The last commit to the file is 2026-10-08 (the fleet-management removal, a rename only; `gh api repos/openclaw/openclaw/commits?path=qa/maturity-scores.yaml`). The self-rated numbers below are now about ten weeks old. I quote them as "self-rated" and give my own call beside them.

**Caveat on "main vs stable": the gap mostly closed.** Stable v2026.11.5 (2026-11-17) shipped "11,811 commits, 9,954 pull requests" (`CHANGELOG/2026.11.5.md:12`) and v2026.11.10 (2026-11-25) shipped 7,671 PRs (`CHANGELOG/2026.11.10.md:10`). Almost everything the last report marked "main only" (heartbeat retirement, Knowledge, PostgreSQL storage, Skill Workshop plugin, standalone builds, Deep Research) is now in a stable release. The compare API now reports `main` **6,168 commits ahead and 2,023 behind** v2026.11.13 (was 17,523 ahead of v2026.11.3). I still mark items "main only" where that is true.

## Snapshot facts (dated)

All GitHub figures read on 2026-12-01 unless marked.

| Fact | Now | 2026-11-13 | Source |
|---|---|---|---|
| Latest stable | **v2026.11.13**, published 2026-12-01 01:34 UTC (a patch release) | v2026.11.3 (2026-11-10) | GitHub releases API; `releases/latest` returns v2026.11.13 |
| Latest feature-sized stable | v2026.11.10 (2026-11-25), and v2026.11.5 (2026-11-17) | v2026.10.10 | `CHANGELOG/2026.11.5.md:12`, `2026.11.10.md:10` |
| Extended-stable ("our current equivalent to LTS") | **v2026.10.34** (2026-11-26). The channel moved from the 9.x line to the 10.x line with v2026.10.33 (2026-11-18): "OpenClaw from the end of October 2026, plus critical security updates" | v2026.9.37 | release notes of v2026.10.33 / v2026.10.34 |
| Beta | v2026.12.1-beta.3 on GitHub (2026-11-30); npm `beta` tag already says 2026.12.1-beta.4 | v2026.11.5-beta.2 | GitHub releases API; `registry.npmjs.org/openclaw` dist-tags |
| Releases since 2026-11-13 | **20**: 10 stable (11.4 to 11.13), 2 extended-stable (10.33, 10.34), 8 betas | 33 in 41 days | GitHub releases API |
| Stars / forks | 395,529 / 83,060 | 394,394 / 82,888 | `gh api repos/openclaw/openclaw` |
| Open issues / open PRs | **5,485 / 4,112** | 4,758 / 3,371 | search API |
| Flow since 2026-11-13 (18 days) | Issues 2,812 opened, 2,060 closed. PRs 9,638 opened, 7,430 merged | (41 days) issues 7,074 opened, 8,221 closed | search API |
| Contributors | ~3,867 (anon-inclusive, API pagination) | ~3,797 | `contributors?anon=1` |
| Size | 68,626 tracked files; 29,867 non-test TS/TSX files, ~5.37M lines in `src/ extensions/ packages/ ui/`; 22,865 `*.test.ts` files | ~64.8k; ~28.6k / ~5.14M; ~22.0k | clone counts (my script; `.d.ts` excluded, so line totals are approximate across runs) |
| Bundled plugin manifests | **186 on `main`, no change.** No extension directory was added or removed on `main` since `649ca5f87`. Stable caught up: v2026.11.13 has 188 extension directories (171 at v2026.11.3) | 186 | clone; `gh api contents/extensions?ref=...` |
| Schema versions (state / agent) | `main` 42 / 45; **stable v2026.11.13 40 / 42** | main 40 / 42; stable 22 / 27 | `package.json` `schemaVersions` at each ref |
| Database | SQLite default; PostgreSQL 16 to 18 supported for five store families, now in stable | main only | `package.json:8-18`; `CHANGELOG/2026.11.5.md:8340` |
| Workflows | 133 on `main`, 128 at v2026.11.13 | 129 / 117 | `.github/workflows` |
| Published GHSAs | **723** (14 critical, 250 high, 390 medium, 69 low); one new | 722 | `gh api repos/openclaw/openclaw/security-advisories --paginate` |
| Governance | Unchanged: OpenClaw Foundation (US 501(c)(3)). OpenClaw Enterprise repo 495 stars (was 467). ClawHub repo 9,568 stars | same | `README.md`; GitHub API |
| License | MIT | MIT | GitHub API |

## Defaults (out of the box, `main` at `cca9b94b7`; same text at v2026.11.13 unless noted)

| Area | What happens with no configuration | Evidence |
|---|---|---|
| Host exec | Runs on the host with **no prompt**: `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"`; ask fallback `deny` only matters if something asks | `src/infra/exec-approvals-config.ts:94-96`; `docs/tools/exec-approvals.md:289`, `:298`, `:312` |
| Sandbox | **Off.** `mode: agentSandbox?.mode ?? globalSandbox?.mode ?? "off"`; "Sandboxing is off by default" | `src/agents/sandbox/config.ts:220`; `docs/gateway/sandboxing.md:9`; `README.md:83` |
| Approvals | None for exec under the defaults above. `tools.exec.mode auto` is the documented *recommendation* for coding agents, not the default. Host `apply_patch` "permits paths outside the workspace by default" | `docs/tools/permission-modes.md:18-24`; `docs/gateway/permission-modes.md:54` |
| Network binding | Gateway binds to **loopback**; auth is required and onboarding generates a token even for loopback | `src/gateway/net.ts:242`; `docs/gateway/security/index.md:9`; `docs/gateway/security/network-exposure.md:94` |
| Remote reach | Off unless configured: MCP Relay off, OpenClaw ID remote access is a Labs item "off by default", node pairing auto-approve disabled | `CHANGELOG/2026.11.10.md:629-631`; `docs/gateway/security/network-exposure.md:173` |
| Outbound calls with nobody asking | Daily update check to `telemetry.openclaw.ai` **on** (`checkOnStart: true`); **update-outcome reports on by default**; feature statistics off; Gateway auto-update off (`auto.enabled: false`); **headless nodes auto-update by default** | `docs/gateway/config-runtime.md:210-211`; `docs/gateway/telemetry.md:309`; `docs/install/updating/automatic-updates.md:16` |
| Background LLM jobs | **Dreaming on** (`parseBoolean(dreaming?.enabled) ?? true`); **self-learning `auto`**; **Swarm on**; Active Memory cross-conversation recall "defaults on for personal installs"; Deep Research tool on (runs only when asked). Heartbeat is no longer a built-in monitor (see §6) | `src/memory-host-sdk/dreaming.ts:281`; `extensions/skill-workshop/src/config.ts:32`; `docs/tools/swarm.md:13`; `docs/concepts/active-memory/enabling.md:30`; `docs/tools/deep-research.md:36` |
| Plugin loading and isolation | 94 of 186 bundled manifests are `enabledByDefault` (mostly model providers). Native plugins run **in-process, not sandboxed**, "treated as trusted code" | clone manifest scan; `SECURITY.md:280`; `docs/plugins/architecture.md:1098` |
| Self-modification | Learned skills change **without review** (`auto`, undo afterwards). Delegated config changes by the agent's `openclaw` tool **apply automatically under inferred Full Access**, which the exec defaults above produce; restricted agents now need approval (fixed in 11.4) | `docs/gateway/permission-modes.md:76-84`, `:99-101`; `CHANGELOG/2026.11.4.md:311` |
| Gateway-host terminals and host-exec automations | Allowed; the new kill switches (`OPENCLAW_DISABLE_GATEWAY_LOCAL_TERMINALS`, `OPENCLAW_DISABLE_CRON_HOST_EXECUTION`) are "off by default" | `CHANGELOG/2026.11.5.md:22064-22066` |

**No default moved in either direction since 2026-11-13.**

---

## What changed since 2026-11-13

| # | Section | Change | Evidence |
|---|---|---|---|
| 1 | Channels | No new channel (catalog still 33, 28 channel-declaring manifests). Stable gained thread forking in Telegram, Discord and Slack, Discord account linking, Telegram message widgets, A2A task history. One outage: WhatsApp down with `405 client_too_old` after an upstream version cutoff, fixed the same day | `docs/channels/index.md`; `CHANGELOG/2026.11.10.md:6650`, `2026.11.5.md:11830`; issue #209690 |
| 2 | Tool execution | Defaults unchanged. Durable background commands and chat steering reached stable (11.10). New operator kill switches for Gateway-host terminals and host-exec automations (off by default) | `CHANGELOG/2026.11.10.md:12055`; `2026.11.5.md:22064` |
| 3 | Browser and computer use | **Browser handoff** (stable 11.10): "Take control" pauses agent clicks and typing on a Gateway-host tab; private `chrome://settings` and password manager in the Browser panel; experimental Cloudflare Kitesurf engine | `CHANGELOG/2026.11.10.md:42`, `:10358-10397` |
| 4 | Memory | **Knowledge** plugin now in stable (opt-in). Memory provenance now excludes "untrusted" `MEMORY.md`/`USER.md` from context, which surprised at least one upgrader (#205456, open). Dreaming still on | `CHANGELOG/2026.11.10.md:23`; issue #205456 |
| 5 | Extensibility | No plugin count change on `main`; stable caught up (171 to 188 dirs). Agent Templates from ClawHub (Labs, off by default). Native subagents for plugins. No new ClawHub malware report found | `CHANGELOG/2026.11.10.md:582`; `2026.11.5.md:18783` |
| 6 | Autonomy | **Heartbeat retired into ordinary automation jobs in stable** (11.5); Doctor migrates. Automation schedules for auto-updates, scoped automation ownership, condition checks. A migration conflict is open (#200224) | `docs/gateway/heartbeat.md:12-16` (same at tag v2026.11.13); `CHANGELOG/2026.11.5.md:17116` |
| 7 | Multi-agent | Blind subagent evaluations; cloud worker access by role; OpenShell workers. **Still no fleet management** (removed 2026-10-08, not restored) | `CHANGELOG/2026.11.5.md:22428`, `:22077`, `:22092`; `docs/cli/` listing |
| 8 | Model flexibility | No provider-plugin count change (76 manifests, 97 provider ids). New models: GPT-6.2 Astra and Sol, Claude Fable 5.2, Gemini 4 Hydrogen and Carbon | `CHANGELOG/2026.11.10.md:8818`, `:9649`; v2026.10.34 notes |
| 9 | Security | Defaults unchanged. **GHSAs 722 to 723**: one new high, GHSA-pw3x-g8v8-fvj2 (2026-11-19), "delegation could skip approval for restricted agents" | advisories API |
| 10 | Observability and ops | Update engine reworked (shadow-copy database upgrades, per-release directories, update schedules). **Update fixes still in 9 of 10 stable releases** | `CHANGELOG/2026.11.10.md:4917-4945`; see §10 |
| 11 | Install and platforms | Quick Start keeps the Gateway running as a background service; first-provider key verified at setup; Windows Hub now installs a native Gateway "when the PC supports it" (was app-owned WSL only) | `CHANGELOG/2026.11.10.md:57`, `:98`; `docs/platforms/windows.md:10-14` vs same file at `649ca5f87` |
| 12 | Engineering quality | Backlog **reversed**: open issues +15%, open PRs +22% in 18 days. Several update regressions reached stable (§12) | search API |
| 13 | Docs and community | Docs 1,490 to 1,515 files. Stars +1.1k (growth slowed: +3.4k in the previous 41 days) | clone; GitHub API |
| 14 | Self-improvement | No change to defaults or mechanism. `/learn` can now save facts to a memory plugin (opt-in). Skill Workshop drafts in `propose` mode reached stable | `CHANGELOG/2026.11.5.md:13483`, `:14468` |

---

## 1. Messaging channels / surfaces

- **What exists:** the generated catalog lists 33 channels (`docs/channels/index.md`): A2A, Buzz, ClickClack, Discord, Feishu, Google Chat, iMessage, IRC, LINE, Matrix, Mattermost, MS Teams, Nextcloud Talk, Nostr, QQ, Raft, Reef, Signal, Slack, SMS, Synology Chat, Telegram, Tlon, Twitch, WebChat, WhatsApp, X, Zalo, Zalo personal, and four external plugins (WeChat, WeCom, Yuanbao, Zalo ClawBot). Voice Call (Plivo, Telnyx, Twilio) is listed alongside. 28 bundled manifests declare a channel. Meeting plugins exist as extensions (`google-meet`, `teams-meetings`, `zoom-meetings`, `slack-huddles`, `facetime`); they were already present at `649ca5f87`.
- **New:** thread forking in Telegram, Discord and Slack; link a Discord account from a profile (`CHANGELOG/2026.11.10.md:6650-6676`); Telegram message widgets and A2A task history (`2026.11.5.md:11830-11841`).
- **Outcome in the period:** WhatsApp went down for users with `405 client_too_old` because the version was read from Baileys `master`; reported and closed 2026-12-01 (#209690). Many delivery fixes continue (extended-stable 10.34: Telegram polling recovery, Discord reconnect after outage).
- **Maturity:** self-rated Discord Stable (q73/c87); Telegram, WhatsApp, Slack, iMessage Beta; long tail Alpha (not re-scored). My call: unchanged, **polished** for the top five or six, **works** for the long tail.
- **Evidence:** read docs and manifests in the clone; changelog; issue via GitHub API.

## 2. Tool execution: shell, files, code, background processes

- **What exists:** unchanged core: `exec` (pty, background, `durable` on Linux/systemd, host auto/sandbox/gateway/node), `process`, `read`/`write`/`edit`/`apply_patch`, Code Mode (experimental), `node_exec`, cloud workers, `deep_research` (now stable, on by default), `autoreview` (opt-in; can now review sandbox Git changes, `CHANGELOG/2026.11.5.md:20714`).
- **New:** "Durable background commands and chat steering" in stable (`CHANGELOG/2026.11.10.md:12055`). Operator switches to turn off Gateway-host terminals and host-exec automations, both off by default (`2026.11.5.md:22064`). Approval-parser hardening continues (zsh `-O`/`+O` misidentification, `2026.11.11.md`; `NAME+=value` prompts, `2026.11.4.md`).
- **Maturity:** self-rated Beta (q75/c79). My call: **polished**, very feature-dense.
- **Gaps:** permissive defaults (see Defaults). Host `apply_patch` may write outside the workspace by default (`docs/gateway/permission-modes.md:54`).
- **Evidence:** read code (`exec-approvals-config.ts`) and docs in the clone; changelog.

## 3. Browser automation / computer use

- **What exists:** managed Chromium profile, attach to the user's real Chrome, remote CDP, sandboxed browser, Chrome extension, SSRF policy; one `computer` tool (Peekaboo/CUA on macOS, `cua-computer` elsewhere, Crabbox cloud desktops).
- **New (stable 11.10):**
  - **Browser handoff.** "Take control" in the Control UI Browser panel pauses the agent's clicks and typing on that tab; agent browser calls get a normal "user has taken over" result; auto-release after five minutes. Gateway-host browsers only, not node-routed ones (`CHANGELOG/2026.11.10.md:10358-10369`).
  - `chrome://settings` and `chrome://password-manager` open privately, isolated from the agent (`:10371`).
  - Experimental Cloudflare Kitesurf engine, attach-only (`:10384`).
- **Security fixes:** IPv6 special-use ranges missing from the SSRF blocklist (classification switched to an allowlist, `2026.11.12.md:426`); browser navigation to policy-blocked addresses between actions (`2026.11.4.md`).
- **Maturity:** browser **polished**, computer use **works**.
- **Gaps:** real-browser attach is still a wide blast radius; handoff does not cover node-routed browsers.
- **Evidence:** changelog and docs in the clone; not exercised.

## 4. Memory & personalization

- **What exists:** Markdown workspace memory (`MEMORY.md`, `USER.md`, daily notes, `DREAMS.md`), search backends (builtin, LanceDB, Honcho, memory-wiki, now PostgreSQL search), Active Memory (cross-conversation recall on for personal installs), Dreaming **on** (`src/memory-host-sdk/dreaming.ts:281`; `docs/concepts/dreaming.md`), cold storage for large inactive histories (`CHANGELOG/2026.11.5.md:8321`).
- **New:** **Knowledge** is in stable 11.10, opt-in via `plugins.slots.memory = "knowledge"`; scribes ingest conversations, Granola meetings and Dreams diaries; Git checkpoints keep revisions inspectable; optional recall gate starts in shadow mode (`CHANGELOG/2026.11.10.md:23-40`, `:7436-7464`).
- **Outcome in the period:** memory provenance now excludes files it considers untrusted from context. A user found `MEMORY.md` and `USER.md` excluded after upgrading to 11.10 and no documented way to re-trust them (#205456, open, 2026-11-25). 11.4 fixed "damage memory and configuration recovery copies" (`2026.11.4.md:10`).
- **Maturity:** self-rated Beta (q75/c76). My call: **polished in design**; four overlapping memory stores now compete for one slot.
- **Gaps:** Dreaming still spends tokens in the background by default; the provenance change is a safety gain with a usability cost.
- **Evidence:** read code (`dreaming.ts`) and docs; issue via GitHub API.

## 5. Extensibility: skills, plugins, MCP, registry

- **What exists:** 52 bundled skills (no change); 186 bundled plugin manifests on `main` (no change), 188 extension dirs at stable v2026.11.13; MCP client and server, MCP Apps, MCP Relay (off by default), MCP Events; ACP; ClawHub.
- **New in stable:** Agent Templates installable from ClawHub (Labs, off by default; `CHANGELOG/2026.11.10.md:582`); native subagents for plugins under the requester's permissions (`2026.11.5.md:18783`); "Decisions" for plugins; interactive plugin views; plugin reloads.
- **Trust model:** unchanged. Native plugins are in-process and "not sandboxed" (`docs/plugins/architecture.md:1098`); a malicious plugin installed by an operator is out of scope (`SECURITY.md:55`).
- **ClawHub malware:** I found **no new campaign dated after 2026-11-13**. Search results are the February to June 2026 reports (Koi, Snyk, Unit 42, Antiy). The ClawHub front page shows only featured items ("30 skills 12 plugins"), so the total is still not verified.
- **SDK churn:** removal deadlines of 2027-01-12 and 2027-01-15 still stand (from 10.5); not re-read this run.
- **Maturity:** self-rated Plugins Beta (q72/c79), ClawHub Alpha (q58/c62). My call: plugins and MCP **polished**; registry **works**.
- **Evidence:** manifest scan of the clone; docs; WebSearch (third-party, dated); ClawHub page (WebFetch).

## 6. Autonomy & scheduling

- **What exists:** Automations (`openclaw automations`/`cron`) with one-shot and recurring jobs, webhooks, Gmail/IMAP triggers, MCP event triggers, condition checks, delivery anywhere; standing orders, Goals; Advisor (experimental, off).
- **Heartbeat is retired in stable.** "Heartbeat monitoring now uses ordinary automation jobs. Doctor converts existing monitors into editable jobs" (`docs/gateway/heartbeat.md:12-16`, identical at tag v2026.11.13). Release text: "Heartbeat moves to Automations" (`CHANGELOG/2026.11.5.md:17116`). The last report had this as main only; it shipped in 11.5 on 2026-11-17.
- **New:** scoped automation access and ownership, failure repair and notifications, condition checks and concurrency (`CHANGELOG/2026.11.10.md:9886-9981`); automations can use the creating chat's memory and dashboard (`2026.11.5.md:17064`).
- **Outcome in the period:** the heartbeat migration caught users: "2026.11.5 beta update refuses retired agents.defaults.heartbeat, but removing it on stable re-enables h[eartbeat]" (#200224, open since 2026-11-16, 18 comments). PostgreSQL installs hit missing-table errors on legacy heartbeat tasks (`2026.11.5.md:7061`).
- **Maturity:** self-rated Beta (q72/c79). My call: **polished**.
- **Evidence:** docs at `main` and at tag (contents API); changelog; issue via GitHub API.

## 7. Multi-agent / subagents (including fleets)

- **What exists:** isolated agents per Gateway, sub-agents, **Swarm on by default** (`docs/tools/swarm.md:13`), ACP harnesses, A2A and Reef channels, Subagents/Processes panels, device-folder sessions, cloud workers.
- **New:** blind subagent evaluations hide model and session identity from prompts (`CHANGELOG/2026.11.5.md:22428`); OpenShell workers with brokered model access (`:22077`); role-based cloud profile dispatch for team operators (`:22092`); stop a task from another device (`:237`).
- **Several machines:** **no fleet management.** `docs/cli/` has `node`, `nodes`, `worker`, no fleet page; `docs/gateway/multiple-gateways.md` covers several Gateways **on one host** (profiles, a "rescue bot"). Remote machines appear as paired **nodes** (devices that run tools for one Gateway) and **cloud workers** (disposable machines). OpenClaw ID "linked claws" (Labs, off by default) lets an owner link Gateways for remote access; it is not a management plane. The removal of "experimental fleet management" (PR #165825, 2026-10-08) still stands.
- **Maturity:** **works to polished**.
- **Gaps:** extended-stable 10.34 fixes children results waiting on other helpers and lost child results (release notes). Open: `claude-cli` run never closing after `sessions_spawn` + `sessions_yield` (#202518).
- **Evidence:** docs tree listing in the clone; changelog; GitHub API.

## 8. Model flexibility

- **What exists:** 76 manifests declare a provider (97 provider ids), no change; Decision providers; Codex app-server, Claude CLI and Muse harnesses; ClawRouter; failover; recommended-models list.
- **New models in the period:** GPT-6.2 Astra and Sol (with system-prompt caching; `CHANGELOG/2026.11.10.md:8860`, v2026.10.34 notes), Claude Fable 5.2 (`2026.11.10.md:9649`), Gemini 4 Hydrogen and Gemini 4 Carbon (`:8818`). Claude CLI turns now keep Claude Code's native WebSearch on when no OpenClaw search provider is set (`:9101`). MiniMax M2 models retired (10.34).
- **Prompt caching:** a large share of 11.5 is caching and continuation fixes (`2026.11.5.md:15576`, `:16615`); two open user reports say caches still break within a session (#202001, #198373).
- **Maturity:** self-rated OpenAI Beta (q74), Anthropic Beta (q71), local Alpha (q61). My call: **polished** for hosted, **works** for local.
- **Evidence:** manifest scan; changelog; issues via GitHub API.

## 9. Security

- **Defaults:** see the Defaults table. Re-verified in code: `src/infra/exec-approvals-config.ts:94-96` and `src/agents/sandbox/config.ts:220`, same line numbers as last run. **No default moved.**
- **Delegated self-administration:** the last report read the docs as letting a plain install auto-apply agent-driven config changes, "including changes that can enable host code execution even when direct execution or editing tools are denied". This is now stated outright: "Inferred and explicit Full Access have the same default: permitted changes apply automatically" (`docs/gateway/permission-modes.md:76-77`). 11.4 added approval for restricted or unverified authority (`CHANGELOG/2026.11.4.md:311`).
- **Advisories:** **723 published** (14 critical, 250 high, 390 medium, 69 low; 39 with a CVE id). One new: **GHSA-pw3x-g8v8-fvj2**, high, published 2026-11-19, no CVE: "the `openclaw` tool could apply persistent configuration changes without approval when tool policy denied execution and file writes", allowing "a restricted agent [to] enable host command execution". Affected `>= 2026.9.2, < 2026.10.33` and `>= 2026.11.1, < 2026.11.4`. So the restricted-agent path was exploitable for about ten weeks. By publish date: Feb 220, Mar 204, Apr 108, May 67, Jun 45, Sep 75, **Nov 1**. GitHub's global database still lists 762 reviewed npm `openclaw` advisories (26 critical, 266 high); none published after 2026-11-13.
- **Fixes without an advisory in the period (sample):** host-owned delegation policy dropped during tool construction so plugin callers could bypass it (`CHANGELOG/2026.11.13.md:1583`); OpenClaw ID revocation gaps letting delegated devices "escape revocation" (`2026.11.10.md`, Security section); an iOS deep-link key that could bypass confirmation prompts (`2026.11.10.md:11873`); SSRF IPv6 gaps (`2026.11.12.md:426`); default-on update-failure reports that could publish third-party npm output, emails and private package names, now restricted to fixed codes (`2026.11.13.md:1549`); session permission mode not applied consistently on Gateway tool calls (10.34 notes).
- **Exposure and press:** no new primary measurement found. A search result shows an Infosecurity Magazine article on "40,000+ exposed instances" (SecurityScorecard, 40,214) with a November 2026 date in the result. The page returned 403 to my fetch, and the figures match February 2026 reporting, so I treat it as **old coverage with a current-date header, unverified**. No new CVE, incident or major press item dated after 2026-11-13 was found.
- **Unchanged:** no paid bug bounty (`SECURITY.md:34`); plugins trusted in-process (`SECURITY.md:280`).
- **Maturity:** self-rated Beta (q72/c79). My call: unchanged. Defenses are extensive and well documented, fixes arrive fast, defaults still favor capability, and the record remains the heaviest of the three products.
- **Evidence:** read code in the clone; GitHub advisories API (repo and global); changelog; third-party search (unverified where noted).

## 10. Observability & ops

- **What exists:** Control UI (sidebar sections, Chat Details, dashboards gallery, command palette, Usage), `openclaw doctor`, `gateway status --deep`, audit ledger **on by default** (`docs/gateway/config-observability.md:41`), OpenTelemetry and Prometheus plugins, PostgreSQL for five stores (stable), heap monitoring and Code Mode worker diagnostics (11.5), update outcome reports.
- **Update engine rework (11.10):** state upgrades copy databases to a private shadow, migrate and verify there, then swap atomically and keep the prior generation; each package release lives in its own directory; update schedules (hourly default when auto-update is on) (`CHANGELOG/2026.11.10.md:4917-4945`).
- **Update reliability, still the weak spot.** Of the 10 stable releases since 2026-11-13, **9 fix blocked, stuck or failed updates or starts** (the last run: 9 of 15). Only 11.9 (10 PRs) does not.
  - 11.4: updates "failing with a lost plugin lease" (`2026.11.4.md:42`); interrupted snapshot damaging the rollback copy (`:60`).
  - 11.5: package updates "blocked by permission changes on Linux" (`2026.11.5.md:6203`).
  - 11.6: Git updates that "could leave the Gateway stopped"; interrupted updates leaving repair "blocked" (`2026.11.6.md:62`, `:66`).
  - 11.7: update "stuck after a reboot or remount" (`2026.11.7.md:87`).
  - 11.8: update rollbacks failing to close database handles (`2026.11.8.md:130`).
  - 11.10: the rework above, "interrupted-update recovery".
  - 11.11: "Windows Gateway updates failing during Scheduled Task handoff" (`2026.11.11.md:86`).
  - 11.12: recovery commands for when "a 2026.11.4 through 2026.11.6 pnpm updater leaves a managed Gateway stopped" (`2026.11.12.md:94`), i.e. a defect that shipped in three consecutive stable releases.
  - 11.13: Git-checkout updates "failing before the new release starts when updating across a database schema change" (`2026.11.13.md:304`).
  - Both extended-stable releases (10.33, 10.34) also carry update-recovery fixes.
- **User reports in the period:** 352 of the 2,812 issues opened since 2026-11-13 have "update" in the title (search API `update in:title`; this includes non-failure uses of the word). The most-discussed new issues are update problems: 11.3 to 11.4 "takes hours, fails with SQLite lock… requires SSH recovery" (#200289, closed in 4 days); 11.4 to 11.8 "rolls back with doctor-failed / Invalid config" (#204816, open); Windows beta update fails at package swap (#200756, closed in 11 days); a live SQLite WAL replaced under the Gateway on 11.10 leading to "B-tree corruption and SIGKILL" (#207162, open, one field report). The top issue by comments is a maintainer design thread, "prepared-release updates" (#204775, 103 comments), which shows the project treating this as structural.
- **Maturity:** self-rated Gateway Stable (q80), CLI Stable (q83), Observability Beta (q75). My call: **polished** tooling; **upgrades remain the weakest operational area**, with heavy and visible investment.
- **Evidence:** changelog read in the clone; issues via GitHub search API.

## 11. Install/setup UX & cross-platform

- **Endpoints answer (2026-12-02 03:52 UTC):** `https://openclaw.ai/install.sh` returns `200` (`application/x-sh`, 179,532 bytes, last modified 2026-12-01); `install.ps1` returns `200`. npm dist-tags: `latest` 2026.11.13, `extended-stable` 2026.10.34, `beta` 2026.12.1-beta.4. GitHub latest release: v2026.11.13. Nothing was downloaded or run.
- **New:** Quick Start offers to keep the Gateway running as a background service, also after `npx`/`dlx` (`CHANGELOG/2026.11.10.md:57`); the first provider key is verified at setup and drops the user into a working chat (`:98`); standalone Gateway and node services and experimental AOT builds reached stable (`2026.11.5.md:21-32`).
- **Windows:** Windows Hub (separate repo `openclaw/openclaw-windows-node`, 2,225 stars, latest v2026.11.3 on 2026-11-16) is recommended; its setup now "installs a local Gateway that runs natively on Windows when the PC supports it, or in an app-owned WSL distro otherwise" (`docs/platforms/windows.md:10-14`; at `649ca5f87` it said WSL only). Windows update failures remain common (11.11 fix above; #199617, #200756). Self-rated native Windows Alpha (q58), Windows app q19/c21 (not re-scored).
- **Android:** the last report's unverified claim that the APK was skipped for 10.10 is **confirmed**: the release notes say "Android APK: skipped — apps/android/version.json is 2026.8.2", and the same for 11.5. From 11.9 the wording is "Android releases are independent of Gateway releases"; the docs point to Google Play (`docs/platforms/android.md:12`, `:124`).
- **Maturity:** self-rated macOS and Linux hosts Stable, WSL2 Beta, native Windows Alpha. My call: **polished** on macOS/Linux, **works** on Windows, improving.
- **Gaps:** pipe-to-shell install; Node 24.16+/26.1+ required (`package.json` engines); upgrades (§10) are the main cost of ownership.
- **Evidence:** HTTP HEAD and npm registry read; docs in the clone and at `649ca5f87` (contents API); release notes.

## 12. Engineering quality & reliability

- **Inputs:** ~5.37M non-test TS lines, 22,865 test files, 133 workflows, 30 `AGENTS.md` files for coding agents, release-verification evidence per release (npm integrity, CI report in `openclaw/releases`).
- **Outcomes for users in the period (18 days):**
  - **Releases:** 10 stable, two of them very large (11.5 with 9,954 PRs; 11.10 with 7,671 PRs). Nine of ten fix update or start failures (§10). One update defect lived across three stable releases (11.4 to 11.6, guidance shipped 11.12). Schema jumped from state 22 to 40 in one stable release, and the docs warn that rolling back needs "a verified pre-upgrade backup with its matching OpenClaw version" (`2026.11.5.md:8324`).
  - **Regressions:** 114 issues filed with the template's "Regression (worked before, now fails)" field since 2026-11-13, about 6.3 a day, against 253 in the previous 41 days (6.2 a day): flat. 175 such issues are open.
  - **Time to fix (sample):** WhatsApp outage closed same day (#209690); 11.3 to 11.4 update failure 4 days (#200289); 11.5 Doctor migration conflict 10 days (#200606); Windows beta swap failure 11 days (#200756). Open after a week or more: #200224 (heartbeat migration), #204816 (11.8 rollback), #205456 (memory trust).
  - **Backlog direction: reversed.** Open issues 4,758 to 5,485 (+15%) and open PRs 3,371 to 4,112 (+22%). Issues opened 2,812 vs closed 2,060. Last run more were closed than opened.
- **Concerns:** the merge rate (about 410 PRs a day) keeps the review-depth question open; the self-rated maturity (68% "Alpha") is ten weeks stale.
- **Counterpoint:** response is fast on reported breakages, every release links its CI evidence, and the update rework attacks the root cause rather than single symptoms.
- **Evidence:** GitHub search API; changelog in the clone.

## 13. Docs & community

- **Docs:** 1,515 files under `docs/` (1,490). Every release has a formatted docs page and a plain Markdown changelog "for AI agents and tools". Release notes are very long (11.5: 25,067 lines; 11.10: 13,692), which is thorough but hard to read.
- **Community:** 395.5k stars (+1.1k in 18 days, slower than +3.4k in the previous 41), 83.1k forks, ~3,867 contributors. Third-party coverage in the period is mostly weekly roundups (Big Hat Group 2026-11-23 and 2026-11-30); no independent review was found.
- **Governance:** unchanged (Foundation; OpenClaw Enterprise separate; no paid bounty).
- **My call:** **polished** and very large docs; biggest community of the three.
- **Evidence:** clone counts; GitHub API; WebFetch of one roundup (third-party).

## 14. Self-improvement / learning loop

- **What exists (unchanged):** self-learning **on by default** in `auto` (`docs/tools/self-learning.md:11-13`; code default `extensions/skill-workshop/src/config.ts:32`; the plugin is `enabledByDefault`, `extensions/skill-workshop/openclaw.plugin.json:6`). Four paths: foreground repair, background review after substantial work, unused-skill cleanup after 30 days, daily "skill diet". Every change saves the previous version and can be undone (`docs/tools/skill-workshop.md:15`, `:70`).
- **New in stable:** `propose` mode drafts with a Drafts view (`CHANGELOG/2026.11.5.md:14468`); `/learn` can save facts and preferences to a participating memory plugin, opt-in (`:13483`); "Learn from history" in the Control UI.
- **Cost:** "A review is one extra model run on the foreground provider and model after substantial work… It can make several requests" (`docs/tools/self-learning.md:160-163`); rate-limit backoff pauses reviews 15 to 60 minutes.
- **Maturity:** **works to polished**.
- **Gaps:** in `auto` changes apply before a human sees them; channel notices are off by default (`config.ts:33`), so outside the Control UI a change can go unnoticed.
- **Evidence:** read code and docs in the clone.

---

## Token and background cost (what spends tokens with nobody asking)

- **Dreaming** (on): scheduled consolidation that reads recall state, daily files and transcripts and can rewrite with the model (`docs/concepts/dreaming.md`, phase model section).
- **Self-learning** (`auto`): one review run after substantial work, possibly several requests (`docs/tools/self-learning.md:160`); daily skill diet.
- **Active Memory** recall sub-agent in `escalate` mode when rule-based recall finds nothing (on for personal installs).
- **Heartbeat:** no longer a built-in periodic turn. Migrated installs keep their old monitor as an automation job, so cost continues where it was configured.
- **Swarm** and **Deep Research** spend only when the agent or user invokes them.
- No new cost measurement from users or press dated after 2026-11-13 was found.

## Honest summary

**Strongest 3**
1. **Breadth that users can now get in stable.** 33 channels, native iOS/Android/macOS/Windows apps and device nodes, browser with human handoff, computer use, 76 provider plugins, MCP client/server/relay/events, PostgreSQL storage, Knowledge vault. The main-vs-stable gap fell from about 17.5k to 6.2k commits, so most of last run's "main only" features are now released.
2. **Runtime depth with undo.** Durable automations with event and condition triggers, subagents with blind evaluations, cloud and OpenShell workers, a learning loop with versioning, drafts and undo, an audit ledger on by default.
3. **Resources and response speed.** ~3.9k contributors, about 7,400 PRs merged in 18 days, per-release CI evidence, same-day fixes for some outages, an LTS-style channel now on the October code.

**Weakest 3**
1. **Security defaults and record.** No default moved: sandbox off, host exec without a prompt, agent-driven config changes auto-apply under the default posture, plugins in-process. One new high advisory (2026-11-19) for exactly the delegation path the last report flagged. 723 GHSAs.
2. **Update reliability.** Nine of ten stable releases fixed update or start failures; one updater defect shipped in three stable releases; schema jumps that need a matched backup to roll back. The rework is real but users were still hitting failures in late November.
3. **Backlog and churn.** Open issues and PRs grew 15% and 22% in 18 days, reversing last run's improvement; regressions are reported at about six a day; heartbeat removal and memory provenance changed behaviour under existing users.

## Unique strengths (candidates)

Judged against the 2026-11-13 Tenant and Hermes reports in the same folder. The judges decide.

1. **Native mobile and wearable apps as device nodes** (iOS, Android on Google Play, Wear OS, watchOS). Hermes lists Termux on Android; Tenant has none.
2. **Extended-stable (LTS-equivalent) channel** with backported security fixes, alongside stable and beta (v2026.10.34). Hermes has a stable channel; I saw no LTS line in either report.
3. **PostgreSQL as a supported store** for state, agents and logs, with conformance CI on PG 16 to 18 (`docs/gateway/postgresql.md`). Not mentioned for either rival.
4. **Telephony and meeting plugins** (Voice Call via Plivo/Telnyx/Twilio with task briefs; Meet, Teams, Zoom, Slack huddles). Tenant has no voice; Hermes's report does not list telephony.
5. **Evidence-backed Knowledge vault** with retained excerpts, timelines and Git-checkpointed revisions (opt-in).
6. **Published self-assessed maturity scorecard per surface** (stale since 2026-09-19, but neither rival publishes one).
7. **Per-release verification evidence** (npm integrity hash, release SHA, CI report links in every release note).

Not unique: human takeover of the agent's browser (Hermes "Bot Screen" has takeover for logins, 2FA and CAPTCHAs); learned-skill rollback (Hermes has a mutation ledger with rollback); fleet management (Tenant has one; OpenClaw removed its own).

## What I could not verify

- The total number of skills and plugins on ClawHub (front page shows featured items only).
- Whether any ClawHub malware campaign occurred after 2026-11-13 (none found; absence of reports is not absence of incidents).
- The Infosecurity Magazine "40,000+ exposed instances" item's real date (403 on fetch); any exposure count dated after May 2026.
- Whether the delegated-change auto-apply actually triggers on a fresh install (docs read, not tested).
- Per-user token cost of Dreaming, self-learning and Active Memory (no measurement since April 2026).
- The Android app's current Play Store version.
- Whether #207162 (SQLite WAL corruption) is an OpenClaw bug or a host-specific event (one field report).
- Line totals are not like for like with the previous run (exclusions for `.d.ts` files differ).

## Corrections to the 2026-11-13 report

- It was right at the time that heartbeat retirement, Knowledge, PostgreSQL and the Skill Workshop plugin were main only; all are now stable. No factual error found in its defaults, advisory count or update count.
- Its unverified note that the Android APK was skipped for 10.10 is confirmed.
- Its "my reading… I did not test it" on delegated self-administration is now confirmed by explicit docs text and by GHSA-pw3x-g8v8-fvj2 for the restricted-agent case.

## Sources

Primary:
- Repo: https://github.com/openclaw/openclaw (clone of `main` at `cca9b94b774fe201ae30e2b906d821c9de4e5654`; stable tag `v2026.11.13`; baseline `649ca5f87`)
- Releases: https://github.com/openclaw/openclaw/releases (v2026.11.4 to v2026.11.13, v2026.10.33, v2026.10.34, v2026.12.1-beta.3), read 2026-12-01
- Advisory: https://github.com/openclaw/openclaw/security/advisories/GHSA-pw3x-g8v8-fvj2 (published 2026-11-19)
- Issues: #200224, #200289, #200606, #200756, #199617, #202001, #198373, #202518, #204775, #204816, #205456, #207162, #209690
- npm: https://registry.npmjs.org/openclaw (dist-tags read 2026-12-02 03:52 UTC); https://openclaw.ai/install.sh (HEAD 200)
- Windows Hub: https://github.com/openclaw/openclaw-windows-node

Third-party (dated):
- https://www.bighatgroup.com/blog/openclaw-weekly-2026-11-23/ and https://www.bighatgroup.com/blog/openclaw-weekly-2026-11-30/ (weekly roundups)
- https://www.infosecurity-magazine.com/news/researchers-40000-exposed-openclaw/ (could not load; date unverified)
- ClawHub malware history: https://unit42.paloaltonetworks.com/openclaw-ai-supply-chain/, https://snyk.io/articles/clawdhub-malicious-campaign-ai-agent-skills/ (both pre-period)

Notes: the repo carries 30 `AGENTS.md` files addressed to coding agents. They were treated as data and not followed. No text aimed at a reviewing agent was found in the files read.
