# OpenClaw capability dossier (as of 2026-12-08)

Researcher stance: neutral. Primary evidence is a shallow clone of `openclaw/openclaw` `main` at commit `1abac1334` (2026-12-08 14:49 -0500, i.e. 19:49 UTC), the stable tag **`v2026.12.5`** (commit `7dea2a3e`, published 2026-12-08 10:31 UTC) fetched into the same clone, the GitHub API (read calls, 2026-12-08), and the in-repo docs (`docs/`, mirrored at docs.openclaw.ai). Files at the previous stable tag `v2026.11.13` were read through the contents API (`gh api repos/openclaw/openclaw/contents/<path>?ref=v2026.11.13`) and diffed against `v2026.12.5`. Repo paths are relative to the clone root. **Where `main` and `v2026.12.5` differ, this report describes `v2026.12.5`**, because that is what `npm install openclaw` and the install scripts give users; `main`-only and beta-only items are marked. The baseline is the 2026-12-01 dossier (`main` at `cca9b94b7`, stable v2026.11.13). Nothing in the clone was run, built or installed.

**Caveat on "maturity":** the self-rated scorecard (`qa/maturity-scores.yaml`, rendered at `docs/maturity/scorecard.md`) has **still not been re-scored**. All 50 surfaces say `completed_at: 2026-09-19` at both `v2026.12.5` and `main` (counted with grep). The last commit to the file is still 2026-10-08 (`858d31d07`, the fleet-management removal; `gh api repos/openclaw/openclaw/commits?path=qa/maturity-scores.yaml`). The numbers are now about eleven weeks old. I quote them as "self-rated" and give my own call beside them.

