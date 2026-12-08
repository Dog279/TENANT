# Hermes Agent (Nous Research): capability dossier

Compiled 2026-12-08. Neutral evidence report for the 2026-12-08 review. It scores nothing.

## Header and caveats

- **Headline:** Hermes Agent **v1.0.0, "The Olympus Release"**, was published 2026-12-08 12:23:18 UTC, tag commit `2e0157dd` (committed 2026-12-08 00:40 -0800). It is a normal release, not a pre-release, with 0 GitHub assets (`gh api releases/tags/v1.0.0`). Docker `nousresearch/hermes-agent:stable`, `:latest` and `:v1.0.0` were pushed at 12:24 UTC (Docker Hub tags API). `releases/latest` redirects to v1.0.0 (`curl -sI`).
- **Code read:** a fresh shallow clone of `NousResearch/hermes-agent`, `main` at `0cc9202e` (2026-12-08 20:32 +0100, "Merge pull request #166271 ... fix/approval-deny-fail-closed"), plus tags `v1.0.0` and `v0.23.5` at depth 1. Read and searched only. Nothing was run, built, installed or imported. Files at `v0.23.6` were read through the contents API.
- **Stable vs main:** `gh api compare/v1.0.0...main`: main is **112 commits ahead**, 0 behind. Those 112 include several security fixes (listed in §9) that are **not in v1.0.0**. Users install the stable tag, so **this report scores v1.0.0 where it differs from main** and says so.
- **The release before 1.0:** **v0.23.6** was published 2026-12-02 05:35 UTC, a few hours after the 2026-12-01 dossier's live figures were taken. The previous review therefore scored v0.23.5, but stable users ran v0.23.6 for six days. Distances: v0.23.5 to v0.23.6, 2,545 commits; v0.23.6 to v1.0.0, 4,716 commits; v0.23.5 to v1.0.0, **7,261 commits** (compare API). "New in 1.0" below means not in v0.23.6 unless stated.
- **Baseline:** the 2026-12-01 dossier (clone `d29f6663`, stable v0.23.5). Every "then" figure comes from it. Where I re-checked one of its claims and found it wrong, I say so.
- **Live figures** (stars, issues, CI, advisories) were taken through `gh api` at about 2026-12-08 19:55-20:10 UTC, seven and a half hours after the release. They are marked [as of 2026-12-08].
- **Line numbers** are at `v1.0.0` unless another ref is named. Most `config_defaults.py` lines are identical to the 2026-12-01 dossier's `main` lines, because `main` then already held most of what shipped.
- **Third-party claims** are marked as such. A web search for third-party coverage of 1.0 found nothing indexed yet.

## Snapshot facts (dated)

