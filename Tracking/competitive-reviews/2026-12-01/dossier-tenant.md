# Tenant: capability dossier (audit of `main`, 2026-12-01)

Checked out: the review worktree at `main` = `a8d96a09` (`git rev-parse HEAD`: `a8d96a09ee17bde776f8ce0d08410af5bc488992`, 2026-12-01 16:14 PST), which is also the tag `v0.4.0-beta.2`. Every file:line below is from that tree. Remote: `github.com/Dog279/TENANT`, now **public** (`gh repo view`: `visibility: PUBLIC`, MIT, 0 stars, 0 forks, 0 watchers besides the owner, issues and discussions enabled, 0 issues ever filed). The repo went public on 2026-11-24, between `v0.2.0-rc.6` (release smoke job skipped as private, run 45477704366) and `v0.2.0-rc.7` (smoke ran, run 45506867144).

**Releases** (`gh release list`): GitHub's "Latest" is **`v0.3.0`** (published 2026-12-01 08:05 UTC, from `943863e0`). Also full release `v0.2.0` (2026-11-25). Pre-releases since the last review: `v0.2.0-rc.3..7`, `v0.3.0-rc.1..5`, `v0.4.0-alpha.1..4`, `v0.4.0-beta.1`, `v0.4.0-beta.2`. That is 20 tags in 18 days. `main` is 8 commits ahead of `v0.3.0` (PRs #104 to #106: a runbook fix, fleet remove-and-wipe, the project-key signature check), and those are only in the betas.

