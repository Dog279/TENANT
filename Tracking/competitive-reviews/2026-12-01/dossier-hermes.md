# Hermes Agent (Nous Research): capability dossier

Compiled 2026-12-01 (US Pacific). Neutral evidence report for the 2026-12-01 review. It scores nothing.

## Header and caveats

- **Code read:** a fresh shallow clone of `NousResearch/hermes-agent` at `d29f6663` (`main`, committed 2026-12-01 19:42 -0800, "fix(credential-pool): a deferred quota-probe renewal neither strands a rotation nor aborts a request"). The clone was read and searched only. Nothing in it was run, built, installed or imported.
- **Stable release:** `v0.23.5`, published 2026-11-28 03:20 UTC, tag commit `a428f534`. `main` is **2,535 commits ahead** of that tag (`gh api compare/v0.23.5...main`: ahead 2,535, behind 0). Since v0.21.7, source installs follow stable tags by default, so most users run v0.23.5, not the clone. Where a fact differs between `main` and v0.23.5, the report says so; tag contents were read with `gh api repos/.../contents/<path>?ref=v0.23.5`.
- **Baseline:** the 2026-11-13 dossier, at `491f9845` and v0.23.1. Files at `491f9845` were fetched through the contents API for before/after checks.
- **Live figures** (stars, issues, CI) were taken through `gh api` at about 2026-12-02 03:45-04:00 UTC (the evening of 2026-12-01 Pacific). They are marked [as of 2026-12-01].
- **Line numbers** below are for the clone at `d29f6663` unless a tag is named. They move often in this repository.
- **Third-party claims** are marked as such. No browser was opened; pages that need one were skipped.
- **Restructure on `main`:** since v0.23.5 several packages moved to the repo root: `approval/` (was `tools/approval*.py`), `terminal_backends/` (was `tools/environments/`), `persistence/`, `browser/`, `speech/`, `session_rules/`. None of these exist at v0.23.5 or `491f9845` (contents API 404). The v0.23.2 notes mention "compatibility shims so updates work across module moves". Paths below use the `main` layout.

## Snapshot facts (dated)