| Fact | 2026-12-08 | 2026-12-01 | Source |
|---|---|---|---|
| Latest stable release | **v1.0.0** (2026-12-08) | v0.23.5 (2026-11-28) | `gh api releases` |
| Stable releases since previous run | 2 (v0.23.6 12-02, v1.0.0 12-08) | 4 | same |
| Stable releases, all time | 54 | 52 | same |
| Canary pre-releases | 1 new listed (`canary.20261204T064749Z-v0.23.6`); 12 of 12 canary runs since 12-01 07:01 failed | 13 listed | `releases`; `stable-release.yml` runs |
| Commits in the windows (project's notes) | v0.23.6: 2,533 non-merge, 586 PRs; v1.0.0 "since v0.23.0": ~22,110 commits, ~5,345 PRs, ~3,340 issues closed | v0.23.2-v0.23.5: ~12,000 | release notes |
| Stars | 269,275 | 267,557 | `gh api repos/...` |
| Forks | 61,434 | 60,904 | same |
| Open issues | 20,293 | 19,743 | `search/issues is:issue is:open` |
| Open PRs | 34,359 | 34,267 | `is:pr is:open` |
| Issues opened / closed since 2026-12-01 | 1,288 opened (1,016 still open); 953 closed | n/a | `created:>=` / `closed:>=2026-12-01` |
| PRs opened / merged since 2026-12-01 | 2,944 opened; 1,416 merged | n/a | search |
| Open `type/bug` | **12,106** | 11,787; 11,148 on 11-13; 7,953 on 10-02 | search |
| Bugs opened / closed since 2026-12-01 | 857 opened (632 still open); 787 closed (537 completed) | n/a | search |
| Open `type/security` | 279 | 208 (450 on 11-13) | search; 75 opened, 35 closed (9 not planned) since 12-01 |
| Open `P1` issues | 8 | not recorded | `label:P1 is:open` |
| Contributors (API, anonymous included) | about 7,288 | about 7,019 | `contributors?anon=1`, 73 pages, last page 88 |
| Repo size (GitHub `size`) | 1,618,395 KB | 1,585,719 KB | `gh api repos/...` |
| Files in tree | 30,376 at v1.0.0 (27,866 at v0.23.5) | 28,397 at `main` | `git ls-tree -r` |
| Python | 13,545 files, 3.22M lines (1.98M under `tests/`) at v1.0.0 | 3.13M lines at `main` (v0.23.5: 3.09M) | `git grep -c ''` at tag |
| TypeScript (`.ts`/`.tsx`) | 7,128 files, 1.60M lines at v1.0.0 | 5,861 files, 1.26M at `main` | same |
| Python test files / `def test_` | 9,224 / about 67,230 at v1.0.0 | 9,080 / about 66,170 | counted at tag |
| Workflow files | 51 at v1.0.0 (48 at v0.23.5) | 49 | `.github/workflows/` |
| Bundled platform adapters | **21 at v1.0.0** (v0.23.5: 26) | 26 in v0.23.5, 21 on `main` | `plugins/platforms/` at each tag |
| Bundled model-provider plugins | **37** (Google left core) | 38 | `plugins/model-providers/` |
| Bundled memory plugins | **0** (v0.23.5: ByteRover, RetainDB) | 2 in v0.23.5, 0 on `main` | `plugins/memory/` |
| Bundled / optional skills | 44 / 141 | 44 / 141 | `SKILL.md` count |
| Plugin catalog entries | 2,972 files (28 official, 20 verified, rest community); notes say 2,918 | 2,788 on `main`; 2,685 at v0.23.5 | `plugin-catalog/*.yaml` at tag |
| Optional MCP definitions | **0: the in-tree MCP catalog was deleted** | 66 | `optional-mcps/` absent at v1.0.0; PR #148223 |
| Browser tools | 4 (`browser_exec`, `browser_cdp`, `browser_dialog`, `browser_vault`) plus `computer_use` | 4 | registered names in `tools/` |
| Docs pages | 440 | 438 | `website/docs` `.md`/`.mdx` |
| CVEs listed for the product | **48** (OpenCVE total; newest CVE-2026-144411) | 46 | OpenCVE page JSON `"total": 48`; radicalnotion.ai also 48 (third party) |
| Repo security advisories published | 3 (2 new: GHSA-8hwc-9vw4-p6q9, GHSA-rfch-f32v-386j) | 1 | `gh api .../security-advisories` |
| License | MIT, plus a new "Third-Party Credentials and Fork Notice" appended to `LICENSE`; GitHub now reports `NOASSERTION` | MIT | `git diff v0.23.5 v1.0.0 -- LICENSE` |

## Defaults (out of the box)

Checked in `hermes_cli/config_defaults.py` at `v1.0.0` and at `v0.23.5` (`git show <tag>:...`), and in the Desktop and installer sources where the default lives outside config. `git diff --stat v0.23.5 v1.0.0 -- SECURITY.md` is empty: **SECURITY.md is byte-identical**.

**Summary: no security-relevant config default moved in either direction.** Several behaviour defaults did move: two tighten (unattended turns cannot ship code; `/yolo` admin-only in a private chat), and several widen what runs by default (Hermes starts at login on new installs; the Hermes Mobile connector and the Google provider plugin install by default; subagents lose their 250-step cap; terminal status reports on). Details in the "Moved in 1.0?" column.

| Area | Default at v1.0.0 | Moved in 1.0? (vs v0.23.5) | Evidence |
|---|---|---|---|
| Terminal execution | `terminal.backend: "local"`: commands run on the host as the user | No | `config_defaults.py:286` (v0.23.5 `:286`) |
| Approvals, interactive CLI/TUI/Desktop and chat gateways | `approvals.mode: "smart"`: an auxiliary LLM may auto-approve what it judges low-risk; otherwise a person is asked; unanswered prompts fail closed after 300 s | No | `:1620-1621` (v0.23.5 `:1622`) |
| Approvals, cron / `-q` / unattended platforms | `deny` for each | Values no. **Scope widened (tighter):** Kanban, process and delegation wake turns now count as unattended, and in those contexts `gh pr merge`, `gh release create/edit/delete`, `gh api` writes and `git push` to `main`/`master` are refused however spelled | `:1623-1625`, comment `:1600-1606`; `approval/detection/remote_vcs.py:1-9`; PR #163453 (not in v0.23.6) |
| Turning on `/yolo` in chat | Only a gateway admin, and only in a chat only they are in (DM or per-user group session). With no admins configured, every allowed user counts as an admin | **Yes, tighter** | `gateway/slash_commands.py:1063-1072`; PR #163433; `website/docs/user-guide/security.md` |
| Who may answer a chat approval | `approvers: ["*"]` (any admitted member). New opt-in `approvers_only: False` | No (option added) | `:1636-1637`. **Correction:** the 2026-12-01 dossier placed `approvers_only` in v0.23.5; it is absent there (`git grep approvers_only v0.23.5` finds nothing) |
| Approval floor below YOLO | hardline blocklist and `approvals.deny` globs block even under YOLO; now also Windows disk wipes, drive-root deletes, shutdowns, heredoc-following commands, fetch-then-run patterns | Tighter (patterns added) | release notes "The approval floor catches more" (#155280, #155467, #155408) |
| Subagent approvals | auto-deny (`delegation.subagent_auto_approve: False`) | No | `:1337` |
| Subagent step cap | `delegation.max_iterations: None` (unlimited) | **Yes, looser:** was 250 | `:1308`; v0.23.5 `:1310`; PR #164764 |
| Unattended tool loops | hard stop on repeated same-tool failure on unattended platforms; identical-call steer everywhere | No (wording only) | `:543-550` |
| Plugin loading | third-party Python plugins load **in-process**, unsandboxed (`plugins.isolation: "in_process"`); bundled plugins always in-process; auto-apply of updates off | No | `:1671`, `:1677` |
| Default-installed catalog plugins | **Hermes Mobile connector** (`default: true`; in-process, adds dashboard routes and two background threads, idle until a phone is paired); **Google provider** (`default: ">=1.0.0"`); QQ Bot and Weixin (`">=0.24.0"`) for homes that used them | **Yes, new in 1.0** (mobile default set 12-07, PR #165323) | `plugin-catalog/hermes-mobile-app-connector.yaml:9`; `google.yaml:9`; `qqbot.yaml:8`; `weixin.yaml:8` |
| Skill installs | hub installs scanned by Skills Guard (`skills-guard-v17`, regex); agent-written skills **not** scanned (`guard_agent_created: False`); inline shell off | Scanner v16 to v17 only | `:1415`, `:1420`; `tools/skills_guard.py:26` |
| MCP servers | user-added only (the curated catalog is gone); `trust: untrusted` servers need approval even for tools claiming read-only; invisible Unicode stripped from all tool text | Tighter (#163496, #151112); catalog removed (#148223) | release notes; `website/docs/user-guide/features/mcp.md:91-97` |
| Network binding | dashboard `--host` `127.0.0.1`; API server `127.0.0.1`; Webapp **off**, `127.0.0.1:9120`; webhook adapter (when enabled) binds all interfaces on 8644 and rejects body-only V1 signatures | No (V1 rejection already in v0.23.5) | `hermes_cli/subcommands/dashboard.py:41`; `gateway/platforms/api_server.py:171`; `:981`; `gateway/platforms/webhook.py:60-64` |
| "Execution on this computer" (remote agent acting on the Desktop's machine) | **Off**; Ask every time or Always allow are opt-in | New feature, default off | `apps/desktop/electron/user-device/settings.ts:30`; PR #165743 |
| Background service at login | **On for new installs** from the bootstrap installer and first-run Desktop; existing installs unchanged; CI, Docker, Nix and non-interactive installs unchanged | **Yes, new in 1.0** | `apps/bootstrap-installer/src/store.ts:81-82` (`$installGatewayService = atom<boolean>(true)`); PR #165216 |
| Desktop / Webapp layout | redesigned workspace default; classic one switch away | Yes (UI only) | release notes; PR #152168 |
| Dashboard and `hermes serve` chats | run in the profile's gateway (`dashboard.sessions` unset = `gateway`); both commands print a deprecation notice | Yes (architecture) | `hermes_cli/web_server_session_relay.py:41-81`; PR #163897 |
| Hosted connectors | `tools.connectors.enabled: True` (Nous tool gateway apps) | No | `:1972` |
| Telemetry | shared metrics off, send off | No | `:2276-2279` |
| Terminal status reports | OSC 7501 status and OSC 7577 resume on (`display.program_status`, `program_resume`) | New, on | `:838` |
| Background LLM jobs | skill review every 10 tool iterations (code default; example config 15); memory review every 10 user turns; both skipped for cron; curator on (7 days, after 2 h idle), consolidation off | No | `agent/agent_init.py:1198`; `cli-config.yaml.example:1223`; `:1270`; `agent/turn_finalizer.py:635-641`; `:1445-1453` |
| Self-modification of skills and memory | allowed without approval (`write_approval: False` for both); every skill mutation ledgered (`ledger: True`) | No | `:1429`, `:1266`, `:1434` |
| Session history | auto-prune off | No | `:2223` |
| Cost display | token analytics hidden; comment says local totals "can be 10x-100x under the provider bill" | No | `:989-994` |

## What changed since 2026-12-01

"v0.23.6" means it shipped 2026-12-02. "1.0" means new in v1.0.0. "Main only" means after the tag.

| # | Section | Change | In | Evidence |
|---|---|---|---|---|
| 1 | Channels and surfaces | Adapters 26 to 21 in stable: Feishu, Weixin, QQ Bot official plugins; DingTalk, WeCom, Yuanbao unsupported Labs plugins; auto-migration. Channels connect live without restart; polite restarts; redesigned Desktop and Webapp; Inbox; Cloud machines auto-listed; group chats editable and cross-machine. | v0.23.6 (moves); 1.0 (rest) | `plugins/platforms/` at tags; v0.23.6 and v1.0.0 notes |
| 2 | Tool execution | New `device` backend: a remote or Cloud agent can run commands and edit files on the Desktop's own computer, off by default. Subagent step cap removed. Commands faster, secrets kept off disk (already v0.23.5). Pseudo-filesystem writes refused (#156063 fixed). | 1.0 | `terminal_backends/device.py:1-11`; PR #165743; `802d3d71` |
| 3 | Browser and computer use | Chromium pin fixed to 158.0.8127.88 (KEV fix) in **v0.23.6**; Desktop no longer bundles Chromium (downloaded on first use). Open P1 #157913: `browser_exec` runs arbitrary local Python with no approval gate, unfixed in 1.0. | v0.23.6; 1.0 | `pm/lock.json:67` at v0.23.6 and v1.0.0; #157913; PR #159303 open |
| 4 | Memory | ByteRover and RetainDB left core (no bundled memory plugin) in v0.23.6. Cross-profile `session_search` bug #159263 closed 12-08 as not reproducing on `main`. Storage behind one interface. | v0.23.6; 1.0 | `plugins/memory/` empty; #159263 |
| 5 | Extensibility | **In-tree MCP catalog (66 definitions) deleted**; `/mcp` picker; MCP self-healing reconnects; catalog 2,685 to 2,972 files; verified tier 9 to 20; default plugins auto-install; published plugin API list. | 1.0 | PR #148223; `mcp.md:91-97`; `plugin-catalog/` |
| 6 | Autonomy and scheduling | Unattended turns cannot merge, release or push to main; Inbox for job results; `/loop --forever`/`--later`; cron restart safety; start at login. | v0.23.6 / 1.0 | `remote_vcs.py`; notes |
| 7 | Multi-agent | Subagents unlimited steps by default; opt-in auto-resume; "N branches" view; group chats on a gateway across computers; Cloud machines appear on sign-in; `hermes cloud transfer`. | 1.0 | `:1308`, `:1342`; notes |
| 8 | Model flexibility | Providers 38 to 37 bundled (Google became a default-installed official catalog plugin). New models in pickers. About 2,600 fewer prompt tokens per request (project's figure). Google AI Ultra sign-in blocked for non-testers on day one. | 1.0 | `plugin-catalog/google.yaml`; notes; #166172 |
| 9 | Security | **No security default moved; SECURITY.md byte-identical.** Two tightenings (unattended VCS writes, `/yolo`). Two new advisories, both for flaws fixed in old versions. Five security fixes landed on `main` after the tag (not in 1.0). | 1.0 / main | diffs; advisories API; post-tag commits |
| 10 | Observability and ops | Idle-CPU P1 #160281 and DB-mutex P1 #156978 closed as fixed (in v1.0.0; mutex fix also v0.23.6). Update completes or rolls back; `hermes doctor` shows which process owns sessions. | v0.23.6 / 1.0 | compare API on fix commits |
| 11 | Install and setup | New installs start at login; signed per-arch `.msixbundle`; AppImage delta updates; one-question setup (v0.23.3). Desktop Bundled Release workflow still idle since 11-20; installers now built in `stable-release.yml`. | 1.0 | `store.ts:81-82`; Actions runs |
| 12 | Engineering quality | v0.23.6 shipped a gateway crash-loop for homes with a leftover QQ Bot folder (#163932, P1). v1.0.0 published from a failed rc.3 run with two tests waived by a maintainer. 71 issues in the first 7.5 hours, 51 bugs. Bugs 11,787 to 12,106 (+2.7%). CI on `main` 29 of last 30 decided runs green. | v0.23.6 / 1.0 | issues; Actions API |
| 13 | Docs and community | 1.0 notes finally curate v0.23.1-v0.23.6. hermesagent.com becomes the official address (main only). README drift persists. Version-window docs still name v0.24-v0.27. | 1.0 / main | notes; `README.md:26`; `plugins/index.md:321` |
| 14 | Self-improvement loop | **No change** to mechanism or defaults. New `post_curator_run` plugin hook. | 1.0 | `background_review.py:533`; notes |

## Follow-ups from 2026-12-01

| Item (2026-12-01) | Status at 2026-12-08 | Evidence |
|---|---|---|
| Stable bundled Chromium 156.0.8078.80 lacking the fix for KEV-listed CVE-2026-125350 (#161567) | **Fixed in stable** with v0.23.6 (12-02) and v1.0.0: `158.0.8127.88`. Desktop no longer ships Chromium at all; it downloads on first browser use. | `pm/lock.json:67` at v0.23.6 (contents API) and v1.0.0; #161567 closed 2026-12-01 |
| Outside posture review #40889 (June) | **Unchanged.** Open, P4, 0 comments, last update 2026-11-11. | `gh api issues/40889` |
| Smart approvals judged by a model | **Still the default** (`mode: smart`, `:1620`). Narrow tightenings only: unattended VCS writes refused, `/yolo` admin-only, more floor patterns. SECURITY.md still calls in-process screening a heuristic (`SECURITY.md:58-65`). | config; `remote_vcs.py` |
| Mis-built release history | No 1.0 or v0.23.6 tag was built from the wrong commit (both tags are ancestors of `main`: compare API `behind_by: 0`). But v0.23.6 shipped a start-up crash-loop regression (#163932), and v1.0.0 was published after its release-candidate run failed, with two tests waived (release note banner). No pulled release. | compare API; release notes; Actions |
| Idle CPU (#127647, #160281) and DB mutex (#156978) | #160281 (P1, idle gateway 50-70% of a core) **closed completed 12-02**; fix `9d838884` is in v1.0.0, not v0.23.6. #156978 (P1, 20-35 s writer mutex) **closed 12-02**; fix `6483a42e` in v0.23.6 and v1.0.0. Tracker #127647 (Desktop idle burn) **still open**, P2, 42 comments. Not re-measured. | `gh api compare/<sha>...v1.0.0` |
| Cross-profile memory search bug #159263 | **Closed 2026-12-08 17:18 UTC** by a maintainer: "does not reproduce" on `main` at `f2408d72` (after the tag). No fix commit named; not shown at v1.0.0. A related cross-profile `@file` leak was fixed after the tag (`3ca14315`, main only). | issue comment; post-tag commits |
| Adapters 26 to 21 and the unsupported tier | **Done in stable.** v1.0.0 bundles 21. Feishu, Weixin, QQ Bot are official plugins; DingTalk, WeCom, Yuanbao are Labs plugins (`tier: community`, repo `hermes-labs-plugins`), described as unsupported. Homes that used them get the plugin installed automatically. ByteRover and RetainDB memory also moved to Labs. | `plugins/platforms/` at tag; `plugin-catalog/dingtalk.yaml`; upgrade notes |
| #156063 (file tools write to `/dev`, `/proc`) | **Fixed in v1.0.0** (`802d3d71`, "refuse device and kernel pseudo-filesystem mutations"; not in v0.23.5 or v0.23.6). | compare API |
| #127094 (no overall deadline on sequential tool execution) | Open, P2, unchanged since 2026-09-29. | issue |
| v0.23.6 "in flight" | Shipped 2026-12-02 05:35 UTC after rc.3 failed, rc.4 cancelled, rc.5 passed. | `stable-release.yml` runs |

---

## 1. Messaging channels and surfaces

- **What exists (v1.0.0):** one gateway per machine serves all profiles and owns every session.
  - **Bundled adapters (21):** a2a, bluebubbles, buzz, discord, email, google_chat, irc, line, matrix, mattermost, ntfy, photon, raft, signal, simplex, slack, sms, teams, telegram, whatsapp, whatsapp_cloud (`git ls-tree v1.0.0 plugins/platforms/`).
  - **Catalog platforms:** Feishu/Lark, Weixin, QQ Bot (official, auto-installed for homes that used them); DingTalk, WeCom, Yuanbao (Labs, unsupported); Google Meet and the Teams meeting pipeline (opt-in official plugins); 117 `platform` entries in the catalog in total. The Hermes Mobile connector adds a send-only `push` platform and is installed by default (`plugin-catalog/hermes-mobile-app-connector.yaml:6-9`).
  - **Other surfaces:** CLI and TUI, Desktop (Windows, macOS, Linux AppImage), Webapp (off by default, `:981`), legacy dashboard and `hermes serve` (deprecated, now relayed into the gateway), ACP, `mcp-serve` plugin, Termux, voice, Bot Mode group chats, iOS/Android mobile apps through the connector.
- **New since 2026-12-01:**
  - A channel turns on within seconds of adding a token, with no gateway restart; settings changes restart only that adapter (#160180, already in v0.23.x; extended in 1.0).
  - Restarts wait until the gateway is idle instead of cutting turns (#155532, v0.23.2; extended).
  - Redesigned Desktop and Webapp layout by default (#152168, 1.0).
  - Hermes Cloud machines appear on the Machines page after Nous sign-in (#164777, 1.0).
  - An Inbox for scheduled-job results that you can reply to (#158555).
  - Group chats always run on a gateway, can seat bots from other computers, and can be edited after creation (#150656, #164800).
  - `/mute` per chat; long Telegram/Discord replies arrive as one `.md` file; one-time sign-in codes entered in a private Slack/Discord form the model never sees (#155584).
- **Weak or missing:**
  - Six channels left core; three of them are now unsupported Labs plugins.
  - First-day 1.0 reports: WhatsApp permanently disabled after one transient bridge failure (#166243); Telegram streaming bursts unthrottled edits (#166314); Webapp shows a connected platform as not set up when its token comes from the environment (#166341). All open, P2/P3.
  - #97065 (Keet setup crash) and #156504 (Telegram voice retries on a stale connection) still open.
- **Evidence:** tree listings at both tags; catalog files; v1.0.0 notes; issues via `gh api` (user reports, not reproduced).

## 2. Tool execution

- **What exists (v1.0.0):** PTY shell; background processes with a registry and exit notifications; file tools with fuzzy patching, checkpoints, tailing and directory listing; a persistent code kernel (`execute_code`); scripts calling tools over RPC; Python and TypeScript edits type-checked by ty and tsrs (about 20 ms warm, project's figure) with pyright/tsserver fallback (#162852).
- **Backends:** local (default), docker with egress control, ssh, modal and managed modal, daytona, vercel_sandbox (`terminal_backends/__init__.py:1-4`), plus plugin backends (bubblewrap, singularity in the catalog). New: a `device` backend that only a `device="user"` tool call creates; it runs commands through the Desktop app on the user's own computer with a per-call grant the app minted (`terminal_backends/device.py:1-11`). The Desktop setting defaults to `off` (`apps/desktop/electron/user-device/settings.ts:30`).
- **New since 2026-12-01:**
  - Remote/Cloud agent acting on the user's computer, opt-in, with Allow once / Allow for this chat / Deny cards (#165743, 1.0).
  - Subagents have no step cap by default (`:1308`, was 250).
  - Long foreground commands run to their own timeout instead of a 420 s cut (#137243).
  - `sudo` password passed only to `sudo` through askpass on all backends (#154649).
  - Pseudo-filesystem writes refused (#156063 fix in 1.0).
  - Mistyped tool names refused instead of run as another tool; missing required arguments refused with the field named (#161315, #153189).
  - Linux foreground commands run in their own systemd scope so a heavy build cannot take the gateway down (#132247).
- **Weak or missing:**
  - Default backend is still `local` (`:286`). SECURITY.md §2.2 still says code execution, MCP subprocesses, plugins, hooks and skills are not confined by a terminal-backend sandbox.
  - #127094 (no overall deadline on sequential tool execution) open since 2026-09-29.
  - Plugin `strip_env_keys` were ignored on the foreground `terminal` path; fixed only on `main` after the tag (`64a14bf2` and follow-ups).
  - First-day report #166200: remote `computer_use(device="user")` fails on Windows (Unix socket path passed to the Windows driver). The headline feature is new and has one platform bug on day one.
- **Evidence:** code at v1.0.0; PR file lists; post-tag commit messages; issues.

## 3. Browser and computer use

- **What exists (v1.0.0):** four browser tools (`tools/browser_use_cli.py:1049` `browser_exec`, `tools/browser_cdp_tool.py:510`, `tools/browser_dialog_tool.py:98`, `tools/browser_vault_tool.py:1377`) and `computer_use` (`tools/computer_use_tool.py:12`). `browser_exec` is "the only core browser" (`config_defaults.py:414`). Lightpanda engine; Camofox plugin; Browserbase, Browser Use and Firecrawl cloud browsers; cua computer use; Bot Screen (an agent's own desktop streamed to Desktop, with human takeover).
- **Password-manager sign-in:** Hermes vault, Bitwarden or 1Password fill logins without the model seeing the password; the in-app browser has a key button that fills but never submits; "Use My Real Browser Profile" brings real browser cookies (#150283); real-profile saved logins readable through CDP (`browser/real_profile_logins.py`, new in the tag, absent at v0.23.5).
- **Chromium:** pinned `158.0.8127.88` at v0.23.6 and v1.0.0 (`pm/lock.json:67`), which carries the fix #161567 asked for. Desktop bundles no Chromium; the first browser task downloads about 200 MB (#164163).
- **New since 2026-12-01:** the Chromium fix reached stable (v0.23.6); first-use Chromium download; sign-in codes from Slack/Discord; an agent's Overview page shows its screen live or as the last frame.
- **Weak or missing:**
  - **Open P1 security issue #157913 (filed 2026-11-19):** `browser_exec` runs model-supplied Python locally with only a URL/SSRF check and no approval gate, in any approval mode; a commenter adds that it runs in the gateway's environment, not the profile's terminal backend. The fix PR #159303 is open. At v1.0.0 `browser_exec` still checks only `_code_url_verdict` before running (`tools/browser_use_cli.py:785-799`). Unfixed in 1.0 and on `main`.
  - First-day report #166342: on Windows MSIX v1.0.0, `browser_exec` fails with `ModuleNotFoundError: cdp_use` (open, P3).
  - #156670 (keep computer-use windows off the user's active display; approval for foreground actions) open, P4.
  - Vision and computer-use quality depend on the model; cloud browsers need third-party accounts.
- **Evidence:** code at v1.0.0 and v0.23.6; issues #157913, #161567, #166342 (issue claims not reproduced).

## 4. Memory and personalisation

- **Built-in memory, unchanged:** `MEMORY.md` 2,200 chars and `USER.md` 1,375 chars (`config_defaults.py:1267-1268`), injected as a frozen snapshot; review nudge every 10 user turns (`:1270`); opt-in write approval that stages background writes (`:1266`).
- **Session search:** FTS5 over the session store, which now sits behind a storage interface that backends must pass (SQLite shipped; #149565). `SessionDB` and `hermes_state` modules are gone for plugins, with a stand-in until v0.27.0.
- **External memory:** **no bundled memory plugin** at v1.0.0 (`plugins/memory/` holds only the framework). ByteRover and RetainDB are Labs plugins (unsupported). Honcho, Mem0, OpenViking, Holographic, Supermemory and Hindsight are catalog plugins (`:1271-1273`); 159 `memory` entries in the catalog. Memory providers now receive the model, the previous message and resume state (#150257).
- **Compaction:** dropped tool output archived byte for byte on the local backend with a pointer the agent can page back (#156455); idle chats compacted before the prompt cache expires; summaries kept in the user's language.
- **Personalisation:** custom personalities editable in Desktop; per-profile `.env` keys in Settings; 256 agent orbs.
- **New since 2026-12-01:** the two memory plugins left stable core (v0.23.6); compaction reliability fixes; #159263 closed (see Follow-ups).
- **Weak or missing:** tiny built-in store by design; no bundled external memory; a cross-profile `@file` read leak under multiplexed profiles fixed only on `main` after the tag (`3ca14315`, `da54787a`); first-day bug #166311 (turn after resume and a second model switch writes the transcript out of order, open). No memory CVE found since 12-01.
- **Evidence:** config and tree at v1.0.0; catalog; notes; post-tag commits; issues (not reproduced).

## 5. Extensibility: skills, plugins, MCP

- **Skills:** 44 bundled and 141 optional `SKILL.md` (unchanged). `skills.index_desc_limit` default 60 chars (`:1398`). Optional skills fetched from third-party repos now name the repo (#155827).
- **Skills Guard:** `skills-guard-v17` (was v16), still a regex scan with trust tiers (`tools/skills_guard.py:26`); release notes say it "closes several decoding bypasses" (#153846). SECURITY.md §2.4 still calls it a review aid. Agent-written skills are not scanned (`:1420`).
- **Plugin catalog ("Hermes Market" in Desktop):** 2,972 entry files at v1.0.0 (2,685 at v0.23.5): 28 official, 20 verified, about 2,910 community, 14 without a tier line. Categories: 1,453 tools, 492 desktop, 204 automation, 199 models, 159 memory, 147 general, 117 platform, 107 web, 70 voice. Entries are pinned to a commit SHA and carry a "Disclosure" paragraph on data flow. New admission rules turn away piracy and coin-promotion plugins; a weekly job delists dead repos; a CI warning fires when a core change breaks a pinned catalog plugin (#157986).
- **Default plugins:** catalog entries marked `default` install and enable themselves on install, update and profile creation; a removed default stays removed (#154858, #161335). At v1.0.0: Hermes Mobile connector (`true`), Google provider (`>=1.0.0`), QQ Bot and Weixin (`>=0.24.0`, for homes that used them).
- **Plugin isolation:** default `in_process` (`:1677`); opt-in `host` mode. SECURITY.md §2.5 unchanged: plugins run with full agent privileges.
- **Plugin API:** a published list of importable modules, read by `hermes plugins validate` (#148773); `ctx.register_rpc`, `ctx.post_card`, `ctx.register_session_env`, `on_session_open` and `post_curator_run` hooks; plugins can run a profile's whole backend in a sandbox after a native consent dialog (#156725, #156727).
- **MCP:** client with OAuth (now also Google, Entra, monday.com), sampling, elicitation forms, per-call prices with spend limits (`tools/mcp/policy.py:307-373`), opt-in parallel calls, mTLS; server via `mcp-serve`; tool search on by default. New `/mcp` picker and `hermes mcp` to toggle servers and tools live, including servers bundled in plugins (#163891). Reconnects heal themselves; a server that never starts backs off up to hourly (#163815, #157815).
- **Removed in 1.0:** the **in-tree MCP catalog of 66 reviewed server definitions** (`optional-mcps/`) was deleted by PR #148223 ("refactor!: delete the in-tree MCP catalog", merged 2026-12-03). `hermes mcp install`, `catalog` and `picker` now only print the `hermes mcp add` command (`website/docs/user-guide/features/mcp.md:91-97`). Existing installs keep working. **This removal is not listed in the 1.0 upgrade notes** (searched the notes for "MCP catalog", "mcp install", "removed").
- **Weak or missing:** in-process plugins by default; regex-only skill scanning; review depth of about 2,910 community entries not verified; a new medium advisory (GHSA-rfch-f32v-386j, fixed in v0.23.4) showed that a plugin installed with `--no-enable` could run by claiming an enabled plugin's name in its own manifest, an incomplete fix of an earlier advisory; users who relied on the curated MCP list must now add servers by hand.
- **Evidence:** tree and catalog at v1.0.0 and v0.23.5; PR #148223 via `gh api search`; docs; advisories API.

## 6. Autonomy and scheduling

- **What exists (v1.0.0):** built-in cron with delivery to any channel, the Inbox or a Telegram DM topic; missed-run catch-up (`cron.catch_up_missed: True`, `:1743`); self-healing re-runs and cancel; Kanban workers and multi-gateway Kanban; idle curator; `/goal` with quality gates; `/loop` (now absorbs `/heartbeat`, adds `--forever` and `--later`); outbound webhooks; background service that starts at login on new installs.
- **Guards for unattended work:** cron, `-q`, unattended platforms and (new) Kanban/process/delegation wake turns default to `deny` for dangerous commands, and in those contexts refuse merges, releases, `gh api` writes and pushes to `main`/`master` (`approval/detection/remote_vcs.py:1-9`; `website/docs/user-guide/security.md`, "Remote repository writes with nobody present"). A feature-branch push stays allowed. Unattended platforms hard-stop repeated same-tool failure (`:550`).
- **New since 2026-12-01:** the unattended VCS guard (#163453, 1.0); Inbox; cron runs spanning a gateway restart deliver once; Kanban workers survive gateway stalls; start at login (#165216, 1.0); opt-in `delegation.auto_resume` restarts stopped subagents unattended (`:1342`, default false, comment: "spends tokens unattended").
- **Weak or missing:**
  - Spend limits cover priced MCP tools only, not model spend; token analytics stay hidden because local totals undercount (`:989-994`).
  - Subagents now run with no step cap by default, which removes one cost bound for unattended work.
  - First-day reports: a graceful restart kills a live agent cron fire (#166197); Kanban workers die when the gateway loop blocks on SQLite (#166234); empty cron cards (#166334). All open.
  - #158538 (proactivity design, 25 comments) and #158594 (Kanban cards stranded by drain) open.
- **Evidence:** code and docs at v1.0.0; notes; issues.

## 7. Multi-agent and delegation (including several machines)

- **Delegation:** 10 concurrent children (`:1321`), depth 1 (`agent/subagents/config.py:23`), subagent approvals auto-deny (`:1337`), no step cap (`:1308`). Durable subagents continue after a restart, crash or usage limit with `delegate_task(action="continue")`; up to 32 resumable for 48 h (`:1342`). Sibling subagents share prompt cache. Subagents in separate git worktrees show as an "N branches" list with owner and PR state (#164737).
- **Cross-agent:** A2A adapter (signed agent cards per the notes); Bot Mode group chats seat bots from other computers' gateways and keep running with Desktop closed; peers reach a hosted agent through `/api/peer` with a short-lived pass (#152395).
- **Several machines:**
  - Desktop and the Webapp keep many Hermes backends connected side by side (local, LAN, VPS, SSH, Hermes Cloud) (`website/docs/user-guide/multi-connection-desktop.md`).
  - **New in 1.0:** Hermes Cloud machines on the user's Nous account appear automatically after sign-in; sleeping machines are not woken by polls (#164777). Backup & Transfer saves a whole agent to one file or moves it onto a Cloud agent with Undo; `hermes cloud transfer` over SSH.
  - **New in 1.0:** a remote or Cloud agent can act on the Desktop's own computer (off by default) (#165743).
  - SSH connections attach to the gateway already running on the host.
  - Layered remote config with admin-locked keys and an admin-pinned managed scope (`remote-config.md`, `managed-scope.md`, unchanged).
  - I still found no command that pushes updates or runs commands across separately owned remote machines from one master; "fleet" in the docs means services on one machine or a Hermes Cloud account.
- **Weak or missing:** #97681 (bots collaborating across gateways) open; #159584 (consent rules between different owners' agents) is a plugin prototype; first-day #166267 (active agent on a remote multiplexed connection lists no history) open.
- **Evidence:** config and code at v1.0.0; docs present at both tags; notes; PR file lists.

## 8. Model flexibility and local LLMs

- **Providers:** 37 bundled model-provider plugins at v1.0.0. Google/Gemini left core and is an official catalog plugin installed by default from 1.0 (`plugin-catalog/google.yaml:1-11`), with Google AI Ultra plan sign-in and Gemini API keys. 199 `models` entries in the catalog.
- **New models named in the notes:** Gemini 4 Neon, Hydrogen and Carbon; GPT-6.2 Astra and Sol (+ Pro) with a `-900k` choice on Codex; Claude Fable 5.2; Claude Mythos 5.2 with `/fast` and 1M context; MiniMax-M4 and M3.1-Flash; Amazon Ergo 1.0; Qwen4 35B-A3B in the local catalog.
- **Caching:** one prompt-cache lifecycle per chat; `cache_ttl: auto` (1 h for human-paced chats, 5 m for subagents and cron) (`:689`); keep-alives only while cheaper than re-sending; a "Cache live · 4m" countdown in the status bar.
- **Fallbacks and pools:** fallback announced with the provider's error; short throttles bench a key for 30 s; several logins per agent-CLI provider (#161419); `hermes fallback check [--live]`.
- **Local:** managed llama.cpp runtime with hardware-aware picks; background reviews for the managed local endpoint wait for an idle GPU (`agent/review_idle_queue.py`); custom models can declare reasoning levels (#164699).
- **Fixed prompt size:** the project says three schema trims save about 2,600 prompt tokens per request with the same task success (#152464, #153254, #152474). No third-party measurement after 2026-10-22 found; the last one (DreamHost, v0.22.2) was about 12,200 tokens per CLI call. Not measured here.
- **Weak or missing:** Google AI Ultra sign-in in v1.0.0 is refused by Google for anyone outside the tester list; four reports in the first hours (#166172, #166208, #166210), closed by a maintainer as "isn't open for general availability yet". #156980 (`model.api_mode` ignored through the providers pool, P2) open. First-day: LM Studio reasoning replay re-injects prior thinking (#166205); aggregator `model.default` never resolves (#166213).
- **Evidence:** tree at tags; catalog; notes; issues (not reproduced).

## 9. Security and safe defaults

- **Official stance, unchanged:** SECURITY.md is byte-identical between v0.23.5 and v1.0.0. "The only security boundary against an adversarial LLM is the operating system" (`SECURITY.md:58-65`). The default local backend with untrusted input is "outside the supported security posture" (`:116-120`). Supported posture: whole-process wrapping in Hermes's Docker image or NVIDIA OpenShell. No bug bounty found.
- **Defaults:** see the Defaults table. Host execution, model-judged approvals, in-process plugins and unscanned agent-written skills are all unchanged in 1.0.
- **Tightened in 1.0:**
  - Unattended turns (cron, webhooks, API, Kanban/process/delegation wakes) refuse merges, releases, `gh api` writes and pushes to the default branch (#163453).
  - `/yolo` on a messaging platform needs a gateway admin and a private chat (#163433). With no admins configured every allowed user counts as one (`security.md`), so the gain depends on configuration.
  - `trust: untrusted` MCP servers need approval even for tools that claim read-only (#163496); invisible Unicode stripped from tool text (#151112).
  - Hardline floor blocks Windows disk wipes, drive-root deletes and shutdowns, sees commands after a heredoc, flags fetch-then-run (#155280, #155467, #155408).
  - Files API and previews refuse credential stores and SSH keys; link prefetch refuses private addresses (#153682, #154481); stdio MCP servers no longer get Hermes credentials via secret sources (#153845).
- **New CVEs and advisories since 2026-12-01:**

  | ID | Severity | What | Fix status |
  |---|---|---|---|
  | CVE-2026-144411 / GHSA-8hwc-9vw4-p6q9 (published 12-02) | High, CVSS 7.2 | Any allowed chat user could run host shell commands through `/goal gate add`, outside the terminal backend | Fixed in 0.21.1 (affected `>= 0.20.1, < 0.21.1`); v1.0.0 not affected |
  | GHSA-rfch-f32v-386j (published 12-07, no CVE) | Medium, CVSS 6.7 | A plugin installed with `--no-enable` runs at dashboard start by claiming an enabled plugin's name; incomplete fix of GHSA-mcfc-hp25-cjv7 | Fixed in 0.23.4 (affected `<= 0.23.3`); v1.0.0 not affected |
  | CVE-2026-140425 (OpenCVE updated 2026-12-03) | High, CVSS 4.0 7.3 | Dashboard CORS/WebSocket origin check let a page on another localhost port steal the session token and run commands | Fixed in 0.22.7 per the CVE text; v1.0.0 not affected |

  All three are disclosures of flaws already fixed in older versions. None affects v1.0.0 by the stated ranges. OpenCVE total rose from 46 to 48; radicalnotion.ai (third party) lists 48, 0 in CISA KEV, "40 with public exploits".
- **Open security work that affects v1.0.0:**
  - **#157913 (P1, open):** `browser_exec` runs arbitrary local Python without any approval gate (see §3). The fix PR #159303 is open.
  - **Fixed on `main` after the tag (not in v1.0.0):**
    - `approvals.deny` rules were not enforced when `config.yaml` could not be read and no good backup existed, so denied commands ran under YOLO (#165098, `type/security`, P2; fix `a7c0baec`, #166271, merged 2026-12-08 19:32).
    - Slack file downloads could send the bot token to a Web API path from a forged `url_private` (`349f994d`, `524c173b`, `b07eaced`).
    - A secondary profile's messaging turn could inline another profile's memory, SOUL.md, config or `state.db` through `@file` references (`3ca14315`, `da54787a`).
    - Skill dev servers (p5js, scrollcraft, gitnexus and others) listened on all interfaces (`e963fe80`, `548dd164`; #160824).
    - Plugin `strip_env_keys` ignored on the foreground terminal path (`64a14bf2` and follow-ups).
  - 279 open `type/security` issues (was 208): 75 opened and 35 closed since 12-01, so the count rose again after the triage drop reported last time.
- **Posture review #40889:** unchanged, open, P4, 0 comments.
- **Other:** `approvers: ["*"]` lets any admitted chat member answer an approval unless `approvers_only` is set (new opt-in). The Hermes Mobile connector now loads in-process in every profile by default and adds dashboard routes (idle until paired; catalog disclosure).
- **Evidence:** `git diff` of SECURITY.md and config; code at v1.0.0; advisories API; OpenCVE page (`"total": 48`); radicalnotion.ai (third party); post-tag commit messages via the compare API.

## 10. Observability and operations

- **What exists (v1.0.0):** `hermes doctor` (now shows which process owns chat sessions when an old serve or dashboard runs), summary-first `hermes status`, `hermes logs`, `hermes prompt-size`, `hermes fallback check`, `/usage`, `/context` with cache time left, `/insights`; Desktop and Webapp System pages; update receipts and a per-gateway version matrix; pre-update safety backups; `hermes pm`; config problems shown as a toast at launch (#163859); OSC 7501 terminal status badges; opt-in telemetry.
- **Update path:** a failed `hermes update` now ends fully applied or fully rolled back with a next step (#162750); restarts wait for live work; `hermes update --force` stops at once; MSIX updates stage while running (about 20 s downtime, project's figure); AppImage delta updates.
- **Resource use (outcomes):**
  - #160281 (P1, idle gateway 50-70% of a core, ~110 MB/s reads) closed completed 2026-12-02; fix in v1.0.0, not v0.23.6.
  - #156978 (P1, writer mutex held 20-35 s) closed 2026-12-02; fix in v0.23.6 and v1.0.0.
  - Multi-profile gateways no longer stall into watchdog restarts (notes, #162761 and others).
  - #127647 (Desktop idle burn tracker) still open, P2, 42 comments.
  - None re-measured here.
- **Cost visibility:** token analytics hidden by default because local totals undercount by up to "10x-100x" (`:989-994`).
- **Weak or missing:** first-day #166273 (P2, Windows): `hermes doctor`/`update` deadlock on the update lock for 30 minutes and the version never advances; #166276 (P3): `save_config()` can replace a whole config with defaults if a read came back empty; #166344: Desktop Routines card silently 401s.
- **Evidence:** notes; docs; compare API for fix commits; issues (not reproduced).

## 11. Install, setup and cross-platform

- **Endpoints [as of 2026-12-08]:** `https://hermes-agent.nousresearch.com/install.sh` HTTP 200 `text/plain`; `releases/latest` 302 to v1.0.0; docs 308 redirects on both `hermes-agent.nousresearch.com` and the new `hermesagent.com`. Docker `stable`, `latest`, `v1.0.0` and `-desktop` variants pushed 12:24 UTC. Nothing downloaded or run.
- **Paths:** `install.sh` (Linux, macOS, WSL2), PowerShell one-liner, signed MSIX / Microsoft Store and now signed per-architecture `.msixbundle` downloads, signed macOS app, Linux AppImage, bootstrap installer, Termux, Docker, Nix. GitHub releases carry no assets (0 for v1.0.0).
- **Setup:** one question with a free no-account model; setup never installs a service the user did not ask for on the CLI (#157746); but the bootstrap installer and first-run Desktop **tick "Run Hermes in the background at login" by default** (`apps/bootstrap-installer/src/store.ts:81-82`).
- **New since 2026-12-01:** start at login; Chromium out of Desktop bundles (about 200 MiB smaller per download); Windows non-ASCII user names install; `hermes uninstall` no longer deletes folders it cannot prove are a Hermes home (#144912); `hermes --version` under a second on blobless installs.
- **Desktop cadence:** the separate `Desktop Bundled Release` workflow has still not run since 2026-11-20; release candidates now build signed bundles inside `stable-release.yml` (jobs "Build signed release candidates (win32-x64, win32-arm64, darwin-arm64)"). A first-day report quotes "Store build 2026.8192.2543.0" for v1.0.0 (#166273), so the Store app got 1.0. Whether the `.exe`/`.dmg` installer channel got 1.0 was not confirmed: `hermes-assets.nousresearch.com/releases/tag/v1.0.0` returned 404.
- **Weak or missing:** Windows first-day reports (#166273 update-lock deadlock; #166342 MSIX browser import failure; #166164 window controls unclickable, closed); #161636 (Windows Desktop freezes the OS with a non-ASCII profile) still open, not confirmed against 1.0; #160261 (macOS setup app version 0.0.1) open; narrow desktop support (Windows 11 22H2+, macOS 13+, 64-bit) and Python 3.14 for managed installs.
- **Evidence:** `curl -sI` headers; Docker Hub tags API; Actions runs and job names; code at v1.0.0; issues.

## 12. Engineering quality and reliability [as of 2026-12-08]

**Outcomes for users in the period (2026-12-01 to 2026-12-08):**

- **Is 1.0 a re-badge?** No. v1.0.0 is 7,261 commits after v0.23.5 and 4,716 after v0.23.6; `git diff --shortstat v0.23.5 v1.0.0` reports 10,585 files changed (+809K / -263K lines), of which 2,577 files (+154K / -94K) are outside `apps/`, `tests/`, `website/`, `plugin-catalog/` and `contributors/`. It is also the long-promised curated roll-up: the notes "fully document the v0.23.1-v0.23.6 patch tags", and many headline items had already shipped in those patches (durable subagents, cache controller, one-question setup, browser sign-in, Esc Esc rewind). What is new in the tag itself is mostly product surface (redesigned Desktop/Webapp default, Cloud machines, remote execution on the user's computer, start at login, MCP picker) plus removals (MCP catalog, Google provider out of core). The version number was previously planned as v0.24.0 (every v0.23.x note said so); no versioning or support promise for 1.0 was found in the repo.
- **Release quality:**
  - **v0.23.6** (12-02): rc.3 failed, rc.4 cancelled, rc.5 passed. It shipped a P1 regression: on homes with a leftover QQ Bot folder the gateway crash-looped on every start (#163932, filed 12-04, fixed on `main` 12-04, PR #164154). No v0.23.7 was cut; the fix reached stable with v1.0.0.
  - **v1.0.0** (12-08): rc.2 cancelled; rc.3 at the tag commit **failed** (job "Full CI pipeline / Python tests / e2e"); a separate "Stable Release Publication" run published it at 12:19 UTC. The release note opens with two "Published with waived test" banners (the e2e job and a Windows x64 signed-package acceptance job), "waived by @teknium1", explained as test-harness faults (a test still expecting the Google provider in core; a catalog-refresh egress flake; an update test reading the wrong folder). The push CI run on the tag commit passed. Main later fixed those tests (`037585a0`, `30e23fec`, `17da59fd`).
  - Both tags are ancestors of `main` (compare API, behind 0). No release was pulled. **No hotfix release had been cut** when figures were taken, about 7.5 hours after 1.0; `main` was 112 commits ahead, including the security fixes in §9.
  - Canary builds: all 12 canary runs in `stable-release.yml` since 2026-12-01 07:01 UTC failed.
- **Regressions reported against 1.0 (first 7.5 hours):** 71 issues filed after 12:23 UTC, 51 labelled `type/bug` (51 P2, 21 P3 across all; one P1). The P1 was Google AI Ultra sign-in refused by Google for non-testers (4 reports, closed as "not open for general availability yet"). Others include the Windows remote computer-use socket bug (#166200), the Windows update-lock deadlock (#166273), MSIX browser import failure (#166342), MCP OAuth servers parking at startup despite cached tokens (#166248), MCP `InputRequiredResult` failing calls (#166230), WhatsApp disabled after one bridge failure (#166243), and redesign UI gaps (Inbox missing from the new rail, #166191; hidden sidebar unrecoverable, #166269). Titles with "regression" since 12-01: 2.
- **Bug backlog:** open `type/bug` 11,787 to **12,106** (+319, +2.7% in 7 days). Since 12-01: 857 bugs opened, 787 closed (537 completed). Inflow is about 1.1 times outflow, down from about 1.7 in the previous period; the backlog still grows.
- **Open P1s:** 8, including #157913 (browser_exec approval bypass, since 11-19), #155151 (compaction duplicates transcript rows), #147606 (Docker reinstalls dependencies every start), #135518 (headless gateways on Nous Portal die every 30 days), #125437 (failed update leaves a half-applied install, partly addressed by #162750).
- **"[Audit regression]" items:** #127094 still open, P2.
- **CI on `main`** (`ci.yaml`, push runs):
  - Last 30 decided runs (to 2026-12-08 19:50 UTC): **29 success, 1 failure (97%)**.
  - By window: 12-02 to 12-04: 183 success, 35 failure, 185 cancelled (84% of decided green). 12-05 to 12-08: 326 / 36 / 409 (90%).
  - Cancels remain high (superseded runs on a busy branch).
- **Inputs (context only):** 9,224 Python test files and about 67,230 test functions at v1.0.0; 51 workflow files; Python 3.22M lines with 1.98M in tests.
- **Maturity:** very heavily tested and fast-moving; the release channel kept its tags clean, but in this period it shipped one start-up crash regression (v0.23.6) and published 1.0 over a red release-candidate run with waived tests.
- **Evidence:** GitHub search, Actions and compare APIs; release notes; counts at the tags.

## 13. Docs, community and ecosystem [as of 2026-12-08]

- **Popularity:** 269,275 stars (+1,718 in 7 days), 61,434 forks (+530); about 7,288 contributors including anonymous (+270). 1,031 watchers.
- **License:** MIT, now followed by a "Third-Party Credentials and Fork Notice": forks must not reuse Nous's Google OAuth client ID (`LICENSE`, 11 lines added). GitHub's license detector now reports `NOASSERTION` instead of MIT.
- **Docs:** 440 pages under `website/docs`, a Simplified Chinese tree, 17-language locale files; READMEs in English, Chinese, Urdu, Spanish. `hermesagent.com` was made the official address on `main` after the tag (`c2c3f530`, `3b2d0458`); both domains answer.
- **Release notes:** 1.0 has a full curated note (about 104 KB) with highlights, upgrade notes, per-area changes, reverted items and contributor credits, ending a month of "deferred to v0.24.0" patch notes. The `HERMES_BUILDS_TABLE` placeholder was left in the published body as an HTML comment.
- **Ecosystem:** 2,972 catalog entries; the Plugin Hackathon; 20 verified vendors (Adaption, Apify, Fish Audio, NVIDIA Compass/NVFLARE/Switchyard, Obsidian, OpenShell, Stream, Together, Tripo3D and others); Labs plugin repo; mobile apps through the official connector. No independent coverage of 1.0 found yet (web search, 2026-12-08).
- **Weak or missing:** README drift persists: `README.md:26` still says session search uses "LLM summarization" and lists Honcho in the built-in loop (README changed by two lines only since v0.23.5). Developer docs still state deprecation windows in 0.x numbers ("supported through v0.24, v0.25 and v0.26 and removed no earlier than v0.27.0", `website/docs/developer-guide/plugins/index.md:321`), which no longer match a 1.0 version line; the 1.0 notes repeat "removed in v0.27.0". The MCP catalog removal is documented in the MCP page but not in the release's upgrade notes.
- **Evidence:** GitHub API; Docker Hub; counts at the tag; `curl -sI`; web search.

## 14. Self-improvement loop

Re-verified in code at v1.0.0. Unchanged in mechanism and defaults since 2026-12-01. It is an LLM-driven review loop, not model training.

- **Skill review:** after each reply the finalizer may spawn a background review fork unless `skip_background_review` is set, as it is for cron (`agent/turn_finalizer.py:635-641`). Interval `skills.creation_nudge_interval`, code default 10 (`agent/agent_init.py:1198`), example config 15 (`cli-config.yaml.example:1223`). Review model defaults to the main model replaying the full conversation; other models replay a compact digest (`config_defaults.py:786-796`).
- **Review prompt:** "Review the conversation above and update the skill library. Be ACTIVE" (`agent/background_review.py:533`), under a tool whitelist.
- **Memory review:** every 10 user turns (`:1270`).
- **Cost:** the code still estimates "~30K tokens / event" (`agent/turn_finalizer.py:636`; `agent/background_review.py:312`). On the managed local runtime reviews wait for an idle GPU.
- **Controls:** ledger of every skill mutation with before/after hashes and rollback (`:1434`); opt-in write approval for skills and memory (`:1429`, `:1266`); per-skill and curator locks; `/refine` on demand; `/review` spawns an independent reviewer subagent.
- **Curator:** every 7 days after 2 h idle; stale after 14 days, archived after 30, never deleted automatically; LLM consolidation off (`:1445-1453`).
- **New since 2026-12-01:** a `post_curator_run` plugin hook (notes, #151095 group); nothing else.
- **Weak or missing:** still **no evaluation gate** that tests whether a new or changed skill helps; agent-written skills are not scanned (`:1420`); quality rests on the model, the prompt, locks and the optional approval queue.
- **Evidence:** code at v1.0.0; config diff v0.23.5 to v1.0.0 shows no change in these keys.

---

## Stars and users

- 269,275 stars and 61,434 forks [as of 2026-12-08]. About 245 stars a day over the week, the same pace as the previous period; the 1.0 release had not visibly moved it 7.5 hours in.
- Usage signals: 1,288 issues and 2,944 PRs opened in 7 days; 71 issues in the first 7.5 hours after 1.0; Microsoft Store, Docker and Hermes Cloud distribution; a mobile app connector installed by default. No install or active-user counts are published; telemetry is opt-in and off.
- Honest reading: the largest community of the three by GitHub counts, with issue and PR volume well beyond what the project closes.

## Honest summary

**Strongest**

1. **A real 1.0 with breadth that users can get today.** 21 core adapters plus catalog channels, six core terminal backends plus a new opt-in "run on my computer" backend, 37 core provider plugins plus Google by default, polished MCP with a live picker and self-healing connections, cron with an Inbox, durable subagents, Cloud machines on sign-in, and a curated release note at last. Docker, Store and the CLI got 1.0 on the day.
2. **Learning loop with brakes,** unchanged and code-verified: background skill and memory review, curator, mutation ledger with rollback, locks, optional approval queue.
3. **Ecosystem:** about 269k stars, about 7.3k contributors, a SHA-pinned catalog of about 2,970 entries with data-flow disclosures and 20 verified vendors.

**Weakest**

1. **Security by default did not move at 1.0.** Host execution, model-judged approvals, in-process plugins, unscanned agent-written skills, identical SECURITY.md, posture review #40889 untouched. The release added narrow guards (unattended VCS writes, `/yolo`), but an open P1 approval bypass in the core browser tool (#157913) ships in 1.0, and five security fixes landed on `main` hours after the tag, not in it. More code runs by default (start at login, mobile connector, Google plugin).
2. **Release discipline under load:** v0.23.6 shipped a start-up crash-loop; v1.0.0 was published over a failed release-candidate run with two waived tests; every canary since 12-01 failed; 51 bugs in the first 7.5 hours, including a day-one sign-in feature that Google blocks for non-testers; no hotfix yet.
3. **Backlog, churn and removals:** 12,106 open bugs and still rising, 20.3k open issues, 34.4k open PRs; 7,261 commits between the previous review's stable and 1.0; six channels, two memory plugins, the Google provider and the 66-entry MCP catalog left core, the MCP catalog without an upgrade-note line.

## Unique strengths (candidates)

Judged against the 2026-12-01 OpenClaw and Tenant dossiers in the folder above (`../2026-12-01/`). Candidates only; the judges decide. The rivals may have changed since 2026-12-01.

1. **Browser sign-in through a password manager without the model seeing the password,** with one-time codes typed into a private Slack/Discord form (`tools/browser_vault_tool.py`; #155584). OpenClaw's report mentions a password-manager settings page in its browser panel, not agent sign-in through 1Password/Bitwarden; Tenant's lists none. **Option.** In v1.0.0.
2. **Declared per-call prices on MCP tools with spend limits** (`tools/mcp/policy.py:307-373`). Neither rival report describes per-tool pricing. **Option per server, enforced where declared.** In v1.0.0.
3. **A SHA-pinned plugin catalog with per-entry data-flow disclosures, official/verified/community tiers and default-install rules** (`plugin-catalog/*.yaml`). OpenClaw has ClawHub (different model); Tenant has no hub. **Default for installs.** In v1.0.0.
4. **Managed local llama.cpp runtime with hardware-aware picks and background reviews deferred until the GPU is idle** (`agent/review_idle_queue.py`). Neither rival report describes a managed local runtime. **Option.** In v1.0.0.
5. **Layered remote config plane with admin-locked keys and an admin-pinned managed scope,** plus Cloud machines that appear on sign-in. Tenant has a fleet with its own controls; OpenClaw removed its fleet management. The config-plane design is not described in either. **Option.** In v1.0.0.
6. **Unattended-turn guard that refuses merges, releases, API writes and pushes to the default branch however spelled** (`approval/detection/remote_vcs.py`). Neither rival report describes a VCS-specific guard for unattended turns. **Default.** New in v1.0.0.
7. **Signed MSIX / Microsoft Store and Termux distribution.** OpenClaw ships native mobile apps and a Windows app; neither rival report lists a Store package or Termux install. **Default install paths.**

No longer unique: human takeover of the agent's screen (OpenClaw lists browser human handoff); a remote agent acting on the user's machine (OpenClaw has device nodes; Tenant has a fleet).

## What I could not verify

- Anything that needs running Hermes: prompt size and the "2,600 fewer tokens" claim, review token cost (the 30K figure is the code's comment), idle CPU after the #160281 fix, approval behaviour, the new remote-execution grants.
- Whether `#159263` (cross-profile `session_search`) is fixed at v1.0.0; it was closed as not reproducing on a post-tag `main` commit, with no fix named.
- Whether the installer-based Desktop (`.exe`/`.dmg`) received 1.0: the Store build did per a user report; the assets host returned 404 for the tag URL.
- That `browser_exec` is enabled in every platform's default toolset (taken from #157913 and `config_defaults.py:414`; toolset membership not traced end to end).
- Whether the waived release tests hid a real product fault; the waiver says harness faults and the later test commits are consistent with that, but I did not re-run anything.
- The full CVE list: OpenCVE's total says 48 but only the first 20 were readable; radicalnotion.ai's "40 with public exploits" is a third-party figure.
- GHSA-mcfc-hp25-cjv7 (the advisory GHSA-rfch fixes incompletely) returns 404 in both advisory APIs; it may be unpublished.
- Review depth of about 2,910 community catalog entries.
- Whether the rise in open `type/security` (208 to 279) reflects new reports or relabelling.
- Third-party coverage of 1.0: none indexed when searched.

## Sources

- Repo: https://github.com/NousResearch/hermes-agent at `main` `0cc9202e` (2026-12-08); tags `v1.0.0` (`2e0157dd`), `v0.23.5` (`a428f534`); `v0.23.6` (`a6d60eda`) via contents API. Files: `SECURITY.md`, `LICENSE`, `README.md`, `hermes_cli/config_defaults.py`, `cli-config.yaml.example`, `approval/detection/remote_vcs.py`, `gateway/slash_commands.py`, `gateway/platforms/webhook.py`, `terminal_backends/`, `tools/browser_use_cli.py`, `tools/mcp/policy.py`, `tools/skills_guard.py`, `agent/`, `plugin-catalog/`, `pm/lock.json`, `apps/bootstrap-installer/src/store.ts`, `apps/desktop/electron/user-device/settings.ts`, `website/docs/`.
- Releases: https://github.com/NousResearch/hermes-agent/releases/tag/v1.0.0 and `/tag/v0.23.6`, fetched 2026-12-08.
- GitHub API [as of 2026-12-08]: repository, releases, compare (`v1.0.0...main`, `v0.23.5...v1.0.0`, `v0.23.6...v1.0.0`, fix-commit ancestry), search/issues, Actions runs (`ci.yaml`, `stable-release.yml` 366510197, `desktop-bundled-release.yml` 341569584, "Stable Release Publication"), jobs of run 48022218121, contributors, `security-advisories`, global `advisories`, pulls #148223, #152168, #154153, #157913-related #159303, #163433, #163453, #163897, #164764, #165216, #165323, #165743, #166103, #166271.
- Advisories: GHSA-8hwc-9vw4-p6q9 (CVE-2026-144411), GHSA-rfch-f32v-386j, GHSA-p22p-9ph6-gmrh (CVE-2026-130164).
- Issues: #40889, #97065, #97681, #125437, #127094, #127647, #135518, #147606, #155151, #156063, #156504, #156670, #156978, #156980, #157913, #158538, #158594, #159263, #159584, #160261, #160281, #160824, #161567, #161636, #163932, #165098, #166164, #166172, #166191, #166197, #166200, #166205, #166208, #166210, #166213, #166230, #166234, #166243, #166248, #166267, #166269, #166273, #166276, #166311, #166314, #166334, #166341, #166342, #166344.
- CVE databases: https://app.opencve.io/cve/?vendor=nousresearch&product=hermes-agent (fetched 2026-12-08, total 48); https://radicalnotion.ai/vendor/nousresearch/hermes-agent (third party, 48).
- Docker Hub: `hub.docker.com/v2/repositories/nousresearch/hermes-agent/tags` (fetched 2026-12-08).
- Install endpoints: `curl -sI` on `install.sh`, `releases/latest`, both docs domains (2026-12-08).
- Prompt size (third party, older): https://www.dreamhost.com/guides/hermes-agent/hermes-agent-monthly-cost/ (2026-10-22).
- Rival baselines for "Unique strengths": `../2026-12-01/dossier-openclaw.md`, `../2026-12-01/dossier-tenant.md`.