**Since the previous base `8b9bbf7` (`v0.2.0-rc.2`)**: 490 commits (412 non-merge: 126 docs, 93 feat, 93 fix, 89 test, 11 other), **36 merged PRs (#71 to #106)**. The other 42 merge commits are branch syncs, not PRs, so "78 merged PRs" in the brief is a miscount. 570 files changed, +117,748 / -1,477 (`git diff --shortstat 8b9bbf7 HEAD`). All 36 PRs were opened and merged by the owner with no review recorded (`gh pr list --state merged --json reviews`: 0 of 36 with a review).

**Branch state**: no open PRs (`gh pr list --state open` is empty). `git branch -r --no-merged origin/main` lists two: `origin/internal/911` (last commit 2026-10-27, a docs regeneration) and `r340/feat/onepassword-plugin` (a local remote, 2026-10-30, superseded by PR #79). Neither counts here.

**Tests**: the local `go test` result is in section 12. The organiser ran it; the researcher built and ran nothing.

---

## Defaults: what happens out of the box

| Area | Default | Evidence |
|---|---|---|
| Shell exec (`os_exec`) | The OS plugin is registered but enabled only with `--os` or `/enable os`. When a surface has an approval broker, `AllowExec` is forced false and every command goes to the broker | `cmd/tenant/plugin_os.go:103-120`; `cmd/tenant/plugindesc.go:200-205` |
| Where commands run (interactive: TUI, dashboard, serve chat, Discord, iMessage) | **Host**, no confinement, behind approvals | `cmd/tenant/execprofiles.go:364-374`; `internal/sandbox/host.go:15, 35-39` |
| Where commands run (cron) | macOS: Seatbelt in **dry run** (a refusal is logged and the command re-runs on the host). Linux and Windows: **host**. Cron shell jobs get "no network" in the policy, which the host backend cannot enforce | `execprofiles.go:14-18, 42-44, 355-356, 383-385, 431-450` |
| Cron jobs that can execute | **Off**: shell jobs and exec-enabled prompt jobs run only when `cron.allow_exec` is true | `internal/config/config.go:709-711` |
| Container sandbox | Opt-in only, through `exec_profiles` in the settings file; no agent tool can change a profile | `execprofiles.go:14-23` |
| Approvals, local surfaces | Every category (exec, write, destructive, web, send, egress, mcp, sandbox) **ask** | `internal/approval/broker.go:123-125`; `categories.go:16-37` |
| Approvals, Discord | Every category **ask**, and the relay's exec mode is **off**, which refuses exec, write, destructive, sandbox and send before any rule or mode is read | `broker.go:172-174, 360-368`; `config.go:536-541`; `cmd/tenant/discordtools.go:33, 39-45` |
| Approvals, iMessage | Every category **deny** | `broker.go:148-150` |
| Read-only shell commands | Skip the prompt on local surfaces when the classifier judges every segment read-only; tightened in this period (see section 9). Never skipped on fleet machines | `broker.go:450`; `internal/plugins/osys/classify.go`; `internal/approval/fleet.go:13-16` |
| Dashboard | On, `127.0.0.1:9770`, sign-in key | `cmd/tenant/commands.go:3243`; `config.go:483-485` |
| Dashboard LAN listener | **Off**. When on: `0.0.0.0:9771`, HTTPS, private and link-local addresses only unless allowed | `config.go:494-501`; `cmd/tenant/dashboardlan.go:44`; `CHANGELOG.md:416-437` |
| Fleet port | **Off** until `tenant fleet init`; then `0.0.0.0:9777`, mutual pinned TLS | `cmd/tenant/fleethub.go:43`; `config.go:567-570` |
| Fleet enrollment | A valid one-time code **confirms the machine on its own** (was: six digits typed at the master). Digits are opt-in (`fleet digits on`). Remote confirm from another browser **off** | `config.go:571-583`; `CHANGELOG.md:261-271, 374-387` |
| Peer listener | Off until started; `tenant peer serve` defaults to `127.0.0.1:9100`, the TUI's `/peer serve` to `0.0.0.0:9100` (TLS) | `cmd/tenant/peerctl.go:110-122`; `commands.go:3093`; `internal/tui/cmd_peers.go:643` |
| MCP SSE gateway | Off unless chosen; `127.0.0.1:8765`, bearer token required | `cmd/tenant/setupctl.go:171`; `cmd/tenant/ssegateway.go` |
| Team-run limits | **Off**: no default token, cost, time, tool-call or helpers-per-run limit. Machine guards on: 4 sub-agents at once, 4 browsers, 1,000 bus messages | `internal/orchestra/budget.go:86-94` |
| Background LLM jobs (TUI and `serve`, `--self-improve` defaults true) | **On**: distillation every 10 min, profile re-synthesis every 15 min (an LLM call per run), fact consolidation every 6 h (an LLM call per cluster), skill induction (heuristic). **Off**: SoulNudge, reflection/SME synthesis, nightly eval, the Judge. An embedder check every 5 min | `commands.go:1766-1772, 2825-2900, 2927-2958`; `internal/improve/scheduler.go:16`; `cmd/tenant/serve.go:73`; `CHANGELOG.md:242-247` |
| A fleet child, from the master's own terminal or dashboard | Reads (`fleet_read`, `fleet_list_dir`, `fleet_list`, `fleet_tools`) run with no prompt. Exec, write, edit, copy ask, because a new machine copies the master's approval modes **exactly** (default: ask). Every shell command asks until "always" saves a rule for that one machine. At most 10 prompts at once per machine, then one per 6 s | `cmd/tenant/fleettools.go:107-119, 501-507`; `internal/approval/fleetlayers.go:11-18, 591-601`; `fleet.go:13-16, 366-397`; `CHANGELOG.md:276-284` |
| A fleet child, from Discord, iMessage or cron | **Refused**, reads included, until that relay's or job's fleet switch is opened; cron then has nobody to ask, so "ask" becomes deny | `config.go:558-562, 619-621`; `fleet.go:398-453` |
| A fleet child itself | Installs as root or SYSTEM from boot; ceiling `full`; sandbox `host`; updates only a release it verifies itself | `cmd/tenant/childctl.go:93-97`; `CHANGELOG.md:160-183` |
| Process protection | **On** for every command, no switch | `cmd/tenant/main.go:31-35`; `CHANGELOG.md:453-551` |

---

## What changed since 2026-11-13

| # | Capability | Change | Evidence | Earlier gap or weakness |
|---|---|---|---|---|
| 1 | Channels and surfaces | No new channel. Dashboard restyled (Web Awesome 3.15.0, vendored, light/dark, alerts bell, two-column pages, week-grid cron editor), an Update page, a Fleet area, an optional LAN listener | `internal/dashboard/templates/wa.css`, `wa-LICENSE.md`; `CHANGELOG.md:84-117, 308-335, 416-437`; `git grep` for telegram/slack/whatsapp/signal-cli/whisper in non-test Go finds nothing relevant | Channels: **unchanged** (Discord and iMessage only) |
| 2 | Tool execution | Read-only classifier rewritten after it was found bypassable (+1,127 lines in `classify.go`, 1,126 lines of tests, a fuzz target). PowerShell wrapper unwrapping. No PTY, no code runner | `git diff --stat 8b9bbf7 HEAD -- internal/plugins/osys`; `CHANGELOG.md:285-290, 774-836`; `go.mod` has no pty module | PTY, code runner, sandboxed background jobs: **unchanged** |
| 3 | Browser and computer use | Only process-protection plumbing for Chrome on Windows (15 lines) | `git diff 8b9bbf7 HEAD -- internal/plugins/web` | No coordinate clicks, no desktop control: **unchanged** |
| 4 | Memory | Core memory: 59 lines. New: each fleet machine's memory, kept encrypted on both ends | `git diff --stat 8b9bbf7 HEAD -- internal/memory` (4 files, +59/-14); `internal/fleet/memory.go`; `CHANGELOG.md:688-734` | Brute-force vector scan, separate embedder: **unchanged**. Embedder start-up hang **fixed** |
| 5 | Extensibility | New first-party 1Password plugin (service account, Connect, desktop-app sign-in). Skills, MCP client, MCP server: **no diff** | `internal/plugins/onepassword/` (1,975 non-test lines); `git diff --stat 8b9bbf7 HEAD -- internal/skillpkg internal/memory/skills internal/improve internal/plugins/mcpremote internal/mcpserver` is empty | Skills ecosystem: **unchanged** |
| 6 | Autonomy and scheduling | Cron fixes (journal writes, egress for reports, helpers in exec jobs). Cron can reach chosen fleet machines. Self-restart after update | `internal/cron` +130 lines; `CHANGELOG.md:291-307`; `fleet.go:440-453` | Event triggers, heartbeat: **unchanged** |
| 7 | Multi-agent and delegation | **Fleet**: one Tenant drives other machines through 11 `fleet_*` tools, with per-machine approvals, groups, bulk changes, rollouts and remove-and-wipe (the last in betas only) | `internal/fleet/` (10,374 non-test, 16,072 test lines), `internal/fleet/shadow/`, `cmd/tenant/fleettools.go:107-119`; `docs/fleet-runbook.md` (1,106 lines) | Per-sub-agent workspaces: **unchanged**. Team-run spend limit: **unchanged** (off) |
| 8 | Model flexibility | **No change** (`internal/config/providers.go` and backends untouched; one 3-line edit in `internal/model/llm.go`). The Judge was already on main last time and has no diff | `git diff --stat 8b9bbf7 HEAD -- internal/model internal/route internal/config/providers.go cmd/tenant/judgeloop.go` | No new presets: **unchanged** |
| 9 | Security | Read-only bypass fixed; process protection; CNSA 2.0 transport for fleet and peers; release signing with a built-in project key (beta.2 only); fleet enrollment by code alone (a looser default) | Section 9 | Host by default, cron unconfined, no spotlighting, no peer rate limit: **unchanged** |
| 10 | Observability and operations | Fleet log (50 events), `embedder-silent` alert, doctor rows for process protection and fleet machines, Update page with stages and self-restart, live fleet update status with codes | `CHANGELOG.md:84-131, 236-247, 397-415`; `docs/EVENTS.md` +1,446 lines | Release smoke job: **now runs and is green** |
| 11 | Install and cross-platform | Repo public; Latest `v0.3.0` carries both install scripts; scripts pin their own release; fleet child as a system service | `curl -sI -L .../latest/download/install.sh` → 200 via `v0.3.0`; `CHANGELOG.md:389-395` | Install one-liner: **fixed**. Homebrew, Docker, packages: **unchanged** |
| 12 | Engineering quality | Go 1.27.4; production Go 179.8K → 220.1K, tests 129.6K → 194.4K lines; fuzz targets 3 → 52; `main` CI red on 4 of 36 runs, all flaky tests | `docs/ARCHITECTURE.md:27-38`; `go.mod:3-5`; `gh run list --branch main` | Large files: **unchanged** (`tui.go` 3,727 lines) |
| 13 | Docs and community | Repo public; docs site 56 pages with frozen copies for v0.2.0 and v0.3.0; 1,106-line fleet runbook | `https://findtime.net/tenant/docs/versions.js` → `["v0.3.0","v0.2.0"]` | Public repo: **fixed**. Community: **unchanged** (no contributing guide, templates, or outside users) |
| 14 | Self-improvement | **No change**: `internal/improve`, `internal/skillpkg`, `internal/memory/skills`, `internal/eval`, `baselines/` all byte-identical | `git diff --stat 8b9bbf7 HEAD -- internal/improve internal/skillpkg internal/memory/skills internal/eval baselines` (empty) | Learning loop: **unchanged** for a third review in a row |

---

## Follow-ups from 2026-11-13

**"Found along the way"**

| Item | Status | Evidence |
|---|---|---|
| Public install page does not work for outsiders | **Fixed.** `releases/latest/download/install.sh` and `install.ps1` answer 302 → `v0.3.0` → 200 (7,192 and 5,670 bytes) with no credentials. The page now says the line installs the latest full release, explains prerelease scripts, and lists signatures correctly (sigstore bundle on every release, `checksums.txt.sig` only after 0.4.0-beta.1). "Open source under the MIT license" is now true | `curl -sI -L` on both URLs (2026-12-01); `curl -sL https://findtime.net/tenant/docs/setup/install.html` |
| Cron not confined by default | **Unchanged.** Host on Linux and Windows, Seatbelt dry run on macOS. Mitigation the last report did not mention: exec-capable cron jobs do not run at all until `cron.allow_exec` is set | `execprofiles.go:364-374, 431-450`; `config.go:709-711` |
| Team runs have no default spend limit | **Unchanged** | `internal/orchestra/budget.go:86-94` |
| Release smoke job has never run | **Fixed.** Ran on every release from `v0.2.0-rc.7` to `v0.4.0-beta.2`, green on Ubuntu, Windows and macOS. It installs through the release's own script, checks the version, installs and removes the service (those steps are `continue-on-error`, but passed on v0.3.0), and reinstalls through `tenant update` with cosign | `gh run list --workflow release.yml`; `gh run view 46603139043` (v0.3.0, all steps success); `.github/workflows/release.yml:105-197` |
| Fixed token cost unrecorded | **Unchanged: not measured.** No figure in the repo, and no command prints the prompt size. The only local `usage.db` on this PC holds 6 echo-backend rows from 2026-09-24. Method for next time: count the system prompt plus surfaced tool schemas of a first turn against `POST /tokenize` on the vLLM server, or read `tokens_in` of a session's first call from `usage.db` on a machine that uses a real model | `git grep` for token/prompt-size wording in `*.md`; `sqlite3 -readonly usage.db` |

**"Where Tenant trails"**

| Gap | Status | Evidence |
|---|---|---|
| Running commands (PTY, code runner, sandboxed background) | **Unchanged.** Classifier hardened | `go.mod`; `CHANGELOG.md:774-836` |
| Vision (coordinate clicks, desktop control) | **Unchanged** | `internal/plugins/web` diff is 15 lines of process protection |
| Channels | **Unchanged** | grep above |
| Install and upgrade | **Mostly fixed.** Public, Latest carries scripts, smoke green on three OSes, Update page and self-restart. Still no Homebrew, Docker image, notarisation, .deb/.rpm, winget, scoop | `.goreleaser.yaml` has no `brews`, `dockers`, `nfpms`, `scoops` |
| Skills ecosystem and learning loop | **Unchanged** (byte-identical code) | empty diff |
| Autonomy and delegation | **Partly.** Fleet adds delegation to other machines. No event triggers, heartbeat or per-sub-agent workspaces | `git grep webhook|fsnotify` in `cmd/tenant` and `internal/cron`: only peer and Discord heartbeats |
| Public repo, community, docs | **Partly.** Public and documented; community health 57% (`gh api .../community/profile`: no contributing guide, code of conduct, issue or PR templates) | `gh api` |
| Docker sandbox | **Unchanged.** `docs/plans/docker-sandbox-hardening.md` has no diff; no new live run; Linux and macOS (wave 3) not started | `git diff --stat 8b9bbf7 HEAD -- docs/plans` |

---

## 1. Messaging channels and surfaces

- **TUI** (`internal/tui/tui.go`, 3,727 lines): unchanged in kind. New `/fleet`, `/dashboard serve lan`, `/tools` in columns (`CHANGELOG.md:438-441`).
- **CLI**: new `fleet`, `child`, `onepassword`, `update --stage`; `README.md:222-226`.
- **Dashboard**: restyled with vendored Web Awesome CSS (no external loads: no `cdn`/`unpkg`/Google Fonts URL in `internal/dashboard/templates`); 34 templates, 2,887 lines. New pages: Fleet (list, machine, group, set-up), Update. Every page's explanatory notes were removed at the owner's request (`CHANGELOG.md:112-122`). A second listener can serve the local network over HTTPS, off by default, tried only on macOS loopback (`CHANGELOG.md:436-437`).
- **Discord and iMessage**: unchanged apart from the fleet switches (off).
- **MCP server, JSON API**: unchanged (`internal/mcpserver` no diff). `GET /api/fleet` added.
- **Not present**: Telegram, Slack, WhatsApp, Signal, Matrix, email channel, SMS, voice, mobile app.

Still weak: channel reach is two chat channels plus local UIs, the same as at the last two reviews.

Evidence: read code and changelog; ran `git grep` and `git diff --stat`.

## 2. Tool execution

- Same tools as before plus nothing new on the host side. `os_process` and paged reads unchanged.
- **Read-only classifier, rewritten (PR #76, in `v0.2.0` onward).** The old check could be fooled into running arbitrary commands with no prompt: `echo hi  [DANGER: x]; <any command>` passed as `echo hi`; `env <cmd>`, `$(…)` in place of a command, PowerShell method calls, `git log --output=FILE`, `sort -o`, UNC paths that leak Windows credentials, and more (`CHANGELOG.md:774-836`). The new check reads a line as sh and as PowerShell at once and asks when unsure. Some harmless forms now ask (`find . -name *.go` unquoted, `cat $HOME/x`). Fuzzed (`internal/plugins/osys/testdata/fuzz/FuzzReadOnly/`).
- `tenant service`/`tenant update` are now caught anywhere in a line and behind `sudo`, `sh -c`, `iex` and others (`CHANGELOG.md:837-846`).
- PowerShell: a `powershell -Command "..."` wrapper is removed so `$vars` survive (`CHANGELOG.md:285-290`).
- On a fleet child, the same tools run as root or SYSTEM with the child's sandbox (default host) (`cmd/tenant/childmux.go:140-150`).
- **Still missing**: PTY, a code runner, background jobs inside a sandbox.

Earlier weaknesses: all three still hold. The classifier is still a UX layer, not the boundary (`internal/sandbox/sandbox.go:3-5`).

Evidence: read code and changelog; `git diff --stat`.

## 3. Browser and computer use

No change. chromedp headless Chrome, text and CSS locators, screenshots the model can see. New: on Windows Chrome is started outside Tenant's process protection (`internal/plugins/web/web.go`). On a Linux fleet child running as root, the browser does not start unless `browser_no_sandbox` is set inside a container (`CHANGELOG.md:181-183`). No coordinate clicking, no desktop control.

Evidence: read the 15-line diff.

## 4. Memory and personalisation

- Core tiers, hybrid FTS5 plus brute-force vector scan, compaction: no material change (`internal/memory` +59/-14).
- **Fleet memory (new, in `v0.2.0`)**: each machine's turns form its own memory in the master's RAM; on disk only as encrypted snapshots, sent to the machine every 5 minutes; the machine cannot read them; a recovery identity shown once at `fleet init` (`CHANGELOG.md:688-734`; `internal/fleet/memory.go`, `internal/fleet/shadow/`). Forget reaches every machine. Machine output comes back framed as untrusted.
- Embedder robustness: start-up no longer hangs on a stuck embedder; "embeddings OK" means a real embedding came back; an `embedder-silent` alert (`CHANGELOG.md:229-247`).
- Still open: embeddings need a separate endpoint; FTS-only without one.

Evidence: read changelog and package list; `git diff --stat`. Fleet memory encryption read only at the doc-comment level.

## 5. Extensibility: skills, plugins, MCP

- 15 first-party plugin packages (`docs/ARCHITECTURE.md:35`). New: **1Password** (`op_vaults`, `op_items`, `op_item`, `op_read` gated as egress, `op_create`/`op_edit` gated as write, `op_delete` destructive; `internal/plugins/onepassword/dispatch.go:16-27, 92-104`). Off until configured.
- MCP client and server, Agent Skills, lazy tool loading: **no diff**.
- No skills hub, registry or catalogue. Bundled skill scripts are still listed, not run (`internal/skillpkg/skillpkg.go:19-20`).
- No third-party plugin API by design (`docs/adr/0001-appliance-not-framework.md`). The GitHub description still says "MCP framework in GO", which contradicts the README's "appliance, not a library".

Evidence: read code; empty diffs.

## 6. Autonomy and scheduling

- Cron engine unchanged in kind. Fixes: an exec job may write its journal and the wiki; its reports may quote what it read (each flow a Security record); exec jobs keep the helper tools (`CHANGELOG.md:291-307`).
- A cron job can be given a list of fleet machines; with nobody to ask, ask is deny (`internal/approval/fleet.go:440-453`).
- `serve` now restarts itself after an update with a keeper process (`CHANGELOG.md:125-131`).
- No webhook, file-watch or heartbeat trigger. `/goal` unchanged.

Evidence: read code and changelog.

## 7. Multi-agent and delegation

- In-process sub-agents: unchanged (`cmd/tenant/team.go` +10 lines). Limits still off by default (`budget.go:86-94`). No per-sub-agent workspace.
- **Fleet (new; core in `v0.2.0`, CNSA and Update page in `v0.3.0`, remove-and-wipe in betas only):**
  - A master's agent works on enrolled machines through `fleet_list`, `fleet_exec`, `fleet_process`, `fleet_read`, `fleet_list_dir`, `fleet_write`, `fleet_edit`, `fleet_copy`, `fleet_tools`, `fleet_call`, `fleet_note` (`cmd/tenant/fleettools.go:107-119`; `CHANGELOG.md:630-670`). A child has no model; it serves its tools over one outbound link.
  - Enrollment: one pasted line installs Tenant and joins (`CHANGELOG.md:602-616`); the code alone now confirms (`CHANGELOG.md:261-271`).
  - Approvals stay on the master, per machine, with groups and fleet defaults laid only at named moments (`internal/approval/fleetlayers.go:1-21`). A turn that read from one machine asks before acting on another (`CHANGELOG.md:663-665`).
  - The child holds a ceiling the master cannot lift (`full`, `no-exec`, `read-only`, tool list) and writes a hash-chained audit record before each call (`internal/fleet/child.go:50-80`; `CHANGELOG.md:658-662`).
  - Updates over the link: the machine verifies the release itself, tries it, rolls back; calls are held during the update; rollouts 1 to 8 at a time survive a master restart (`CHANGELOG.md:184-228, 671-687, 735-746`).
  - Rehome and recover after losing the master (`CHANGELOG.md:747-764`).
- Peering (machines with different owners): unchanged apart from the transport. Per-peer rate limiting still absent (`internal/peering/pair.go:72-98`, pairing only).
- Comparison note: OpenClaw already has `node_exec` on paired devices and device-folder sessions (2026-11-13 OpenClaw dossier, lines 74 and 142), so "drive another machine" is not unique; the approval, audit and memory model around it may be (see the end).

Evidence: read code and changelog. Real-machine use: see section 12.

## 8. Model flexibility

No change since 2026-11-13: same backends (`vllm`, `anthropic`, `claudecode`, `echo`), same presets (`internal/config/providers.go:34-144`), same text tool-call formats, vision probe, fallback chain, Supra router, sticky tool set. The Judge (one kind, `clef`) is unchanged and off by default (`cmd/tenant/judgeloop.go:22-45`). Still no first-class Gemini, OpenRouter, Bedrock, Vertex or Azure. Fixed per-call token cost: not measured (see follow-ups).

Evidence: empty or trivial diffs.

## 9. Security

- **Approvals**: unchanged defaults (table above). The read-only skip was a real hole in `v0.2.0-rc.1`/`rc.2` and earlier main, fixed in PR #76 (`v0.2.0`).
- **Sandbox**: no change in backends or defaults. Interactive surfaces on the host; cron on the host on Linux and Windows, dry run on macOS; container opt-in, live-tested once on Windows (2026-11-10). Stale messages remain: `internal/sandbox/sandbox.go:375` ("the container backend once it ships") and `cmd/tenant/execprofiles.go:431-434` ("the container backend is planned").
- **Process protection (new, on, no switch; `v0.2.0`)**: Linux refuses ptrace, `/proc/<pid>/mem`, `environ`, `process_vm_readv`, `pidfd_getfd`, `perf_event_open` and core dumps (`internal/procprotect/protect_linux.go:13-51`); Windows denies memory read, dumps, debugger attach and thread access, with stated holes (the starter's handle, the start-up instant); macOS denies attach and signs the installed binary with the hardened runtime, **not yet run on a Mac** except the CI codesign check (`CHANGELOG.md:453-551`; `.github/workflows/packaging.yml`). Reported by doctor and the security audit.
- **Fleet and peer transport (`v0.3.0`)**: TLS 1.3, `TLS_AES_256_GCM_SHA384`, ML-KEM-1024, ML-DSA-87 certificates pinned by SHA-384, both ends check what was negotiated; Go 1.27 standard library `crypto/mldsa` (`internal/cnsa/cnsa.go:30, 88-105`; `internal/fleet/tls.go:47-49, 325-347`). Not FIPS mode. A legacy path for older machines remains until a later release removes it (`tls.go:47-49, 432, 462`; `CHANGELOG.md:46-55`).
- **Fleet defaults that loosened**: enrollment by code alone (digits optional); a new machine copies the master's modes exactly, so a master set to allow exec gives every new machine allow exec (`CHANGELOG.md:261-284`). A replayed code pauses the first machine and refuses the second.
- **Fleet defaults that are tight**: relays and cron reach no machine until opened; per-machine prompt rate limit; child ceiling and secret paths; child-side audit log; remote confirm off and only switchable at the master's terminal.
- **Release signing**: every release since 2026-11-24 carries a keyless cosign bundle (`checksums.txt.sigstore.json`) and GitHub attestation. `v0.3.0` (Latest) has **no** project-key signature; `tenant update` on it checks SHA-256 and the cosign bundle only if cosign is installed (`internal/selfupdate/verify.go:73-110`). Since PR #106 (`v0.4.0-beta.2` only) releases carry `checksums.txt.sig` (Ed25519) and binaries carry the public key; such a binary refuses an unsigned release with nothing installed (`CHANGELOG.md:23-29`; `release.yml` "Check the project key"; `gh variable list` shows `TENANT_RELEASE_PUBKEYS` set 2026-12-01 22:23 UTC). A fleet child without cosign or key checks the release against GitHub over HTTPS (`CHANGELOG.md:133-145`).
- **CI security workflow**: govulncheck, gofmt, docfacts drift, gitleaks (`.github/workflows/security.yml:34-61`). **No CodeQL**: the 2026-11-13 report said "CodeQL/security workflow", which was wrong then too (`git show 8b9bbf7:.github/workflows/security.yml` has no CodeQL; `gh api .../code-scanning/alerts` → "no analysis found").
- **Still open**: host execution by default; no confinement on Linux or Windows without Docker; no general tool-result spotlighting (fleet results are framed, others are not; `internal/agent/infoflow.go` diff only changes egress labelling); no peer rate limit; no team-run spend limit; no outside security review (0 PR reviews).

Evidence: read code and changelog; ran `gh release view`, `gh variable list`, `gh api`.

## 10. Observability and operations

- **Fleet log** (`fleet`, 50 catalogued events), apart from the Security log's audit records (`CHANGELOG.md:397-415`). `docs/EVENTS.md` grew by 1,446 lines.
- **Update page**: four stages (Stable, RC, Beta, Alpha) with a button each; verified download, backup, rollback, self-restart; needs a signed-in browser, not the API key (`CHANGELOG.md:84-90, 123-131`). `tenant update` follows the running stage and never goes backwards unless named (`CHANGELOG.md:66-82`).
- **Fleet updates**: one card with per-machine and per-group boxes, 1 to 8 at once, live step and Done/ERROR codes (`CHANGELOG.md:91-111`).
- **Doctor**: process protection, fleet machines, fleet key, embedder with a 30-second limit.
- **Alerts**: built-in `embedder-silent` (`CHANGELOG.md:242-247`).
- Backups now skip empty lock files so they work beside a running master on Windows (`CHANGELOG.md:248-253`).

Earlier weakness "self-update never run end to end against a published release": **closed** by the smoke job (section above).

Evidence: changelog; `gh run view` of release runs.

## 11. Install, setup and cross-platform

- **Public and working**: the README and docs one-liners resolve without credentials to `v0.3.0`'s scripts (follow-ups). Scripts verify SHA-256, install per user without sudo or admin, and since PR #83 install their own release (`CHANGELOG.md:389-395`). Before that, a script from a pre-release installed `v0.1.0`, a defect the last report did not catch.
- **Release smoke on three OSes** is green on `v0.3.0` (section above).
- **Fleet child**: `tenant child install` needs an elevated terminal and installs a root or SYSTEM service from boot; binary under `%ProgramFiles%` or `/usr/local/bin` (`CHANGELOG.md:160-183`). Linux `tenant service` for the operator is still a user unit that stops at logout without lingering (`cmd/tenant/service_linux.go:5-11`).
- **Still no** Homebrew tap, Docker image, macOS notarisation, .deb/.rpm, winget or scoop.
- **Download numbers**: `v0.3.0` assets were fetched 2 to 3 times each, `v0.2.0` 3 to 6 (`gh api .../releases`), which matches CI smoke runs plus the owner.
- **Platform skew**: macOS process protection and LAN dashboard on Linux/Windows untried; container sandbox live on Windows only; ESXi runs a hand-made build that "is not a supported system" (`CHANGELOG.md:152-159`).

Evidence: ran `curl -sI -L`, `gh release view`, `gh run view`; read changelog.

## 12. Engineering quality and reliability

- **Size** (`docs/ARCHITECTURE.md:27-38`, docfacts dated 2026-12-01; `git ls-files`):

  | Measure | 2026-11-13 | 2026-12-01 |
  |---|---|---|
  | Go packages | 102 | 109 |
  | Go files / test files | 1,351 / 647 | 1,657 / 847 |
  | Production Go lines | 179,845 | 220,117 (13,236 vendored goldmark) |
  | Test Go lines | 129,612 | 194,370 |
  | `func Test` / `func Fuzz` | 3,716 / 3 | 4,521 / 52 |
  | `cmd/tenant` non-test | 177 files, 52,590 | 217 files, 69,856 |
  | `internal/fleet` (non-test / test) | none | 10,374 / 16,072 |
  | Largest files | `tui.go` 3,696 | `tui.go` 3,727; `commands.go` 3,381; `agent.go` 2,550; `fleetctl.go` 1,950 |
  | CHANGELOG | 519 | 1,435 |

  Test lines grew faster than code (+64.8K against +40.3K). Fuzz targets grew from 3 to 52, mostly on fleet parsing and approval layers.
- **Local test run** (organiser, 2026-12-01, Windows 11, Go 1.27.4, `go test -json -timeout 20m ./...`, four packages at a time, no `-race`): 109 packages, of which 96 pass, 12 have no tests and 1 fails (`cmd/tenant`). Counting top-level tests: **4,389 pass, 89 skip, 2 fail**. Counting subtests and fuzz seeds as well: 8,302 pass, 92 skip, 2 fail. The 2026-11-13 figure (4,488 passes) did not record which way it counted, so the two are not like for like.
  - **The two failures are caused by the shell the run was started from, not by a product defect.** The run was started from PowerShell. `TestBashCompletionParses` calls `bash`, which there is the WSL launcher and cannot open a Windows temp path. `TestLoggingEndToEnd` runs `printf ok` through `os_exec`, and `printf` is only found when Git's Unix tools are on the path. Both pass when re-run from Git Bash, the shell the earlier reviews used, and both pass in CI's Windows job. It is still a small weakness: two tests depend on what else is installed on a Windows machine.
- **CI on `a8d96a09`** (`gh run list --commit a8d96a09ee17bde776f8ce0d08410af5bc488992`): CI green on `ubuntu-latest`, `windows-latest`, `macos-latest` (Go 1.27): build, vet, test, offline smoke eval. `-race` runs **on Linux only** (60-minute limit; Windows and macOS run plain tests, 20 minutes; `.github/workflows/ci.yml:46-56`). Security, docfacts and the `v0.4.0-beta.2` release with three smoke jobs also green. These five checks are required on `main` (`gh api .../branches/main/protection`); admins are not bound by them (`enforce_admins: false`).
- **`main` red in the period**: 4 of 36 CI runs on `main` since 2026-11-13 failed, all on tests that later passed: `TestHousekeeperOneHolderAndTakeover` (Windows timeout), `TestLinkConcurrencyLimitDeadlineAndCancel` (`internal/fleet`, under `-race`). One of the red runs is `4ebda71b`, the `v0.2.0` release commit.
- **Field-found defects**: 22 "Fixed" or "Security" entries were added to the changelog in the period (`git diff 8b9bbf7 HEAD -- CHANGELOG.md`), plus defects described under "Changed": `tenant update` on `0.3.0-rc.3` installed `0.2.0`; a fleet machine on the default rule refused every update without cosign, so the dashboard's Update button failed out of the box; scripts from pre-releases installed `0.1.0`. **Worst**: the read-only classifier bypass (any command could run with no prompt on host and Discord surfaces where exec was "ask"), shipped in `v0.2.0-rc.1`/`rc.2`. Others: start-up hang on a stuck embedder, Windows update rollbacks from a file still open, ESXi update rollback, power-cut config corruption, Windows service and logon-task stop and restart bugs.
- **Release churn**: 20 tags in 18 days, one an exception to the owner's own one-tag-a-day rule; the rc label was retired because "rc" builds were broken (`CHANGELOG.md:59-65`).
- **Deferred work in code**: 1 TODO/FIXME in own non-test code; 62 `ponytail:` comments mark deliberate simplifications with a known ceiling (38 at the base, tests included).
- **Docs-code mismatches found**: 21 code comments cite `docs/plans/gap6-fleet-plan.md`, which is not in the repo (`git grep -l gap6-fleet-plan`; `git ls-files`). `docs/fleet-runbook.md:35` says a fleet port was "not yet tried on a real master", while the changelog records field fixes from real fleet machines. The two stale sandbox messages in section 9.
- **Real-world proof, separate from tests**:
  - In the repo: the stage rules say a beta "has been through an update round on real machines" (`CHANGELOG.md:59-61`; `docs/serve-runbook.md:255`), and two betas are tagged. Changelog fixes come from real fleet machines: a Windows rename race during a fleet update, an ESXi host without `/proc` (`CHANGELOG.md:146-159`). Process protection rows for Linux (WSL2, kernel 6.18) and Windows 11 were run on real machines (`CHANGELOG.md:461, 481`; `SECURITY.md:113`). The container sandbox's one live run (Windows, 2026-11-10) is unchanged.
  - Not shown in the repo: how many machines the fleet has run on, for how long, or any acceptance record. There is no `Tracking/` or `docs/qa/` entry for fleet acceptance (`docs/qa/` holds one old report). macOS process protection, the LAN listener off loopback, Connect mode of 1Password: not run.
  - "Has tests": nearly everything new. "Has been used": fleet enroll, link, update and rollback (per the changelog's field fixes); the rest is unproven in the repo.

Evidence: ran `gh`, `git`; read docfacts. No local build or test by me.

## 13. Docs and community readiness

- **Docs site**: https://findtime.net/tenant/docs/ (fetched 2026-12-01): 56 pages in eight areas (setup 8, first launch 7, security 5, fleet 7, models 10, MCP and tools 7, dashboard 7, reference 5). Frozen copies for `v0.3.0` and `v0.2.0` (`versions.js`). The install page matches the release assets.
- **In the repo**: README, QUICKSTART, ARCHITECTURE (1,768 lines, CI-checked facts), SECURITY, runbooks (fleet 1,106 lines, serve, dashboard), 123 Markdown files, 33,693 lines.
- **Community**: public since 2026-11-24, 0 stars, 0 forks, 0 issues, 0 outside PRs, discussions enabled but empty. No CONTRIBUTING, CODE_OF_CONDUCT, issue or PR templates (`gh api .../community/profile`: health 57%). Traffic in the last 14 days: 272 views from 1 unique visitor, 1,214 clones from 168 uniques (most likely CI runners; `gh api .../traffic/*`).
- **Mismatches**: README still names only Seatbelt among sandboxes (`README.md:141, 247`); GitHub description "MCP framework in GO"; the dangling fleet plan reference (section 12). The 2026-11-13 mismatches about a private repo and a missing signature are resolved.

Evidence: fetched pages with `curl`; ran `gh api`.

## 14. Self-improvement and learning loop

No change for the third review running. `internal/improve`, `internal/skillpkg`, `internal/memory/skills`, `internal/eval` and `baselines/` have no diff since `8b9bbf7`. On by default: distillation, profile re-synthesis, consolidation, heuristic skill induction (proposals need acceptance). Off: SoulNudge (still fails closed without `baselines/fitness.json`, which is still not shipped: `baselines/` holds `full.json`, `smoke.json`, `logbook-darwin.json`), reflection, nightly eval. No outcome-based skill scoring. Fleet adds distillation of each machine's own turns into its own facts (`commands.go:2847`), which is more of the same mechanism, not a new loop.

Evidence: empty diffs; read `commands.go:2825-2958`.

---

## Stars and users

Public since 2026-11-24 with 0 stars, 0 forks, 0 issues, one contributor, and download counts in single digits per asset. The only deployments the repo hints at are the owner's own machines (a fleet with Windows machines and an ESXi host, per the changelog's fix notes). Nobody outside has used it that the evidence shows.

## Honest summary

**Strongest 3**
1. **Operations**: log book, doctor, backups, Security log and audit, now with a self-restarting Update page, release stages, a fleet log, live fleet update status, and a release smoke job that installs, services and updates on three OSes every release.
2. **Safety design around execution**: approvals on by default everywhere, a hardened read-only classifier with fuzzing, process memory protection on by default, and a fleet whose machines keep their own ceilings and audit logs, reached only over pinned post-quantum TLS.
3. **Engineering discipline**: about 207K lines of own Go with about 193K lines of tests, 52 fuzz targets, three-OS CI required on `main`, docs and changelog that state what was not tested.

**Weakest 3**
1. **Reach and ecosystem**: still Discord and iMessage only; no skills hub; public but with no users, stars or outside contributors.
2. **Default isolation**: commands still run on the host on every interactive surface, cron is unconfined on Linux and Windows, the container sandbox is opt-in with one machine's live evidence, team runs have no spend ceiling, and two fleet defaults loosened (code-only enrollment, exact copy of the master's modes).
3. **Learning loop and agent depth**: no change in the learning loop, triggers, sub-agent workspaces, PTY, browser actions or model presets since 2026-11-13. Nearly all new work went to fleet, transport, update and dashboard.

## Unique strengths (candidates)

Judged against the 2026-11-13 OpenClaw and Hermes dossiers only; the judges decide. Each is on `main` and in a full release unless marked.

1. **Approvals on by default on every surface, with information-flow tracking**: both rival dossiers report host execution with no prompt or model-judged approval by default. (Default; in `v0.3.0`.)
2. **Multi-machine control with per-machine approval schemes, a child-side ceiling the master cannot lift, a hash-chained audit log on each machine, and encrypted per-machine memory**: OpenClaw drives paired nodes, but its dossier describes none of these controls. (Default when a fleet is set up; in `v0.3.0`. Real-machine evidence is thin.)
3. **Post-quantum (CNSA 2.0) mutual-pinned transport between machines**: no rival dossier mentions ML-KEM or ML-DSA. (In `v0.3.0`; peers must re-pair.)
4. **Process memory protection against same-user programs, on by default**: no rival dossier mentions it. (In `v0.2.0` onward; macOS part unproven.)
5. **Hash-chained Security log plus `tenant security audit`**: no rival dossier mentions a tamper-evident log. (Unchanged since earlier reviews.)
6. **Built-in release-signature check with no external tool**: on `main` and `v0.4.0-beta.2` only, not in `v0.3.0`, and no update has yet been verified by it in public. Does not count yet under a strict reading.

## What I could not verify

- A `-race` run locally: the organiser's run had none. CI's Linux job runs `-race` and was green on this commit.
- Any fleet behaviour on real machines beyond what the changelog's fix notes imply; how many machines, how long, which OSes.
- The macOS process protection and hardened-runtime signing outside CI's codesign check.
- The LAN dashboard from a second computer, on Linux or Windows.
- 1Password Connect mode against a real server.
- Whether the release smoke job's service steps would fail the job if broken (they are `continue-on-error`).
- The fixed per-call token cost (not measured).
- Who the 168 unique cloners are.
- The fleet memory encryption scheme beyond its documentation (I read doc comments and the changelog, not the crypto code).
