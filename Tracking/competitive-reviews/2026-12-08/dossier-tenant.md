# Tenant: capability dossier (audit of `main`, 2026-12-08)

> **Organiser's note, added after this report was written.** The owner is cutting `main` as the next full
> release on 2026-12-08 and asked that the review score `main` as the release. This report was written while
> `v0.3.0` was still the newest full release. Where it says "pre-release only", "alpha only", "`main` only" or
> "not in `v0.3.0`", read "new since `v0.3.0`, and in the release being cut today". What it says about each
> feature's proof on real machines stands. `main` was fetched again at 20:20 UTC and was still `06786d0`; PR #118
> was still open.

Checked out: the review worktree at `main` = `06786d0` (`git log -1`: `06786d0fb4f589f7360a703a25600269f67db3c5`, 2026-12-08 06:21 PST, "fix(scripts): harden-windows.ps1 takes -OpenPorts 9777,9771 under -File"). `git describe --tags` gives `v0.4.2-alpha.1-1-g06786d0`: one commit past the newest tag. Every file:line below is from that tree. Remote: `github.com/Dog279/TENANT`, public (`gh repo view`: `visibility: PUBLIC`, MIT, 0 stars, 0 forks, 0 watchers, issues and discussions enabled, 0 issues ever filed).

**Releases** (`gh release list`): GitHub's "Latest" is still **`v0.3.0`** (2026-12-01 08:05 UTC). It is the release the README and the docs one-liners install. Everything tagged since is a **pre-release**: `v0.4.0-beta.1` and `beta.2` (2026-12-01, both before or at the previous base), `v0.4.0-beta.3` (2026-12-02), `v0.4.1-alpha.1..4` (2026-12-05 to 2026-12-07), `v0.4.2-alpha.1` (2026-12-08). Six new tags in seven days, five of them **alpha**. By the project's own stage rule an alpha has not yet been "through an update round on real machines" (commit `b309de1`, `.claude/skills/versioning`). **So every capability listed as new below is pre-release only, and most of it is alpha only.** Nothing in this period reached `v0.3.0` users.