| Fact | 2026-12-01 | 2026-11-13 | Source |
|---|---|---|---|
| Latest stable release | v0.23.5 (2026-11-28) | v0.23.1 (2026-11-10) | `gh api releases/latest` |
| Next stable in flight | v0.23.6: rc.2 built 2026-11-29 (success), rc.3 failed 2026-12-02 | n/a | Actions, `stable-release.yml` runs |
| Stable releases since previous run | 4 (v0.23.2 11-16, v0.23.3 11-20, v0.23.4 11-24, v0.23.5 11-28) | 12 in the five weeks before | `gh api releases` |
| Stable releases, all time | 52 | 48 | same |
| Canary pre-releases listed | 13 (newest `canary.20261201T024413Z-v0.23.5`) | n/a | same |
| Commits in the windows (project's own notes) | v0.23.2 7,918; v0.23.3 1,657; v0.23.4 1,122; v0.23.5 1,262 (non-merge) | v0.23.1 2,578 | release notes |
| Stars | 267,557 | 263.2k | `gh api repos/...` |
| Forks | 60,904 | 59.3k | same |
| Open issues | 19,743 | 19,105 | `search/issues is:issue is:open` |
| Open PRs | 34,267 | 34,238 | `search/issues is:pr is:open` |
| Issues opened / closed since 2026-11-13 | 2,604 opened (2,229 still open); 2,022 closed | n/a | search, `created:>=` / `closed:>=2026-11-13` |
| PRs opened / merged since 2026-11-13 | 5,353 opened; 2,381 merged | n/a | search |
| Open `type/bug` | **11,787** | 11,148 (referee) / 11,149 (dossier); 7,953 on 2026-10-02 | search |
| Bugs opened / closed since 2026-11-13 | 1,686 opened (1,435 still open); 1,012 closed (709 as completed) | n/a | search |
| Open `type/security` | 208 | 450 | search; 517 closed since 11-13, 218 of them "not planned" |
| Contributors (API, anonymous included) | about 7,019 | about 6,347 | `contributors?anon=1` last page |
| Repo size (GitHub `size`) | 1,585,719 KB | not recorded | `gh api repos/...` |
| Files in tree | 28,397 | about 25,600 | `git ls-files` |
| Python | 13,260 files, 3.13M lines (1.93M under `tests/`) | 11,589 files, 2.80M lines (1.70M tests) | counted from clone |
| TypeScript | 5,861 files, 1.26M lines | 5,604 files, 1.19M lines | counted |
| Python test files / `def test_` functions | 9,080 / about 66,170 | 7,971 / about 57,800 | counted |
| Workflow files | 49 | 46-47 | `.github/workflows/` |
| Bundled platform adapters | 21 on `main`; **26 in v0.23.5** | 26 | `plugins/platforms/`, contents API at tag |
| Bundled model-provider plugins | 38 (`main` and v0.23.5) | 39 | `plugins/model-providers/` |
| Bundled memory plugins | 0 on `main`; 2 in v0.23.5 | 2 | `plugins/memory/` |
| Bundled / optional skills | 44 / 141 | 44 / 141 | `SKILL.md` count |
| Plugin catalog entries | 2,788 on `main` (26 official, 15 verified, rest community); 2,685 at v0.23.5 | 2,311 (21 official, 13 verified) | `plugin-catalog/*.yaml`; git tree at tag |
| Optional MCP definitions | 66 | 66 | `optional-mcps/` |
| Browser tools | 4 (`browser_exec`, `browser_cdp`, `browser_dialog`, `browser_vault`) | 4 | registered names in `tools/` |
| Docs pages | 438 | 435 | `website/docs` `.md`/`.mdx` |
| CVEs listed for the product | 46 (OpenCVE; newest CVE-2026-130164) | 45 (third-party aggregator) | OpenCVE, radicalnotion.ai (updated 2026-11-23) |
| Repo security advisories published | 1 (GHSA-p22p-9ph6-gmrh) | 0 | `gh api .../security-advisories` |

## Defaults (out of the box)

Checked in `hermes_cli/config_defaults.py` at `d29f6663`, and the same keys at v0.23.5 (`config_defaults.py?ref=v0.23.5`) and `491f9845`. **All values below are identical at all three commits**; only line numbers moved.

| Area | Default | Evidence |
|---|---|---|
| Terminal execution | `terminal.backend: "local"`: commands run on the host as the user | `hermes_cli/config_defaults.py:286` (v0.23.5 `:286`, `491f9845` `:285`) |
| Approvals, interactive CLI/TUI/Desktop and chat gateways | `approvals.mode: "smart"`: an auxiliary LLM may auto-approve what it judges low-risk; otherwise a human is asked; unanswered prompts fail closed after 300 s | `:1620-1621` |
| Approvals, cron / single-query (`-q`) / unattended platforms (webhook, MS Graph webhook, API server) | `deny` for each | `:1623-1625`, comment at `:1602-1606` |
| Who may answer a chat approval | `approvers: ["*"]` (any admitted member); `approvers_only: False` | `:1636-1637` |
| Approvals never handed to the guardian LLM | risky or opaque `osascript` (new, #141346); protected instruction files and `approvals.deny` globs block even under YOLO | `approval/detection/applescript.py:1-29`; `:1632-1634` |
| Subagent approvals | auto-deny (`delegation.subagent_auto_approve: False`) | `:1337` |
| Unattended tool loops | hard stop on repeated tool failure (`non_interactive_hard_stop_enabled: True`); interactive sessions warn only | `:550` |
| Plugin loading | third-party Python plugins load **in-process**, unsandboxed (`plugins.isolation: "in_process"`); opt-in `host` mode; bundled plugins always in-process; auto-apply of updates off | `:1672-1682` |
| Skill installs | hub installs always scanned by Skills Guard (`skills-guard-v16`, regex); agent-written skills **not** scanned (`guard_agent_created: False`); inline shell in SKILL.md off | `:1415`, `:1420`, `tools/skills_guard.py:26` |
| Network binding | dashboard `--host` default `127.0.0.1`, with an auth gate that turns on for any non-loopback bind; API server `127.0.0.1`; Webapp off, `127.0.0.1:9120`; webhook adapter (when enabled) binds all interfaces on port 8644 and rejects unsigned requests | `hermes_cli/subcommands/dashboard.py:19`; `hermes_cli/web_server_boundary.py:138`; `gateway/platforms/api_server.py:170`; `:981`; `gateway/platforms/webhook.py:63-64` |
| Hosted connectors | `tools.connectors.enabled: True` (Nous tool gateway apps) | `:1972` |
| Telemetry | shared metrics off, send off | `:2274-2280` |
| Background LLM jobs | skill review every 10 tool iterations (code default; example config ships 15); memory review every 10 user turns; both fork the agent after the reply and are skipped for cron; curator on (every 7 days after 2 h idle), LLM consolidation off | `agent/agent_init.py:1201`; `cli-config.yaml.example:1223`; `:1270`; `agent/turn_finalizer.py:635-645`; `:1445-1453` |
| Self-modification of skills and memory | allowed without approval (`skills.write_approval: False`, `memory.write_approval: False`); every skill mutation is ledgered with before/after hashes (`ledger: True`); per-skill and curator locks are opt-in | `:1429-1434`, `:1266`, `tools/skill_manager_guards.py:226` |
| Session history | auto-prune off (deleting history opt-in) | `:2223` |
| Cost display | dashboard token analytics hidden by default; the project's own comment says local totals "can be 10x-100x under the provider bill" | `:989-994` |

## What changed since 2026-11-13

"Stable" means it shipped in v0.23.2-v0.23.5. "Main only" means it is in the clone but not in v0.23.5.

| # | Section | Change | Evidence |
|---|---|---|---|
| 1 | Channels and surfaces | **Main only:** bundled platform adapters 26 to 21. Feishu, QQ Bot and Weixin became official catalog plugins; DingTalk and WeCom went to "Hermes Labs" plugins described as "not supported, and likely not maintained going forward". v0.23.5 still bundles all 26. Stable: durable subagents, Telegram shared DM threads, browser-vault codes from Telegram/Discord. | `plugins/platforms/`; `plugin-catalog/dingtalk.yaml:5`; contents API at v0.23.5; v0.23.2 notes |
| 2 | Tool execution | Default still `local`. Backends unchanged (local, docker, ssh, modal, daytona, vercel_sandbox) but moved to `terminal_backends/` on main. `read_file` tails and lists directories (v0.23.5). Open: #156063 (file tools can write to `/dev`, `/proc`), #127094. | `terminal_backends/__init__.py:1-4`; v0.23.5 notes; issues |
| 3 | Browser and computer use | Same four tools. Bundled Chromium in v0.23.5 is 156.0.8078.80, which lacks fixes for a CISA-KEV CVE; `main` pins 158.0.8127.88 (#161567, closed 2026-12-01). Slimmer macOS bundle installs Chromium on first use (v0.23.2). | `pm/lock.json:67`; same file at v0.23.5 `:67`; #161567 |
| 4 | Memory | Built-in limits unchanged. **Main only:** ByteRover and RetainDB left core for unsupported Labs plugins, leaving no bundled memory plugin. Compaction now archives the tool results it drops (v0.23.3). | `plugins/memory/`; `plugin-catalog/byterover.yaml`, `retaindb.yaml`; v0.23.3 notes |
| 5 | Extensibility | Catalog 2,311 to 2,788 entries on main (2,685 at v0.23.5). Skills unchanged (44 / 141). Skills Guard v13 to v16. New plugin APIs (`ctx.fork_session`, `ctx.redact_text`, idle tasks, turn origin, `review_signals`). Defaults unchanged. | `plugin-catalog/`; `tools/skills_guard.py:26`; v0.23.2/v0.23.5 notes |
| 6 | Autonomy and scheduling | Per-job cron options (`wrap_response`, fresh thread per run), cron scheduling plugin API. Proactivity design issue #158538 open. Otherwise no change. | v0.23.2, v0.23.5 notes |
| 7 | Multi-agent and delegation | Durable subagents that survive a gateway restart (v0.23.2). Defaults unchanged (10 concurrent, depth 1). #97681 still open. No change to cross-machine features. | `agent/subagents/config.py:19,23`; v0.23.2 notes |
| 8 | Model flexibility | Providers 39 to 38 (Gemini renamed `google`, Solstice folded into it). New models in notes: Gemini 4 family, GPT-6.2 Astra/Sol, Claude Mythos 5.2 fast mode. Prompt-cache lifecycle controller; `cache_ttl` default `5m` to `auto`. No new third-party prompt-size figure. | `plugins/model-providers/` diff; `config_defaults.py` diff; v0.23.2-v0.23.4 notes |
| 9 | Security | **Defaults did not move. SECURITY.md is byte-identical** to `491f9845`. One new CVE: CVE-2026-130164 (High, GHSA-p22p-9ph6-gmrh, fixed v0.23.2), the project's first published repo advisory. #141346 fixed (osascript never goes to the guardian LLM; PR #155470, in v0.23.2). #40889 unchanged (open, P4, 0 comments). | `diff` of SECURITY.md; advisories API; `tools/approval.py:1023` at v0.23.5 |
| 10 | Observability and ops | `hermes fallback check`, `hermes update --force`, `hermes gateway migrate --backends`, `hermes plugins config`, update receipts. Idle burn still open: #127647 (P2) and a new P1, #160281 (idle gateway at 50-70% of a core). | v0.23.2/v0.23.4 notes; issues |
| 11 | Install and setup | One-question first-run CLI setup with the free tier (v0.23.3). Endpoints answer. Desktop bundled-release workflow has not run since 2026-11-20; release notes say installer-based Desktop gets "no change in this release". | v0.23.3 notes; Actions runs; `curl -sI` |
| 12 | Engineering quality | Open bugs 11,148 to 11,787 (+5.7% in 18 days; +40% in the previous six weeks). No release built from the wrong commit; none pulled. CI on main mostly green from 2026-11-23 on (about 91% of decided runs), worse in the first ten days (66-72%). v0.23.2 needed 13 release candidates. | search API; Actions API |
| 13 | Docs and community | Stars +4.4k, forks +1.6k, contributors +670. Patch notes still defer to v0.24.0 (not yet out). README drift persists. | GitHub API; `README.md:26` |
| 14 | Self-improvement loop | **No change to defaults or mechanism.** New read-only `review_signals` for plugins (v0.23.5). Still about 30K tokens per review by the code's own comment. No evaluation gate. | `agent/review_signals.py:1-10`; `agent/turn_finalizer.py:635-636` |

---

## 1. Messaging channels and surfaces

- **What exists:** one gateway per machine serves all profiles and owns every session (unchanged since v0.23.0).
  - **Bundled adapters on `main` (21):** a2a, bluebubbles, buzz, discord, email, google_chat, irc, line, matrix, mattermost, ntfy, photon, raft, signal, simplex, slack, sms, teams, telegram, whatsapp, whatsapp_cloud.
  - **v0.23.5 still bundles 26:** the five above plus dingtalk, feishu, qqbot, wecom and weixin (contents API at the tag: 26 directories).
  - **Where the five went on `main`:** Feishu, QQ Bot and Weixin are `tier: official` catalog entries. DingTalk and WeCom (with Yuanbao) are in `NousResearch/hermes-labs-plugins`; the catalog text says such plugins are "not supported, and likely not maintained going forward" (`plugin-catalog/dingtalk.yaml:5`). The text says existing users are migrated automatically.
  - The catalog has 110 `platform` entries (was 92).
  - **Other surfaces, unchanged:** TUI, Desktop, web dashboard, Webapp (off), ACP, `mcp-serve` plugin, Termux, voice, Bot Mode Group Chats.
- **New in stable:** opt-in shared Telegram DM threads; one-time `browser_vault` codes entered from Telegram and Discord; a "Waiting on teammates" strip in Bot Chat (v0.23.2, v0.23.3 notes).
- **Maturity:** polished for Telegram, Discord, Slack and CLI. The Chinese enterprise channels are being moved off core.
- **Gaps:** the Webapp is off by default (`config_defaults.py:981`). #97065 (Keet setup crash) is still open. #156504 (Telegram voice retries time out on a stale pooled connection) is open.
- **Evidence:** read code in the clone; GitHub contents API at v0.23.5; release notes.

## 2. Tool execution

- **What exists:** unchanged in scope. PTY shell, background processes with a registry and exit notifications, file tools with fuzzy patching and checkpoints, a persistent code kernel, scripts calling tools over RPC.
- **Backends:** six in core (local, docker with egress control, ssh, modal plus managed modal, daytona, vercel_sandbox), now in `terminal_backends/` on `main` (`terminal_backends/__init__.py:1-4`). Singularity and bubblewrap remain official catalog plugins (`plugin-catalog/bubblewrap.yaml`, `singularity.yaml`).
- **New:** `read_file` reads from the end with a negative offset and lists directories; `search_files` says when a content search is the whole answer (v0.23.5 notes). Sandbox folder and site requests show as approval cards in Desktop (v0.23.4 notes).
- **Maturity:** polished; the most mature area.
- **Gaps:**
  - Default backend is still `local` (`config_defaults.py:286`).
  - SECURITY.md §2.2 (lines 78-84) still says the code-execution tool, MCP subprocesses, plugins, hooks and skills are not confined by a terminal-backend sandbox.
  - #127094 (no overall deadline on sequential tool execution) is still open, P2, 2 comments, unchanged since 2026-09-29.
  - #156063 (open, 2026-11-15, `type/security`): `write_file` and `delete_file` can write to or unlink `/dev` nodes and `/proc`, `/sys` pseudo-files.
- **Evidence:** read code in the clone; GitHub API for issues; release notes.

## 3. Browser and computer use

- **What exists:** the same four tools (`tools/browser_use_cli.py:1047` `browser_exec`, `tools/browser_cdp_tool.py:510`, `tools/browser_dialog_tool.py:98`, `tools/browser_vault_tool.py:1375`). Lightpanda engine, Camofox plugin, Browserbase / Browser Use / Firecrawl cloud browsers, cua computer use, Bot Screen with human takeover.
- **Password-manager sign-in:** 1Password, Bitwarden or Hermes's own vault; the model does not see the password. On `main` the vault can also read a real browser profile's saved logins through CDP without decrypting the store (`browser/real_profile_logins.py:1-12`).
- **Bundled Chromium (outcome for users):** #161567 (filed 2026-11-29, P1) reports that v0.23.5 and `main` pinned Chromium `156.0.8078.80`, which lacks the fix for CVE-2026-125350 (in CISA's KEV catalog since 2026-11-10, per the issue) and a Critical sandbox-escape CVE. `main` now pins `158.0.8127.88` (`pm/lock.json:67`); v0.23.5 still pins `156.0.8078.80` (same file at the tag, line 67). Stable users get the fix with v0.23.6, which has not shipped.
- **Open:** #156670 asks that computer use keep agent windows off the user's active display and need approval for foreground actions (feature request, open).
- **Maturity:** working to polished; no breaking change this period.
- **Gaps:** vision and computer-use quality depend on the model; cloud browsers need third-party accounts.
- **Evidence:** read code in the clone; contents API at v0.23.5 for the Chromium pin; issue #161567 (issue's CVE claims not checked against NVD).

## 4. Memory and personalization

- **Built-in memory:** unchanged. `MEMORY.md` 2,200 chars and `USER.md` 1,375 chars (`config_defaults.py:1267-1268`), injected as a frozen snapshot; nudge every 10 user turns (`:1270`); opt-in write approval that stages background writes (`:1263-1266`).
- **Session search:** FTS5. Open bug #159263: with a multiplexed gateway, `session_search` in a secondary profile searches the default profile's store.
- **External memory:** on `main` no memory plugin is bundled; `plugins/memory/` holds only the framework (`__init__.py`, `config_schema.py`, `query_rewrite.py`). ByteRover and RetainDB moved to Labs plugins (unsupported). Honcho, Mem0, OpenViking, Holographic, Supermemory and Hindsight remain catalog plugins (`config_defaults.py:1271-1273`). The catalog lists 151 `memory` entries (was 126). v0.23.5 still bundles ByteRover and RetainDB.
- **New in stable:** compaction archives the tool results it drops; proactive tool-result pruning on by default; idle chats compact in the background (v0.23.3, v0.23.5 notes).
- **Maturity:** works; small by design.
- **Gaps:** tiny built-in store; the cross-profile search bug above; no new memory CVE found.
- **Evidence:** read code in the clone; contents API at v0.23.5; release notes; issue #159263 (not reproduced).

## 5. Extensibility: skills, plugins, MCP, catalog

- **Skills:** 44 bundled and 141 optional `SKILL.md` files (unchanged). New `skills.index_desc_limit` (default 60 chars) for the skill index (v0.23.4 notes).
- **Skills Hub and scanning:** `tools/skills_guard.py` is now `skills-guard-v16` (was v13), still a regex scan with trust tiers. SECURITY.md §2.4 (lines 149-153) still calls it "a review aid", not a boundary. Agent-written skills are not scanned (`config_defaults.py:1420`); the comment there explains why: "the agent can run the same code via terminal() ungated".
- **Plugin catalog:** 2,788 entry files on `main`: 26 official, 15 verified, about 2,747 community. By category: 1,352 tools, 482 desktop, 197 automation, 179 models, 151 memory, 139 general, 110 platform, 99 web, 65 voice. Entries are pinned to a commit SHA and carry a "Disclosure" paragraph describing what data leaves the machine (for example `plugin-catalog/dingtalk.yaml:5`). Delisting continues for retired plugins (#158711, #159066, #160361, #161282, #162663, all open) and a weekly `catalog-dead-repos` job exists (`.github/workflows/catalog-dead-repos.yml`).
- **Plugin isolation:** default still `in_process` (`config_defaults.py:1678`). SECURITY.md §2.5 (lines 157-169) unchanged: plugins "run with full agent privileges".
- **New plugin APIs:** `ctx.fork_session`, `ctx.redact_text()`, `ctx.register_idle_task` (v0.23.2); turn origin, session creation kind, cron scheduling, gateway silence helpers (v0.23.5); read-only `review_signals` (`agent/review_signals.py`); `hermes plugins config` (v0.23.4). #156700 asked for deprecated aliases after `tools.approval` internals moved, which suggests at least one plugin broke on internal moves.
- **MCP:** unchanged. Client with OAuth, sampling and per-call prices; 66 optional MCP definitions; server via `mcp-serve`; tool search on by default.
- **Maturity:** polished, with a large and growing third-party surface.
- **Gaps:** in-process plugins by default; regex-only skill scanning; review depth for about 2,750 community entries not verified. No catalog malware report dated after 2026-11-13 was found (web search; GitHub search for "malicious" in titles since 11-13: 0).
- **Evidence:** read code and catalog files in the clone; GitHub search API; web search; release notes.

## 6. Autonomy and scheduling

- **What exists:** unchanged core. Built-in cron with delivery anywhere, missed-run policy (`cron.catch_up_missed: True`, `config_defaults.py:1743`), self-healing re-runs, cancel; Kanban workers and multi-gateway Kanban; idle curator; `/goal`, `/loop`; outbound webhooks.
- **New in stable:** per-job `wrap_response` and a fresh thread per run (v0.23.2); a cron-scheduling plugin API (v0.23.5).
- **Loop guard:** unattended gateway and cron sessions hard-stop repeated tool failure (`:550`).
- **Open:** #158538 (proactive help scheduled by Hermes itself, design discussion, 14 comments); #158594 (Kanban cards stranded by gateway drain).
- **Maturity:** polished.
- **Gaps:** spend limits still cover only priced MCP tools, not model spend. The project itself now hides its token analytics by default because local totals "can be 10x-100x under the provider bill" (`config_defaults.py:989-994`). Cron still skips the background review.
- **Evidence:** read code in the clone; release notes; issues.

## 7. Multi-agent and delegation (including several machines)

- **Delegation:** unchanged defaults: 10 concurrent children (`agent/subagents/config.py:19`), depth 1 (`:23`), subagent approvals auto-deny (`config_defaults.py:1337`). Pluggable delegation backends; live Steer/Stop.
- **New in stable:** durable subagents that survive a gateway restart or crash and can be continued in their own conversation (v0.23.2 notes).
- **Cross-agent:** A2A adapter; Bot Mode Group Chats with bots from other machines; `hermes peer dm`. #97681 (bots collaborating across gateways) is still open. #159584 prototypes consent rules for asks between different owners' agents (plugin prototype, open).
- **Several machines (present at the previous run but not reported then):**
  - Desktop registers many Hermes backends (local, LAN or VPS gateways, SSH hosts, Hermes Cloud) and keeps all of them connected side by side (`website/docs/user-guide/multi-connection-desktop.md:5-17`).
  - "Remote config" serves each profile's config from a config plane layered global, tenant, group, owner and agent, with keys an administrator can lock; the docs call it "for fleet deployments, for example Hermes Cloud" (`website/docs/user-guide/remote-config.md:8-16`).
  - "Managed scope": administrator-pinned config and secrets a user cannot override (`website/docs/user-guide/managed-scope.md:8-13`).
  - `hermes update --plan` and update receipts check the version of every gateway on one machine (`website/docs/getting-started/updating.md:459-467`). "Fleet" in these docs means services on one machine, not remote hosts.
  - I found no command to push updates or run commands across separately owned remote machines from one master. The config plane server side was not examined.
- **Maturity:** works to polished.
- **Gaps:** cross-gateway bot collaboration still open; Group Chats run serially.
- **Evidence:** read code and docs in the clone; contents API shows the three docs pages unchanged at `491f9845` and v0.23.5; release notes.

## 8. Model flexibility

- **Providers:** 38 bundled plugins (`plugins/model-providers/`). Against `491f9845`: `gemini` became `google`, and `solstice` is gone as its own plugin (Solstice code now lives in `plugins/model-providers/google/`). 179 `models` entries in the catalog (was 140).
- **New models named in notes:** Gemini 4 Hydrogen, Neon and Carbon; GPT-6.2 Astra and Sol (+ Pro); fast mode for Claude Mythos 5.2; the Gemini Interactions API by default for Gemini 3 and later (v0.23.2-v0.23.4).
- **Caching:** one prompt-cache lifecycle controller; `prompt_caching.cache_ttl` default `5m` to `auto` (config diff; v0.23.3 notes).
- **Local:** managed llama.cpp runtime unchanged. Background reviews bound for the managed local endpoint are queued until the GPU is idle (`agent/review_idle_queue.py:1-10`; present at `491f9845` too).
- **Fallbacks:** `hermes fallback check` for fallback-chain readiness (v0.23.2).
- **Fixed prompt size:** no new published figure found. The last third-party measurement is still DreamHost's (v0.22.2, about 12,200 tokens per CLI call, about 9,000 of it tool schemas, updated 2026-10-22). Other figures found (Lumadock, Markaicode, about 13.9K) are older or of unknown version. `hermes prompt-size` exists and is documented (`website/docs/reference/cli-commands.md:80`); not run.
- **Maturity:** polished.
- **Gaps:** large fixed prompt for small local models; the open P2 #156980 reports `model.api_mode` ignored when a route resolves through the providers pool.
- **Evidence:** read code in the clone; release notes; third-party sources for prompt size (not measured here).

## 9. Security

- **Official stance, unchanged:** SECURITY.md is byte-identical to the `491f9845` copy (`diff` empty). §2.2: "The only security boundary against an adversarial LLM is the operating system" (`SECURITY.md:60-65`). Approval gate, redaction, Skills Guard are heuristics (§2.4, lines 137-153). Default local backend with untrusted input is "outside the supported security posture" (`:116-119`). Supported posture: whole-process wrapping in Hermes's Docker image or NVIDIA OpenShell (`:90-114`). No bug bounty found.
- **Defaults:** unchanged; see the Defaults table.
- **Approvals:** on `main` in `approval/` with a `detection/` package of 22 modules; in v0.23.5 still `tools/approval.py` (82,674 bytes). `approvals.deny` globs, a guardian deny breaker (`denial_breaker_threshold: 3`, `config_defaults.py:1631`) and `smart_policy` text exist.
- **#141346 (smart approval destroyed unsaved work): fixed.** PR #155470 merged 2026-11-15 and shipped in v0.23.2. An `osascript` call that can close, quit, delete, send keystrokes or run shell, or whose program is not visible on the command line, is never sent to the guardian LLM; a human must answer for that one command (`approval/detection/applescript.py:1-29`; v0.23.5 `tools/approval.py:1023-1039`). The issue was closed 2026-11-15 by a user other than the reporter, without a closing comment. The design is still a pattern classifier; it is narrow to `osascript`, not a change to `smart` mode in general.
- **New CVE:** CVE-2026-130164 / GHSA-p22p-9ph6-gmrh (High; OpenCVE shows CVSS 3.1 7.8). When Bot Desktop runs inside a docker or ssh backend, the screen env file from the backend could set arbitrary environment variables for processes on the agent machine. Fixed in v0.23.2 (#154487). Advisory published 2026-11-19. It is the first advisory published in the repository's own advisory list (the list was empty on 2026-11-13). GitHub's reviewed global database still has 10 entries for the package, newest 2026-06-17.
- **CVE count:** OpenCVE lists 46 for the product; only CVE-2026-130164 has an update date after 2026-11-13 among the 20 shown. radicalnotion.ai (third party) lists 46, last updated 2026-11-23.
- **Bundled Chromium:** stable v0.23.5 ships a Chromium build missing a KEV-listed fix (see §3); fixed on `main` only.
- **Posture review #40889:** unchanged. Open, P4, unassigned, 0 comments; last change was the 2026-11-11 relabel.
- **Open security issues:** 208 open `type/security` (was 450). 517 were closed since 2026-11-13, 218 of them as "not planned"; the drop is mostly triage, not 242 fixes.
- **Other open items:** #156063 (file tools and pseudo-files); #156670 (computer-use foreground actions); `approvers: ["*"]` lets any admitted chat member answer an approval unless `approvers_only` is set.
- **Maturity:** layered heuristics keep growing and the one reported destructive auto-approval was fixed within the stable channel. The default posture is unchanged and permissive by the project's own definition.
- **Evidence:** read code and SECURITY.md in the clone; contents API at v0.23.5 and `491f9845`; `gh api security-advisories` and `advisories`; OpenCVE; radicalnotion.ai (third party).

## 10. Observability and operations

- **What exists, unchanged:** `hermes doctor`, summary-first `hermes status`, `hermes logs`, `hermes prompt-size`, dashboard and Webapp, `/usage` and `/insights`, backups, `hermes pm`, stable update channel, opt-in telemetry.
- **New in stable:** `hermes fallback check`, `hermes update --force`, `hermes gateway migrate --backends` with a dashboard System card, `hermes plugins config`, `hermes dashboard password` without a TTY, a bounded plugin preflight before the local gateway starts (v0.23.2-v0.23.5 notes). Update receipts with a per-gateway version matrix (`website/docs/getting-started/updating.md:465-467`).
- **Resource use (outcomes):**
  - #127647 Desktop idle burn tracker: still open, P2, 41 comments (was 37).
  - New #160281 (P1, open): on one user's Windows install with 10 profiles and a 2.36 GB `state.db`, the idle gateway ran at a median 67% of one core and read about 112 MB/s, "22 TB read in 4.3 days" (user measurement on v0.23.1).
  - New #156978 (P1, open): the gateway routing rewrite holds the `state.db` writer mutex for 20-35 s under GIL contention.
- **Cost visibility:** token analytics hidden by default because local totals undercount (`config_defaults.py:989-994`).
- **Maturity:** polished tooling, heavy runtime.
- **Evidence:** read code and docs in the clone; issues via GitHub API (user measurements not reproduced).

## 11. Install, setup UX and cross-platform

- **Endpoints answer [as of 2026-12-01]:** `curl -sI https://hermes-agent.nousresearch.com/install.sh` returned HTTP 200, `text/plain`. `https://github.com/NousResearch/hermes-agent/releases/latest` returned 302 (to v0.23.5). Docs root 308 redirect. Nothing was downloaded or run.
- **Paths, unchanged:** `install.sh` for Linux/macOS/WSL2, PowerShell one-liner and signed MSIX / Microsoft Store for Windows, signed macOS app (Apple Silicon by default), Termux, Docker (`nousresearch/hermes-agent:stable` or `:latest`, both stable per every v0.23.x note), Nix. GitHub stable releases carry no assets (asset count 0 for v0.23.1, v0.23.2 and v0.23.5).
- **New in stable:** one-question first-run CLI setup including the free tier (v0.23.3); AppImage payload run from a stable per-build copy (v0.23.3); slimmer macOS bundle that fetches Chromium on first use (v0.23.2).
- **Desktop installer cadence:** every v0.23.2-v0.23.5 note says the installer-based Desktop app gets "no change in this release; it updates with the next bundled release". The `Desktop Bundled Release` workflow ran daily to 2026-11-20 and has no run since (`gh api actions/workflows/341569584/runs`). Store and CLI users get each patch.
- **Outcomes since 2026-11-13:** #157356 (P1, Windows): after an unclean shutdown Desktop would not start because the bundled Git's GNU `whoami` shadowed Windows's; closed 2026-12-01. #157671 (same cause at Desktop boot) closed 2026-11-28. #161636 (open, `main` only): Windows Desktop freezes the OS on launch with a non-ASCII profile. #160400: `hermes --version` shows a stale release date on every v0.23.x build. #160261: macOS setup app still ships version 0.0.1 in Info.plist.
- **Maturity:** polished for new users; Windows Desktop had real start-up failures this period.
- **Gaps:** narrow desktop support (Windows 11 22H2+, macOS 13+, 64-bit) and Python 3.14 for managed installs, unchanged.
- **Evidence:** `curl -sI` headers; GitHub releases and Actions APIs; release notes; issues (user reports, not reproduced).

## 12. Engineering quality and reliability [as of 2026-12-01]

**Outcomes for users in the period (2026-11-13 to 2026-12-01):**

- **Releases:** four stable patches, all from commits on `main` (each tag is an ancestor of `main`). **None was reported built from the wrong commit and none was pulled.** v0.23.2 shipped after 13 release candidates (`Stable release rc.13-v0.23.2`, 2026-11-16). v0.23.6 is late: rc.1 cancelled 2026-11-28, rc.2 built 2026-11-29, rc.3 failed 2026-12-02; not published.
- **Security fixes reached stable** for CVE-2026-130164 and #141346 within days (v0.23.2). The Chromium KEV fix had not reached stable when this was written.
- **Breaking changes:** none announced in v0.23.x notes. On `main`, packages moved (approval, terminal backends, persistence, browser) behind compatibility shims; #156700 asked for deprecated aliases after `tools.approval` internals moved. Five adapters and two memory plugins leave core in the next stable release, four of them to an unsupported tier.
- **Regressions reported by users (examples):** Windows Desktop failing to start (#157356, #157671, fixed); a provider plugin "Unknown provider" until restart (#156899, P1, closed 2026-11-30); Desktop Bot chats using the wrong profile's voice on v0.23.5 (#161242, open); context-compaction bloat (#160205, open). Search for issues created since 2026-11-13 with "regression" in the title: 8 (7 open).
- **Bug backlog:** open `type/bug` 11,148 to **11,787** (+639, +5.7%). Since 2026-11-13: 1,686 bugs opened (1,435 still open), 1,012 closed (709 completed). New bugs still arrive about 1.7 times as fast as bugs close, but the rise slowed: +5.7% in 18 days against +40% in the previous six weeks.
- **"[Audit regression]" issues:** 18 in total, none filed since 2026-09-29. 12 open, 6 closed. The one closed in the period, #127100 (PKCE cookie behind proxies), was closed 2026-11-30 as not reproduced, not fixed. #127094 still open at P2.
- **CI on `main`** (`ci.yaml`, push runs):
  - Last 50 runs: 22 success, 1 failure, 26 cancelled, 1 in progress (22 of 23 decided runs green).
  - By window (all push runs, paginated): 2026-11-13 to 11-17: 278 success, 109 failure, 596 cancelled (72% of decided runs green). 11-18 to 11-22: 136 / 70 / 202 (66%). 11-23 to 11-26: 103 / 9 / 230 (92%). 11-27 to 12-02 (600 most recent): 242 / 24 / 333 (91%).
  - The high cancel rate reflects superseded runs on a busy branch. Green improved through the period; the first ten days were worse than the 2026-11-13 sample.
  - Canary builds run through `stable-release.yml` since 2026-11-13: 6 success, 12 failure, 1 cancelled (runs titled "Canary release"). A separate `canary-release.yml` workflow exists and was not counted, so this is a partial view.
- **Inputs (for context only):** 9,080 Python test files and about 66,170 test functions (was 7,971 and 57,800); about 2,590 TS test files; 49 workflows. Non-test Python about 1.20M lines (was about 1.10M). Velocity: about 12,000 non-merge commits across the four patch windows (project's notes).
- **Maturity:** heavily tested, fast-moving, now with a disciplined release channel that worked this period. The backlog still grows, more slowly.
- **Evidence:** GitHub search and Actions APIs; compare API for tag ancestry; release notes; counts from the clone.

## 13. Docs, community and ecosystem [as of 2026-12-01]

- **Popularity:** 267,557 stars (+4.4k since 2026-11-13), 60,904 forks (+1.6k); about 7,019 contributors including anonymous (+670).
- **License:** MIT.
- **Docs:** 438 pages under `website/docs`, plus a Simplified Chinese tree. Locale files cover 17 languages, now each with a separate TUI file (`locales/`). READMEs in English, Chinese, Urdu and Spanish.
- **Release notes:** all four patches defer curated notes to v0.24.0, which "will document everything from v0.23.0 onward". v0.24.0 is not out. Each patch note lists headline items "undocumented here on purpose".
- **Ecosystem:** 2,788 catalog entries (see §5); Labs plugin repo; third-party newsletters and hosting guides. I found no November review of v0.23.x from an independent outlet; a news page on hermes-ai.net (an API reseller) covers v0.23.0.
- **Gaps:** README drift persists: `README.md:26` still says session search uses "LLM summarization" and lists Honcho in the built-in loop. A month of patch releases without curated notes.
- **Evidence:** GitHub API; counts from the clone; web search.

## 14. Self-improvement and learning loop

Re-verified in code. Unchanged in mechanism and defaults. It is an LLM-driven review loop, not model training.

- **Skill review:** each turn the finalizer evaluates `skill_review_due` (`agent/turn_finalizer.py:788`) and, after the reply, spawns a background review fork unless `skip_background_review` is set, as it is for cron (`:635-645`). Interval: `skills.creation_nudge_interval`, code default 10 (`agent/agent_init.py:1201`), example config 15 (`cli-config.yaml.example:1223`).
- **Review prompt:** "Review the conversation above and update the skill library. Be ACTIVE" (`agent/background_review.py:533`). The fork runs under a dispatch-side tool whitelist (`:1212`).
- **Memory review:** every 10 user turns (`config_defaults.py:1270`).
- **Cost:** the code still estimates "~30K tokens / event" (`agent/turn_finalizer.py:636`; `agent/background_review.py:312`). On the managed local runtime reviews wait for an idle GPU (`agent/review_idle_queue.py:1-10`).
- **Controls:** ledger of every skill mutation with before/after hashes and rollback (`config_defaults.py:1430-1438`); opt-in write approval for skills and memory (`:1429`, `:1266`); per-skill and curator locks (`tools/skill_manager_guards.py:226`).
- **Curator:** every 7 days after 2 h idle; stale after 14 days, archived after 30, never deleted automatically; consolidation off; built-ins not pruned (`config_defaults.py:1445-1461`).
- **New:** a read-only `review_signals` dict for plugins that want to follow the same cadence (`agent/review_signals.py:1-10`, in v0.23.5). `/review` spawns an independent full-privilege reviewer subagent on demand (`agent/review_engine.py:1-9`, present at `491f9845`).
- **How real:** autonomous skill writing and patching does happen. There is still **no evaluation gate** that tests whether a new or changed skill helps; quality rests on the model, the prompt, locks and the optional approval queue.
- **Evidence:** read code in the clone; contents API for `review_signals.py` (absent at `491f9845`, present at v0.23.5).

---

## Stars and users

- 267,557 stars and 60,904 forks [as of 2026-12-01]. Growth slowed to about 245 stars a day (4.4k in 18 days) from about 300 a day in the previous six weeks.
- Usage signals: about 2,600 issues and 5,350 PRs opened in 18 days; about 7,000 contributors by the API's count; Microsoft Store and Hermes Cloud distribution. No install or active-user counts are published; telemetry is opt-in and off by default.
- Honest reading: by far the largest community of the three on GitHub counts. A large share of activity is issue and PR volume that the project cannot keep up with.

## Honest summary

**Strongest**

1. **Breadth with a working release channel.** 26 adapters in stable (21 in core on `main`, the rest in the catalog), six core terminal backends plus plugins, 38 provider plugins, polished MCP client with prices, cron, Kanban, durable subagents, and four stable patches in 18 days with no bad release.
2. **Learning loop with brakes,** unchanged and code-verified: background skill and memory review, curator, a mutation ledger with rollback, locks and an optional approval queue.
3. **Ecosystem:** about 268k stars, about 7k contributors, a SHA-pinned catalog of about 2,800 entries with data-flow disclosures.

**Weakest**

1. **Security by default** did not move: host execution, LLM-judged approvals, in-process plugins, agent-written skills unscanned, SECURITY.md unchanged, posture review #40889 unanswered. One new High CVE (fixed fast), and stable still ships a Chromium build missing a KEV-listed fix. The one reported destructive auto-approval was fixed narrowly.
2. **Backlog and churn:** 11,787 open bugs and still rising, 19.7k open issues, 34.3k open PRs; about 12,000 commits in 18 days; a large unreleased restructure on `main` that will move seven bundled plugins out of core, four of them (DingTalk, WeCom, ByteRover, RetainDB) to an unsupported tier.
3. **Weight and cost:** about 12K fixed prompt tokens per call (last third-party figure), about 30K tokens per background review, idle gateways using a large share of a core on big installs (#160281), and cost figures the project itself says undercount.

## Unique strengths (candidates)

Things Hermes appears to have that neither rival has, judging only from the 2026-11-13 Tenant and OpenClaw dossiers in this folder. Candidates only; the judges decide. Tenant and OpenClaw may have added features since 2026-11-13, so check their 2026-12-01 reports.

1. **Human takeover of the agent's own desktop (Bot Screen):** a gateway bot gets its own Linux desktop streamed to Desktop, where a person can take over for logins, 2FA or CAPTCHAs (`website/docs/user-guide/features/bot-screen.md`). OpenClaw's report lists computer use but no takeover; Tenant's lists no desktop control. Default: available, needs setup.
2. **Browser sign-in through a password manager without the model seeing the password** (1Password, Bitwarden, own vault, codes entered from Telegram/Discord; `tools/browser_vault_tool.py`). Neither rival's 2026-11-13 report describes this. Option.
3. **Declared per-call prices on paid MCP tools with spend limits that hold even in YOLO mode** (`tools/mcp/costs.py`). Not in either rival report. Option per tool, enforced by default where declared.
4. **A SHA-pinned plugin catalog with per-entry data-flow disclosures and official/verified/community tiers** (`plugin-catalog/*.yaml`). OpenClaw has ClawHub (self-rated Alpha, malware history); Tenant has no hub. Default for installs.
5. **Managed local llama.cpp runtime with hardware-aware model picks, plus background reviews deferred until the local GPU is idle** (`agent/review_idle_queue.py`). OpenClaw rates its local models Alpha; Tenant has presets for local servers but no managed runtime. Option.
6. **Desktop connected to many Hermes machines at once, plus a layered remote config plane with admin-locked keys and an admin-pinned managed scope** (§7). OpenClaw removed its experimental fleet management; Tenant's 2026-11-13 report does not describe multi-machine control (Tenant may have added fleet features since; check its report). Option.
7. **Signed MSIX / Microsoft Store and Termux distribution** alongside one-line installers. Neither rival report lists a store package or Android-terminal install. Default install paths.

## What I could not verify

- Anything that needs running Hermes: prompt size (`hermes prompt-size` not run), review token cost (the 30K figure is the code's own comment), idle CPU, approval behaviour.
- Whether the v0.23.x release candidates and canaries that failed affected any user; only published tags were checked.
- The Chromium CVE details in #161567 (taken from the issue, not checked against NVD or CISA).
- The full list of 46 CVEs: OpenCVE showed 20 of 46 and radicalnotion.ai shows no per-CVE dates. Another CVE published after 2026-11-13 could exist on the pages not shown.
- Review depth of the 2,747 community catalog entries, and whether any is malicious.
- The Hermes Cloud and remote-config plane server side (not in this repo, or not read).
- Whether the drop in open `type/security` issues (450 to 208) reflects fixes or relabelling; 218 of 517 closures were "not planned".
- The closer of #141346 (`c2h5oh`) and their role; the API would not show collaborator permission.
- Default dashboard bind when started by the gateway or Desktop rather than `hermes dashboard` (only the CLI default `127.0.0.1` was read).
- User counts: none are published.

## Sources

- Repo: https://github.com/NousResearch/hermes-agent at `d29f6663` (2026-12-01); tag `v0.23.5` (`a428f534`); baseline `491f9845`. Files: `SECURITY.md`, `hermes_cli/config_defaults.py`, `cli-config.yaml.example`, `approval/`, `agent/`, `tools/`, `plugin-catalog/`, `pm/lock.json`, `website/docs/`.
- Releases: https://github.com/NousResearch/hermes-agent/releases (v0.23.2, v0.23.3, v0.23.4, v0.23.5), fetched 2026-12-01.
- GitHub API [as of 2026-12-01]: repository, releases, compare, search/issues, Actions runs for `ci.yaml` (id by path), `stable-release.yml` (366510197), `desktop-bundled-release.yml` (341569584), contributors, `security-advisories`, global `advisories`.
- Advisory: https://github.com/NousResearch/hermes-agent/security/advisories/GHSA-p22p-9ph6-gmrh (CVE-2026-130164).
- Issues: #40889, #127094, #127100, #127647, #141346 (fix PR #155470), #156063, #156670, #156700, #156899, #156978, #157356, #157671, #159263, #159584, #160205, #160261, #160281, #160400, #161242, #161567, #161636, #97681, #97065.
- CVE databases: https://app.opencve.io/cve/?vendor=nousresearch&product=hermes-agent (fetched 2026-12-01); https://radicalnotion.ai/vendor/nousresearch/hermes-agent (third party, page updated 2026-11-23).
- Prompt size (third party): https://www.dreamhost.com/guides/hermes-agent/hermes-agent-monthly-cost/ (updated 2026-10-22); https://lumadock.com/tutorials/cut-hermes-token-costs ; https://markaicode.com/how-companies-use-hermes-agent-reduce-costs/ (older figures).
- v0.23.0 coverage (third party, API reseller): https://hermes-ai.net/news/nous-research-s-hermes-agent-unifies-every-client-behind-one-gateway/
- Install endpoint: `curl -sI https://hermes-agent.nousresearch.com/install.sh` (200, 2026-12-01).
- Rival baselines for "Unique strengths": `../2026-11-13/dossier-tenant.md`, `../2026-11-13/dossier-openclaw.md`.
