# Tenant: capability dossier (stable `v0.4.2` and `main`, 2026-12-27)

Checked out: `main` = `3c2b4c52` (merge of PR #36, committed 2026-12-26 19:19 PST). This is the same commit as the tag **`v0.4.3-rc.5`** (`git rev-parse v0.4.3-rc.5^{commit} HEAD` gives one hash; `git diff --stat v0.4.3-rc.5 HEAD` is empty). Unless a line says `v0.4.2:`, every `path:line` below is from that tree. Remote: `github.com/Dog279/TENANT`, public, MIT (`gh repo view`).

**How to read the release labels.** The normal rule applies this time: what a user gets from the default install is the stable release.

| Label | Meaning |
|---|---|
| **stable** | In `v0.4.2` (commit `208dcdc`, published 2026-12-10). GitHub's "Latest", and what the install one-liners fetch |
| **pre-release only** | First in one of `v0.4.3-rc.1` to `rc.5`. A user has to ask for it |
| **main only** | On `main` after `rc.5`. **This set is empty today** |

**Releases since the last review** (`gh release list`; times UTC): `v0.4.2-rc.1` and `v0.4.2` (both 2026-12-10), `v0.4.3-rc.1` (2026-12-12), `rc.2` (2026-12-13), `rc.3` (2026-12-25), `rc.4` (2026-12-26), `rc.5` (2026-12-27). One stable, six pre-releases. The gap between stable and `main` is large: `git rev-list --count v0.4.2..HEAD` = 626 commits, 2,122 files, +120,543 / -71,300. `rc.3` alone holds 498 of those commits, and `rc.5` was published hours before this report.

**The repository was recreated.** On 2026-12-08 it became a new SHA-256 repository that starts from one commit. Commit hashes in the previous report (such as `06786d0`) do not exist in this clone, and pull request numbers restarted at #1. The root commit's message says earlier history stays "in the previous repository". This is not lost history, but it cannot be inspected here.

**Base for "what changed": `be8c5b9`**, the root commit (2026-12-08 14:33 PST = 22:33 UTC). I looked for the last commit at or before 2026-12-08 20:20 UTC; there is none (`git log --before` is empty), so the root commit is the nearest. It is about two hours later than the last review. Its message says its tree is the old `main` "after pull request 119", with the `crm` plugin removed. So it already contains old PRs #118 (container on native Linux Docker) and #119, which were not in the tree reviewed last time. I count the #118 fix as a change since the last review.

**Since the base:** 678 commits, 610 of them non-merge (264 fix, 153 docs, 138 feat, 39 test, 16 other; 79 of the docs commits only regenerate counted facts). 2,143 files, +124,562 / -70,981. Much of the deletion is PR #23, which removed 66,769 comments from the Go files. **36 pull requests: 35 merged (#2 to #36), 1 closed (#1, Dependabot). 0 have a GitHub review** (`gh pr list --state all --json reviews`: the lengths sum to 0). **No commit reached `main` outside a pull request** (`git log --first-parent --no-merges be8c5b9..HEAD` is empty). Last time there were five.

**Branch state:** no open pull request; `main` is the only remote branch.

**Tests:** section 12. The organiser runs the local suite. I built and ran nothing.

---

## Defaults: what happens out of the box

| Area | `v0.4.2` (stable) | `main` = `v0.4.3-rc.5` | Evidence |
|---|---|---|---|
| Shell exec (`os_exec`) | OS plugin registered, on only with `--os` or `/enable os`. Then category `exec`, which asks | Same | `cmd/tenant/plugin_os.go:56, 74, 91` |
| Where agent commands run, **macOS** | Interactive surfaces: **host**. Scheduled jobs: Seatbelt in **dry run**, which blocks nothing | **Seatbelt, enforcing, on every surface, by default.** Writes only to Desktop, Documents, Downloads and temp; secrets closed; network **on**. If the sandbox cannot start, commands ask or fail; they do not move to the host | `cmd/tenant/execprofiles.go:313-392, 417-460`; `CHANGELOG.md:200-274`; `docs/changes/exec-defaults-dry-run.md` |
| Where agent commands run, **Linux and Windows** | **Host, no confinement** | **Host, no confinement.** Unchanged | `execprofiles.go:446-450`; `SECURITY.md:1022` |
| Container sandbox | Opt-in through `exec_profiles`. Works on Docker Desktop, native Linux Docker Engine and rootless Docker | Same, opt-in | `v0.4.2:CHANGELOG.md` "Container sandbox (Linux)"; `CHANGELOG.md:1760-1817` |
| A command that names a secret file | Runs, if `exec` is allowed or it is read-only | **Refused before any approval** (text check, on every OS) | `CHANGELOG.md:285-298`; `internal/plugins/osys/paths.go:232-244` |
| Approvals, local surfaces | Nine categories, all **ask** | Same | `internal/approval/categories.go:5-17` |
| Approvals, Discord (and Telegram on `main`) | All **ask**, `computer` **deny**; the relay's exec mode **off** refuses commands, writes, irreversible actions and sends | Same; Telegram has its own broker and the same default | `internal/approval/broker.go:106-124`; `internal/config/config.go:277-290`; `CHANGELOG.md:1118-1134` |
| Approvals, iMessage | Every category **deny** | Same | `broker.go:101-103` |
| Read-only shell commands | Skip the prompt on local surfaces | Same | `broker.go:334-337`; `internal/plugins/osys/classify.go:439` |
| Scheduled jobs that can execute | **Off** until `cron.allow_exec` | Same. Turning it on now needs a signed-in browser or the terminal app; the API key alone cannot | `config.go:379`; `CHANGELOG.md:103-107` |
| The agent's own job tools (`cron_add` and others) | **Change the schedule without asking anyone, from any surface**, Discord and iMessage included | Every change asks. Defaults for what the agent may schedule: `host` ask; `host-exec`, `fleet`, `fleet-exec` deny | `CHANGELOG.md:1155-1171`; `cmd/tenant/cronperms.go:269` |
| Steps per turn | 16 (`DefaultPlanCeiling`) | **No limit** unless set. A turn ends on the repeat guard, a timeout or a stop; scheduled jobs keep a 15-minute limit | `v0.4.2:internal/config/config.go:771`; `CHANGELOG.md:501-509`; `cmd/tenant/cronmgr.go:1142-1145` |
| Computer use | **Off** until the operator's switch; then category `computer`, which asks. macOS and Windows | Same | `config.go:35`; `internal/plugins/desktop/dispatch.go:19-26`; `driver_other.go:1-9` |
| `tool_script` (scripts that call tools) | Not present | **Off** (`script_tools`) | `config.go:50`; `cmd/tenant/wiring.go:673-676` |
| On-demand tool loading | Off unless set | **On** above 40 enabled tools | `internal/agent/lazytools.go:58-64`; `CHANGELOG.md:888-897` |
| Cap on one tool result | 4,096 tokens on self-hosted vLLM only; no cap elsewhere | 4,096 on vLLM, **8,192 elsewhere** | `internal/model/profile.go:59-74` |
| Dashboard | On, `127.0.0.1:9770`, sign-in key | Same | `cmd/tenant/commands.go:2614` |
| Dashboard on the LAN | **Off**; when on, `0.0.0.0:9771` over HTTPS | Same | `cmd/tenant/dashboardlan.go:33`; `config.go:254-257` |
| Webhook for scheduled jobs | Not present | Route exists on the dashboard's own address, needs the dashboard key | `internal/dashboard/cron.go:89`; `CHANGELOG.md:1202-1218` |
| Fleet port | **Off** until `tenant fleet init`; then `0.0.0.0:9777`, mutual pinned TLS | Same | `cmd/tenant/fleethub.go:23` |
| Fleet enrollment | A valid one-time code confirms the machine on its own | Same | `cmd/tenant/fleethub.go:450-463` |
| A new fleet machine's modes | Copied from the master, except `computer`, which starts on ask | Same | `internal/approval/fleetlayers.go:509` |
| A fleet machine itself | Runs as root or SYSTEM; ceiling `full`; sandbox `host` | Same, **a Mac included**: the new macOS default does not reach fleet machines | `cmd/tenant/childctl.go:64-65`; `CHANGELOG.md:203-208` |
| Peer listener | Off until started; `127.0.0.1:9100` from the CLI, `0.0.0.0:9100` from the TUI | Same | `cmd/tenant/peerctl.go:94-106`; `commands.go:2496` |
| Team-run limits | **Off**: no default token, cost, time, tool-call or helpers-per-run limit. Guards: 4 helpers, 4 browsers, 1,000 bus messages | Same; now editable on the dashboard | `internal/orchestra/budget.go:76-82` |
| Background memory jobs | **On**: distillation every 10 min, profile re-synthesis every 15 min (an LLM call), consolidation, heuristic skill proposals | Same | `cmd/tenant/serve.go:50-51`; `commands.go:2352-2381` |
| Improvement loop, turn grading, candidate check, day's-work intake, nightly eval | Only the nightly eval existed: off | **All off** until a cadence is set. The two master switches are "on", but that starts nothing without a cadence | `cmd/tenant/improvectl.go:148-166`; `config.go:311-331, 342-344` |
| Improvement of scheduled jobs | Not present | A daily pass is on, but **every job's setting is Off**, so it does nothing until a job is set to Ask or Allow | `cmd/tenant/improvesettings.go:18, 36-44`; `CHANGELOG.md:43-61` |
| A change the loop kept | n/a | Goes live **by itself** when the loop ran in the background (`improve.approval` unset means allow) | `config.go:365`; `docs/EVAL.md` "The improvement loop" |
| Conversation titles | Not present | **On**: one extra model request per conversation, then one per ten messages | `cmd/tenant/wiring.go:657`; `CHANGELOG.md:128-139` |
| Update verification | The binary carries the project's Ed25519 key and takes only a release whose `checksums.txt.sig` verifies | Same | `internal/selfupdate/checks.go:14-24`; `gh release view v0.4.2` (asset `checksums.txt.sig` present) |
| Process protection | **On**, no switch | Same | `cmd/tenant/main.go:16-19` |

---

## What changed since 2026-12-08

"Release" says where a user first finds it. Checked with `git tag --contains` on the feature's commit.

| # | Capability | Change | Release | Evidence |
|---|---|---|---|---|
| 1 | Channels and surfaces | **Telegram relay** with approval buttons; `deliver` sends job and goal results to Discord or Telegram; Chat page can reopen the last 30 conversations, rename, compact, add a message mid-task; generated titles | rc.3; titles rc.4 | `dfc495f`, `06459b5`, `9c5953d`; PRs #16, #33, #34 |
| 2 | Tool execution | Container sandbox works on native Linux Docker and rootless Docker | **stable** | `CHANGELOG.md:1760-1817` |
| | | macOS Seatbelt enforcing by default; secret-file check; `tool_script`; skill scripts; at most 32 tool calls a reply; no step limit by default | rc.3; no step limit rc.5 | PRs #15, #24, #26, #27, #33, #36 |
| 3 | Browser and computer use | Run dialog, Task Scheduler, Automator and Shortcuts treated as terminals; Spotlight named correctly; API-key helpers refused | **stable** | `CHANGELOG.md:1588-1701` |
| | | Screens of fleet machines reach the model; macOS permission requests; one scheduled job can be allowed the screen | rc.3 to rc.5 | PRs #33, #34, #35 |
| 4 | Memory | Per-conversation archive files; memory jobs work on servers that refuse `guided_json`; prompt start fixed during a task | rc.3 | `CHANGELOG.md:428-482` |
| 5 | Extensibility | Trusted skills' **scripts run**; long skills listed and read on demand; MCP SDK 1.9.1; changed connector tools held for approval, across restarts | rc.3 | PRs #15, #17, #20, #21, #24, #31 |
| 6 | Autonomy | **Webhook** starts a job; per-job settings, editing and powers; jobs on fleet machines; clean conversation for every run | rc.3 to rc.5 | PRs #15, #33, #34, #36 |
| 7 | Multi-agent | Fleet acceptance round on three machines; eleven timing faults fixed; scheduled jobs on machines; helpers get fleet tools | Record: **stable**. Rest: rc.1, rc.3 | `docs/qa/2026-12-09-fleet-acceptance-lab.md`; PRs #10, #33 |
| 8 | Models | Token counts recorded for OpenAI-compatible servers | **stable** | `CHANGELOG.md:1748-1759` |
| | | OpenRouter and Gemini presets; reasoning effort reaches vLLM; Claude Code provider isolated from the CLI's own tools; smaller prompts | rc.3 | PRs #15, #18, #21, #33 |
| 9 | Security | PowerShell module hole closed; first machine-checked decisions | **stable** | `CHANGELOG.md:1573-1586, 1648-1680` |
| | | Nine verified files in all; many fixes (section 9) | rc.1 to rc.5 | `ls **/*_core.go`; `SECURITY.md:874-989` |
| 10 | Operations | Safer update (first-run wait, downgrade guard, failed-restart rollback); new alerts; log index repair | Part stable, part rc | `CHANGELOG.md:1706-1747, 449-454` |
| 11 | Install | First stable release with the signature; install script permissions fixed on Windows | **stable**; script rc.1 | `gh release view v0.4.2`; TEN-660 |
| 12 | Engineering | Coding rules with checks; live container CI; proofs CI; admins now bound by required checks; all comments removed from Go | n/a | PRs #12, #13, #23; `gh api .../protection` |
| 13 | Docs and community | Contributing guide, code of conduct, issue forms, roadmap, PR template | On `main` | PR #15; health 85% |
| 14 | Self-improvement | **Improvement loop** that measures changes on the user's own work, per-job improvement with watch and revert | **rc.5 only** (one day old) | PR #36; `docs/EVAL.md` |

---

## Follow-ups from 2026-12-08

Jira status from one search on 2026-12-27.

**(a) The previous report's "found along the way" items**

| Ticket | Item | Jira | Code now | Evidence |
|---|---|---|---|---|
| TEN-599 | Fleet secret list missed homes outside `/home` | Done | Fixed, and now in **stable** | `v0.4.2` changelog |
| TEN-600 | Latest checked less than the betas | Done | **Closed.** `v0.4.2` carries the key check and ships `checksums.txt.sig` | `gh release view v0.4.2` |
| TEN-601 | Two fleet defaults got looser | To Do | **Unchanged** | `fleethub.go:450`; `fleetlayers.go:509` |
| TEN-602 | Unattended work not confined by default | To Do | **Partly.** macOS jobs confined (pre-release only). Linux, Windows and all fleet machines: unchanged | `execprofiles.go:446-460` |
| TEN-603 | No default spend limit for team runs | To Do | **Unchanged**; limits can now be edited on a page | `budget.go:76-82` |
| TEN-604 | Fixed token cost per call unrecorded | To Do | **Partly measured** (section 8): tool definitions 2,386 to 3,046 tokens a call in the eval's 25-tool setup. No figure for a full install, and background jobs' spend is not recorded | `docs/qa/2026-12-15-tool-loop-baseline.md`; `2026-12-16-prompt-size.md` |
| TEN-605 | Tests that depend on the shell on Windows | Done | Fixed (skips when `bash` is only the WSL launcher) | commit `bf86c7e`; PR #3 |
| TEN-606 | Stale text | Done | Fixed: no file outside `Tracking` and the changelog cites the missing plans; README says nine categories. New stale text: section 13 | `git grep gap6-fleet-plan` is empty |
| TEN-607 | `git` runs what a hostile folder's config names, with no prompt | To Do | **Unchanged** | `classify.go:275` |
| TEN-587 | Process: admins, reviewers, tag cadence | Done | **Half.** `enforce_admins` is now **true** and nobody pushed straight to `main`. Still no required review and 0 reviews on 35 merged PRs | `gh api .../branches/main/protection` |

**(b) The previous gap table**

| Gap | Tickets (Jira) | Moved? |
|---|---|---|
| Channels | TEN-494 (To Do) | **Yes, pre-release only:** Telegram and `deliver`. Slack is not built |
| Docs, community | TEN-576, 586, 448 (To Do); TEN-585 (Done) | Entry points: yes. Outside users, outside review: **no** |
| Browser | TEN-579, TEN-581 (To Do) | **No:** no coordinate clicks, no full-page capture, no human takeover |
| Desktop control | TEN-574, 580 (In Progress) | Now in **stable** on macOS and Windows. Linux: no |
| Skill scripts | TEN-590 (Done) | **Yes, pre-release only** |
| Skill marketplace | TEN-591 (To Do) | **No** |
| Webhook | TEN-593 (Done) | **Yes, pre-release only** |
| Watchdog for `serve` | TEN-594 (To Do) | **No** |
| Code runner, sandboxed background jobs | TEN-583 (Done), TEN-575 (In Progress) | Now in **stable** |
| PTY | TEN-582 (To Do) | **No** (no pty module in `go.mod`) |
| Learning loop | TEN-592, TEN-452 (To Do) | **Code yes, rc.5 only.** Jira does not reflect it. No fitness baseline is shipped |
| Homebrew, Docker image; Linux system service | TEN-596, TEN-597 (To Do) | **No** |
| Model presets | TEN-588 (Done) | OpenRouter and Gemini: yes, pre-release only. Bedrock, Vertex, Azure: no |
| Fleet acceptance record | TEN-598 (Done) | **Yes** |
| Worktree per helper | TEN-595 (To Do) | **No** |
| Bundled embedder, vector index | TEN-589 (To Do) | **No** |
| Container on native Linux Docker | (old PR #118) | **Yes, stable** |

**(c) Items the previous report could not verify, now answered.** The macOS host-job exit path ran on a real Mac and passed, for a clean stop and for a kill. macOS process protection ran on a real Mac (`docs/qa/2026-12-09-macos-acceptance-macos-26.md`, rows 5 and 6). Still not run: the screen tools on a real second machine, and a root child reaching the logged-in user's screen on a Mac (row 10).

---

## 1. Messaging channels and surfaces

**What exists**

| Surface | What it does | Release | Evidence |
|---|---|---|---|
| Terminal app (TUI) | Streaming chat, activity feed, slash commands, image paste, message mid-turn, approval cards | stable | `internal/tui/` (10,055 non-test lines) |
| CLI | One-shot per plugin (`tenant os`, `tenant web`), `chat`, `orchestrate`, `research`, `goal`, `review`, `fleet`, `child`, `update`, `service`, `sandbox`, `security audit`, `doctor`; shell completion | stable | `cmd/tenant/cliregistry.go`; `README.md` "Commands" |
| Web dashboard | Server-rendered, no external loads, sign-in key. Pages for overview, chat, approvals, safety, tools, helpers, scheduled jobs, logs, memory, MCP, models, fleet, quality, research, skills, access, update | stable | `internal/dashboard/` (15,734 non-test lines); `internal/dashboard/templates/` |
| Discord | Direct messages drive the agent; approve with buttons; attachments; catch-up of messages sent while down. Off until configured | stable | `cmd/tenant/discordrelay.go` |
| **Telegram** | Private messages drive a dedicated agent; Approve and Deny buttons only the operator can press; photos and files to 20 MB; long polling, so no open port; exec mode off by default | **pre-release only** (rc.3) | `cmd/tenant/telegramrelay.go`; `internal/plugins/telegram/client.go:19`; `CHANGELOG.md:1118-1134` |
| iMessage | Native macOS or BlueBubbles; passive and respond modes; allowlist; every category denied by default | stable | `cmd/tenant/imessagerelay.go`; `broker.go:101` |
| MCP server | `tenant mcp-memory` over stdio, or SSE with a bearer token; memory tools, or every tool with `--tools` | stable | `internal/mcpserver/`; `commands.go:364` |
| JSON API | Chat, logs, fleet, tools, jobs, with an API key | stable | `internal/dashboard/`; docs page `dashboard/api` |

**Dashboard Chat, new and pre-release only:** the last 30 conversations can be listed, opened and renamed, and every open page follows (`CHANGELOG.md:460-473`). A message sent while the agent works joins the running task (`:405-414`). A meter shows how full the context is, with Compact (`:415-427`). Titles are written by the model (`:128-139`). Only a signed-in browser can list, open or rename.

**`deliver`, pre-release only:** a scheduled job's result and a finished `/goal` go to the feed and to Discord or Telegram (`cmd/tenant/deliver.go`). In `v0.4.2` job results go to Discord only.

**Proof.** No record in `docs/qa/` or in a pull request says that Telegram ran against the real service. PRs #29, #30 and #31 each say that chat cards were not tried on real Discord, Telegram or iMessage. The evidence for Telegram is unit tests and two code reviews by agents (PR #16).

**Not present:** Slack, WhatsApp, Signal, Matrix, Teams, email as a channel, SMS, voice in or out, a mobile app. `docs/ROADMAP.md` defers voice, mobile and "20 channels" on purpose.

**Weaknesses.** Stable users have two chat channels, the same two as at the last four reviews. In `v0.4.2`, anyone in a Discord server who mentioned the bot could deny every pending card, or approve one by typing a code shown in the channel. The fix is pre-release only (`CHANGELOG.md:1149-1153`).

## 2. Tool execution

**What exists in stable `v0.4.2`**
- **Tools:** `os_sysinfo`, `os_read_file`, `os_read_image`, `os_list_dir`, `os_processes`, `os_write_file`, `os_append_file`, `os_edit_file`, `os_make_dir`, `os_exec`, `os_process`, `os_python` (`internal/plugins/osys/dispatch.go:149-165` and on).
- **`os_exec`:** PowerShell on Windows, `sh` elsewhere. Timeout 120 s by default, 600 s at most (`osys.go:33-34`).
- **Background commands:** at most 8 at once, 64 MB of log each (`process.go:43-44`). List, read the log, wait, kill, type one line. A job ends whole, and ends when Tenant dies.
- **`os_python`:** a Python session that keeps its variables between calls; 60 s by default, 10 minutes at most (`pyrun.go:23-26`). Uses the machine's Python, or the image's in the container.
- **Container sandbox (opt-in):** one hardened container per command: read-only root, no capabilities, only the named folders. Background jobs run inside it under a small supervisor that ends the container when Tenant's heartbeat (every 30 s) stops (`internal/sandbox/container_job.go:21, 206`). Since `v0.4.2` it works on a native Linux Docker Engine and on rootless Docker. The changelog records 25 of 25 live cases and 4 of 4 self-test cases on six set-ups (`CHANGELOG.md:1810-1817`).
- **File edits** go through a temporary file and a rename. Reads page by line.
- **Read-only commands** skip the prompt on local surfaces (`classify.go:439`).
- **Command rules** such as `os_exec(brew install *)` allow, ask or deny (`README.md` "Safety").

**New, pre-release only**
- **macOS sandbox enforcing by default** (rc.3). See Defaults and section 9. `git` and `gh` can use the ssh agent and file-based logins inside it without asking; keychain logins still ask (`CHANGELOG.md:157-199`).
- **`tool_script`** (rc.3, **off by default**): the model writes one script in Starlark, a small Python-like language built into the binary, and the script makes many tool calls. Each call is approved exactly as a direct call. Limits: 50 calls a step, 2 minutes, 1 GB allocated, 500 million steps (`internal/agent/scripttools.go:24`; `internal/script/child.go:30-31`; `run.go:23`). It runs in a child process with an empty environment.
- **Skill scripts** (section 5).
- **On-demand tools:** above 40 enabled tools the model gets a small set, a catalogue, `tool_search` and `load_tool` (`lazytools.go:58-91`).
- **One reply runs at most 32 tool calls**, and repeats run once (`CHANGELOG.md:912-920`).
- **A sandboxed task can no longer use a background process started outside the sandbox** (rc.4, `CHANGELOG.md:96-102`).

**Measured** (`docs/qa/2026-12-20-script-writes.md`, three runs each way): with `tool_script` on, Opus passed 17 of 17 tasks either way and used 38% fewer prompt tokens (PR #27). A self-hosted model passed 17, 17, 17 against 17, 16, 16 and used 25% fewer. The note says "nothing here is a statistical result", and that nearly all the saving on the self-hosted model comes from one large-file task.

**Weaknesses**
- **No PTY.** Full-screen and interactive programs do not work. `ROADMAP.md` lists it under Next.
- On Linux and Windows commands run on the host by default, in stable and in the pre-release.
- On macOS under the new sandbox, a command still running at its timeout is **ended**, not moved to the background, and background commands and `os_python` have no "ask to run outside" step (`CHANGELOG.md:209-216`).
- The secret-file check reads the command's text. A path built at run time gets past it; `SECURITY.md` says so. It does not cover `os_python` code (`SECURITY.md:404`).
- `tool_script` approvals were tested with fake approvers, not on a real install (`2026-12-20-script-writes.md`, "Not verified").
- An exec profile that is skipped at load falls back to the host (TEN-754, To Do).

## 3. Browser and computer use

**Browser (stable)** (`internal/plugins/web`, 2,041 non-test lines): headless Chrome with `web_search`, `web_navigate`, `web_read`, `web_find`, `web_links`, `web_screenshot`, `web_click`, `web_fill`, `web_select` (`dispatch.go:86` and on). Clicks take visible text or a CSS selector. Models that can see get the screenshot. Private addresses are blocked unless named (`cmd/tenant/plugin_web.go:65`). No new browser feature since the last review; the diff since `v0.4.2` is +78 / -422 lines, mostly the comment removal. On macOS the pre-release moves the browser's profile and control port out of reach of sandboxed commands (`CHANGELOG.md:253-256`).

**Desktop computer use (stable since `v0.4.2`; off by default).** Eight tools: look, zoom, click, drag, scroll, type, key, bring a program forward (`internal/plugins/desktop/dispatch.go:19-26`).
- **macOS and Windows. Linux is not built**: every call answers "unsupported" (`driver_other.go:1-9`).
- Needs the operator's switch. Then every look and every action asks in its own category, `computer`. The card names the program and window.
- **Refused before anyone is asked:** turns from Discord, iMessage or a scheduled job, and turns sent with only the API key, their helpers included (TEN-646, stable). Keys and text into a terminal, a code editor, the Windows Run dialog, Task Scheduler, or on a Mac Automator and Shortcuts. `win+r` is never sent (TEN-622, stable).
- The rule "no keys or text to a terminal" is machine-checked (`terminal_core.go`). Which programs count as terminals is a list and is not proven.
- **Stated gap:** the Start menu's search box, an Explorer address bar, and a browser's address bar and developer console also run what is typed, and are typed into after approval (`CHANGELOG.md:1691-1700`).

**New, pre-release only**
- **The model sees a fleet machine's screen** (rc.3): pictures come back over the link, at most four and 1.5 MiB an answer (`CHANGELOG.md:308-317`).
- A Mac is asked for Screen Recording and Accessibility at install and when computer use is turned on (`CHANGELOG.md:336-350`).
- **One scheduled job at a time can be allowed the screen** (rc.4), by a signed-in person only; it then acts with nobody asked (`CHANGELOG.md:67-95`).
- Two fixes in rc.5 (PR #35). With computer use on, a strict model server (vLLM with a Mistral model) refused **every** turn, because one tool's definition was malformed. And a scheduled job allowed the screen could not see the pictures. **The first fault is present in `v0.4.2`** (`v0.4.2:internal/plugins/desktop/dispatch.go:113-115` encodes an empty list as `null`; the fix is only in rc.5).

**Proof on real machines**
- Windows 11, 2026-12-09: a look and an action the operator **denied**; nothing was captured, nothing moved (`docs/qa/2026-12-09-computer-use-denied-windows-11.md`).
- macOS 26.5, 2026-12-09: approved actions happened, denied ones touched nothing, terminals were refused keys (`docs/qa/2026-12-09-macos-acceptance-macos-26.md`, row 7).
- Windows, rc.5's fix: a scheduled job looked, clicked, typed a line into Notepad and reported it, in 1m12s with 9 pictures (PR #35).
- **Not run:** computer use on a real second machine through the fleet (PR #33: "a fleet Mac's screen over a real link" is not verified); the macOS permission request from a real Mac's service (`docs/fleet-runbook.md:929`).

**Weaknesses.** Browser: no clicks at a point, no full-page capture (TEN-579), no way for a person to take over a login (TEN-581). Desktop: no Linux.

## 4. Memory and personalisation

**What exists (stable)** (`internal/memory`, 8,140 non-test lines)
- **Tiers:** an operator-only identity file ("soul"), the working window, episodes (SQLite with full-text search and embeddings), distilled facts with quality and decay, skills, an append-only archive, a user profile put into every turn, per-project documents, and Markdown import (`ls internal/memory`).
- **Search:** full text plus cosine similarity over embeddings. The vector part compares against every row; there is no index (`internal/memory/cosine/cosine.go:5`).
- **Compaction** summarises from the archive and keeps a goal header.
- **Tools:** `memory_remember`, `memory_recall`, `memory_search`, `memory_history`, `memory_fact_add`, `recall`.
- **Background, on by default:** facts distilled every 10 minutes, profile rewritten every 15, duplicates merged (`serve.go:50-51`; `commands.go:2352-2381`).
- **Privacy:** retention per kind of data, forget, export (`tenant privacy`).
- **Fleet memory:** each machine's turns form a separate memory, saved to the machine only as encrypted snapshots, every 5 minutes (`cmd/tenant/fleetmemory.go:36`).
- **Inspection:** dashboard pages for facts, where a fact came from, history over time, removed facts and the soul (`internal/dashboard/templates/memory_*.html`).

**New, pre-release only**
- Each new conversation is a session with its own archive file. Before, one file held everything since start, and a compaction could bring a cleared conversation back into the prompt (`CHANGELOG.md:474-482`). That fault is in `v0.4.2`.
- Distillation, consolidation and reflection failed on model servers that refuse the `guided_json` field; fixed (`:444-454`). So in `v0.4.2` memory upkeep fails on those servers.
- Self-improvement jobs read the **newest** turns (rc.5). Before, they read the oldest, so once an agent had enough history "its new work was never looked at" (`:702-712`). Also in `v0.4.2`.
- A running Tenant keeps its database locks. Before, on macOS and Linux, another program opening the database could make Tenant blind to later changes (`:993-1010`).
- Forgetting one episode now removes the whole task from the archive (`:455-459`).

**Weaknesses.** Embeddings need a separate service, usually Ollama; without one, search is text only. No bundled embedder and no vector index (TEN-589, To Do). Data is stored in plain text on disk (`SECURITY.md:170`). The eval has four recall tasks (`internal/eval/tasks/fitness/`); no other measurement of memory quality was found.

## 5. Extensibility: skills, plugins, MCP

**What exists (stable)**
- **First-party plugins,** compiled in: shell and files, web, SQL (SQLite), wiki, Google Workspace, X, iMessage, Discord, GitHub, Atlassian, SimpleFIN, cron, remote MCP, 1Password, desktop: 15 packages. `main` has 16 with Telegram (`docs/ARCHITECTURE.md` facts table). The `crm` plugin was removed; it had wrapped a program Tenant never shipped.
- **No third-party plugin interface, by design** (`docs/adr/0001-appliance-not-framework.md`). Extension is through MCP servers and skills.
- **MCP client:** local (stdio) and remote (Streamable HTTP) servers, OAuth sign-in. The agent can add a server itself (`mcp_add`, `mcp_list`, `mcp_remove`, `mcp_trust`), behind the `mcp` category. New servers are untrusted.
- **MCP server:** section 1.
- **Agent Skills** (`SKILL.md`): import, export, versions, diff, revert, trust. `skill_save` lets the agent write one; it stays untrusted until a person accepts it.
- **1Password:** read, create, edit and delete items, each in its own category (`cmd/tenant/plugin_onepassword.go:63` and the `op_*` tools).

**New, pre-release only (rc.3 unless a line says otherwise)**
- **A trusted skill's scripts run** (`skill_script`): `.sh`, `.bash`, `.py`, `.ps1`; at most 32 scripts of 120 KiB (`internal/skillpkg/skillpkg.go:32-33`). Hashes are checked against the import. Every run asks, even when `exec` is on allow. None runs from a chat channel or a fleet machine. Checked on a real Mac (PR #17). In `v0.4.2` scripts are listed and not run.
- **Long skills are listed by name** and read with `skill_read` when needed (`CHANGELOG.md:1012-1021`).
- **Helpers can read their starter's skills** (rc.5, `:666-671`). Before, a helper was told there was no such skill.
- **MCP:** SDK v1.9.1 and the `2026-07-28` protocol revision; structured results reach the model; a server's changed tool list is picked up live (`:1050-1071`).
- **A new or changed connector tool is held** until the operator accepts the definition shown, across restarts (`:627-644, 968-991`). In `v0.4.2` a server could change a tool's description and the model got it unasked.

**Proof.** The live tool change was tested against a real local server process (PR #20, comment). Signing in to a hosted connector on this build was **not** tested; the ticket for that user test is still open (TEN-699, To Do).

**Weaknesses.** No skill hub, registry or marketplace (TEN-591, To Do; `ROADMAP.md` "Later"). No third-party plugins. Skills that ship with scripts work only in the pre-release.

## 6. Autonomy and scheduling

**What exists (stable)**
- **Scheduled jobs** (`internal/cron`): crontab and `@every` schedules, time zones, prompt jobs and shell jobs, history, delivery to Discord. Jobs that execute need `cron.allow_exec`.
- **`/goal`:** works until a model judges that a condition holds, with a turn cap.
- **`tenant serve`** as a service: launchd agent, systemd user unit, Windows logon task or system service (`tenant service`). It shuts down in order, records a cut turn and catches up on missed Discord messages.
- **Windows service restart** after a failed start.
- **Triggers:** schedules, inbound chat messages, and log alerts, including a model that investigates an alert.

**New, pre-release only**
- **Webhook** (rc.3): `POST /api/cron/<id>/run` with the dashboard key starts a job (`internal/dashboard/cron.go:89`). A body of up to 64 KiB goes in as untrusted text; that run cannot keep memory, send anything out or reach other machines. Shell and exec jobs refuse a body (`CHANGELOG.md:1202-1218`). It listens where the dashboard does: this computer only, by default. It shares the dashboard's key.
- **Per-job settings** (rc.3): defaults plus each job's own rules for execute, machines and each category; a page and `/cron job` to edit them (`:351-380`).
- **Per-job powers** (rc.4): leave the sandbox, use the computer, start outside. Off by default; only a signed-in person can give one; the security audit names every job that has one (`:67-95`).
- **Edit a job in place** (rc.4, `:108-117`).
- **Jobs on fleet machines** (rc.3): the machine runs the job by its own clock even with no link, and reports each run once. **It also keeps running after its master revokes it**, until paused on the machine (`:381-392`).
- **Every run starts with a clean conversation** (rc.5). Before, prompt jobs shared one conversation. PR #36 shows it: one job was told a made-up code word and a different job repeated it. **That fault is in `v0.4.2`.**
- **The agent's own job tools ask first** (rc.3; Defaults table).

**Proof.** A scheduled job with the screen ran on a real Windows machine (PR #35). Not checked on a real install: a job allowed to leave the sandbox (PR #34). No record of a scheduled job on a real fleet machine was found.

**Weaknesses.** No mail or file-watch trigger. No general watchdog that restarts a hung `serve` (TEN-594, To Do). On Linux the service is a user unit, which stops at logout unless lingering is on (TEN-597, To Do). In the pre-release, macOS jobs that wrote outside the allowed folders now fail until the folder is listed (`CHANGELOG.md:216-219`).

## 7. Multi-agent and delegation

**Helpers in one process (stable)** (`internal/orchestra`, 1,078 non-test lines): `spawn_agent`, `team_await`, `team_send`, `team_broadcast`, `team_check`, `team_history`, `team_roster`. Five built-in specialists (`cmd/tenant/builtinagents.go:13`). Modes: `orchestrate`, `research` (cited report from several web researchers), `review`, `goal`. A pinned model per helper is possible. Limits exist for tokens, cost, time, tool calls and helpers, and **all are off by default** (`budget.go:76-82`).

**Fleet: one Tenant drives other machines (stable)**
- Eleven tools: `fleet_list`, `fleet_exec`, `fleet_process`, `fleet_read`, `fleet_list_dir`, `fleet_write`, `fleet_edit`, `fleet_copy`, `fleet_tools`, `fleet_call`, `fleet_note` (`cmd/tenant/fleettools.go:68` and on). Windows, Linux and macOS machines. A machine needs no model and opens no port: it dials the master.
- Enrollment with a pasted one-time code (valid 15 minutes, `internal/fleet/enroll.go:30`).
- Approvals stay on the master, per machine and per group. Each machine keeps its own ceiling (`full`, `no-exec`, `read-only`) that the master cannot lift; that rule is **machine-checked** (`internal/fleet/gate_core.go`, stable). Each machine writes a hash-chained audit log.
- Transport: TLS 1.3 with post-quantum algorithms (ML-KEM-1024, ML-DSA-87), pinned keys.
- Updates over the link with a trial run and automatic rollback; rollouts to 1 to 8 machines at once (`cmd/tenant/fleetrollout.go:25`).
- At most 10 approval requests at once per machine, then one per 6 seconds (`internal/approval/fleet.go:284-285`).

**Peering (stable):** two Tenants with different owners share chosen things by mutual consent (`internal/peering`). No rate limit per peer was found.

**Proof: there is now a fleet acceptance record** (`docs/qa/2026-12-09-fleet-acceptance-lab.md`; in `v0.4.2`). A Windows Server 2025 master with a Windows Server 2025 and an Ubuntu 24.04 machine. Eleven steps: enroll, remove, commands, background jobs, edits, an update, a broken build that the machine rolled back itself, a refused build. The next day a signed release was sent to all machines and rolled back and forward. The record states its limits: **fifteen minutes, two machines, one call at a time, requests answered by a script, no Mac, no screen tools, no rollout of several at once, no change of master.**

**New, pre-release only**
- Eleven timing faults in the fleet link found by review and fixed (rc.1, PR #10). Examples: a `fleet.json` missing for a moment made the master tell **every** machine it was revoked; a cancelled command could run on; `tenant child audit` could report tampering that had not happened. These faults are in `v0.4.2`.
- A request too long to show is refused, not cut (rc.3). Before, a command over 8,192 bytes was cut before the approver saw it and the machine **ran all of it** (`CHANGELOG.md:759-767`; PR #30). In `v0.4.2` (`v0.4.2:internal/fleet/link.go:123`).
- Helpers get the fleet tools their starter has (`:318-322`).
- `ssh`, `scp` or `sftp` to a fleet machine asks every time (`:323-335`). Its limits are listed there.
- `orchestrate` no longer ends while helpers still work; before, their files "were never delivered" (rc.5, `:510-515`).
- A helper on the user's own models is handed what its parent read without a prompt; before, unattended team runs could not delegate anything they had read (rc.5, `:483-493`).

**Weaknesses.** No separate workspace or git worktree per helper (TEN-595, To Do). No default spend limit (TEN-603). Commands on a fleet machine are not sandboxed by default, Macs included. A new machine's code confirms it alone and it copies the master's modes (TEN-601).

## 8. Model flexibility and local LLMs

**What exists (stable)**
- **Backends:** `vllm` (any OpenAI-compatible server), `anthropic`, `claudecode` (runs the `claude` CLI on a subscription), `echo` (offline test) (`ls internal/model/backend`).
- **Presets:** vLLM, Ollama, llama.cpp, generic OpenAI-compatible, OpenAI, Grok, Z.ai in four forms, Sakana, Anthropic, Claude Code, echo. `main` adds **OpenRouter and Google Gemini** (`internal/config/providers.go:101-189`; pre-release only).
- **Local models:** text tool-call formats for Qwen, GLM, Gemma, Llama and Mistral with a repair step (`internal/model/toolfmt/`); context length read from the server; a launch check of whether a model can see images; tool lists kept stable so the server can cache them.
- **Routing:** per-role models, a fallback chain, a small local model that routes each prompt (`/route`).
- **Switching** live with `/model use` and `/model pick`.
- **Token counts** for vLLM, Ollama and other OpenAI-compatible servers are recorded since `v0.4.2`. Before that, every such streamed turn was stored as **zero tokens**, and team token and cost limits counted nothing there (`CHANGELOG.md:1748-1759`).

**New, pre-release only**
- **Claude Code provider fixed** (rc.3, PR #18). Before, the CLI kept its own tools, connectors, settings and hooks. The model then used the CLI's tools "without passing Tenant's permissions, sandbox or logs", and each call carried at least 55,000 extra tokens. Eval result: 2 to 4 of 13 tasks before, 12 to 13 of 13 after. **`v0.4.2` still has the old behaviour** (`v0.4.2:internal/model/backend/claudecode/claudecode.go:132-142` passes none of the limiting flags; `claudecode.go:186-205` on `main` does).
- **Reasoning effort reaches vLLM** (rc.3). On the tested model `low` used fewer reasoning tokens on 8 of 8 prompts (`docs/qa/2026-12-24-model-wait.md`).
- **The start of the prompt stays fixed during a task,** so a server's cache survives a profile refresh (`CHANGELOG.md:428-434`). The same note lists causes that are still open, such as long conversations cut from the front at every step.
- An empty tool result no longer ends a turn with an error on strict servers (rc.3, PR #32).
- Self-hosted servers are "internal" only at an address of the user's own (rc.5, `CHANGELOG.md:19-23`).

**Token cost of a call.** Now partly measured. With the eval's set of about 25 tools, tool definitions take 2,386 to 3,046 tokens in each first call, and 792 with on-demand loading forced on (`docs/qa/2026-12-16-prompt-size.md`). A one-tool task cost 6,682 prompt tokens over two calls (`docs/qa/2026-12-15-tool-loop-baseline.md`). One plain chat turn on a real `serve` used 7,639 prompt tokens (PR #3). There is no figure for an install with many plugins, or for the background jobs.

**Tested with real models in this period:** DeepSeek V4.1 Flash, GLM 5.3 Flash, a Mistral model on vLLM, Opus 5.5 through `claude -p`, Ollama for token counts. OpenRouter and Gemini: no record of a live call was found.

**Weaknesses.** No Bedrock, Vertex or Azure preset. The context length of hosted models is assumed to be 128K, not asked (`CHANGELOG.md:1220-1229`). The automatic switch to on-demand tools above 40 has never been exercised by an eval, which has about 25 tools (stated in both notes). Forced on, it cost about one extra model call per task that loads a tool.

## 9. Security and safe defaults

**What exists (stable, on by default unless noted)**
- **Approvals.** Nine categories, each ask, allow or deny, per surface (`categories.go:5-17`). Everything asks on local surfaces and Discord; everything is denied on iMessage. Per-tool and per-command rules and presets. Only the operator's own surfaces reach the screen tools.
- **Private-data tracking.** Text read from mail, files, tickets, connectors or fleet machines is labelled, and a call that repeats it to the outside asks (category `egress`). It compares text word for word: data the model or a script has rewritten is not caught (`docs/qa/2026-12-20-script-writes.md`, "Accepted"). It can also over-ask: with nobody to ask, it blocked ordinary connector chains in the eval (`docs/qa/2026-12-15-tool-loop-baseline.md`, "The information-flow guard").
- **Sandboxes** (`internal/sandbox/sandbox.go:309-316`): `host` (none); `restricted` (macOS Seatbelt); `jobobject` (Windows resource limits only); `container` (Docker, opt-in, any OS).
- **Process protection:** debuggers and memory reads by the same user are refused, with no switch. Measured on a real Mac: a debugger is refused; Apple's own `vmmap`, `sample`, `heap` and `leaks` are **not** stopped, but showed no contents of writable memory (`docs/qa/2026-12-09-macos-acceptance-macos-26.md`, finding 2).
- **Hash-chained Security log** and `tenant security audit`; a second chained log on each fleet machine.
- **Update signature:** Ed25519 key built into the binary; cosign bundle, attestations and SBOMs on each release as well.
- **Fleet transport:** pinned, post-quantum TLS (section 7).
- **Hardening scripts** for Linux and Windows hosts (`scripts/hardening/`).

**Machine-checked decisions.** Small functions whose behaviour the Gobra verifier proves for every input, re-run in CI when one changes. `v0.4.2` has three files (container user ids, the fleet ceiling, the terminal rule). `main` has nine: it adds wildcard rule matching, who may use the screen, both log chains, refusing a fleet link, and the update verdict (`git ls-files '*_core.go'`, test data aside; list in `SECURITY.md:874-910`). `SECURITY.md` says plainly what is not proven: the callers, the kernel, the container engine, and "nothing else in Tenant is machine-checked". The first proof found a gap that no real input could reach (TEN-645).

**New protections, pre-release only**
- **macOS commands sandboxed and enforcing by default** (rc.3), scheduled jobs included. Stated limits (`CHANGELOG.md:234-260`; `SECURITY.md:1023`): the network is on; a command can reach any local service without a login; it can read the starting environment and arguments of the user's other processes; there are no CPU or memory limits; `git` and `gh` hooks from a repository get the same login reach. **Linux, Windows and all fleet machines are not covered.**
- **A command that names a secret file is refused** before approval, and a second try raises an alert (rc.3).
- **Changed connector tools are held** (rc.3; section 5).
- **The API key alone can do less** (rc.4, rc.5): it cannot give a job powers, turn on executing jobs, or make an improvement live. It can still answer a waiting approval, accept or trust a proposed skill, and raise a run limit (PRs #34, #36).
- **Every call on a fleet machine that could change a privacy or browser security setting asks** (rc.3).

**Security faults that are in the stable `v0.4.2` and fixed only in a pre-release.** All from the changelog's own entries. I checked the starred ones against `v0.4.2`'s source.

| Fault in `v0.4.2` | Fixed in | Evidence |
|---|---|---|
| The agent's job tools changed the schedule unasked from any surface, so hostile text could schedule a job that runs commands (such a job still needs `cron.allow_exec` to run) | rc.3 | `CHANGELOG.md:1155-1171` |
| A fleet command over 8,192 bytes was cut before the approver or a rule saw it, then run whole * | rc.3 | `:759-767`; `v0.4.2:internal/fleet/link.go:123` |
| With the Claude Code provider, the CLI used its own tools outside Tenant's approvals, sandbox and logs * | rc.3 | `:1091-1102`; `v0.4.2:.../claudecode.go:132-142` |
| Anyone who mentioned the Discord bot in a server could deny every card, or approve one with a code shown in the channel | rc.3 | `:1149-1153` |
| A connector could change a tool's description and the model got it unasked | rc.3 | `:1050-1065` |
| A secret file the file tools refuse could be read with `cat`, with no prompt | rc.3 | `:285-290` |
| A folder name in an odd spelling got past the secret list on macOS; `wiki_save` and `wiki_read` did not obey the lists | rc.3 | `:613-626, 925-936` |
| A sandboxed task could type into a process running outside the sandbox | rc.4 | `:96-102` |
| Scheduled jobs shared one conversation, so one job's content reached another | rc.5 | `:62-66` |
| A crafted reply could end the process; a crafted tool name could stall the rule matcher for 33 s | rc.1 | `:1332-1354` |

There is no `v0.4.3` stable release and no back-patch. `SECURITY.md:3-11` says there are "no back-patches".

**Weaknesses (all releases)**
- **On Linux and Windows, commands run unconfined on the host by default**, scheduled ones included (TEN-602).
- The file tools are not sandboxed and can read the user's files apart from the listed secrets (`SECURITY.md:1023`).
- `git` treated as read-only runs what a hostile folder's config names, with no prompt (TEN-607, To Do).
- An exec profile skipped at load falls back to the host (TEN-754, To Do). Known ways past the file lists remain (TEN-753, To Do).
- Data is not encrypted at rest (`SECURITY.md:170`).
- No outside security review: "There has been no formal security audit" (`SECURITY.md`, Known Security Considerations; TEN-586, To Do).
- `go.mod` names toolchain `go1.27.4`, which has six standard-library advisories fixed in 1.27.5. CI and releases use the newest patch; a build from source may not (PR #34, "Follow-ups").

## 10. Observability and operations

**What exists (stable)**
- **Log book** (`internal/logs`, 12,275 non-test lines): one store for every subsystem with a filter language, numbered events, each documented (`docs/EVENTS.md`, 9,036 lines), traces that tie events of a turn together, export and verification. `tenant logs query|show|trace|stats|export|verify`.
- **Built-in alerts:** `critical`, `unexpected-exit`, `sandbox-unattended`, `audit-failures`, `logbook-full`, `embedder-silent`, `eval-not-scored` (`internal/logs/alerts/alerts.go:48-56`). The pre-release adds `secret-file-retry` and `fleet-job-missed` (`:54-55`). Actions: feed, Discord, iMessage, a job, or an investigation by the model.
- **Run records** (`runs.db`) and a token ledger; the Overview page shows tokens, estimated cost and tasks for 1, 7 or 30 days.
- **`tenant doctor [--fix]`**, `tenant security audit`, `tenant sandbox probe`.
- **`tenant update`:** signature check, trial run, backup, swap, restart, confirm, roll back. New in `v0.4.2`: waits for a file held by another program; gives a slow first run 90 s; refuses an older version without `--force` (`CHANGELOG.md:1706-1747`).
- **Backups** as one verifiable file; retention per kind of data.
- **Release smoke job:** installs with the release's own script on three systems, installs the service and updates. **Green on all seven releases** since the base (`gh run list --workflow release.yml`).

**New, pre-release only**
- A failed restart after an update puts the previous binary back (rc.2). In `v0.4.2` the update stops there and says a restart would finish it.
- Each tool call's time is kept (rc.5). Approval records hold the line that was shown (rc.3).
- `tenant doctor --fix` repairs the log's search index (rc.3).
- Stopping with a dashboard page open no longer looks like a crash at the next start (rc.3).
- A `turns/1007` line says how much of a prompt the server had cached (rc.3).

**Proof.** The update path ran on real machines against `v0.4.2-rc.1`: a Mac, alone and as a launchd service; a Windows Server service; a Linux and a Windows fleet machine. Update, rollback and forward again. Open ports, services and accounts were compared before and after and did not change (`docs/qa/2026-12-09-fleet-acceptance-lab.md`, "Before and after").

**Weaknesses.** No Prometheus or OpenTelemetry export (only indirect modules in `go.mod:76-81`). No watchdog for a hung process. `config.json` has several writers and no shared lock (PR #34, "Follow-ups"). Cost figures need the user to enter prices.

## 11. Install, setup and cross-platform

**What exists (stable)**
- **One static binary**, no C dependency, for Linux, macOS and Windows on amd64 and arm64: six archives of 18 to 20 MB, six SBOMs, checksums, signature, cosign bundle (`gh release view v0.4.2`).
- **One-liners** `install.sh` and `install.ps1` from `releases/latest/download/` answer 200 and serve `v0.4.2`'s scripts (checked 2026-12-27; 7,192 and 5,670 bytes). No admin rights needed.
- **`tenant setup`** wizard, `tenant doctor`, and a no-key trial with `--backend echo`.
- **Service** on all three systems. **`tenant update`** with release stages.
- Both install scripts ran on lab machines against `v0.4.2-rc.1` (lab record).

**New.** `v0.4.2` is the first stable release to carry this list of work: computer use, `os_python`, background jobs that end with Tenant, the project signature, the Linux container fix and the Windows folder sealing. Pre-release only: `install.ps1` gives the binary the folder's permissions from the start (TEN-660).

**Platform differences**

| Feature | macOS | Windows | Linux |
|---|---|---|---|
| Built-in sandbox that confines | Yes (enforcing in the pre-release; dry run or none in stable) | No | No |
| Container sandbox | Docker Desktop | Docker Desktop | Docker Engine, rootless, Desktop |
| Computer use | Yes | Yes | **No** |
| iMessage | Yes | Through BlueBubbles | Through BlueBubbles |
| Service without a login | No (LaunchAgent) | Yes (`--system`) | No (user unit) |

**Weaknesses.** No Homebrew tap, Docker image, .deb, .rpm, winget or scoop (TEN-596, To Do). The macOS binary is not notarised, and the changelog expects macOS to switch off the screen permissions after each update until it is signed with a Developer ID (`CHANGELOG.md:349`). Memory search with embeddings needs a separate service. Setup does not offer to install a sandbox (TEN-758, To Do). The pre-release changes behaviour on a Mac at update: `git` with a keychain login asks each time and fails in a scheduled job.

**Downloads** (`gh api .../releases`): `v0.4.2` archives 26 in all; each pre-release 12 to 28. These include the release smoke jobs and the owner's machines.

## 12. Engineering quality and reliability

**Size** (`docs/ARCHITECTURE.md:29-39`, checked in CI; counts with `git grep` and `git ls-files`)

| Measure | Base (2026-12-08) | `v0.4.2` | `main` |
|---|---|---|---|
| Go packages | 110 | 110 | 113 |
| Production Go lines | 228,906 | 230,125 | 224,963 |
| Test Go lines | 203,172 | 204,592 | 249,144 |
| `func Test` / `func Fuzz` | 4,701 / 52 | 4,728 / 52 | 6,364 / 56 |
| Markdown files | 143 | 148 | 165 |

The production count fell because the comments went, not the code. Largest files on `main`: `commands.go` 2,736, `tui.go` 2,725, `agent.go` 2,371.

- **Local test run** (filled in by the organiser, who ran it; details in `audit.md`): `main` at `3c2b4c52`, Linux under WSL2, Go 1.27.4, no race detector, 2026-12-27. 113 packages: 101 pass, 12 have no tests, **none fail**. Top-level tests: **6,041 pass, 149 skip, 0 fail**. The stable `v0.4.2` tree was not run locally.
- **CI on `main` at the head** (`3c2b4c52`): CI, Security and Documentation facts all green (`gh run list --branch main`).
- **CI on `main` since the base:** 35 CI runs, 30 green, **5 failed**. One is the root commit, whose checkout step could not read a SHA-256 repository (fixed in PR #2). The other four, each on one system and all after a merge:

| Merge | System | Test | Later |
|---|---|---|---|
| `c0d71abc` (#3) | macOS | `TestLinkStateChangesWhileTheHelloIsOut` | A real fault in the fleet master, fixed in #5 (TEN-647) |
| `1a67b9ed` (#16) | macOS | `TestTelegram_Attachments` | The next run on `main` was green |
| `01bd2bab` (#18) | Windows | `TestExecBackgroundAndProcess` | Timing on the runner; three such tests fixed in #31 (TEN-712) |
| `a4808660` (#23) | Windows | `TestWriteFailuresRunOnTheMirrorThenRecover` | The next run was green |

  No release was tagged on a red commit. On pull requests, 14 of 54 CI runs failed (`gh run list --workflow ci.yml --event pull_request`). Security, Proofs, Packaging and Sandbox live on `main`: all green apart from the root commit.
- **What CI runs:** build, vet and the whole suite on Linux (with the race detector), macOS and Windows. New since the base: **live container tests on a real Docker Engine** when the sandbox changes (`.github/workflows/sandbox-live.yml`), **proofs** (`proofs.yml`), and lint.
- **Coding rules with checks** (PR #12): no new function over 60 lines (232 older ones are listed and may not grow), no new recursion, no unchecked errors beyond a list of 128 (`internal/archtest/`; `scripts/errcheck-baseline.txt`).
- **Comments removed** (PR #23): 66,769 comments deleted from 1,726 files, "on the owner's decision". About 300 that tools read were kept. The 72 `ponytail:` notes that marked known shortcuts in `v0.4.2` are gone from the tree. Ten safety rules that lived only in comments moved to `docs/ARCHITECTURE.md:1814`, whose text says "Nothing in the code will remind you of them". A reader or outside contributor now has less to go on.

**Process**
- **0 of 35 merged pull requests has a GitHub review.** `CONTRIBUTING.md` says changes to approvals, the updater, the fleet or the screen tools get "a second review before it merges". Most PR descriptions report one or more passes by fresh reviewer agents and list what they found (PR #36: 39 findings, all fixed). No person other than the owner is recorded as a reviewer.
- **Large, fast merges:** #33 (+47,141 lines) merged 72 minutes after it was opened; #36 (+21,332) after 44 minutes.
- **Direct pushes to `main`: none** since the base. Admins are now bound by the five required checks (`enforce_admins: true`). No review is required.
- 643 commit trailers name a Claude model as co-author; the work is written largely by AI agents under one owner.
- **Real faults are found late:** the changelog's `Unreleased` section has 170 entries, 34 of them headed "Fixed" or "Security", and others describe fixes under another heading.

**Real-world proof, by feature new since the base**

| Feature | Release | Ran on a real machine? | Record |
|---|---|---|---|
| Update, rollback, install scripts, signature | stable | **Yes:** Mac, Windows Server, Ubuntu | Both 2026-12-09 QA records |
| Fleet core | stable | **Yes:** three machines, 15 minutes | Lab record |
| Computer use, approve and deny | stable | **Yes:** Windows 11, macOS 26.5 | Two QA records |
| Container on native Linux Docker | stable | **Yes:** Ubuntu 26.04 and others | `CHANGELOG.md:1810-1817` |
| macOS process protection, background job end | stable | **Yes** | macOS record |
| macOS enforcing sandbox | rc.3 | Local tests on a Mac. "no real ssh keys, git or gh logins" | PR #33 |
| Skill scripts | rc.3 | **Yes:** Mac, under the sandbox | PR #17 |
| `tool_script` | rc.3 | Evals with real models; not on a real install | `2026-12-20-script-writes.md` |
| Telegram, `deliver` | rc.3 | **No record** | PRs #16, #30 |
| Webhook | rc.3 | **No record** beyond tests | PR #15 |
| OpenRouter, Gemini | rc.3 | **No record** of a live call | PR #15 |
| Jobs on fleet machines, fleet screens | rc.3 | **Not run** over a real link | PR #33 |
| Job powers | rc.4 | Screen: **yes**, Windows. Leaving the sandbox: no | PRs #34, #35 |
| Improvement loop | rc.5 | **Yes:** 18 loops, about 110 graded runs with a local model | PR #36 |
| Improvement per job, watch and revert | rc.5 | Clean-conversation test on a running Tenant; no record of a watched change | PR #36 |

No record shows a long unattended run or any user other than the owner. The macOS record notes that the machine was under CPU load on the second day.

## 13. Docs, community and ecosystem

- **Docs site** (https://findtime.net/tenant/docs/, fetched 2026-12-27): "Latest" now documents `v0.4.2`, "Pre-release" documents `main`, and `v0.4.2`, `v0.3.0` and `v0.2.0` are frozen (`versions.js`). The Pre-release copy covers Telegram and the enforcing Mac sandbox; Latest does not mention Telegram, which matches the release. The pages for the improvement loop and per-job improvement (three new, 25 changed) are written but **not published**: findtime-net PR #83 is open. The live Pre-release eval page mentions the loop; its Scheduled jobs page does not mention improvement.
- **In the repository:** 165 Markdown files. README, quickstart, architecture (facts checked in CI), security policy (1,135 lines), event reference, runbooks (fleet 1,574 lines, serve 730), and ten dated QA records that say what was not tested.
- **New community files** (PR #15): contributing guide, code of conduct, issue forms, pull request template, `ROADMAP.md`, private advisory form. GitHub's community health is 85% (57% last time).
- **Use by others: none that can be seen.** 0 stars, 0 forks, 0 watchers, 0 issues, no outside pull request (the only one not by the owner is Dependabot's). Discussions are switched off. The repository has no description on GitHub (`gh api repos/Dog279/TENANT`: `description` is null).
- **Ecosystem:** no plugin or skill marketplace; two reference clients (`reference/logging`, `reference/mcp`); it can use any MCP server and serve its memory to other MCP clients.

**Text that does not match the code**
- `ROADMAP.md` lists Telegram, approval buttons and delivery of job results as "Next", though all three are in `v0.4.3-rc.3`.
- `README.md` on `main` is the page a visitor sees, and its install line fetches `v0.4.2`. It describes Telegram, Gemini, OpenRouter and "Seatbelt on macOS, on by default", which `v0.4.2` does not have, with no note.
- `README.md` says the screen tools are "on a Mac"; they also work on Windows.
- `docs/ARCHITECTURE.md` still carries "Operator-verified 2026-07-17 on Windows" under current verification, and its facts table gives the version as `0.0.1`.
- `CHANGELOG.md` puts everything since `v0.4.2` under one "Unreleased" heading, so a reader cannot see which release candidate a change is in.

## 14. Self-improvement loop

**In stable `v0.4.2`**
- **On by default:** episodes distilled into facts (10 min), user profile rewritten (15 min), duplicate facts merged, and heuristic skill proposals from repeated tool sequences, which wait for acceptance (`cmd/tenant/commands.go:2352-2381`).
- **Agent-written skills** (`skill_save`) start untrusted.
- **Off by default:** nightly eval, reflection, and a job that proposes changes to the soul. That last one cannot act: it needs a fitness baseline, and none is shipped (`cmd/tenant/souljob_wire.go:27`; `baselines/` holds `full.json`, `smoke.json`, `logbook-darwin.json`; TEN-452, To Do).
- **Fault:** the skill, soul and reflection jobs read the oldest turns, not the newest (section 4).
- **Nothing measures whether a learned skill helps.**

**New, pre-release only, and only in `v0.4.3-rc.5`** (published 2026-12-27; PR #36, +21,332 lines; `docs/EVAL.md:226-707`)
- **Checks from the user's own work.** A past task becomes a check with 1 to 20 pass-or-fail points, or with none. A check can redo real work in a scratch folder and be graded on the files it delivers. Drafts wait for the user's OK.
- **Points held back.** About half the checks are never shown to the model that writes changes, so a gain on them is not learned from the test.
- **The loop** (`tenant improve loop`): run the checks three times; a model lists what the work lacks; a model writes one change to skills and standing instructions; run three times again. **Kept only when** at least two more checks pass in an average run and neither the shown nor the held-back kind falls by more than one. Checks without points are judged by blind comparison, asked twice with the order swapped; a pair counts only when both answers agree. It resumes after a stop and is told what earlier loops tried.
- **Per scheduled job:** Off (default, frozen), Ask or Allow. A job's past runs are read and a change is suggested. An applied change is watched for three runs and compared blind with the three before; if it is not better, or as good and at least a fifth cheaper, it is **reverted by itself** (`cmd/tenant/jobwatch.go:30-34`). A kept change can be offered to the whole agent.
- **Measured skills:** `tenant improve effect` runs the checks with and without a skill, three times each.
- **Guards:** a job that makes changes or has a power changes only when a person applies it. A change that quotes a check is refused. The agent cannot read the checks. An internal job's runs never go to an external model. Making a change live by hand needs a signed-in browser; the API key gets 403.
- **Control:** two switches, runs at once, a time limit per night, and whether changes go live or ask. Old skill text and instructions are kept, so a change can be undone.

**What the evidence shows**
- PR #36: "18 loops on two benchmark jobs with a local model (about 110 graded runs): one kept change took a job from 20.7 to 24.0 checks of 39". So one of the 18 loops is reported as a kept gain. The runs' records are not in the repository. What the other loops ended with is not stated.
- `docs/EVAL.md` itself says "most proposed changes do nothing", and gives the noise: a harmless skill read -3.8 points with no check changed.
- An adversarial review of the branch found 39 faults before the merge, all reported fixed.

**Weaknesses**
- **Everything new is off by default**, except that the daily job pass exists and finds every job set to Off. A user must create or accept checks and set a cadence first.
- It is one day old, in a release candidate. No record from everyday use, and none of a job's change being watched and kept or reverted on a real install.
- When the loop runs in the background, a kept change goes live without asking unless `improve.approval` is `"ask"`.
- On the `host` backend, the default on Linux and Windows, nothing confines a work check's commands (`docs/EVAL.md`, "Checks that do real work"). `improve.work_checks` is off by default.
- The model that judges is the agent's own model unless a quality model is set and private data may be shared.
- The cost of loops and of the background memory jobs is not recorded (TEN-604). A loop makes at least four full runs of the checks.

---

## Stars and users

`gh api repos/Dog279/TENANT` (2026-12-27): **0 stars, 0 forks, 0 watchers, 0 issues.** The older repository (`TENANT-Legacy`) also has 0 stars. Traffic over 14 days: 306 views from 8 unique visitors; 509 clones from 89 unique cloners, probably mostly CI and the owner's machines. Two contributor logins, `Dtaylor252` (608 commits) and `Dog279` (71). The git author names are "Dylan Taylor" and "Dog279", and I take both to be the owner. Nothing shows a user outside the owner.

## Honest summary

**Strongest 3**
1. **Control over what the agent may do.** Nine approval categories that ask by default, private-data tracking, per-machine ceilings, chained logs, process protection, and a handful of security decisions proven by a verifier. (Stable; six of the nine verified files are pre-release only.)
2. **Managing other machines, now with a record.** Enrollment, approvals on the master, signed updates with automatic rollback, tested on three real machines and written up with its limits. (Stable.)
3. **Candid engineering records.** QA notes and PR texts list what was not tested. The suite grew from 4,701 to 6,364 test functions; live container tests and proofs run in CI; all seven releases passed their install smoke job.

**Weakest 3**
1. **Most of this period's work is not in the stable release.** Telegram, the webhook, skill scripts, OpenRouter and Gemini, the enforcing Mac sandbox, the held connector tools and the whole improvement loop are in release candidates. So are the fixes for at least ten security faults that `v0.4.2` has.
2. **No isolation by default on Linux and Windows**, for interactive and for scheduled commands, and none on fleet machines.
3. **One person, no users, no outside eyes.** 0 stars, 0 issues, 0 reviews on 35 pull requests, no outside audit, two PRs of 21,000 and 47,000 lines merged in about an hour each. Reach is narrow: three chat channels at most, no marketplace, no packages, no PTY, no browser takeover.

## Unique strengths (candidates)

I did not check these against the rivals. They are what a judge may want to compare. Each is marked with its release and default.

1. **Security decisions proven by a program verifier**, re-run in CI. Three files in stable, nine in the pre-release. (Always active. The proof covers small functions, not the product.)
2. **A fleet machine's own ceiling that the master cannot lift**, a chained audit log on each machine, and signed updates that the machine checks and rolls back itself. (Stable; active once a fleet exists.)
3. **Post-quantum pinned transport between machines.** (Stable.)
4. **An improvement loop that keeps a change only after repeated runs on the user's own tasks, with held-back points, and that watches and reverts changes to scheduled jobs.** (rc.5 only; off by default; one kept gain on record.)
5. **Scripts whose every tool call is approved like a direct call** (`tool_script`). (Pre-release only; off by default.)
6. **Connector tools held when their definition changes, across restarts.** (Pre-release only; on by default.)
7. **Computer use with a per-action category that asks by default** and refuses terminals. (Stable; the feature is off by default.)
8. **Background jobs in a container that end when Tenant's heartbeat stops.** (Stable; needs a container profile.)
9. **Protection of the process's memory from the same user's programs, on by default.** (Stable.)

## What I could not verify

- The local test run: the researcher ran nothing; the organiser's result is in section 12 and in `audit.md`.
- Any of the real-machine runs. I read the records; I ran nothing.
- That each fault in section 9's table can be triggered on `v0.4.2`. I checked two against its source; the rest rest on the changelog.
- Telegram, `deliver`, the webhook, OpenRouter and Gemini against the real services. No record exists either way.
- The improvement loop's raw results. They are not in the repository.
- What an install with many plugins pays in tokens per call, and what the background jobs spend.
- How long any Tenant has run unattended.
- Who the 89 cloners are, and that both contributor logins belong to the owner.
- What happened in the two hours between the previous review's commit and this repository's first commit, beyond what the root commit message says.