**Since the previous base `a8d96a09` (tag `v0.4.0-beta.2`)**: 121 commits (105 non-merge: 46 docs, 30 fix, 18 feat, 8 test, 2 chore, 1 perf; `git log --no-merges --format=%s a8d96a09..HEAD`). Of the 46 docs commits, about 30 are "regenerate docfacts counts". 308 files changed, +23,518 / -3,399 (`git diff --shortstat a8d96a09 HEAD`). **11 merged PRs (#107 to #117)**, all opened and merged by the owner, **0 with a review** (`gh pr list --state all --json reviews`: `reviews=0` on every one). Five more commits went to `main` with **no pull request at all** on 2026-12-08 (`2b09a22`, `e4f00d2`, `e3139a0`, `b309de1`, `06786d0`; `gh api repos/Dog279/TENANT/commits/<sha>/pulls` returns 0 for each). One of them, `e4f00d2`, is a security fix to the Windows fleet child, and it shipped in `v0.4.2-alpha.1`. PRs #104 to #106 (remove-and-wipe, the project-key check) were merged before the base and were counted last time; they are still not in `v0.3.0`.

**Branch state**: one open PR, **#118** "fix(sandbox): a container command can write its work folder on a Linux engine" (0 reviews). It records that the container sandbox did not work on a native Linux Docker Engine in any release up to `v0.4.2-alpha.1` (section 9). `git branch -r --no-merged origin/main` lists the same two stale branches as last time (`origin/internal/911`, `r340/feat/onepassword-plugin`).

**Tests**: section 12. The organiser runs the local suite; the researcher built and ran nothing.

---

## Defaults: what happens out of the box

Where `v0.3.0` (what users install) and `main` differ, the row says so.

| Area | Default | Evidence |
|---|---|---|
| Shell exec (`os_exec`) | The OS plugin is registered but on only with `--os` or `/enable os`. With an approval broker, every command goes to the broker. Same in `v0.3.0` | `cmd/tenant/plugin_os.go:75, 84, 117` |
| Code runner (`os_python`) | **`main` only** (first in `v0.4.1-alpha.4`). Part of the OS plugin; action `os_python` in the **exec** category, so it asks wherever exec asks. The read-only skip and command rules never judge it; with no rule of its own it follows an `os_exec` rule | `internal/plugins/osys/dispatch.go:166, 204, 247`; `CHANGELOG.md:141-156`; `git tag --contains aff0bc0` |
| Where commands run (interactive: TUI, dashboard, serve chat, Discord, iMessage) | **Host**, no confinement, behind approvals. Unchanged | `cmd/tenant/execprofiles.go:364-374` |
| Where commands run (cron) | macOS: Seatbelt in **dry run**. Linux and Windows: **host**. Cron shell jobs get "no network" in the policy, which the host cannot enforce. Unchanged (`internal/cron`, `cronmgr.go` byte-identical) | `execprofiles.go:364-387, 425-450` |
| Cron jobs that can execute | **Off** until `cron.allow_exec` is true. Unchanged | `internal/config/config.go:718-720` |
| Background commands | Host surfaces: as before, plus (**`main` only**) a command now ends whole and ends when Tenant dies (process-group watcher on Linux/macOS, kill-on-close Job Object on Windows). Sandboxed surfaces: `v0.3.0` refuses `background: true`; **`main`** runs it inside the sandbox (a container with a heartbeat supervisor). At most 8 at once, 64 MB of log each | `execprofiles.go:528-560`; `internal/plugins/osys/process.go:67-71`; `CHANGELOG.md:158-188` |
| Container sandbox | Opt-in only, through `exec_profiles`; no agent tool can change a profile. Unchanged. **Broken on a native Linux Docker Engine** in every release to `v0.4.2-alpha.1` (fix in open PR #118) | `execprofiles.go:14-23`; PR #118 body |
| Computer use (screen tools) | **`main` only** (first in `v0.4.1-alpha.1`). macOS and Windows; not built for Linux. **Off** until the operator turns the switch on (`/computer enable` or the dashboard, from a signed-in browser, after a confirmation; `desktop` in `config.json`). With it on, every look and action is in a new category, `computer`, which **asks**; the `full` preset leaves it on ask | `internal/config/config.go:76-83`; `cmd/tenant/plugin_desktop.go:17-53`; `internal/plugins/desktop/driver_other.go:1-13`; `CHANGELOG.md:282-314` |
| Approvals, local surfaces | Every category **ask**. `main` has nine categories (adds `computer`); `v0.3.0` has eight | `internal/approval/broker.go:123-125`; `categories.go:31-32` |
| Approvals, Discord | Every category **ask**, except `computer` **deny** (`main`). The relay's exec mode is **off**, which refuses exec, write, destructive, sandbox and send first. Screen tools refuse any relay turn | `broker.go:165-179`; `config.go:545-555` |
| Approvals, iMessage | Every category **deny** | `broker.go:148-150` |
| Read-only shell commands | Skip the prompt on local surfaces when every segment only looks. Classifier byte-identical since the base. Never skipped on fleet machines. Known limit: `git` runs what a repository's config names (TEN-607, open) | `broker.go:452-457`; `internal/plugins/osys/classify.go:607-620`; `internal/approval/fleet.go:13-16` |
| Dashboard | On, `127.0.0.1:9770`, sign-in key | `cmd/tenant/commands.go:3246`; `config.go:494` |
| Dashboard LAN listener | **Off**. When on: `0.0.0.0:9771`, HTTPS, private and link-local addresses only. **`main` only**: `tenant setup` asks who may open the dashboard; `tenant dashboard serve lan` works while the service runs; a running Tenant follows `dashboard.lan` in `config.json` live. Never turned on from the dashboard, API key or a tool | `config.go:508`; `cmd/tenant/dashboardlan.go:49`; `CHANGELOG.md:365-384` |
| Dashboard sign-in from another computer | **`main` only**: a signed-in browser anywhere may turn computer use on and reach the screen tools. The changelog warns the sign-in key "is now enough to open this computer's screen to the agent from the network" | `CHANGELOG.md:329-335`; `SECURITY.md:200-203` |
| Fleet port | **Off** until `tenant fleet init`; then `0.0.0.0:9777`, mutual pinned TLS. **`main` only**: ML-DSA-87 certificates only, the bridge from 0.2.0's ECDSA removed (TEN-561) | `cmd/tenant/fleethub.go:43`; `config.go:575-579`; `CHANGELOG.md:406-414` |
| Fleet enrollment | A valid one-time code **confirms the machine on its own** (`confirm` empty = "auto"). Digits opt-in. Remote confirm **off**. Unchanged | `config.go:580-593` |
| A new fleet machine's approval modes | Copied **exactly** from the master's own modes, except (**`main` only**) `computer`, which starts on ask | `internal/approval/fleetlayers.go:591-603` |
| Peer listener | Off until started; `tenant peer serve` defaults to `127.0.0.1:9100`, the TUI's `/peer serve` to `0.0.0.0:9100` (TLS). Unchanged (`internal/peering` byte-identical) | `cmd/tenant/peerctl.go:110-122`; `commands.go:3095` |
| MCP SSE gateway | Off unless chosen; `127.0.0.1:8765`, bearer token. Unchanged | `cmd/tenant/setupctl.go:171` |
| Team-run limits | **Off**: no default token, cost, time, tool-call or helpers-per-run limit. Machine guards: 4 sub-agents, 4 browsers, 1,000 bus messages. Unchanged | `internal/orchestra/budget.go:86-94` |
| Background LLM jobs (TUI and `serve`, `--self-improve` true) | **On**: distillation every 10 min (and per fleet machine), profile re-synthesis every 15 min (LLM call), consolidation on its interval, heuristic skill induction. **Off**: nightly eval (`--eval-every 0`), SoulNudge, reflection, the Judge. Unchanged | `cmd/tenant/commands.go:1766-1773, 2828-2903` |
| Update verification | `v0.3.0`: SHA-256, plus the cosign bundle only if cosign is installed (the `v0.3.0` release has no `checksums.txt.sig`). **`main`** (from `v0.4.0-beta.2`): the binary carries the project's Ed25519 key and takes only a release whose `checksums.txt.sig` verifies; Tenant no longer runs cosign at all (from `v0.4.1-alpha.1`) | `internal/selfupdate/projectkey.go:3-35`; `CHANGELOG.md:394-405, 462-468`; `gh release view v0.3.0 --json assets` |
| A fleet child itself | Installs as root or SYSTEM from boot; ceiling `full`; sandbox `host`. **`main` only**: on Windows the install also seals `C:\ProgramData\tenant`; a Windows child service restarts after a failed start | `cmd/tenant/childctl.go:62, 97`; `CHANGELOG.md:8-21, 56-70` |
| Process protection | **On** for every command, no switch. **`main` only**: Microsoft Store programs start through a relay copy of Tenant held in its own Job Object | `cmd/tenant/main.go:31-37`; `CHANGELOG.md:85-103` |

---

## What changed since 2026-12-01

| # | Capability | Change | Evidence | In `v0.3.0`? | Earlier gap or weakness: moved? |
|---|---|---|---|---|---|
| 1 | Channels and surfaces | No new channel. Dashboard: new Overview (needs-you strip, tokens, estimated cost, tasks over 1/7/30 days), live update progress, folded tool runs, sub-agent popup, Autopilot page removed. `/computer` slash command | `CHANGELOG.md:206-257`; PR #112; `internal/plugins/discord`, `imessage`, `cmd/tenant/discord*.go`, `imessage*.go`: **byte-identical** (`git diff --stat` empty) | No: `v0.4.1-alpha.1` to `.3` | Channels: **not moved** (Discord and iMessage only) |
| 2 | Tool execution | `os_python` code runner; background commands end whole, end with Tenant, and run inside the sandbox (container job with heartbeat supervisor); Store-app relay on Windows; container gets the host's time zone | `internal/plugins/osys/pyrun.go` (278 lines), `internal/sandbox/container_job.go` (289), `internal/sandbox/supervisor/main.go` (244); PRs #113, #114, #116 | No: `v0.4.1-alpha.4` onward | Code runner and sandboxed background jobs: **moved** (pre-release). PTY: **not moved** (no pty module in `go.mod`) |
| 3 | Browser and computer use | New `desktop` plugin: 8 tools, coordinate clicks on screenshots, own switch and own approval category; macOS and Windows; fleet machines too, through `fleet_call` | `internal/plugins/desktop/` (3,293 non-test, 2,240 test lines); PRs #110 to #112. `internal/plugins/web`: **byte-identical** | No: `v0.4.1-alpha.1` onward | Desktop control and coordinate clicks: **moved** (pre-release, desktop only). Browser coordinate clicks, full-page view, human takeover: **not moved** |
| 4 | Memory | Token counts cached per text (a long vLLM turn no longer calls `/tokenize` per message per step). Otherwise no change | `internal/memory/assemble/assemble.go` (+54 lines); `git diff --stat a8d96a09 HEAD -- internal/memory` (2 files) | No | Bundled embedder, vector index: **not moved** |
| 5 | Extensibility | 1Password: set up once with the desktop app (`desktop_setup` makes a service account). Skills, MCP client, MCP server: **byte-identical** | `cmd/tenant/plugin_onepassword.go:24, 75`; `git diff --stat` empty for `internal/skillpkg internal/memory/skills internal/plugins/mcpremote internal/mcpserver cmd/tenant/mcp*.go` | No | Skill scripts, skill install: **not moved** |
| 6 | Autonomy and scheduling | Windows service restarts after a failed start and says why; unattended start failures are logged. Cron engine **byte-identical** | `CHANGELOG.md:56-83`; `git diff --stat` empty for `internal/cron cmd/tenant/cronmgr.go` | No: `v0.4.1-alpha.4` | Webhook trigger, watchdog: **not moved** (the service restart is a partial watchdog on Windows only) |
| 7 | Multi-agent and delegation | Fleet: secret-path fix, more fleet logging, revoke fixes (a machine revoked while connecting; a record deleted within a second), `child.json` read retry on Windows, computer use on fleet machines, ProgramData sealing, ECDSA bridge and `--arch` removed. Sub-agents: **byte-identical** | `internal/fleet` +1,468/-1,320; `CHANGELOG.md:38-47, 127-139, 198-204, 406-417, 437-446, 469-485`; `git diff --stat` empty for `internal/orchestra cmd/tenant/team.go` | No | Worktree per sub-agent, default spend limit, fleet acceptance record: **not moved** |
| 8 | Model flexibility | Two small fixes: Claude Code CLI failures report the real reason; image scaling helper. Presets **byte-identical** | `internal/model/backend/claudecode/claudecode.go` (+5), `internal/model/image.go` (+31); `internal/config/providers.go` empty diff | No | Presets: **not moved** |
| 9 | Security | `computer` category; secret-path fix (TEN-599); ProgramData folder sealing (found by a standard-user check); cosign removed, project-key signature is the only signature check; hardening scripts for a fresh host | Section 9 | No | Host by default, cron unconfined, spotlighting, peer rate limit: **not moved** |
| 10 | Observability and operations | Update logged (`system/1502`, `1503`, `3501`; `security/4511`); fleet log records refusals, rollouts, memory changes; `eval-not-scored` alert; Windows service start failures reported; `tenant service status` shows last start | `CHANGELOG.md:56-83, 418-446` | No | Already strong; **moved** slightly (pre-release) |
| 11 | Install and cross-platform | Hardening scripts (`scripts/hardening/`, 4 files); `tenant setup` asks about LAN access; Latest one-liners still answer 200 (to `v0.3.0`). No package manager or image | `curl -sL` on both `releases/latest/download/install.*` → 200, 7,192 and 5,670 bytes; `.goreleaser.yaml` unchanged in kind | Scripts: on `main` (no tag needed). Rest: no | Homebrew, Docker, notarisation, system Linux service: **not moved** |
| 12 | Engineering quality | Production Go 220.1K → 228.3K, tests 194.4K → 202.0K; `func Test` 4,521 → 4,689; fuzz 52 (same). `main` CI red on 2 of 13 CI runs, both real timing defects later fixed | `docs/ARCHITECTURE.md:26-37`; `gh run list --branch main` | n/a | Reviews 0, admins unbound, direct pushes: **worse** (5 commits with no PR) |
| 13 | Docs and community | Docs site now separates Latest (`v0.3.0`, 56 pages) from Pre-release (`main`, 57 pages, adds Harden the machine). README still says "Eight categories" and names only Seatbelt | `curl` of both copies; `README.md:140-145` | Latest docs = `v0.3.0` | Community: **not moved** (0 stars, 0 issues, no CONTRIBUTING) |
| 14 | Self-improvement | **No change** to the loop: `internal/improve`, `internal/skillpkg`, `internal/memory/skills`, `baselines/` byte-identical; `internal/eval` +5 lines (a log event). A quality run that could not be graded now shows "Not scored" | `git diff --stat a8d96a09 HEAD -- internal/improve internal/eval baselines` → `internal/eval/events.go | 5`; `CHANGELOG.md:418-427` | No | Learning loop: **not moved**, fourth review in a row |

---

## Follow-ups from 2026-12-01

Jira status from a JQL search of the keys on 2026-12-08 (`searchJiraIssuesUsingJql`).

**(a) "Found along the way"**

| Ticket | Item | Jira | Code now | Evidence |
|---|---|---|---|---|
| TEN-599 | Fleet secret list misses homes outside `/home` | Done | **Fixed, pre-release only** (`v0.4.0-beta.3` onward). The child now takes homes from `/etc/passwd`, the macOS directory service, or the Windows profile list, and adds shell histories and Docker container/swarm folders. Still not covered (stated): LDAP/SSSD-only accounts with homes outside `/home`, a moved Docker `data-root`, `.env` files, `/etc/sudoers` | `cmd/tenant/childmux.go:330, 440`; `CHANGELOG.md:469-485`; commits `ec2d696`, `b9424d5` |
| TEN-600 | Latest checks less than the betas | To Do | **Unchanged for users.** `v0.3.0` is still Latest and has no `checksums.txt.sig`. `main` goes further: cosign is gone from Tenant entirely, so a build with no key checks SHA-256 only | `gh release view v0.3.0` (only `checksums.txt.sigstore.json`); `CHANGELOG.md:394-405` |
| TEN-601 | Two fleet defaults got looser | To Do | **Unchanged.** Code alone still confirms; a new machine still copies the master's modes, now with `computer` excepted (starts on ask) | `config.go:586-593`; `fleetlayers.go:591-603` |
| TEN-602 | Cron not confined by default | To Do | **Unchanged** | `execprofiles.go:364-374, 425-450`; `internal/cron` empty diff |
| TEN-603 | Team runs have no default spend limit | To Do | **Unchanged** | `internal/orchestra/budget.go:86-94` (byte-identical package) |
| TEN-604 | Fixed token cost unrecorded | To Do | **Unchanged: not measured.** No file in the repo gives a per-call figure (`git grep` for "fixed token", "prompt size", "tokens per turn" finds nothing). New and related: the dashboard Overview shows tokens and an estimated cost per task and per range from `runs.db`, so an operator can now see spend, but not the fixed prompt overhead | `CHANGELOG.md:206-225` |
| TEN-605 | Two tests depend on the shell on Windows | To Do | **Half fixed.** `TestLoggingEndToEnd` now runs `cmd /c echo ok` on Windows (commit `52194ca`). `TestBashCompletionParses` (`cmd/tenant/cliregistry_test.go:104`) has no commit since the base. The same commit also made three other tests pass on a fresh Server 2025 | `git log a8d96a09..HEAD -- cmd/tenant/cliregistry_test.go` (empty); `git show 52194ca` |
| TEN-606 | Stale text | To Do | **Mostly unchanged.** Fixed: the fleet tools comment now says "eleven" (`cmd/tenant/fleettools.go:453`). Not fixed: 22 non-Tracking files still cite `docs/plans/gap6-fleet-plan.md`, which is not in the repo (was 21); a new dangling plan, `docs/plans/exec-depth-plan.md`, is cited in 2 files and absent (PR #114 says so); `README.md:144` still names only Seatbelt and `:140` says "Eight categories" (there are nine on `main`); `execprofiles.go:429-431` and `internal/sandbox/sandbox.go:375` still call the container backend "planned" / "once it ships"; GitHub description still "MCP framework in GO " | `git grep -l gap6-fleet-plan`; `ls docs/plans`; `gh repo view --json description` |
| TEN-607 | Read-only git runs what a folder's config names | To Do | **Unchanged.** `classify.go` is byte-identical; the limit is documented in the code | `internal/plugins/osys/classify.go:607-620` |
| TEN-587 | Process: admins not bound, no reviewers, tag churn | To Do | **Unchanged or worse.** `enforce_admins: false`, no required reviews; 0 of 11 PRs reviewed; 5 commits pushed straight to `main` (one a security fix that was then tagged); 6 tags in 7 days | `gh api .../branches/main/protection`; section 12 |

**(b) The 2026-12-01 gap table**

| Gap | Tickets | Jira | Code moved? | Evidence |
|---|---|---|---|---|
| Channels | TEN-494 | To Do | **No.** Discord and iMessage code byte-identical; no Telegram, Slack or other channel code | empty `git diff --stat`; `git grep` for telegram/slack in non-test Go finds nothing relevant |
| Docs, community | TEN-576, TEN-585, TEN-586, TEN-587, TEN-448 | All To Do | **No** for community (health 57%, no CONTRIBUTING, templates or code of conduct; 0 outside issues; no outside review). Docs site gained a Pre-release copy and a hardening page | `gh api .../community/profile` |
| Browser and computer control | TEN-574 (To Do), TEN-579 (To Do), TEN-580 (In Progress), TEN-581 (To Do) | | **Partly.** TEN-580 desktop control shipped in alphas (macOS, Windows, fleet). TEN-579 browser coordinate clicks and full-page capture: no (`internal/plugins/web` byte-identical). TEN-581 human takeover: no | section 3 |
| Extensibility | TEN-590, TEN-591 | To Do | **No.** `internal/skillpkg` byte-identical; scripts still listed, not run (`skillpkg.go:19-20`) | empty diff |
| Autonomy | TEN-593, TEN-594 | To Do | **No** webhook (0 hits for webhook/fsnotify in non-test `cmd/tenant` and `internal/cron`). Watchdog: only the Windows service's restart-on-failure (`CHANGELOG.md:62-70`) | `git grep` |
| Running commands | TEN-575 (To Do), TEN-582 (To Do), TEN-583 (To Do), TEN-584 (Done) | | **Mostly, in alphas.** Code runner (TEN-584) and background jobs in the sandbox (TEN-583) landed in PRs #113 and #114; PTY (TEN-582) did not. Jira still shows TEN-575 and TEN-583 as To Do, which does not match the code | `pyrun.go`, `container_job.go`; `go.mod` |
| Learning loop | TEN-592, TEN-452 | To Do | **No.** `baselines/` still `full.json`, `smoke.json`, `logbook-darwin.json`; no `fitness.json` | `ls baselines` |
| Install | TEN-596 (Homebrew, Docker image), TEN-597 (Linux system service) | To Do | **No.** Notarisation also not done. New: hardening scripts (not a package) | `.goreleaser.yaml`; `ls scripts/hardening` |
| Model presets | TEN-588 | To Do | **No.** `providers.go` byte-identical | empty diff |
| Multi-agent | TEN-598 (fleet acceptance record), TEN-595 (worktree per sub-agent) | To Do | **No** code. Fleet real-machine evidence grew in commit messages and PR bodies (a lab with a Server 2025 master, Ubuntu 24.04 and Server 2025 Core children), but there is still no acceptance record in `docs/` or `Tracking/` | section 12 |
| Memory | TEN-589 | To Do | **No** (only a token-count cache) | `internal/memory` diff |
| Docker sandbox | TEN-453 | In Progress | **Yes, in alphas.** Container background jobs with a supervisor, live-tested on Docker Desktop (Windows 11, WSL 2); time zone pass-through. And a defect found: no working container sandbox on native Linux Docker Engine in any release (open PR #118) | PRs #113, #114, #118 |

---

## 1. Messaging channels and surfaces

**What exists today**

| Surface | What it does | Evidence |
|---|---|---|
| TUI (terminal app) | Bubble Tea UI with streaming, turn blocks rendered from Markdown, an activity feed, slash commands (`/fleet`, `/computer`, `/permissions`, `/dashboard serve lan`, `/tools`, `/goal`, ...), image paste, mid-turn interject, approval cards | `internal/tui/tui.go` (3,744 lines), `internal/tui/cmd_*.go` |
| CLI | One-shot per plugin (`tenant os`, `tenant web`, ...), `chat` over stdin, `orchestrate`, `research`, `goal`, `review`, `fleet`, `child`, `update`, `service`, `dashboard`, `sandbox`, `security audit`, `doctor` | `cmd/tenant/cliregistry.go`; `README.md:222-226` |
| Web dashboard | Server-rendered, no external loads (vendored Web Awesome CSS), sign-in key with back-off, streaming chat with tool cards. Pages include Overview, Approvals & safety, Tools, Sub-agents, Cron, Logs, Memory, MCP, Fleet, Update, Quality. 38 template files | `internal/dashboard/` (15,412 non-test lines); `internal/dashboard/templates` |
| Discord relay | DM the agent; approve with buttons; attachments; catch-up of DMs sent while down. Exec mode off by default; fleet and screen refused | `cmd/tenant/discordrelay.go`, `discordapprove.go`, `discordingest.go`, `discordmgr.go` |
| iMessage | Native macOS (chat.db read plus AppleScript send) or BlueBubbles; passive and respond modes; per-handle allowlist; every category deny by default | `cmd/tenant/imessagerelay.go`; `internal/plugins/imessage/` |
| MCP server | Stdio; SSE gateway with bearer token on `127.0.0.1:8765`; memory tools by default, the whole tool mux with `--tools` | `internal/mcpserver/`; `cmd/tenant/ssegateway.go` |
| JSON API | REST for chat, logs, fleet and more, with an API key (which cannot turn on the LAN listener or computer use) | `internal/dashboard/rest.go`; `CHANGELOG.md:282-285, 336-338` |

**Not present:** Telegram, Slack, WhatsApp, Signal, Matrix, email as a channel, SMS, voice (no speech in or out), mobile app.

**New since 2026-12-01 (all pre-release only, `v0.4.1-alpha.1` to `.4`)**
- Dashboard **Overview** rebuilt: a "Needs you" strip (pending approvals, unreachable model, alerts, expired sign-ins, update notices, skills to review), tokens, estimated cost and tasks for 1, 7 or 30 days with a server-drawn chart and a table, and the latest tasks, alerts, approvals and fleet events, each linking into Logs. Cost needs per-million rates in `config.json` (`CHANGELOG.md:206-225`).
- Update page shows live progress (`CHANGELOG.md:227-231`); chat folds runs of tool calls ("Ran 4 tools"); Tools page groups fold; Sub-agents edit in a popup; **Autopilot page removed** (`/goal` stays in the TUI) (`CHANGELOG.md:233-257`).
- Alerts list fits a phone in Chromium 143 (`CHANGELOG.md:49-54`).
- `/computer enable|disable|status [--fleet <name>]` in the TUI and a Computer use switch on the dashboard (section 3).
- Dashboard on the LAN can be opened while running as a service (`tenant dashboard serve lan`), and `tenant setup` asks (TEN-608; `CHANGELOG.md:365-384`).

**Still weak / missing:** the same two chat channels as at the last three reviews. No outbound delivery to any channel but Discord (cron). Channel code is byte-identical since 2026-12-01.

Evidence: `git diff --stat a8d96a09 HEAD` on the Discord and iMessage paths (empty); read changelog and PR #112; listed `internal/dashboard/templates`.

## 2. Tool execution

**What exists today**
- **Tools** (`internal/plugins/osys/dispatch.go:143-171`): `os_sysinfo`, `os_read_file`, `os_read_image`, `os_list_dir`, `os_processes`, `os_write_file`, `os_append_file`, `os_edit_file`, `os_make_dir`, `os_exec`, `os_process`, and (**`main` only**) `os_python`.
- **`os_exec`**: PowerShell on Windows, `sh` elsewhere; `workdir` (default home), timeout default 120 s, cap 600 s; head-and-tail clipping. Off unless the OS plugin is enabled; gated by the `exec` category; destructive commands need explicit approval.
- **Background**: `background: true` returns an id; a foreground command still running at its timeout moves to the background. `os_process` lists, pages the log, waits, kills, and writes one line to stdin. At most 8 at once, 64 MB of log each (`process.go:67-71`).
- **File reads** page by lines (about 100K characters a page, `next_offset`); writes go through a temp file and rename.
- **Read-only skip**: the rewritten classifier (sh and PowerShell read at once, fuzzed) lets look-only commands skip the prompt on local surfaces. Stated limits include git running what a repository's config names (`classify.go:607-620`, TEN-607).
- **Command rules**: `os_exec(<glob>)` allow/deny/ask per segment.
- **Fleet**: the same kind of tools on enrolled machines through `fleet_exec`, `fleet_process`, `fleet_read`, `fleet_write`, `fleet_edit` and the rest (section 7). Fleet machines do not offer `os_python`.

**New since 2026-12-01 (pre-release only; PRs #113, #114 in `v0.4.1-alpha.4`, #116 in `v0.4.1-alpha.4`)**
- **`os_python`**: one Python runner per surface and conversation that keeps variables between calls; returns printed output, the last expression's value or the traceback; default timeout 60 s, max 10 min, `reset` (`pyrun.go:35-36`; `CHANGELOG.md:141-156`). In the container sandbox it uses the image's `python3` as a supervised job; on the host it uses the machine's Python and installs none. On Windows it skips the Microsoft Store stand-ins and falls back to the `py` launcher.
- **Background commands end whole**: `os_process kill` and shutdown end the whole process tree; a Tenant that dies takes its jobs with it (pipe watcher on Linux/macOS, kill-on-close Job Object on Windows). A command that ends on its own lets go of what it started detached (`CHANGELOG.md:158-174`).
- **Background commands inside the sandbox**: a sandboxed surface can now run `background: true`. In the container sandbox each job gets its own container whose process 1 is a small static Go supervisor (`internal/sandbox/supervisor/main.go`), embedded in the binary (about 4 MB) and mounted read-only. Tenant sends a heartbeat every 30 s from a one-way SHA-256 chain; the container ends when stdin closes or 3 beats are missed (`container_job.go:29-33`; PR #113). Building from source now needs `go generate ./internal/sandbox` first (`README.md:75-77`).
- **Windows Store programs** start through a relay copy of Tenant held in its own Job Object (`CHANGELOG.md:85-103`). A Store program started by a shell command is still outside that command's job (stated).
- Container commands see the host's time zone; `tenant sandbox run` warns when quotes were lost; `tenant os` names all three command tools to the model (`CHANGELOG.md:105-125`).

**Proof beyond tests:** PR #113 and #114 record live runs against Docker 29.10.1: a SIGKILLed Tenant's container gone in about 340 ms (Linux) and 162 ms (Windows 11, Docker Desktop with WSL 2); forged or stopped heartbeats end the container; a hostile job's `kill -9 1`, `kill -STOP 1`, `/proc/1/fd/0` and `ptrace` do nothing; `os_python` in the container runs as uid 65532 with no network. PR #116 records a Windows 11 end-to-end session with a real model driving `tenant os` and `tenant serve` in the container sandbox and on the host, which found six defects, all fixed. PR #118 (open) records `os_exec` and `os_python` turns on Ubuntu 26.04 Desktop and Server. **The macOS host path (`exitwait_darwin.go`) "has never run"** except in CI (PR #114, "Not tested"). The live container tests do not run in CI (they need `TENANT_SANDBOX_LIVE=1`).

**Still weak / missing**
- **No PTY** (no pty module in `go.mod`): full-screen or interactive programs do not work; stdin is one line at a time.
- No JavaScript or other runner; `os_python` only.
- Interactive surfaces still run on the host by default, so the sandboxed background path matters only to operators who opted into a sandbox profile.
- The container path did not work on a native Linux Docker Engine in any release so far (PR #118, open).

Evidence: read code and the PR bodies of #113, #114, #116, #118; `git tag --contains` for release status.

## 3. Browser and computer use

**What exists today**
- **Browser** (`internal/plugins/web`, byte-identical since 2026-12-01): chromedp headless Chrome per agent with `web_search`, `web_navigate`, `web_read`, `web_find`, `web_links`, `web_screenshot`, `web_click`, `web_fill`, `web_select`. `web_click` takes visible text or a CSS selector, not coordinates. Screenshots are shown to vision models (Anthropic base64 blocks, OpenAI-compatible `image_url` with a launch probe; the Claude Code backend gets a path only). Images are scaled and capped per request (`internal/model/image.go`). Egress policy and proxy settings apply. On Windows Chrome starts outside process protection.
- **Desktop computer use (new, `main` only, first in `v0.4.1-alpha.1`; TEN-580)**: plugin `desktop` with eight tools: `desktop_look` (a picture of a display), `desktop_zoom`, `desktop_click`, `desktop_drag`, `desktop_scroll`, `desktop_type`, `desktop_key`, `desktop_front` (bring a program forward by name) (`internal/plugins/desktop/dispatch.go:21-28`).
  - Each action returns a new picture taken just after it; the answer says if the target window closed.
  - **macOS**: Go plus `screencapture`, `osascript` and `open`; needs Screen Recording and Accessibility grants, which `tenant doctor` checks. **Windows**: Go plus user32 and gdi32 in process, pixel-exact on any display scale, types with the layout's keys at about 30 characters a second. **Linux: not built** (`driver_other.go:1-13`: every call returns "unsupported").
  - **Off until the operator's switch** (`desktop` in `config.json`); then category `computer`, which asks (section 9). The card names the target program and window ("left click at 640,412 in picture 3, on Safari (window "Inbox")").
  - **Refused before anyone is asked**: turns from Discord, iMessage or cron; dashboard messages with only the API key; anything aimed at Tenant's own dashboard; keys, text and paste-capable pointer actions into a terminal or code editor; lock, log-out and force-quit key combinations; an action while another approval is pending. On Windows: session 0 (a SYSTEM service), a locked screen or UAC prompt, or an elevated target when Tenant is not elevated (`CHANGELOG.md:336-357`).
  - **Fleet machines**: each has its own switch in `child.json`, turned on the machine or from the master; the master's agent uses it through `fleet_call`, every look and action asked under that machine's `computer` mode. A child installed as a service runs as root, and the path that starts screen programs in the logged-in user's session "has not been run on a real machine yet" (`CHANGELOG.md:287-299`).

**Proof beyond tests:** the changelog and PR #110 record four Windows 11 trials with a self-hosted model (DGX `glm-5.3-flash`): a two-app task (Notepad edits, a Calculator result pasted, VS Code refused) passed all file checks in 85 steps; an approvals run with six screen calls each recorded in the Security log; a 200-step run where 97 steps were looks; a run where the model closed a Notepad tab by mistake and spent 13 minutes looking for it (which led to `desktop_front`). PR #112 records `/computer` and the `computer` category checked by hand on macOS; the changelog mentions a macOS two-app trial (`CHANGELOG.md:273-274`). Not exercised on a real machine: a denied screen action (unit tests only), `/computer --fleet` against a real second machine, the root-child session path.

**Still weak / missing**
- Browser: no coordinate clicks, no full-page capture (TEN-579), no human takeover of the browser (TEN-581).
- Desktop: no Linux; no takeover mode; menus close when the operator switches window to answer, so the agent is told to prefer keyboard shortcuts; models that answer on a 0-to-1000 scale have no setting yet (`CHANGELOG.md:358-363`).
- All of it is alpha-stage and absent from `v0.3.0`.

Evidence: read `internal/plugins/desktop`, `cmd/tenant/plugin_desktop.go`, the changelog and PR bodies #110 to #112.

## 4. Memory and personalisation

**What exists today** (`internal/memory`, 8,873 non-test lines; `internal/improve`, 1,968)
- **Tiers**: T0 soul, T1 working window, T2 episodic (SQLite, FTS5, embeddings), T3 semantic facts with quality and decay, T4 skills, T5 append-only JSONL archive, a user profile injected every turn, per-project SME documents, Markdown import.
- **Retrieval**: hybrid FTS5 plus cosine similarity; the vector search is a brute-force scan (`internal/memory/cosine`, no index).
- **Compaction**: archive-sourced with a goal header; image references survive as paths.
- **Tools**: `memory_remember`, `memory_recall`, `memory_search`, `memory_history`, `memory_fact_add`.
- **Background**: distillation every 10 minutes, profile re-synthesis every 15, consolidation (section 14).
- **Privacy**: retention per data class, forget, export, saved attachments covered.
- **Fleet memory**: each fleet machine's turns form its own memory, held in the master's RAM and stored only as encrypted snapshots sent to the machine every 5 minutes, which the machine cannot read; a removed machine's copy is moved to `<data dir>/fleet-removed/`, still encrypted (`CHANGELOG.md:447-456`; `internal/fleet/memory.go`, `internal/fleet/shadow/`).
- **Embedder health**: start-up does not hang on a stuck embedder; built-in `embedder-silent` alert.

**New since 2026-12-01 (pre-release only, `v0.4.1-alpha.1`)**: token counts are remembered per distinct text (up to 8,192), because on vLLM every count is a `/tokenize` request and a 200-step computer-use turn spent 12 s a step counting (`internal/memory/assemble/assemble.go:51-101`; `CHANGELOG.md:259-262`). The fleet log now records memory state changes (`fleet/1409`, `2415`).

**Still weak / missing**: embeddings need a separate endpoint (usually a local Ollama); without one retrieval is FTS only. No vector index. No bundled embedder (TEN-589, To Do).

Evidence: `git diff --stat a8d96a09 HEAD -- internal/memory` (2 files, +89/-3); read the diff; line counts by `git ls-files | xargs cat | wc -l`.

## 5. Extensibility: skills, plugins, MCP

**What exists today**
- **First-party plugins** (Go, compiled in): 16 packages under `internal/plugins` (`docs/ARCHITECTURE.md:35`): osys, web, sql, wiki, gsuite, x, imessage, discord, github, atlassian, simplefin, crm, cron, mcpremote, onepassword and (new) desktop. 27,194 non-test lines.
- **No third-party plugin API, by design** (`docs/adr/0001-appliance-not-framework.md`). Extension is through MCP servers and skills.
- **MCP client**: stdio and Streamable HTTP, OAuth 2.1 with DCR and PKCE; the agent adds servers live with `mcp_add`, `mcp_list`, `mcp_remove`, `mcp_trust`; new servers are untrusted until trusted. Byte-identical since 2026-12-01.
- **MCP server**: memory tools, the whole tool mux with `--tools`, SSE gateway with bearer token, Origin and Host checks.
- **Agent Skills (SKILL.md)**: import, export, version, trust; `skill_save` for agent-written skills (untrusted until reviewed). Bundled `scripts/`, `references/` and `assets/` are **listed, not run** (`internal/skillpkg/skillpkg.go:19-20`).
- **Lazy tool loading** with a sticky surfaced set per session.
- **1Password**: `op_vaults`, `op_items`, `op_item`, `op_read` (egress), `op_create`, `op_edit` (write), `op_delete` (destructive); service account, Connect or desktop sign-in.

**New since 2026-12-01 (pre-release only, `v0.4.1-alpha.1`)**
- 1Password **`desktop_setup`**: one prompt in the 1Password app makes a service account for named vaults (`access`: `read` default, or `read_write`) and stores its token, so scheduled and remote turns no longer hit desktop sign-in timeouts. Needs a Teams or Business account (`CHANGELOG.md:385-393`; `cmd/tenant/plugin_onepassword.go:24, 75`).
- The `desktop` plugin (section 3).
- On Windows, an MCP server whose command is a Store app now starts (`CHANGELOG.md:85-92`).

**Still weak / missing**: no skills hub, registry or catalogue; skill scripts do not run (TEN-590, To Do); no community skill install (TEN-591). Skills and MCP code byte-identical. The GitHub description "MCP framework in GO" still contradicts the README's "appliance, not a library".

Evidence: empty `git diff --stat` for `internal/skillpkg internal/memory/skills internal/plugins/mcpremote internal/mcpserver cmd/tenant/mcp*.go`; read `skillpkg.go`, the 1Password descriptor and changelog.

## 6. Autonomy and scheduling

**What exists today**
- **Cron engine** (`internal/cron`, 1,096 non-test lines; byte-identical since 2026-12-01): crontab and `@every`, prompt and exec jobs, run history, delivery to Discord, tools `cron_add`, `cron_list`, `cron_remove`, `cron_run_now`, `cron_set_enabled`. Exec-capable jobs run only with `cron.allow_exec`. Exec jobs may write their journal and the wiki; reports may quote what they read (each such flow a Security record). A job may be given a list of fleet machines; with nobody to ask, "ask" becomes deny (`config.go:744`).
- **`/goal`** in the TUI: a loop on a stop condition with an LLM judge and a turn cap. Its dashboard page was removed in this period.
- **`serve` daemon**: improvement scheduler, cron, retention, MCP connectors, relays, ordered shutdown that records a cut turn, a reminder after boot, Discord catch-up; restarts itself after an update with a keeper process.
- **`tenant service`**: launchd LaunchAgent, systemd user unit, Windows logon task or (`--system`) SCM service.
- **Event-like triggers that exist**: inbound Discord and iMessage messages, log alerts and the LLM alert investigator.

**New since 2026-12-01 (pre-release only, `v0.4.1-alpha.4`)**: a Windows service whose `serve` fails to start (usually an embedding server not up yet at boot) now reports the failure to Windows (events 7024, 7031) and is restarted after 10 s, 1 min, then every 5 min; a `TenantChild` service gets the same. A `serve` with nobody at a terminal records why it failed to start (`system/3011` and the OS log). `tenant service install` waits up to 20 s and says whether Tenant answers; `tenant service status` shows the last failed start. The Windows logon task and the macOS LaunchAgent are not restarted after a failed start (`CHANGELOG.md:56-83`). Found on a fresh Windows Server 2025.

**Still weak / missing**: no webhook, mail or file-watch trigger (TEN-593); no heartbeat check-in; no general watchdog (TEN-594) beyond the Windows service restart; delivery only to Discord.

Evidence: empty diff for `internal/cron cmd/tenant/cronmgr.go internal/lifecycle`; `git grep -i 'webhook\|fsnotify'` in non-test `cmd/tenant/*.go` and `internal/cron/*.go` → 0 hits; changelog.

## 7. Multi-agent and delegation

**What exists today**
- **In-process sub-agents** (byte-identical since 2026-12-01): `spawn_agent`, `team_await` (event-driven, 30-minute no-news ceiling), `team_send`, `team_broadcast`, `team_check`, `team_history`, `team_roster`. Five built-in specialists (Programmer, Researcher, Writer, QA, Strategist) plus Main, inheriting the user's model. `research`, `orchestrate` and `review` modes. Sensitive-data provenance follows data across agents. Run limits **off** by default; guards 4 helpers, 4 browsers, 1,000 bus messages (`budget.go:86-94`). Sub-agents share the spawning turn's exec surface; **no workspace or worktree per sub-agent**.
- **Fleet** (one Tenant drives other machines; core in `v0.2.0`, CNSA transport and Update page in `v0.3.0`):
  - 11 tools: `fleet_list`, `fleet_exec`, `fleet_process`, `fleet_read`, `fleet_list_dir`, `fleet_write`, `fleet_edit`, `fleet_copy`, `fleet_tools`, `fleet_call`, `fleet_note` (`cmd/tenant/fleettools.go:100-125, 453`). A child has no model; it serves its tools over one outbound link.
  - Enrollment by a pasted line; the code alone confirms (digits opt-in). Groups; fleet defaults; per-machine approval schemes on the master; reads need no prompt from the master's own terminal or dashboard; every command asks until "always" saves a rule for that machine; at most 10 prompts at once per machine, then one per 6 s (`internal/approval/fleet.go:372-373`). Relays and cron reach no machine until their fleet switch is opened.
  - The child keeps a ceiling the master cannot lift (`full`, `no-exec`, `read-only`, a tool list), refuses secret paths, and writes a hash-chained audit record before each call.
  - Verified updates over the link with try and rollback; rollouts of 1 to 8 machines that survive a master restart; rehome and recover.
  - Remove-and-wipe (`tenant fleet remove`) and group-at-enrollment: in `v0.4.0-beta.2` onward, not in `v0.3.0`.
- **Peering** (machines with different owners): unchanged; no per-peer rate limit (`internal/peering` byte-identical).

**New since 2026-12-01 (pre-release only)**
- Secret-path fix (TEN-599, `v0.4.0-beta.3`), plus shell histories and Docker container records now secret (follow-ups table).
- Fleet log records what each call acted on, calls refused before reaching a machine (`fleet/2202`), rollouts start to end, memory state changes (`CHANGELOG.md:437-446`).
- Revoke fixes: a machine revoked while its hello was out was never told and dialed forever (`CHANGELOG.md:127-139`); a record written and deleted between two one-second reads left a connection up (`CHANGELOG.md:38-47`). Both found by tests (one on CI macOS), both `v0.4.1-alpha.4` or later.
- Windows: `child.json` read retries a busy file (`CHANGELOG.md:198-204`); the install seals `C:\ProgramData\tenant` (`CHANGELOG.md:8-21`, `v0.4.2-alpha.1`); a failed `TenantChild` start is retried.
- Computer use on fleet machines (section 3).
- Removed: the ECDSA-to-ML-DSA bridge (a machine that never moved must re-enroll) and `tenant fleet update --arch` (TEN-561, TEN-562; `CHANGELOG.md:406-417`).

**Proof beyond tests:** commit messages describe a "security-test lab" with a Windows Server 2025 master and Ubuntu 24.04 and Server 2025 Core children, where the hardening scripts and the ProgramData fix were run (`git show 2b09a22`, `e4f00d2`). PR #116 records `TestFleetEndToEnd` (a real master and child as processes on one machine) passing three times after the revoke fix. There is still **no acceptance record** of a fleet round (machines, OSes, duration) in `docs/` or `Tracking/` (TEN-598, To Do), and `docs/fleet-runbook.md:35` still says the LAN fleet port was "Not yet tried on a real" master.

**Still weak / missing**: no worktree per sub-agent (TEN-595); no default team-run spend limit (TEN-603); peer rate limiting absent; fleet acceptance unrecorded.

Evidence: empty diffs for `internal/orchestra`, `cmd/tenant/team.go`, `internal/peering`; read fleet changelog entries and commit bodies; Jira search.

## 8. Model flexibility

**What exists today** (byte-identical `internal/config/providers.go` and `internal/route`)
- **Backends** (`internal/model/backend/`): `vllm` (any OpenAI-compatible endpoint), `anthropic`, `claudecode` (spawns `claude -p` on a subscription), `echo` (offline, deterministic).
- **Presets** (`providers.go:35-145`): vLLM, Ollama, llama.cpp, generic OpenAI-compatible, OpenAI, Grok, Z.ai in four variants (one is the default), Sakana, Anthropic, Claude Code CLI, echo.
- **Text tool-call formats** for local models (`internal/model/toolfmt/`): qwen, glm, gemma, llama, mistral, openai, a family detector and a repair pass.
- **Local-model handling**: a named self-hosted model gets its real context length from `/v1/models`; `request_timeout` per provider so a stalled server fails over; a launch-time vision probe; a stable, growing tool array so servers can cache the prefix (`per_turn_tool_ranking` restores per-turn ranking).
- **Routing**: per-role routing, a fallback chain with health gating, the Supra small-model router.
- **The Judge**: optional decision model (one kind, `clef`), off by default, fails open (`cmd/tenant/judgeloop.go`, byte-identical). The Quality model grades evals.

**New since 2026-12-01 (pre-release only)**: a failed `claude` call reports the reason in its last stream-json line instead of the init line (`claudecode.go:427-434`, found after five days of an unknown model name); a Quality model is tried with one call before it is saved (`CHANGELOG.md:425-430`); vLLM token counts cached (section 4).

**Still weak / missing**: no first-class Gemini, OpenRouter, Bedrock, Vertex or Azure preset (TEN-588, To Do; OpenRouter works through the generic OpenAI-compatible preset, not checked here). **Fixed per-call token cost: still not measured** (TEN-604). The Overview now shows tokens and an estimated cost per task, but no figure for the prompt overhead of one call.

Evidence: `git diff --stat a8d96a09 HEAD -- internal/model internal/route internal/config/providers.go` (3 files, +54/-2); read `providers.go`.

## 9. Security

**What exists today**
- **Approvals**: nine categories on `main` (`exec`, `write`, `destructive`, `web`, `send`, `egress`, `mcp`, `sandbox`, `computer`; `categories.go:31-32`), eight in `v0.3.0`. Each ask/allow/deny per surface; every category **ask** on local surfaces and Discord, **deny** on iMessage; Discord's exec mode off; `computer` deny on Discord. Per-tool rules, per-command rules, presets; `full` leaves `sandbox` and `computer` on ask.
- **Sandbox backends** (`internal/sandbox/sandbox.go:381-395`): `host`; `restricted` (macOS Seatbelt only); `jobobject` (Windows resource caps); `container` (Docker, one container per command, hardened argv, digest-pinned image, own bridge network, escalation in a fresh container, a Security record per run).
- **Defaults**: interactive surfaces on the host; cron on the host on Linux and Windows, Seatbelt dry run on macOS; container opt-in (Defaults table).
- **Information flow**: sensitive data is labelled and quoting it outward asks; fleet results come back marked untrusted. No general spotlighting of tool results in the main prompt (`internal/agent` changed by one line, an event field).
- **Process protection** (on, no switch): Linux refuses ptrace, `/proc/<pid>/mem`, `environ`, `process_vm_readv` and more; Windows denies memory reads, dumps and debugger attach; macOS denies attach and uses the hardened runtime, **not run on a Mac** (`SECURITY.md:440-441, 637`).
- **Fleet and peer transport**: TLS 1.3, `TLS_AES_256_GCM_SHA384`, ML-KEM-1024, ML-DSA-87 pinned by SHA-384 (CNSA 2.0 suite; not FIPS mode).
- **Logs**: hash-chained Security log and `tenant security audit`; a second chained audit log on each fleet machine.
- **Release signing**: keyless cosign bundle and GitHub attestation on every release; Ed25519 `checksums.txt.sig` on releases after `v0.4.0-beta.1`. CI security workflow: govulncheck, gofmt, docfacts drift, gitleaks; no CodeQL.

**New since 2026-12-01 (all pre-release only)**
- **`computer` category** (`v0.4.1-alpha.3` onward; in the first two alphas screen tools were filed under egress and destructive and asked every time). Audit finding `permissions.computer-allow`, critical while the switch is on. The approval record holds what the card showed, typed text included (`CHANGELOG.md:300-314, 358-363`).
- **Wider reach of the dashboard sign-in key**: from `v0.4.1-alpha.3`, a signed-in browser on another computer may turn computer use on and use it; the changelog says to keep the key like a password (`CHANGELOG.md:329-335`). The API key alone cannot.
- **TEN-599 fix** (secret homes outside `/home`), `v0.4.0-beta.3`.
- **ProgramData sealing on Windows fleet children** (`v0.4.2-alpha.1`, commit `e4f00d2`, pushed without a PR): an account that created `C:\ProgramData\tenant` first could swap the sealed child folder and plant a `child.json` for the SYSTEM service. Found by the new standard-user check script on the lab's Windows child; the install now refuses a linked or foreign-owned folder (`CHANGELOG.md:8-21`).
- **Cosign removed from Tenant** (`v0.4.1-alpha.1`, TEN-562): a keyed binary requires the project signature, in `tenant update` and on fleet machines; a build with no key checks SHA-256 only and says so. The release job no longer installs cosign (`.github/workflows/release.yml` diff).
- **Hardening scripts** (`scripts/hardening/harden-linux.sh`, `harden-windows.ps1`, `check-linux.sh`, `check-windows.ps1`, on `main` only): an SSH-key-only, deny-inbound baseline with audit logging, and a standard-user check that tries to read Tenant's secrets, replace its binary, open its process and call the dashboard without its key. Run on lab Ubuntu 24.04 and Server 2025 Core machines per the commit messages (`2b09a22`, `06786d0`).
- **Store-program relay** keeps the `jobobject` caps on Store programs (`CHANGELOG.md:85-103`).

**Defect found in the period (not yet fixed on `main`)**: on a native Linux Docker Engine (not Docker Desktop), a container command runs as uid 65532 and cannot list or write the work folder Tenant creates (mode 0700); `tenant sandbox selftest --backend container` failed 1 of 4 on Ubuntu 26.04 Desktop and Server with `0.4.2-alpha.1`. PR #118 says: "Linux has no other confining backend, so there was no working sandbox on Linux." The PR records 25 of 25 live cases and 4 of 4 selftest on Docker Engine, rootless Docker and Docker Desktop after the fix. It is open and unreviewed.

**Still weak / missing**: host execution by default on every interactive surface; cron unconfined on Linux and Windows (TEN-602); no general tool-result spotlighting; no peer rate limit; no team spend limit; code-only fleet enrollment and exact mode copy (TEN-601); read-only git limit (TEN-607); no outside security review (TEN-586) and no PR review of any change in the period; the `v0.3.0` users have none of this period's fixes.

Evidence: read code and changelog; PR bodies #110 to #118; `gh release view`; commit bodies.

## 10. Observability and operations

**What exists today**
- **Log book** (`internal/logs`, 13,775 non-test lines): query engine, sources (system, security, fleet, sandbox, eval, ...), catalogued event ids (`docs/EVENTS.md`), alerts with built-ins (`critical`, `unexpected-exit`, `audit-failures`, `sandbox-unattended`, `logbook-full`, `embedder-silent`, and new `eval-not-scored`; `config.go:223-226`), an LLM alert investigator, retention.
- **Dashboard**: Overview, approvals, logs, cron, fleet, update, quality and the rest (section 1).
- **`tenant doctor [--fix]`** (`cmd/tenant/doctor.go`, 1,620 lines): rows for process protection, fleet machines and key, embedder, container sandbox, service, and (new) screen access.
- **`tenant update`**: verify (section 9), smoke-run the new binary, back up, swap keeping `tenant.prev`, restart, confirm, roll back; release stages (Stable, RC, Beta, Alpha) with a button each on the Update page; never goes backwards unless named.
- **Backups** (`tenant backup create|verify|restore`), run traces (`runs.db`, 90 days), a token ledger.
- **Release smoke job**: installs through the release's own script, checks the version, installs and removes the service, reinstalls through `tenant update`, on three OSes, every release. Green on all six releases of the period (`gh run list --workflow release.yml`).

**New since 2026-12-01 (pre-release only)**
- `tenant update` writes `system/1502` (started, how verified), `1503` (in place, what restarted), `3501` (where it stopped), and `security/4511` (who, from where) (`CHANGELOG.md:431-436`).
- Fleet log additions (section 7).
- Quality runs where too few tasks were graded show "Not scored" and raise `eval/3002` and the `eval-not-scored` alert, instead of a misleading score (`CHANGELOG.md:418-424`).
- Unattended start failures recorded (`system/3011`) and shown by `tenant service status` (section 6).
- The Overview's tokens, cost and task tiles (section 1).
- `TENANT_CHROME` lets the browser tests run against another Chromium (`CHANGELOG.md:53-54`).

**Still weak / missing**: a real update started from the dashboard's Update page was not run for the new progress bar (checked against a simulated run; PR #112 "Not tested"); no metrics export (Prometheus or OpenTelemetry) found (not searched in depth).

Evidence: changelog; `gh run list --workflow release.yml --limit 8` (all success); `wc -l cmd/tenant/doctor.go`.

## 11. Install, setup and cross-platform

**What exists today**
- **Binaries**: one CGO-free static binary for linux, darwin and windows on amd64 and arm64, with SBOMs, `checksums.txt`, a cosign bundle and (pre-releases) `checksums.txt.sig` (`gh release view v0.4.2-alpha.1`: 6 archives, 6 SBOMs, 2 scripts, 3 checksum files).
- **One-liners**: `releases/latest/download/install.sh` and `install.ps1` answer 200 with no credentials and resolve to `v0.3.0`'s scripts (7,192 and 5,670 bytes, checked 2026-12-08). They verify SHA-256 and install per user without sudo or admin.
- **Setup**: `tenant setup` wizard (now with a dashboard access question on `main`), `tenant doctor`, the echo backend for a no-key trial.
- **Service**: macOS LaunchAgent; Linux systemd **user** unit (stops at logout without lingering; TEN-597 for a system unit is To Do); Windows logon task or `--system` SCM service.
- **Fleet child**: `tenant child install` from an elevated terminal, a root or SYSTEM service.
- **Updates**: `tenant update` and the Update page (section 10).

**New since 2026-12-01**
- Hardening scripts for a fresh Linux or Windows host (on `main`; scripts, not part of a release archive; docs page "Harden the machine" on Pre-release only).
- `tenant setup` asks whether the dashboard is for this computer or the LAN; `tenant dashboard serve lan|off` while the service runs; firewall guidance with the exact command (`CHANGELOG.md:190-196, 365-384`). Pre-release only.
- Windows service restart and start-failure reporting (section 6). Pre-release only.
- Building from source now needs `go generate ./internal/sandbox` before `go build` (`README.md:75-77`).

**Platform skew (current)**: computer use on macOS and Windows only; iMessage native and Seatbelt macOS only; container sandbox working on Docker Desktop (Windows, and by PR #118's table on Linux after the open fix) but not on native Linux Docker in any release; macOS host job exit path and macOS process protection not run on a Mac; Windows `jobobject` caps exist only on Windows.

**Download numbers** (`gh api .../releases`): `v0.3.0` archives 1 to 4 fetches each, scripts 5 and 6; `v0.4.2-alpha.1` linux x86_64 8, windows x86_64 4, others 1 to 3. Consistent with CI smoke jobs plus the owner's lab.

**Still weak / missing**: no Homebrew tap, Docker image, macOS notarisation, .deb/.rpm, winget or scoop (TEN-596 To Do). Nothing from this period is in the release the one-liner installs.

Evidence: `curl -sL -o /dev/null -w` on both URLs; `gh release view`; `gh api .../releases`; changelog.

## 12. Engineering quality and reliability

- **Size** (`docs/ARCHITECTURE.md:26-37`, docfacts dated 2026-12-08; `git ls-files` and `wc -l` at `06786d0`):

  | Measure | 2026-12-01 | 2026-12-08 |
  |---|---|---|
  | Go packages | 109 | 111 |
  | Go files / test files | 1,657 / 847 | 1,709 / 875 |
  | Production Go lines (includes vendored goldmark) | 220,117 | 228,270 |
  | Test Go lines | 194,370 | 201,993 |
  | `func Test` / `func Fuzz` | 4,521 / 52 | 4,689 / 52 |
  | `cmd/tenant` non-test | 217 files, 69,856 | 221 files, 71,732 |
  | `internal/fleet` (non-test / test) | 10,374 / 16,072 | 10,185 / 16,409 |
  | `internal/sandbox` (non-test / test) | not reported | 7,941 / 6,666 |
  | `internal/plugins/desktop` (non-test / test) | none | 3,293 / 2,240 |
  | Largest files | `tui.go` 3,727; `commands.go` 3,381; `agent.go` 2,550; `fleetctl.go` 1,950 | `tui.go` 3,744; `commands.go` 3,391; `agent.go` 2,550; `fleetctl.go` 1,946; `research.go` 1,754; `doctor.go` 1,620 |
  | Plugin packages | 15 | 16 |
  | Markdown in repo | 123 files, 33,693 | 133 files, 36,888 |
  | CHANGELOG lines | 1,435 | 1,891 |
  | `ponytail:` comments (known ceilings) | 62 | 69 |

  Production +8.2K lines, tests +7.6K. Go 1.27.0, toolchain 1.27.4 (`go.mod:3-5`).
- **Local test run** (added by the organiser; 2026-12-08 11:50 to 12:06 PST, Windows 11, Go 1.27.4, started from **Git Bash** in a shell that was not elevated: `go test -json -timeout 30m -p 4 ./...`; no `-race`, because this machine has no C compiler; the machine was also cloning two large repositories and running a Tenant session at the time): 111 packages, of which 97 pass, 13 have no tests and 1 fails (`cmd/tenant`, 953 s). Counting top-level tests: **4,526 pass, 103 skip, 2 fail**. Counting subtests as well: 8,424 pass, 106 skip, 3 fail. The 2026-12-01 run counted the same way (4,389 / 89 / 2) but was started from PowerShell.
  - `TestChildInstallSystemWindows` fails every time on this machine, also when run alone: "install --system: the folder for the child's files is not safe to use: open ...\ProgramData\tenant: Access is denied" (`cmd/tenant/child_windows_test.go:184`). The check it trips is the ProgramData sealing added by `e4f00d2`, the security fix that was pushed with no pull request. CI's Windows job passes, and its runner is an administrator. So the test depends on the rights of the account that starts it.
  - `TestFleetUpdateRealProcesses/an_update_comes_back_on_the_new_version` failed in the full run and passed when re-run alone. The fleet machine could not rename `tenant.exe` to `tenant.prev.exe` ("being used by another process") and rolled back to the old version, as designed. It is a timing fault in the fleet update path on a loaded Windows machine, the same kind as the rename race fixed in the last period.
  - The two tests of TEN-605 (`TestBashCompletionParses`, `TestLoggingEndToEnd`) both passed; this run was started from Git Bash, where they always did. `TestFleetEndToEnd` and `TestChildAsRealProcesses` passed.
- **CI on `06786d0`** (`gh run list --branch main`): CI, Security and Documentation facts all **success** (runs 48087693656, 48087693451, 48087693411). CI runs build, vet and tests on `ubuntu-latest`, `windows-latest` and `macos-latest`; `-race` on Linux only with a 60-minute limit, plain tests elsewhere with 20 minutes (`.github/workflows/ci.yml:47-56`). Required checks on `main`: docfacts, Security checks and the three OS jobs; `enforce_admins: false`, no required reviews, `strict: false` (`gh api .../branches/main/protection`).
- **`main` CI in the period**: 13 CI runs on `main` after the base; **2 failed**, both on fleet timing defects that were real and later fixed:
  - `d0af3fd` (merge of #111, 2026-12-05; this commit is the tag **`v0.4.1-alpha.2`**): Windows, `TestChildAsRealProcesses`. Cause: a fleet machine refused calls when `child.json` was busy for an instant; fixed in #112 (`edcdfe7`, `CHANGELOG.md:198-204`). So one tagged pre-release was cut from a red commit (its release run was green).
  - `1d26786` (merge of #116, 2026-12-07): macOS, `TestLinkStateChangesWhileTheHelloIsOut/revoked_and_its_record_removed`. Cause: a fleet record deleted between two reads; fixed in `00d2c93` (`CHANGELOG.md:38-47`).
  - Security and Documentation facts: green on every push. Packaging ran twice, green. Release runs: six, all green.
- **Process** (TEN-587): 11 PRs, 0 reviews; 5 commits straight to `main` on 2026-12-08, including the ProgramData security fix and the commit after the newest tag; first-CI failures on PRs (#110, #112, #116) fixed before merge.
- **Field-found defects** (`git diff a8d96a09 HEAD -- CHANGELOG.md`: 35 new top-level entries). Defects found on real machines or by live runs, not by unit tests: Windows service start failing silently (fresh Server 2025); alerts off-screen on Chromium 143 (Server 2025's Edge); `os_python` and Store-app MCP servers failing on Windows, and the first relay's Job Object hole (Windows 11 e2e session); container jobs misreported as "lost contact", container clock in UTC, lost quotes in `sandbox run` (e2e session); detached programs killed when a command ended on Windows (PR #114's live testing); typed text dropped by Notepad and terminals receiving keys meant elsewhere (computer-use trials); the ProgramData folder hole (standard-user check, lab); `harden-windows.ps1 -OpenPorts` misparsed (lab master); the native Linux Docker uid problem (Ubuntu 26.04, PR #118). Found by tests or review: the TEN-599 secret path, the two fleet revoke races, the vLLM `/tokenize` slowdown (found in a 200-step trial), a misleading quality score. **Worst** in the period: the ProgramData hole (a local account could steer a SYSTEM service) and the absence of any working Linux container sandbox; neither affected a full release's defaults, since the fleet child path and the container are opt-in, but the fleet child path is in `v0.3.0`, which still has the ProgramData hole (`CHANGELOG.md:16-18` says a child "an earlier version installed" is closed at its next start after an update).
- **Release churn**: 6 tags in 7 days (`v0.4.0-beta.3` 2026-12-02; `v0.4.1-alpha.1`, `.2`, `.3` all 2026-12-05; `v0.4.1-alpha.4` 2026-12-07; `v0.4.2-alpha.1` 2026-12-08). The stage went from beta back to alpha on a new PATCH number. A new versioning skill (`b309de1`) sets a rule: new work takes the next PATCH, the stage comes from real-machine use, and when to tag is the owner's call. No full release since `v0.3.0`.
- **Deferred work in code**: 2 TODO/FIXME grep hits in non-test Go (was 1; not checked whether both are own code); 69 `ponytail:` comments.
- **Docs-code mismatches**: see TEN-606 row. Plus Jira: TEN-575 and TEN-583 "To Do" though their code merged.
- **Real-world proof, separate from tests** (only what the repo, PR bodies and commit messages record; no `docs/qa/` or `Tracking/` record was added in the period: `docs/qa/` still holds only `TEN-31-qa-report.md`):
  - **Windows 11**: four computer-use trials with a real model (PR #110, `CHANGELOG.md:264-279`); an end-to-end session with a real model through `tenant os` and `tenant serve` in the container sandbox and on the host (PR #116); live container job tests on Docker Desktop (PR #114).
  - **Windows Server 2025**: a fresh install found the service, test and alerts defects (`CHANGELOG.md:49-83`; commit `52194ca`: "A full run on a new Server 2025 install ... failed in three tests for reasons of the machine"); a lab Server 2025 master and Server 2025 Core child for the hardening scripts and the ProgramData fix (`2b09a22`, `e4f00d2`, `06786d0`).
  - **Ubuntu**: lab Ubuntu 24.04 child for the hardening scripts (`2b09a22`); Ubuntu 26.04.1 Desktop and Server with Docker Engine and rootless Docker for the container fix (PR #118, open).
  - **macOS**: computer use and `/computer` by hand (PR #112; macOS two-app trial in the changelog). The macOS host job exit path has not run on a Mac (PR #114). macOS process protection has not run on a Mac (`SECURITY.md:441`).
  - **Not recorded**: how long any of these ran; any fleet round across machines as an acceptance record; any user other than the owner.
  - "Has tests": nearly everything new. "Has been used on a real machine": computer use on Windows (and partly macOS), `os_python` and container jobs on Windows 11, the service fixes on Server 2025, the container fix on Ubuntu (unmerged). "Not shown": fleet computer use, the root-child screen path, the macOS job path.

Evidence: ran `git`, `gh run list`, `gh run view --log-failed`, `gh api`; read docfacts. No local build or test by me.

## 13. Docs and community readiness

- **Docs site** (https://findtime.net/tenant/docs/, fetched 2026-12-08): the version menu now has three kinds of copy (`versions.js`): **Latest** = the newest release (`v0.3.0`), **Pre-release** = `main` (`/tenant/docs/pre-release/`, answers 200, with a banner), and frozen `v0.3.0` and `v0.2.0` (`window.TENANT_DOCS_VERSIONS = ["v0.3.0","v0.2.0"]`, unchanged). Counting linked pages from each index: Latest 56, Pre-release 57 (adds `setup/hardening`). Pre-release pages describe the new features (its built-in tools page names all eight `desktop_*` tools and `os_python`; its sandbox page describes the heartbeat supervisor); Latest does not, which matches `v0.3.0`. Per PR #115, Latest used to document `main`; it now documents the release users install.
- **In the repo**: README, QUICKSTART, ARCHITECTURE (1,770 lines, CI-checked facts), SECURITY (508 lines, now with a section on the screen), runbooks (fleet 1,155 lines, serve, dashboard), one ADR, 133 Markdown files. A `CLAUDE.md` rule that every user-visible change ships with its docs change in the site repo.
- **Community**: public since 2026-11-24; 0 stars, 0 forks, 0 watchers, **0 issues ever**, 0 discussions (`gh api graphql`: `discussions.totalCount` 0), 0 outside PRs. Community health 57%: no CONTRIBUTING, code of conduct, issue or PR templates (`gh api .../community/profile`). Contributors API lists three logins (two with about 700 commits each, one with 7); I did not establish whether any is not the owner. All tickets for community work are To Do (TEN-576, TEN-585, TEN-586, TEN-448).
- **Mismatches**: `README.md:140` "Eight categories" (nine on `main`); `README.md:144` names only Seatbelt; GitHub description "MCP framework in GO "; 22 code files cite the missing `gap6-fleet-plan.md`, 2 the missing `exec-depth-plan.md`; two "planned" container messages.

Evidence: `curl` of `versions.js`, both indexes and two pages each; `gh api`.

## 14. Self-improvement and learning loop

**What exists today** (no change for the fourth review: `internal/improve`, `internal/skillpkg`, `internal/memory/skills`, `baselines/` byte-identical since 2026-12-01, and since 2026-10-02 per the earlier dossiers)
- **On by default** under TUI and `serve` (`--self-improve` true): distillation of episodes into semantic facts every 10 minutes (also per fleet machine), profile re-synthesis every 15 minutes (an LLM call), fact consolidation (an LLM call per cluster), heuristic skill induction from repeated tool-call sequences, whose proposals need acceptance (`commands.go:1766-1772, 2849-2903`). Suspended while the model is degraded to echo.
- **Agent-written skills** via `skill_save` start untrusted.
- **Off by default**: SoulNudge (fails closed without `baselines/fitness.json`, which is not shipped: `baselines/` holds `full.json`, `smoke.json`, `logbook-darwin.json`), reflection/SME synthesis, nightly eval (`--eval-every 0`), the Judge.
- **Eval harness**: 78 YAML tasks (fitness 53, ui 13, smoke 5, adversarial 5, route 1, vision 1); Quality model grading.

**New since 2026-12-01**: only reporting. A quality run with too many ungraded tasks shows "Not scored" with an alert (`CHANGELOG.md:418-424`; `internal/eval/events.go` +5). No change to what the loop learns or how.

**Still weak / missing**: no outcome-based skill scoring (TEN-592); no fitness baseline (TEN-452); no loop that changes skills by itself with undo. No evidence in the repo that the on-by-default jobs improve outcomes. The background jobs cost model calls every 10 and 15 minutes by default, and their cost is not recorded (TEN-604).

Evidence: `git diff --stat a8d96a09 HEAD -- internal/improve internal/skillpkg internal/memory/skills internal/eval baselines` → one file, 5 lines; `ls baselines`; `find internal/eval/tasks -name '*.yaml'`.

---

## Stars and users

`gh api repos/Dog279/TENANT` (2026-12-08): 0 stars, 0 forks, 0 subscribers, `open_issues_count` 1 (that is PR #118; 0 issues ever filed), 0 discussions. Traffic for the last 14 days: 441 views from 11 unique visitors; 1,796 clones from 303 unique cloners (most likely CI runners and the owner's machines; I cannot tell). Release downloads are in single digits per asset, the highest being 8 for `v0.4.2-alpha.1` linux x86_64. The repo shows one person's work and a lab of the owner's machines. Nobody outside has used it that the evidence shows.

## Honest summary

**Strongest 3**
1. **Safety design around execution, now extended to the screen**: approvals on by default on every surface; computer use behind both a switch and its own asking category, refused from relays and cron, with cards that name the target window; a hardened, fuzzed read-only classifier; process memory protection on by default; a fleet whose machines keep their own ceilings and audit logs over pinned post-quantum TLS. (Computer use is alpha only.)
2. **Operations and honesty of record**: log book, doctor, backups, hash-chained Security log, a self-restarting Update page, a release smoke job green on all six releases, and a changelog and PR bodies that say plainly what was not tested ("The macOS path has never run").
3. **Real gaps closed in one week, with live evidence**: desktop computer use (macOS and Windows), a persistent Python runner, and background jobs that end with Tenant and run inside the container sandbox, each tried on real Windows machines with a real model and live Docker. All pre-release, mostly alpha.

**Weakest 3**
1. **Nothing reached users**: Latest is still `v0.3.0`; every gain this period is in alphas or one beta; six tags in seven days; no full release.
2. **Reach and ecosystem**: still Discord and iMessage only, no skills hub, skill scripts do not run, no webhook trigger, no model presets added, no users, issues or outside contributors.
3. **Default isolation and process**: commands still run on the host on every interactive surface; cron unconfined on Linux and Windows; the container sandbox did not work on native Linux Docker in any release; no team spend limit; zero reviews on 11 PRs plus five direct pushes, one of them a security fix that was tagged.

## Unique strengths (candidates)

Judged against the 2026-12-01 OpenClaw and Hermes dossiers in this repo; the judges decide. Marked default, option, or pre-release only.

1. **Approvals on by default on every surface, with information-flow tracking.** Both rival dossiers report host execution with no prompt (OpenClaw) or model-judged approval (Hermes) by default. (Default; in `v0.3.0`.)
2. **Multi-machine control with a ceiling on each machine the master cannot lift, a hash-chained audit log written on each machine before each call, encrypted per-machine memory, and verified rollouts with rollback.** (Default once a fleet is set up; in `v0.3.0`; remove-and-wipe pre-release only.) Two cautions re-checked: **per-machine approvals are not unique** (OpenClaw has exec approvals per node, per Judge A on 2026-12-01); **fleet's real-machine proof is still thin**: this period adds commit messages about a lab with a Server 2025 master and Ubuntu 24.04 and Server 2025 Core children, but still no acceptance record (TEN-598 To Do).
3. **Computer use gated per action with a category that asks by default, refused from relays and scheduled jobs, with the target program named on each card and keys refused into terminals and code editors.** OpenClaw's dossier lists a `computer` tool and Hermes's lists cua computer use and Bot Screen takeover; Hermes's own open issue #156670 asks for approval on foreground actions. Neither rival dossier describes a default per-action approval. Tenant lacks takeover, which Hermes has. (Option, off by default; **pre-release only, alpha**.)
4. **Background jobs in the container sandbox that cannot outlive Tenant**, enforced by a supervisor with an unforgeable heartbeat chain. Hermes has six terminal backends and OpenClaw has durable background exec, but neither dossier describes a dead-man heartbeat. (Option: needs a container profile; **pre-release only**; broken on native Linux Docker until PR #118 merges.)
5. **Post-quantum (CNSA 2.0) pinned transport between machines.** No rival dossier mentions ML-KEM or ML-DSA. (In `v0.3.0`.)
6. **Process memory protection against same-user programs, on by default.** No rival dossier mentions it. (In `v0.2.0` onward; macOS part unrun.)
7. **Hash-chained Security log plus `tenant security audit`.** (Default; unchanged.)
8. **Built-in release-signature check with nothing installed.** Still pre-release only (TEN-600); does not count under a strict reading.

## What I could not verify

- The local test run (organiser's placeholder in section 12), and any `-race` run locally.
- Any of the real-machine runs themselves: I read what PR bodies, commit messages and the changelog say about Windows 11, Server 2025, Ubuntu 24.04/26.04 and macOS runs; I ran nothing.
- Fleet computer use, the root child's path into the user's screen session, and the macOS host job exit path on a real Mac (all stated as not run).
- Whether PR #118's fix is correct; it is open and unreviewed.
- The fixed per-call token cost (not measured anywhere).
- Who the 303 unique cloners and the three contributor logins are.
- Whether the two TODO/FIXME hits are in own code.
- Whether the docs site's Pre-release copy matches `06786d0` exactly (I checked only that it names the new tools).
- Whether OpenRouter or Gemini work through the generic OpenAI-compatible preset.
- Jira's "In Progress"/"To Do" fields beyond the single search on 2026-12-08; TEN-575 and TEN-583 disagree with the code.