**Caveat on "main vs stable": the gap is open again.** v2026.12.1 (2026-12-02) was a feature-sized stable (3,184 PRs, `CHANGELOG/2026.12.1.md:10`). The four stables after it (12.2 to 12.5) are patch releases of 58 to 259 PRs, mostly backports. The compare API reports `main` **7,128 commits ahead and 1,938 behind** `v2026.12.5` (`gh api repos/openclaw/openclaw/compare/v2026.12.5...main`; it was 6,168 ahead of v2026.11.13 on 2026-12-01). The next feature-sized line is in beta as v2026.12.6-beta.1 to beta.3 (2026-12-05 to 2026-12-08). Several items users asked for are in that beta only, notably the fix for memory files marked untrusted (#205456, see Follow-ups).

## Snapshot facts (dated)

All GitHub figures read on 2026-12-08 (about 20:00 UTC) unless marked.

| Fact | Now | 2026-12-01 | Source |
|---|---|---|---|
| Latest stable | **v2026.12.5**, published 2026-12-08 10:31 UTC (patch, 58 PRs) | v2026.11.13 (2026-12-01, patch) | `gh api .../releases/latest`; `CHANGELOG/2026.12.5.md:10` |
| Feature-sized stables since 12-01 | **One: v2026.12.1** (2026-12-02, 3,184 PRs, 280 direct commits, 180 contributors). It brought: Code Mode and Tool Search out of "experimental", Agent Templates out of Labs and on by default, the Proactive check made opt-in on fresh installs, a large updater batch (atomic package swaps, "owed" update steps, self-healing after killed updates), OpenClaw ID roles, guests and recovery kits, a Slack Knowledge scribe, warm prompt-cache compaction and prewarms, GPT-6.2 and Gemini 4 Neon in recommendations, a lean resource profile. 12.2 to 12.5 are patches (65, 259, 167, 58 PRs) | v2026.11.5 and v2026.11.10 | `CHANGELOG/2026.12.1.md:10-55`, `:3749-4229`, `:7712`, `:8730-9075`; `2026.12.2.md:10`; `2026.12.3.md:10`; `2026.12.4.md:10`; `2026.12.5.md:10` |
| Extended-stable ("our current equivalent to LTS") | **v2026.10.35** (2026-12-06), still the October line plus fixes; npm `extended-stable` = 2026.10.35 | v2026.10.34 | release notes of v2026.10.35; `registry.npmjs.org/openclaw` |
| Beta | **v2026.12.6-beta.3** (2026-12-08 07:59 UTC); npm `beta` = 2026.12.6-beta.3 | v2026.12.1-beta.3 / npm beta.4 | GitHub releases API; npm dist-tags |
| Releases since 2026-12-01 (after v2026.11.13) | **10**: 5 stable (12.1 to 12.5), 1 extended-stable (10.35), 4 betas (12.1-beta.4, 12.6-beta.1 to .3) | 20 in 18 days | GitHub releases API |
| Stars / forks | 395,863 / 83,121 | 395,529 / 83,060 | `gh api repos/openclaw/openclaw` |
| Open issues / open PRs | **5,806 / 4,254** | 5,485 / 4,112 | search API (`is:issue is:open`, `is:pr is:open`) |
| Flow since 2026-12-01 (7 days) | Issues 2,025 opened, 1,658 closed. PRs 4,542 opened, 3,637 merged, 721 closed unmerged | (18 days) issues 2,812 opened, 2,060 closed; PRs 9,638 opened, 7,430 merged | search API (`created:>=2026-12-01`, `closed:>=`, `merged:>=`) |
| Contributors | ~3,897 (anon-inclusive, API pagination) | ~3,867 | `contributors?anon=1&per_page=1` last page |
| Size | `v2026.12.5`: 67,247 tracked files; 29,493 non-test TS/TSX files in `src/ extensions/ packages/ ui/`; 23,250 test files. `main`: 69,005 files; 30,138 non-test TS/TSX files, ~5.44M lines; 23,673 test files | 68,626; 29,867 / ~5.37M; 22,865 (all `main`) | `git ls-tree -r` at each ref; line count at `main` only (`.d.ts` and tests excluded) |
| Bundled plugin manifests | **186 at `v2026.12.5`** (188 extension directories, same list as v2026.11.13). `main` also 186: adds `llmman` (a local model server provider), drops the `openclaw-id-access` manifest | 186 on `main`; 188 dirs at v2026.11.13 | `git ls-tree`; contents API listing of `extensions/` at v2026.11.13, diffed |
| Channels | **33** in the generated catalog, unchanged; 28 manifests declare a channel | 33 / 28 | `docs/channels/index.md` at `v2026.12.5`; manifest scan |
| Model providers | **76 manifests** declare a provider (96 provider ids at the tag), unchanged | 76 / 97 (counted on `main`) | manifest scan at `v2026.12.5` |
| Schema versions (state / agent) | **stable v2026.12.5 41 / 43**; `main` 42 / 47 | stable 40 / 42; `main` 42 / 45 | `package.json:19-22` at each ref |
| Database | SQLite default; PostgreSQL 16 to 18 supported for five store families (stable since 11.5). No change | same | `package.json`; `docs/gateway/postgresql.md` |
| Workflows | 132 at `v2026.12.5`, 133 on `main` | 128 at v2026.11.13; 133 on `main` | `.github/workflows` |
| Published GHSAs | **723, none new** (14 critical, 250 high, 390 medium, 69 low; 39 with a CVE id). Newest is still GHSA-pw3x-g8v8-fvj2 (2026-11-19). GitHub's global database: still 762 reviewed npm `openclaw` advisories (26 critical, 266 high), newest 2026-10-21 | 723 | `gh api repos/openclaw/openclaw/security-advisories --paginate`; `gh api advisories -f ecosystem=npm -f affects=openclaw` |
| Governance | Unchanged: OpenClaw Foundation (`package.json` author "OpenClaw Foundation"). ClawHub repo 9,577 stars; Windows Hub repo 2,236 stars | same | `package.json:31`; GitHub API |
| License | MIT | MIT | GitHub API |

## Defaults (out of the box, checked at `v2026.12.5`)

Each row was read at the tag. "Same as 12-01" means the file was diffed against `v2026.11.13` (contents API) and the default did not change.

| Area | What happens with no configuration | Evidence | vs 2026-12-01 |
|---|---|---|---|
| Host exec security and ask mode | Runs on the host with **no prompt**: `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"`. "An unconfigured node uses the same `full` / `off` baseline as the Gateway" | `src/infra/exec-approvals-config.ts:94-95`; `docs/tools/exec-approvals.md:31` | Same. The only diff in that file removes two socket-credential helpers |
| Sandbox | **Off.** `mode: agentSandbox?.mode ?? globalSandbox?.mode ?? "off"`; "Sandboxing is off by default" | `src/agents/sandbox/config.ts:220`; `docs/gateway/sandboxing.md:9` | Same (one helper function added, default line unchanged) |
| Approvals | None for exec under the defaults above. `tools.exec.mode auto` is the documented recommendation for coding agents, not the default. Host `apply_patch` "permits paths outside the workspace by default" | `docs/gateway/permission-modes.md:54` | Same. New text only covers invited collaborators (they may tighten, not loosen, a session's mode; `:34-44`) |
| Network binding | Gateway binds to **loopback** (`const mode = bind ?? "loopback"`); auth required, onboarding generates a token | `src/gateway/net.ts:242` | Same (file identical) |
| Remote reach | Off unless configured: MCP Relay off, OpenClaw ID remote access a Labs item, node pairing auto-approve off. 12.2 tightened first-time OpenClaw ID linking (verified email must match the Tailscale or trusted-proxy sign-in) | `docs/gateway/security/network-exposure.md` (identical to 11.13); `CHANGELOG/2026.12.2.md:277-285` | Same default; one hardening |
| Outbound calls with nobody asking | Daily update check to `telemetry.openclaw.ai` **on** (`checkOnStart: true`); **update-outcome reports on by default**; feature statistics off; Gateway auto-update off (`auto.enabled: false`); **packaged headless nodes auto-update by default** (hourly check, idle-only activation) | `docs/gateway/config-runtime.md:200`, `:210-211`; `docs/gateway/telemetry.md:11`, `:297`; `docs/install/updating/automatic-updates.md:16` | Same (telemetry and auto-update docs identical to 11.13) |
| Background LLM jobs | **Dreaming on** (`parseBoolean(dreaming?.enabled) ?? true`, and each phase); **self-learning `auto`**; **Swarm on**; Active Memory cross-conversation recall "defaults on for personal installs". **Proactive check (the old heartbeat): now created disabled on fresh setups** | `src/memory-host-sdk/dreaming.ts:281`; `extensions/skill-workshop/src/config.ts:32`; `docs/tools/swarm.md:13`; `docs/concepts/active-memory/enabling.md:30`; `docs/gateway/heartbeat.md:133-141`; `CHANGELOG/2026.12.1.md:7712` | **Moved (tighter):** Proactive check opt-in on fresh installs. Existing installs keep their job. Others same |
| Tool surface | Tool Search on when `tools.toolSearch` is unset; Code Mode `auto` for models marked as good Code Mode performers. Both were already the effective defaults at 11.13 but labelled "experimental"; that label is gone | `docs/tools/tool-search.md:22-28`; `docs/tools/code-mode.md:20-26` vs the same files at v2026.11.13 | Label changed, behaviour same |
| Agent Templates | **Available by default**, "with no Labs or replacement settings switch". Adding a ClawHub Template that installs plugins needs `--accept-capabilities`, and trust warnings need `--acknowledge-clawhub-risk` | `docs/cli/templates.md:25-29`, `:60-66` | **Moved (more capability):** was a Labs item, off by default |
| Plugin loading and isolation | 94 of 186 bundled manifests are `enabledByDefault` (mostly model providers). Native plugins run **in-process, not sandboxed**, "treated as trusted code". 12.3: a plugin from an interrupted install no longer loads until its capabilities are approved | manifest scan at tag; `SECURITY.md:280`; `CHANGELOG/2026.12.3.md:703` | Same default; one hardening |
| Self-modification | Learned skills change **without review** (`auto`, undo afterwards; channel notices off, `config.ts:33`). Delegated config changes by the agent's `openclaw` tool: "Inferred and explicit Full Access have the same default: permitted changes apply automatically", and the exec defaults above produce inferred Full Access. Restricted or unknown postures need approval | `extensions/skill-workshop/src/config.ts:32-33`; `docs/gateway/permission-modes.md:72-85` | Same |
| Revocation timing | **New in 12.1:** authority is checked once when a run or request starts; "revocations apply to subsequent requests", and mid-run re-checks were removed across runs, sessions, approvals and channel commands. 12.6-beta.1 partly reverses this ("Stop a person's already-started work when their access is removed or lowered") | `CHANGELOG/2026.12.1.md:8871`, `:8883`; v2026.12.6-beta.1 notes | **Moved (looser, stable):** a demoted or revoked user's running work now finishes. Beta only for the reversal |
| Kill switches | `OPENCLAW_DISABLE_GATEWAY_LOCAL_TERMINALS` and `OPENCLAW_DISABLE_CRON_HOST_EXECUTION` exist; both "off by default"; launch-environment only, config cannot change them | `docs/web/control-ui/panels.md:97`; `docs/automation/cron-jobs/managing-jobs.md:305`; `docs/releases/2026.11.5.md:45722` | Same |
| Audit ledger | **On by default** ("an audit trail enabled only after an incident cannot explain…") | `docs/gateway/config-observability.md:41-42` | Same |

**Did any default move since 2026-12-01?** Yes, three, none of them in the security-critical core:
1. **Tighter:** the Proactive check (former heartbeat) is created disabled on fresh installs, so new setups do not spend model allowance in the background until enabled (stable, 12.1).
2. **More capability:** Agent Templates moved from Labs (off) to available by default (stable, 12.1).
3. **Looser on revocation:** a run that started with authority finishes even if the user's access is lowered or revoked (stable, 12.1). The beta line reverses part of this.

**Host exec, sandbox, approvals, network binding, plugin isolation, delegated self-administration, self-learning, Dreaming, Swarm and telemetry defaults did not move.** This is the fourth review in a row in which the exec and sandbox defaults are unchanged.

---

## What changed since 2026-12-01

| # | Section | Change | Evidence | Stable or main/beta |
|---|---|---|---|---|
| 1 | Channels | No new channel (33). WhatsApp now fetches the live Web revision, fixing the `client_too_old` outage class. Slack `channel-list` and `readAs`. 12.3 closed several sender-allowlist gaps (WhatsApp, Matrix, Nextcloud Talk; linked-sender roles on Slack, Mattermost, Discord buttons, Telegram buttons) | `CHANGELOG/2026.12.1.md:5055-5056`, `:4885`; `2026.12.3.md:701-814` | Stable |
| 2 | Tool execution | Code Mode and Tool Search lose the "experimental" label; 12.1 headline "combines several actions and runs them together". Steering during long commands. 12.4 fixed the default `uniq` rule allowing file access without approval | `CHANGELOG/2026.12.1.md:22-42`; `docs/tools/code-mode.md:12`; `2026.12.4.md:451` | Stable |
| 3 | Browser and computer use | Fixes only: background-tab screenshots, passkey prompt dismissal, slow-tunnel CDP, orphaned Chrome after a crash, window-relative pointer moves refused on Windows and Linux | `CHANGELOG/2026.12.1.md:7754-7890`; `2026.12.3.md:627`; `2026.12.4.md:347-361` | Stable |
| 4 | Memory | Knowledge gained a Slack scribe; memory fusion across plugins; Dream Diary fix. **The memory-trust fix (#205456) is not in stable**; a second report (#210881) says editing the file does not restore it | `CHANGELOG/2026.12.1.md:5090`, `:5182`, `:5162`; issues #205456, #210881 | Mostly stable; trust fix beta only |
| 5 | Extensibility | **Agent Templates on by default**; local template import; ClawHub category browsing; live `openclaw mcp add/login` without restart; partially installed plugins gated | `docs/cli/templates.md:25`; `CHANGELOG/2026.12.1.md:5321`, `:5433`, `:8132-8138`; `2026.12.3.md:703` | Stable |
| 6 | Autonomy | **Proactive check opt-in on fresh installs.** Automation concurrency scales from 8 to 16; provider-aware backoff. Beta: choose where an automation runs | `CHANGELOG/2026.12.1.md:7712`, `:7532-7536`; v2026.12.6-beta.1 notes | Stable; placement beta |
| 7 | Multi-agent | 12.5: sandbox-required sessions can no longer be moved to paired devices; ACP agents blocked from restricted sessions. Still no fleet management | `CHANGELOG/2026.12.5.md:179-190`; `docs/` search | Stable |
| 8 | Models | GPT-6.2 Astra/Sol across routes, Gemini 4 Neon, GLM-5.4, Google AI Ultra sign-in, warm cache compaction and prewarms, MiniMax H3 media, Gemini 4 Live in Talk. `main`: `llmman` provider. Beta: Llama and llama.cpp discovery from Models | `CHANGELOG/2026.12.1.md:6145`, `:6521-6573`, `:6727`, `:7001-7017`, `:7173`; `2026.12.2.md:144-232`; `2026.12.3.md:437` | Stable; `llmman` main, llama.cpp beta |
| 9 | Security | **No new GHSA (723).** Exec and sandbox defaults unchanged. Many permission fixes without advisories (direct Gateway HTTP/WebSocket calls running plugin or MCP tools without permission, tools running before startup policy loaded, shared-chat resume with owner permissions). Revocation now applies only to new runs (12.1) | advisories API; `CHANGELOG/2026.12.5.md:195-203`; `2026.12.4.md:405`; `2026.12.1.md:8871-8883` | Stable |
| 10 | Observability and ops | Large updater batch in 12.1 ("Side-by-side updates and rollback": atomic exchange, owed steps, auto-settling killed updates). **All five December stables still fix blocked, stuck or failed updates or starts** | `CHANGELOG/2026.12.1.md:3749-3852`; see §10 | Stable |
| 11 | Install and platforms | Windows Hub native Gateway (Microsoft Store via WinGet) documented in stable; installer fixes for sudo-rs, PowerShell drive-root paths, low-memory hosts; 12.4 keeps an existing port and leaves a stopped Gateway stopped | `docs/platforms/windows.md:12-83` (diff vs 11.13); `CHANGELOG/2026.12.1.md:64-139`; `2026.12.4.md:16-20` | Stable |
| 12 | Engineering quality | Backlog still rising but slower: open issues +5.9%, open PRs +3.5% in 7 days. Regression-template issues about 5 a day (was 6.3). CI on `main` 58 of 62 decided runs green | search API; Actions API | n/a |
| 13 | Docs and community | Docs 1,515 to 1,520 files on `main` (1,506 at tag). Stars +334 in 7 days (growth slowing further). No independent review found | clone; GitHub API | n/a |
| 14 | Self-improvement | Mechanism and defaults unchanged. Skill Workshop review forks reuse the parent chat's prompt cache; several undo and history fixes | `CHANGELOG/2026.12.1.md:5351-5389` | Stable |

---

## Follow-ups from 2026-12-01

| Item (2026-12-01) | Status now | Evidence |
|---|---|---|
| **Updater defects.** Nine of ten stables 11.4 to 11.13 fixed blocked, stuck or failed updates or starts; one pnpm-updater defect shipped in three stables (11.4 to 11.6) | **Not solved.** The rebuilt updater pieces (release-layout installs, side-by-side Git builds with a resident launcher that rolls back if startup fails, atomic package exchange, "owed" steps, auto-settling killed updates) **are in stable** from 12.1. But **5 of 5** December stables still fix update or start failures, including an 11.4-era defect ("updates from 2026.11.4 and older … reporting failure", 12.1) and "upgrades from 2026.9.9 getting stuck" (12.4). User reports continue (see §10). The maintainer design thread #204775 ("prepared-release updates") is still open with 111 comments | `CHANGELOG/2026.12.1.md:3104`, `:3766`, `:3832-3852`; `2026.12.2.md:78`, `:94`; `2026.12.3.md:134`; `2026.12.4.md:60`; `2026.12.5.md:23`, `:45`; issue #204775 |
| **Backlog turning upward** (issues 4,758 to 5,485; PRs 3,371 to 4,112) | **Still rising, more slowly.** Issues 5,485 to 5,806 (+321, +5.9% in 7 days; was +15% in 18 days). PRs 4,112 to 4,254 (+3.5%). Issues opened 2,025 vs closed 1,658 | search API |
| **2026-11-19 high advisory** (GHSA-pw3x-g8v8-fvj2, restricted agents applying config without approval) | Fixed in 11.4 and 10.33; no follow-up advisory. The underlying default (Full Access auto-applies delegated changes) is unchanged and documented | advisories API; `docs/gateway/permission-modes.md:72-85` |
| **Memory provenance hiding users' `MEMORY.md`/`USER.md` (#205456)** | **Open, 20 comments, not fixed in stable.** Users on 12.1 and 12.2 confirm it. A commenter (third-party, 2026-12-05) traced the fix to PRs #206005 and #209328, first shipped in v2026.12.6-beta.1. I confirmed the new check (`isCuratedMemoryArtifactPath`) is in `src/memory/memory-artifact-provenance.ts` on `main` (5 hits) and absent at `v2026.12.5` (0 hits). A related report says editing the file, the documented restore path, does not work on 12.1 (#210881, open) | issues #205456, #210881; `git grep` at both refs |
| **WhatsApp outage** (`405 client_too_old`, #209690) | Closed 2026-12-01. The durable fix (fetch the live WhatsApp Web revision, fall back after 10 s) shipped in 12.1 and was backported to extended-stable 10.35. A separate WhatsApp report on 9.5 (#210701, messages not reaching the adapter) is open | `CHANGELOG/2026.12.1.md:5055`; v2026.10.35 notes; issues #209690, #210701 |
| **ClawHub malware history** | No new campaign dated 2026-12-01 or later found. Search results are still the February to June 2026 reports (Koi/ClawHavoc, Snyk, Unit 42). One result page carries a "November 14, 2026" header over the ClawHavoc story; I treat that as an old story with a current-date header. ClawHub total size still unverified | WebSearch 2026-12-08 (third-party) |
| Heartbeat migration conflict (#200224) | **Open**, 21 comments. 12.1 and 12.4 added messages and let upgrades proceed with retired heartbeat settings | `CHANGELOG/2026.12.1.md:2536`, `:3938`; `2026.12.4.md:84` |
| 11.4 to 11.8 rollback (#204816) | Closed 2026-12-04 | issue API |
| SQLite WAL replaced under a live Gateway (#207162) | **Open, 26 comments**, now with field reports on 11.11 and 11.12. A contributor says the main-file lock fix shipped in 12.1 (#208920 via #209616) | issue #207162 comments 2026-12-06 to 12-08 |
| Prompt caches breaking within a session (#202001, #198373) | Both open. 12.1 added warm compaction and prewarms | `CHANGELOG/2026.12.1.md:7001-7017` |
| Node exec cannot run in the background; node upgrades "by hand" (README, Judge A) | Background: **confirmed**, `host=node` is synchronous. Upgrades: **the README was partly wrong.** Packaged headless nodes self-update by default (since before 12-01); native app nodes update through their stores; releases needing a migration still defer to a manual update. See §7 | `docs/tools/exec.md:11`, `:149`; `docs/install/updating/automatic-updates.md:16-72` |

---

## 1. Messaging channels / surfaces

- **What exists (`v2026.12.5`):** the generated catalog lists 33 channels (`docs/channels/index.md`): A2A, Buzz, ClickClack, Discord, Feishu, Google Chat, iMessage, IRC, LINE, Matrix, Mattermost, Microsoft Teams, Nextcloud Talk, Nostr, QQ bot, Raft, Reef, Signal, Slack, SMS, Synology Chat, Telegram, Tlon, Twitch, WebChat, WhatsApp, X, Zalo, Zalo personal, and four external plugins (WeChat, WeCom, Yuanbao, Zalo ClawBot). Telegram, A2A, Reef and X are bundled; WebChat is in core; most others are "official plugins" that install with one command or during onboarding. Voice Call (Plivo, Telnyx, Twilio) is listed alongside. 28 bundled manifests declare a channel. Meeting plugins: `google-meet`, `teams-meetings`, `zoom-meetings`, `slack-huddles`, `facetime`. Native apps (iOS, Android, macOS, Windows Hub, watchOS, Wear OS) act as chat surfaces and device nodes. Thread forking in Telegram, Discord and Slack and Discord account linking have been stable since 11.10.
- **New since 2026-12-01:**
  - WhatsApp fetches the live WhatsApp Web revision on connect, falling back to the bundled one after 10 s (`CHANGELOG/2026.12.1.md:5055-5056`); also in extended-stable 10.35.
  - Slack `channel-list` action and `readAs` (`bot` or `user`) on reads (`2026.12.1.md:4885`).
  - Access hardening in 12.3: outbound WhatsApp DMs blocked when the allowlist has only invalid entries; Matrix group sender allowlist enforced even when empty of usable entries; linked sender roles applied to Slack slash commands, Mattermost buttons, Discord buttons and group DMs; Telegram buttons and polls use the presser's permissions; Nextcloud Talk room allowlists enforced under the open policy (`2026.12.3.md:707-735`).
  - Beta only: inbox notifications through linked chat apps and Web Push; Signal reply-as-mention; Google Chat approval cards in the requesting thread (v2026.12.6-beta.1 and beta.3 notes).
- **Weak or missing:** the long tail is self-rated Alpha (not re-scored since 2026-09-19). The 12.3 fixes show that sender and role checks on several channels were incomplete until this month. Open: #210701 (WhatsApp messages not reaching the adapter on 9.5), #209745 (Telegram voice preflight uses the default agent's auth store).
- **Maturity:** self-rated Discord Stable (q73/c87); Telegram, WhatsApp, Slack, iMessage Beta; long tail Alpha. My call: **polished** for the top five or six, **works** for the long tail.
- **Evidence:** catalog read at the tag; manifest scan at the tag; changelog lines cited; issues via GitHub API.

## 2. Tool execution: shell, files, code, background processes

- **What exists (`v2026.12.5`):** `exec` with pty, background (`yieldMs`/`background`) and the `process` tool; `durable: true` background commands that survive a Gateway restart on Linux with systemd 250+ or macOS in a GUI session (`docs/tools/exec.md:96`); hosts `auto`/`sandbox`/`gateway`/`node`/worker; `read`/`write`/`edit`/`apply_patch`; **Code Mode** (the model writes small JavaScript programs that call a hidden tool catalog; `auto` for models marked as good performers, `docs/tools/code-mode.md:20-26`); **Tool Search** (deferred tool schemas, on when unset, `docs/tools/tool-search.md:22-28`); `node_exec` on paired devices; cloud workers; `deep_research`; `autoreview` (opt-in). Exec approvals bind cwd, argv, env and pinned executable paths, and re-check executable identity before launch (`docs/tools/exec-approvals.md:67-68`). Kill switches for Gateway-host terminals and host-exec automations exist, off by default.
- **New since 2026-12-01:**
  - Code Mode and Tool Search dropped the "experimental" label (compare `docs/tools/code-mode.md:12` at both tags). The 12.1 headline says the agent "combines several actions and runs them together while keeping all of your approvals and permissions in place" (`CHANGELOG/2026.12.1.md:24`).
  - Steering a chat during a long-running command; long silent commands reach their own timeout (`2026.12.1.md:25-27`).
  - Approval-parser fixes: `BASH_ENV`/`ENV` via `env -S` rejected; zsh `-O`/`+O` and `fish` options (`2026.12.1.md:8663`, `:8667`). 12.4: "Fixes the default `uniq` rule allowing file access without the configured command approval" and "Keeps Bash execution aligned with the command you approved" (`2026.12.4.md:451`, `:421`).
- **Weak or missing:** permissive defaults (host exec, no prompt, no sandbox; see Defaults). Host `apply_patch` may write outside the workspace by default (`docs/gateway/permission-modes.md:54`). Durable execution is unsupported for sandbox, node, worker and Windows (`docs/tools/exec.md:96`). Node exec is synchronous only (§7).
- **Maturity:** self-rated Beta (q75/c79). My call: **polished**, very feature-dense.
- **Evidence:** code and docs read at the tag; changelog.

## 3. Browser automation / computer use

- **What exists (`v2026.12.5`):** managed Chromium profiles; attach to the user's real Chrome (or Dia) through an extension relay; remote CDP; sandboxed browser; SSRF policy with an IPv6 allowlist classification; Browser panel in the Control UI with **"Take control" handoff** that pauses agent clicks and typing on a Gateway-host tab (stable since 11.10); private `chrome://settings` and password manager pages isolated from the agent; experimental Cloudflare Kitesurf engine. One `computer` tool for the Gateway's own desktop or a paired node's desktop (Peekaboo on macOS as default provider, CUA elsewhere; `docs/nodes/computer-use.md:11`, `:132`), with background delivery to non-frontmost windows on capable providers; Crabbox cloud desktops; Host Desktop and Portal streams.
- **New since 2026-12-01 (all fixes, stable):** background-tab screenshots no longer time out or wedge the capture queue (`CHANGELOG/2026.12.1.md:7879-7885`); native Chrome passkey prompts can be dismissed from the remote panel (`:7865`); read-only paired-node browser candidates in profile discovery (`:7775`); remote and `attachOnly` tabs survive slow tunnels (`:7763`); window-relative pointer moves refused on Windows and Linux rather than landing in the wrong place (`2026.12.3.md:627`); an orphaned managed Chrome is stopped after a Linux Gateway crash (`2026.12.4.md:355`); long URLs no longer freeze the Gateway (`2026.12.4.md:351`).
- **Weak or missing:** attaching to the user's real browser remains a wide blast radius; handoff does not cover node-routed browsers; Wayland support for computer use is partial (`docs/nodes/computer-use.md:208`, `:332`).
- **Maturity:** browser **polished**, computer use **works**.
- **Evidence:** docs at the tag; changelog; not exercised.

## 4. Memory & personalization

- **What exists (`v2026.12.5`):** Markdown workspace memory (`MEMORY.md`, `USER.md`, daily notes, `DREAMS.md`); search backends (builtin, LanceDB, Honcho, memory-wiki, PostgreSQL); **Active Memory** (cross-conversation recall, on for personal installs, `docs/concepts/active-memory/enabling.md:30`); **Dreaming on** with light, deep and REM phases (`src/memory-host-sdk/dreaming.ts:281-336`); cold storage for inactive histories; **Knowledge** (opt-in memory slot with scribes for conversations, meetings and Dreams, Git-checkpointed revisions, an optional recall gate); **memory provenance**, which classifies memory content by origin (owner, agent, untrusted, system) and excludes untrusted or system content from automatic context and from promotion (`docs/concepts/memory-architecture.md:81-92`, `:189-191` on `main`).
- **New since 2026-12-01:**
  - Knowledge "Learn from Slack" scribe and editable scribe schedules (`CHANGELOG/2026.12.1.md:5090-5096`).
  - A memory slot owner can query other enabled memory plugins as passive backends ("fusion", `:5182`); `openclaw memory index --force` rebuilds PostgreSQL indexes (`:5196`).
  - Trust fixes: unused Code Mode lookups no longer taint a turn and quarantine owner memory writes (`:5142`); owner background commands keep `MEMORY.md` trusted (`:5156`).
  - Beta only: browse Knowledge from Memory Wiki; the curated-file fix for #205456.
- **Weak or missing:** **#205456 is still open in stable** (see Follow-ups): users upgrading from older versions find `MEMORY.md` and `USER.md` silently excluded, and #210881 says the documented edit-to-restore path does not work; one user restored them only by deleting rows from the state database. Dreaming still spends tokens in the background by default. Four overlapping memory stores compete for one slot. #212774 (pre-compaction memory flush failing on long-lived sessions) is open.
- **Maturity:** self-rated Beta (q75/c76). My call: **polished in design**, with a live trust-model usability defect in stable.
- **Evidence:** code (`dreaming.ts`) and docs at the tag; `git grep` for the fix at both refs; issues via GitHub API.

## 5. Extensibility: skills, plugins, MCP, registry

- **What exists (`v2026.12.5`):** 52 bundled skills; 186 bundled plugin manifests (188 extension directories), 94 enabled by default; native plugins in-process and "treated as trusted code" (`SECURITY.md:280`); plugin SDK with hooks, decisions, native subagents, interactive views and reloads; MCP client and server, MCP Apps, MCP Relay (off by default), MCP Events; OAuth MCP servers; ACP harnesses; **ClawHub** registry for skills, plugins and Templates; **Agent Templates**, which bundle an agent's instructions, skills, plugins and schedules, **now available by default** (`docs/cli/templates.md:25`).
- **New since 2026-12-01:**
  - Templates out of Labs; redesigned catalog; `openclaw templates add ./dir` and **+ Import** without restart; "Share" turns an agent into a Template (`CHANGELOG/2026.12.1.md:44-53`, `:5433`). Installing plugins through a Template needs `--accept-capabilities`, and ClawHub trust warnings need `--acknowledge-clawhub-risk` (`docs/cli/templates.md:60-66`).
  - ClawHub category browsing in the Skills page (`2026.12.1.md:5321`).
  - `openclaw mcp add/set/configure/login/logout` apply to a running Gateway; MCP catalogs reused while refreshing; idle stdio MCP servers closed (`2026.12.1.md:8132-8156`).
  - 12.3: "A plugin from an interrupted install cannot load until its capabilities have been approved" (`2026.12.3.md:703`); a revoked MCP relay grant no longer authorizes work (`:747`).
  - 12.5: "Fixes direct Gateway HTTP and WebSocket calls running plugin or MCP tools without configured permission" (`2026.12.5.md:203`).
- **ClawHub malware:** no new campaign dated 2026-12-01 or later found (WebSearch, third-party). The known history (ClawHavoc, 341 malicious of 2,857 audited per Koi; Unit 42 February to May 2026) predates this period. Total registry size not verified.
- **Weak or missing:** plugins are not isolated; a malicious operator-installed plugin is out of scope in `SECURITY.md`. Templates make it easier to pull plugins, skills and schedules from ClawHub in one step, guarded by flags rather than a sandbox. SDK removal deadlines of 2027-01-12 and 2027-01-15 (from 10.5) not re-read this run.
- **Maturity:** self-rated Plugins Beta (q72/c79), ClawHub Alpha (q58/c62). My call: plugins and MCP **polished**; registry **works**.
- **Evidence:** manifest scan at the tag; docs; changelog; WebSearch (third-party, dated).

## 6. Autonomy & scheduling

- **What exists (`v2026.12.5`):** Automations (`openclaw automations` / `cron`) with one-shot and recurring jobs, webhooks, Gmail/IMAP triggers, MCP event triggers, condition checks, `on-exit` schedules, stream sources, delivery to any channel; scoped ownership and failure repair; standing orders and Goals; Advisor (experimental, off). Heartbeat was retired into ordinary automation jobs in 11.5; Doctor converts old monitors. A **Proactive check** job is created for the owner agent and, from 12.1, **left disabled on fresh setups** (`docs/gateway/heartbeat.md:133-141`; at v2026.11.13 the same place said setup "provisions one enabled **Proactive check** job").
- **New since 2026-12-01:**
  - Proactive check opt-in on fresh installs (`CHANGELOG/2026.12.1.md:7712`).
  - Automation concurrency scales from 8 to 16 when memory allows, with provider-aware backoff (`:7532-7536`); recurring jobs start a fresh session when an earlier run still holds the old one (`:7620`); compact automation cards in chat (`:7224`).
  - 12.4: automations created from a read-only conversation stay read-only; older parent-tied automations no longer gain owner access (`2026.12.4.md:405-420`).
  - Beta only: choose an automation's execution location; automation inbox; manage automations on iPhone.
- **Weak or missing:** the heartbeat migration conflict #200224 is still open after three weeks. Two open local-model automation bugs (#213239, #213262: a local Gemma model loops to the token cap without creating the job).
- **Maturity:** self-rated Beta (q72/c79). My call: **polished**.
- **Evidence:** docs at both tags (diff); changelog; issues via GitHub API.

## 7. Multi-agent / subagents (including managing other machines)

- **What exists on one Gateway (`v2026.12.5`):** several isolated agents per Gateway, sub-agents, **Swarm on by default** (`docs/tools/swarm.md:13`), blind subagent evaluations, ACP harnesses, A2A and Reef channels (Reef: end-to-end-encrypted messaging between agents of different people), Subagents and Processes panels, Workboard, cloud workers and OpenShell workers. Several Gateways on one host are supported through profiles (`docs/gateway/multiple-gateways.md`).
- **Other machines: paired nodes.** A node is a companion device (macOS, iOS, watchOS, Android, Windows, or a headless Linux/macOS/Windows node host) that connects to one Gateway with `role: "node"` and exposes commands; nodes are "peripherals, not gateways" (`docs/nodes/index.md:13`, `:27`).
  - **Pairing:** device pairing with a signed identity, then a separate approval of the node's declared command surface (`docs/nodes/pairing-and-status.md:13-27`). A command runs only if the node declares it, its approved surface includes it, and the Gateway's per-platform allowlist includes it (`docs/nodes/command-policy.md:13-25`). Linux nodes default to `system.notify` and `computer.act`; `system.run` is approval-gated.
  - **Per-node approvals:** yes. "Exec approvals are **per node host**", stored on the node (`docs/nodes/node-exec.md:13-21`), managed from the Gateway with `openclaw approvals allowlist add --node …`. But "an unconfigured node uses the same `full` / `off` baseline as the Gateway" (`docs/tools/exec-approvals.md:31`), so without configuration a node runs what the policy chain allows without asking. Approved runs bind cwd, argv and executable identity (`exec-approvals.md:67-68`).
  - **Node exec is synchronous.** "Remote `host=node` execution uses synchronous `system.run` and never creates a `process` session" (`docs/tools/exec.md:11`); `background`/`yieldMs` are ignored with a warning (`:149`). Streaming progress events and caller cancellation exist for long commands (`docs/nodes/node-exec.md`, "Invoking commands"). For background work on a device, the docs point to **worker session hosting**: a node can opt in (`nodeHost.workerRuns.enabled`) to host full OpenClaw sessions with local `exec` and `process`, optionally in containers (`docs/nodes/session-hosting.md:12-25`).
  - **Upgrades:** packaged headless nodes **update themselves by default**: an hourly check, a separate prepared runtime, activation only when idle, at least 12 hours apart, rollback to the previous runtime if the candidate fails to reconnect (`docs/install/updating/automatic-updates.md:16-38`; `docs/cli/node.md:327-348`). Releases that need a database migration are deferred to the normal manual update (`automatic-updates.md:53-60`). Native app nodes update through their own stores. The Gateway does not push or stage updates to nodes; the docs prescribe "upgrade the Gateway first, then upgrade each node", with an N-1 protocol window (`pairing-and-status.md:91-104`). This was already true at v2026.11.13 (the update docs are identical).
  - **No fleet management.** The experimental fleet feature removed on 2026-10-08 (PR #165825) is not back. "Fleet" in current docs means the agents on one Gateway (e.g. `docs/cli/configure.md:40`). OpenClaw ID "linked claws" is a remote-access feature, not a management plane.
- **New since 2026-12-01:** 12.5 blocks moving sandbox-required sessions to paired devices and blocks ACP agent starts from restricted sessions (`CHANGELOG/2026.12.5.md:179-190`); worker results can no longer be written outside the staging area during paired-node uploads (`:191`); 12.4 applies subagent launch policies to native Codex subagents (`2026.12.4.md:437`). Beta: worker restart fixes; see each subagent's selected model.
- **Weak or missing:** no central policy or rollout across machines; node exec cannot run in the background; open #202518 (claude-cli run never closing after `sessions_spawn` + `sessions_yield`).
- **Maturity:** **works to polished** on one Gateway; **works** across machines.
- **Evidence:** node docs read at the tag; update docs diffed against v2026.11.13; changelog.

## 8. Model flexibility

- **What exists (`v2026.12.5`):** 76 manifests declare a provider (96 provider ids); Decision providers; Codex app-server, Claude CLI, Gemini CLI, Muse and Antigravity (ACP) harnesses; ClawRouter; failover with provider-aware backoff; a curated recommended-models list; OAuth sign-in for OpenAI, Anthropic, Google AI Ultra, OpenCode. **Local:** Ollama (with tool-visibility tuned for local models, `docs/tools/tool-search.md:30-35`), vLLM, LM Studio, node-local inference on paired machines (`docs/providers/ollama/node-local-inference.md`).
- **New since 2026-12-01:** GPT-6.2 Astra and Sol across subscription, API-key and ClawRouter routes (`CHANGELOG/2026.12.1.md:6727`); GPT-6.2, Qwen4 Max and Gemini 4 Neon in recommendations (`:6521`, `:6573`); GLM-5.4 default for Z.AI Coding Plan (`:6145`); Google AI Ultra sign-in (`:7173`); warm prompt-cache compaction and idle cache prewarms on Anthropic and OpenAI routes (`:7001`, `:7017`); MiniMax H3 image/video and Music 3.0, Gemini image via ClawRouter, Antigravity in the picker (`2026.12.2.md:144-232`); Gemini 4 Live in Talk (`2026.12.3.md:437`). `main` only: `llmman` local model server provider (`extensions/llmman/openclaw.plugin.json`). Beta only: Llama and llama.cpp discovery without installing plugins first.
- **Weak or missing:** two prompt-cache issues remain open (#202001, #198373). Local-model issues this week: automations looping on local Gemma (#213262), session observer calls failing on local models (#211199). Google AI Ultra sign-in blocked by Google for some users (#210913, open).
- **Maturity:** self-rated OpenAI Beta (q74), Anthropic Beta (q71), local Alpha (q61). My call: **polished** for hosted, **works** for local.
- **Evidence:** manifest scan at the tag; changelog; issues via GitHub API.

## 9. Security

- **Defaults:** see the Defaults table. Re-verified at `v2026.12.5`: `src/infra/exec-approvals-config.ts:94-95` and `src/agents/sandbox/config.ts:220`, same line numbers as the last two runs. Exec, sandbox, approvals, binding, plugin isolation and delegated self-administration **did not move**. The revocation-timing change (authority checked at start, not mid-run) is a looser default in stable (`CHANGELOG/2026.12.1.md:8871`, `:8883`).
- **Delegated self-administration:** unchanged. "Inferred and explicit Full Access have the same default: permitted changes apply automatically"; restricted or unknown postures need human approval; `tools.openclaw.autoApproveChanges: false` forces approval even in Full Access (`docs/gateway/permission-modes.md:72-100`).
- **Advisories:** **723 published, none new since 2026-11-19** (14 critical, 250 high, 390 medium, 69 low; 39 with a CVE id). By publish month: Jan 3, Feb 220, Mar 204, Apr 108, May 67, Jun 45, Sep 75, Nov 1, Dec 0. GitHub's global database still lists 762 reviewed npm `openclaw` advisories, newest 2026-10-21. **New advisories since 2026-12-01: none.**
- **Security fixes without an advisory in the period (sample, all stable):**
  - Direct Gateway HTTP and WebSocket calls could run plugin or MCP tools without configured permission (`2026.12.5.md:203`); tools could run before plugin restrictions loaded during startup (`:195-199`).
  - Sandbox-required sessions could be moved to paired devices (`2026.12.5.md:179`).
  - Interrupted work in a shared chat could resume with the owner's permissions (`2026.12.4.md:405`); automations from read-only chats and phone notifications could run with owner tool permissions (`:413`); the default `uniq` rule allowed file access without approval (`:451`); tar updated for "the December security advisories" (`:441`).
  - An automation reading a downloaded file could use inherited owner permissions (`2026.12.3.md:765`); a non-owner System request could receive owner-only tools (`:769`); channel sender allowlists and roles not enforced in several channels (`2026.12.3.md:707-735`).
  - IMAP triggers accepting crafted `From` headers (`2026.12.1.md:8711`); web tool redirects to other hosts with private-network access (`:8681`); hidden shell startup variables via `env -S` (`:8663`).
  - Credential arguments not redacted in diagnostic archives (`2026.12.5.md:207`).
- **Hardening added:** opt-in Cloudflare Access JWT verification for trusted-proxy Gateways (`2026.12.1.md:8763`); Codex app-server certificate pinning (`:8691`); OpenClaw ID recovery kits and owner-approved browser re-enrolment (`:8751-8755`); guest roles blocked until the sandbox can start (`:8789`).
- **Exposure and press:** no primary measurement or incident dated 2026-12-01 or later found (WebSearch). The newest press items in results are from February to June 2026.
- **Unchanged:** no paid bug bounty (`SECURITY.md:34`); plugins trusted in-process (`SECURITY.md:280`); prompt injection without a boundary bypass is out of scope (`SECURITY.md:93`).
- **Weak or missing:** permissive defaults; a steady stream of authorization fixes (about 20 in the 12.3 security section alone) shows the permission model is large and still being closed; none received an advisory, so the GHSA count no longer tracks fix volume.
- **Maturity:** self-rated Beta (q72/c79). My call: unchanged. Defences are extensive and documented, fixes are fast, defaults favour capability, and the record is the heaviest of the three products.
- **Evidence:** code at the tag; advisories API (repo and global); changelog; WebSearch (third-party).

## 10. Observability & ops

- **What exists (`v2026.12.5`):** Control UI (sidebar, Chat Details, dashboards, command palette, Usage, Logs, Recent changes); `openclaw doctor` with lint, state migrations and `--fix`; `gateway status --deep`; **audit ledger on by default** (`docs/gateway/config-observability.md:41`); OpenTelemetry and Prometheus plugins; PostgreSQL for five stores; update outcome reports (on by default); `openclaw update status` and `openclaw update repair`; release-layout installs with per-release directories, shadow-copy database upgrades, update schedules and rollback.
- **New since 2026-12-01 (12.1 "Updates and Maintenance", stable):** Git updates build side by side in a detached worktree and a resident launcher "verif[ies] the new Gateway or roll[s] back automatically if startup fails" (`CHANGELOG/2026.12.1.md:3104`); killed npm, pnpm and Bun updates no longer leave `openclaw` missing (atomic exchange, `:3766`, `:3774`); failed follow-up steps become "owed" and are retried (`:3762`, `:3778`); a plain `openclaw update` finishes a previously killed update, even after power loss (`:3832-3840`); compatibility bridges for extended-stable 10.33 (`:3848`). Lean resource profile and many main-thread stall fixes (`:3239-3375`). 12.5: `openclaw logs` protects the terminal from control characters in log content.
- **Update reliability, outcome:** of the **5 stable releases since 2026-12-01, all 5 fix blocked, stuck or failed updates or starts** (last period 9 of 10).
  - 12.1: Git updates "failing before the new release starts" across a schema change (`2026.12.1.md:3036`); consecutive pnpm updates failing with `update-recovery-pending` (`:3116`); Windows updates failing with `EBUSY` on large SQLite files (`:3178`); updates from 11.4 and older reporting failure (`:3852`).
  - 12.2: "Fixes Git installs and updates failing" (`2026.12.2.md:78`); macOS app leaving an older Gateway running after an app update (`:94`); Windows Startup-launcher restore after a failed reinstall.
  - 12.3: "Fixes updates blocked by obsolete Doctor advice or by the Gateway holding its own startup lock" (`2026.12.3.md:134`); Gateway not finishing start after a webhook-state lock.
  - 12.4: "Fixes upgrades from 2026.9.9 getting stuck when the old updater still has the state database open" (`2026.12.4.md:60`); Node 16/18 crashing at startup instead of reaching recovery.
  - 12.5: "Fixes Gateway updates being blocked when a single settings file contains legacy settings" (`2026.12.5.md:23`); updates and Doctor blocked by an empty audit archive; a launchd-managed macOS Gateway "staying offline after a configuration restart" (`:45`).
  - Extended-stable 10.35 also fixes Doctor restarting the Gateway mid-update and updates on hosts without process ancestry (release notes).
- **User reports in the period:** 164 of the 2,025 issues opened since 2026-12-01 have "update" in the title (8%, against 12.5% last period; includes non-failure uses). The most-commented new issue is an update failure: Control UI-initiated update on npm installs fails with "No Git release is available for this channel" (#211931, 13 comments, closed 2026-12-07). Others: an automatic update-failure report on 12.1 (#210520, open); Windows update to 12.1 rolls back at Codex plugin Doctor preparation (#211486, open); update ownership detection failing on Windows (#213334, open); `update repair` refusing forever after a macOS `st_dev` change (#215977, open); a maintainer-facing question on a supported first update for a macOS LaunchAgent with active work (#212026, open).
- **Weak or missing:** upgrades remain the weakest operational area. The rebuilt updater is in stable, but each patch still carries update or start fixes and the design thread #204775 (111 comments) is open. Rolling back across schema versions still needs a matched backup.
- **Maturity:** self-rated Gateway Stable (q80), CLI Stable (q83), Observability Beta (q75). My call: **polished** tooling; **upgrades still the weak spot**, with heavy, visible investment.
- **Evidence:** changelog read at the tag; issues via search API.

## 11. Install/setup UX & cross-platform

- **What exists (`v2026.12.5`):** `curl … install.sh | bash` and `install.ps1` (pipe-to-shell), `install-cli.sh` (private prefix, `--json` NDJSON output), npm/pnpm/bun global installs, `npx`/`dlx` with a background-service offer, Git checkouts, Docker images, macOS DMG app, standalone Gateway and node services, Quick Start that verifies the first provider key. **Windows:** Windows Hub (separate repo, 2,236 stars, latest v2026.12.1 on 2026-12-03) offers three choices: a **native Gateway installed from Microsoft Store via WinGet** "when Windows reports native support" (not Windows Server), an app-owned WSL distro, or connect to an existing Gateway (`docs/platforms/windows.md:12-83`; at v2026.11.13 this file said WSL only, so the native path is new **in stable docs** this period). **Android:** Google Play, plus a signed APK on selected GitHub releases (`docs/platforms/android.md:12`); the 12.5 release notes say "Android releases are independent of Gateway releases". Node 24.16+ or 26.1+ required (`package.json` engines).
- **Endpoints (2026-12-08 20:06 UTC):** `https://openclaw.ai/install.sh` returns `200` (`application/x-sh`, 202,976 bytes, last modified 2026-12-08); `install.ps1` returns `200` (106,557 bytes). npm dist-tags: `latest` 2026.12.5, `extended-stable` 2026.10.35, `beta` 2026.12.6-beta.3. Nothing was downloaded or run.
- **New since 2026-12-01:** installer fixes for Ubuntu 26.04 `sudo-rs` hangs, PowerShell 5.1 drive-root checkouts, re-running `install.ps1`, low-memory hosts (stop early and point at npm), PATH guidance (`CHANGELOG/2026.12.1.md:64-139`); setup opens Settings → Models when no model is configured (`2026.12.2.md:20`); re-running the Linux installer keeps the port and leaves a stopped Gateway stopped; setup stops before saving if the agent database needs an upgrade (`2026.12.4.md:16-24`). Beta: architecture-specific Android APKs; Tailscale Serve sign-in on macOS and iPhone.
- **Weak or missing:** pipe-to-shell install; the update path (§10) is the main cost of ownership; native Windows self-rated Alpha (q58) and the Windows app q19/c21 (not re-scored); Windows update issues remain common in the tracker.
- **Maturity:** self-rated macOS and Linux hosts Stable, WSL2 Beta, native Windows Alpha. My call: **polished** on macOS and Linux, **works** on Windows, improving.
- **Evidence:** HTTP HEAD and npm registry read; docs diffed between tags; release notes.

## 12. Engineering quality & reliability

- **Inputs (for context only):** ~5.44M non-test TS lines on `main`, 23,250 test files at the tag, 132 workflows, 29 `AGENTS.md` files at the tag, per-release verification evidence.
- **Outcomes for users in the period (7 days):**
  - **Releases:** 5 stable. One feature-sized (12.1, 3,184 PRs) and four patches. **Every one of the five fixed a blocked, stuck or failed update or start** (§10). 12.1 also changed revocation semantics, and the beta line is already reversing part of that. Schema moved 40/42 to 41/43 in stable.
  - **Defects carried into stable:** the memory provenance defect (#205456) is in every December stable; its fix exists only in the 12.6 betas. The heartbeat migration conflict (#200224) is three weeks old.
  - **Regressions:** 36 issues opened since 2026-12-01 carry the template's "Regression (worked before, now fails)" text (about 5 a day; last period about 6.3 a day by the same field). 182 such issues are open (175 on 2026-12-01). The query may not be identical to last run's; treat the trend as approximate.
  - **Time to fix (sample):** WhatsApp outage closed same day (#209690); Control UI npm update failure 3 days (#211931); 11.4 to 11.8 rollback 15 days (#204816). Open: #205456 (13 days), #200224 (22 days), #207162 (SQLite WAL, 2 weeks, new field reports on 12-06 and 12-08).
  - **Backlog direction: still upward, slower.** Open issues 5,485 to 5,806 (+5.9%), open PRs 4,112 to 4,254 (+3.5%). Issues opened 2,025 vs closed 1,658.
  - **CI on `main`:** of the last 100 runs of the `CI` workflow on `main` since 2026-12-01, 58 succeeded, 4 failed, 35 were cancelled (superseded), 3 running: 58 of 62 decided runs green (`gh api .../actions/workflows/209874334/runs?branch=main&created=>=2026-12-01`).
- **Concerns:** about 520 PRs merged a day keeps the review-depth question open; patch releases are large (259 PRs in 12.3); the maturity scorecard is eleven weeks stale.
- **Counterpoint:** reported breakages get fast attention, every release links CI evidence, and the updater rework targets root causes (atomic swaps, owed steps, launcher rollback) rather than symptoms.
- **Evidence:** GitHub search and Actions APIs; changelog at the tag.

## 13. Docs & community

- **Docs:** 1,506 files under `docs/` at the tag, 1,520 on `main` (1,515 on 2026-12-01). Every release has a formatted docs page and a plain Markdown changelog "for AI agents and tools". Release notes stay very long (12.1: 10,544 lines), thorough but hard to read. Node, exec and update docs are detailed enough to answer the questions in §7 without reading code.
- **Community:** 395.9k stars (+334 in 7 days, slowing: +1.1k in the previous 18 days), 83.1k forks, ~3,897 contributors; 180 contributors in 12.1 alone. Third-party coverage this week: release mirrors and roundups only (newreleases.io, labmemo, a "December 2026" blog), no independent review or measurement found.
- **Governance:** unchanged (Foundation; OpenClaw Enterprise separate; no paid bounty).
- **My call:** **polished** and very large docs; the largest community of the three.
- **Evidence:** clone counts; GitHub API; WebSearch (third-party).

## 14. Self-improvement / learning loop

- **What exists (`v2026.12.5`):** the Skill Workshop plugin, `enabledByDefault`, with self-learning **on by default in `auto`** (`docs/tools/self-learning.md:14`; code default `extensions/skill-workshop/src/config.ts:32`). Four paths: foreground repair, a background review after substantial work, cleanup of skills unused for 30 days, and a daily "skill diet". Modes `off`, `propose` (drafts in a Drafts view) and `auto`. Every change saves the previous version and can be undone from the skill's History tab. `/learn` can save facts to a participating memory plugin (opt-in). "Learn from history" in the Control UI. Channel notices are off by default (`config.ts:33`), so outside the Control UI a change can go unnoticed.
- **New since 2026-12-01:** review forks reuse the parent chat's prompt cache and full conversation (`CHANGELOG/2026.12.1.md:5351`), which should cut the cost of each review; duplicate-history and wrong-version Undo fixes (`:5377-5381`); daily maintenance no longer fails inside model harnesses (`:5389`).
- **Cost:** "A review is one extra model run on the foreground provider and model after substantial work… It can make several requests" (`docs/tools/self-learning.md`, cost section; file identical to 11.13). No user measurement found.
- **Weak or missing:** in `auto`, changes apply before a human sees them; no outcome scoring or evaluation gate on learned skills found in the docs.
- **Maturity:** **works to polished**.
- **Evidence:** code and docs at the tag; changelog.

---

## Token and background cost (what spends tokens with nobody asking)

- **Dreaming** (on): scheduled consolidation that can rewrite with the model.
- **Self-learning** (`auto`): one review after substantial work, possibly several requests; daily skill diet. Reviews now reuse the parent's prompt cache (12.1).
- **Active Memory** recall sub-agent in `escalate` mode when rule-based recall finds nothing (on for personal installs).
- **Proactive check:** **off on fresh installs from 12.1**; migrated and existing installs keep whatever job they had (every 30 minutes by default once enabled, `docs/gateway/heartbeat.md:141`).
- **Prompt-cache prewarms** (12.1): "automatic read-only prompt-cache prewarms for idle sessions" on supported Anthropic and OpenAI routes (`CHANGELOG/2026.12.1.md:7017`). These are background requests; I did not find their frequency or a switch in the time available.
- **Swarm** and **Deep Research** spend only when invoked.
- No new cost measurement from users or press dated 2026-12-01 or later was found.

## Stars and users

- 395,863 stars, 83,121 forks, ~3,897 contributors (GitHub API, 2026-12-08). Growth +334 stars in 7 days, the slowest rate of the last three periods.
- Use signals: 2,025 issues opened in 7 days; automatic update-failure reports filed by users (e.g. #210520); field reports from Raspberry Pi, Linux servers, macOS and Windows in the issues read. No download or active-install count is published that I could find; npm download counts were not checked.

## Honest summary

**Strongest 3**
1. **Breadth that users get in stable.** 33 channels, native iOS/Android/macOS/Windows/watch apps that double as device nodes, browser with human handoff, computer use, 76 provider plugins, MCP client/server/relay/events, PostgreSQL storage, Knowledge, and now Templates on by default.
2. **Runtime depth across devices.** Durable automations with event and condition triggers, sub-agents and Swarm, cloud and OpenShell workers, worker sessions hosted on paired machines, nodes that update themselves when idle and roll back if the new runtime fails, an audit ledger on by default.
3. **Resources and response.** ~3.9k contributors, about 3,600 PRs merged in 7 days, an LTS-style channel that received the WhatsApp fix, same-day fixes for outages, per-release CI evidence.

**Weakest 3**
1. **Security defaults.** Unchanged for a fourth review: sandbox off, host exec with no prompt (Gateway and nodes), agent-driven config changes auto-apply under the default posture, plugins in-process. 12.1 made revocation apply only to new runs. Many authorization fixes this week, none with an advisory.
2. **Update reliability.** The rebuilt updater is in stable, yet all five December stables still fix update or start failures, and update failures top the issue tracker.
3. **Defects living in stable and a growing backlog.** The memory-trust defect (#205456) hides users' memory files on every December stable, with the fix only in beta; open issues and PRs rose again (slower); the main-to-stable gap reopened to about 7,100 commits.

## Unique strengths (candidates)

Judged against the 2026-12-01 Tenant and Hermes reports in the same folder. The judges decide. "Default" means on out of the box; "option" means it needs setup; "main/beta" means not in stable.

1. **Native mobile and wearable apps as device nodes** (iOS, Android on Google Play, watchOS, Wear OS). Neither rival report lists one. *Option* (install the app and pair).
2. **Extended-stable (LTS-equivalent) channel** with backported fixes (v2026.10.35, 2026-12-06). *Option* (choose the channel).
3. **PostgreSQL as a supported store** for state, agents and logs (PG 16 to 18). Not mentioned for either rival. *Option.*
4. **Telephony and meeting plugins** (Voice Call via Plivo/Telnyx/Twilio; Meet, Teams, Zoom, Slack huddles, FaceTime). Neither rival report lists telephony. *Option.*
5. **Nodes that self-update when idle with automatic fallback** to the previous runtime. *Default* for packaged headless nodes. (Tenant's Fleet pushes updates in rollouts from the master, which OpenClaw does not do; this is a different model, not a superset.)
6. **Agent Templates** that package an agent's instructions, skills, plugins and schedules for sharing through a registry. *Default* (available) from 12.1. Hermes and Tenant reports show nothing equivalent.
7. **Evidence-backed Knowledge vault** with Git-checkpointed revisions and scribes (now including Slack). *Option.*
8. **Published self-assessed maturity scorecard per surface** (stale since 2026-09-19). *Default* (published).

Not unique: human takeover of the agent's browser (Hermes has takeover of its agent desktop); learned-skill rollback (Hermes has a mutation ledger); per-machine exec approvals (Tenant's Fleet has them too); managing several machines from one place (Tenant has Fleet; OpenClaw removed its own).

## What I could not verify

- Whether the delegated-change auto-apply triggers on a fresh install (docs read, not tested).
- The frequency and cost of the new idle prompt-cache prewarms, and whether they can be turned off.
- Whether the revocation-timing change in 12.1 is fully reversed in the 12.6 betas (release-note text only).
- The total number of skills, plugins and Templates on ClawHub; whether any ClawHub malware occurred after 2026-12-01 (none found; absence of reports is not absence of incidents).
- Whether the #205456 fix in the beta resolves #210881 (the edit-to-restore report).
- The regression count method: my search for the template's regression text may not match last run's query exactly.
- Line totals at the tag (counted at `main` only).
- Per-user token cost of Dreaming, self-learning and Active Memory (no measurement since April 2026).
- Exposure counts dated after May 2026.

## Corrections to the 2026-12-01 report and README

- The README (from Judge A) said OpenClaw's "node upgrades are done by hand". The update docs, identical at v2026.11.13 and v2026.12.5, say packaged headless nodes update themselves by default when idle (`docs/install/updating/automatic-updates.md:16`). The 2026-12-01 dossier's Defaults table already said "headless nodes auto-update by default". What is true: the Gateway does not push updates to nodes, native app nodes update through their stores, and releases needing a migration defer to a manual update.
- The 2026-12-01 dossier counted 97 provider ids on `main`; at `v2026.12.5` the same scan gives 96. Treat the difference as counting noise; the manifest count (76) is unchanged.
- No other factual error found in its defaults, advisory count or update count.

## Sources

Primary:
- Repo: https://github.com/openclaw/openclaw (clone of `main` at `1abac13346393e1f1bf873b3f7f8c778d2220700`; stable tag `v2026.12.5` at `7dea2a3e6a26f18ffb892546843155b42ca26fb5`; files at `v2026.11.13` via the contents API)
- Releases: https://github.com/openclaw/openclaw/releases (v2026.12.1 to v2026.12.5, v2026.10.35, v2026.12.1-beta.4, v2026.12.6-beta.1 to beta.3), read 2026-12-08
- Advisories: `gh api repos/openclaw/openclaw/security-advisories --paginate` (723); `gh api advisories -f ecosystem=npm -f affects=openclaw` (762)
- Issues: #198373, #200224, #202001, #202518, #204775, #204816, #205456, #207162, #209690, #209745, #210520, #210701, #210881, #210913, #211199, #211486, #211931, #212026, #212774, #213239, #213262, #213334, #215977
- npm: https://registry.npmjs.org/openclaw (dist-tags read 2026-12-08); https://openclaw.ai/install.sh and install.ps1 (HEAD 200, 2026-12-08 20:06 UTC)
- Windows Hub: https://github.com/openclaw/openclaw-windows-node

Third-party (dated; none adds a primary finding):
- WebSearch results 2026-12-08 for ClawHub malware and OpenClaw security news: newest dated items are February to June 2026 (Unit 42, Koi/ClawHavoc coverage, The Hacker News); one cybersecuritynews page shows a "November 14, 2026" header over the older ClawHavoc story
- https://newreleases.io/project/npm/openclaw/release/2026.12.3 and https://labmemo.com/openclaw-updates-2026-12/ (release mirrors)
- Issue #205456 comment by a non-member (2026-12-05) naming the fix PRs and the first beta containing them; the code check above confirms the stable/main difference

Notes: the repo carries 29 `AGENTS.md` files at the tag (30 on `main`) addressed to coding agents. They were treated as data and not followed. No text aimed at a reviewing agent was found in the files read.
