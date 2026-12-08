# Judge B: security and reliability lens (2026-12-08)

**Model:** Claude Fable 5.2 (`claude-fable-5-2`). **Previous run:** 2026-12-01.

**The question for this lens:** which of these would I trust on a home server, with access to email, files and a shell, running unattended for months?

**What was scored.**
- Tenant: `main` at `06786d0`, one commit past the tag `v0.4.2-alpha.1`, scored as the release a user gets, as the rubric's section on this run requires. My 2026-12-01 card scored `v0.3.0`. No Tenant feature is marked down here for having been in a pre-release. What still counts against a feature: it is off until switched on (rule 2), and how well it is proven on real machines (rule 4, charged to row 12).
- OpenClaw: clone of `main` at `1abac1334`; scored at stable `v2026.12.5`.
- Hermes Agent: clone of `main` at `0cc9202e`; scored at stable `v1.0.0`.

**Method.** I read the rubric, my 2026-12-01 card, the organiser's audit note and the three evidence reports in full. Every cell starts from my 2026-12-01 score. Weights are unchanged. I did not open any other judge's 2026-12-08 card or the 2026-12-08 README.

**What I could check.** Tenant's code by reading and searching the review worktree, `git` history and tags, and live `gh` read calls. The rival clones by reading and searching at the stable tags (`git show <tag>:<path>`, `git grep <tag>`). Issues, releases, advisories and branch protection through `gh api`.

**What I could not check.** I built nothing, ran no tests and started nothing. Every Tenant finding below comes from reading code, not from running it. The real-machine runs that the Tenant report cites (Windows 11, Server 2025, Ubuntu, macOS) are taken from PR bodies, commit messages and the changelog. I did not trace Hermes's toolset wiring end to end, or OpenClaw's revocation change beyond a file count. Rival runtime behaviour is taken from the reports.

## Spot checks

Twenty-one checks. "Held" means the evidence report's claim matched what I found.

**Tenant (11)**

1. **The screen tools' order of checks.** `Dispatch` refuses in this order: switch off, nobody present, the call cannot be planned, not approved, another approval waiting; only then the screen (`internal/plugins/desktop/dispatch.go:191-254`). All eight tools are filed under `computer` (`cmd/tenant/plugin_desktop.go:31-35`). Held.
2. **Who counts as present.** `operatorTurn` needs no off-site approver, the local surface, and no API-key mark (`plugin_desktop.go:123-125`). A Discord, iMessage or cron turn and an API-key message stop before anyone is asked. A signed-in browser on another computer counts as present; the code comment says this was loosened on purpose so a server's dashboard can be used. Held.
3. **`computer` defaults.** Ask on local surfaces; deny on Discord (`internal/approval/broker.go:175-178`); the `full` preset leaves it on ask (`cmd/tenant/permissionsctl.go:77-80`); a new fleet machine starts on ask whatever the master's own mode (`internal/approval/fleetlayers.go:595-603`); `tenant security audit` reports allow-with-switch-on as critical (`cmd/tenant/securityaudit.go:392-397`). Held.
4. **The dashboard switch.** `POST /safety/desktop` goes through a server-side confirm step when turning on (`internal/dashboard/safety.go:96`), refuses a request without a sign-in cookie (`:455-458`), and the dashboard's origin and CSRF checks apply to it (`auth.go:66-89`). Turning off is taken from anywhere. Held. The sign-in key now reaches the screen; it could already answer exec approvals, so the widening is real but small.
5. **What the screen tools refuse on their own.** Keys and text never go to a program on a name list of shells, terminals and code editors, and only a plain left click and the wheel go to them (`desktop.go:187-198`; `driver_windows.go:485-510`). Four key combinations per OS are never sent (`steps.go:191-213`). Tenant's own dashboard is recognised by window title (`plugin_desktop.go:132-143`). Held, with limits: see "Found along the way" 4.
6. **`os_python` gating.** Its own action in the exec category (`cmd/tenant/plugin_os.go:43`), asked through `gatePython`, never judged by the read-only skip or the command rules (`internal/plugins/osys/dispatch.go:211-246`); with no rule of its own it follows an `os_exec` tool rule (`internal/approval/rules.go:297-303`). Fleet machines do not offer it (`cmd/tenant/childmux.go:266-269`). Held.
7. **Background jobs in the container.** The heartbeat is a one-way SHA-256 chain: the supervisor holds only the last value, so nothing in the container can make the next beat; the container ends on stream close or three missed beats (`internal/sandbox/container_job.go:28-98`). Held by reading. The design is sound.
8. **PR #118 is not in what is scored.** `gh pr view 118`: open, 0 reviews; `main` is still `06786d0`. So in the release being scored, the container sandbox cannot write its work folder on a native Linux Docker Engine. Linux has no other confining backend. Held.
9. **ProgramData sealing.** `sealSystemParent` checks the folder and every entry for links and foreign owners, seals it, then checks again (`cmd/tenant/child_windows.go:126-186`). On install a failure is a refusal with exit 2 before the code is spent (`childctl.go:283-288`). At the start of a child that an earlier version installed, a failure is only a logged warning and the child carries on (`childctl.go:727-731`). Held, and narrower than the changelog's "is closed at its next start" reads: see "Found along the way" 2.
10. **The updater and the project key.** A keyed build requires `checksums.txt.sig` and refuses a release without one; a build with no key checks SHA-256 only and says so (`cmd/tenant/update.go:484-512`; `internal/selfupdate/projectkey.go:88-110`). `v0.4.2-alpha.1` carries `checksums.txt.sig` (`gh release view`). The release smoke job reinstalls through `tenant update` on three OSes (`.github/workflows/release.yml:186-196`). Held. One claim in the report and the audit is imprecise: see "Found along the way" 1.
11. **Process.** Branch protection on `main`: admins not bound, no required review, five required checks (`gh api .../branches/main/protection`). `e4f00d2`, the ProgramData security fix, has no pull request and is in the tag. Held.

**OpenClaw (5)**

12. **Exec and sandbox defaults at the tag.** `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"` (`git show v2026.12.5:src/infra/exec-approvals-config.ts`, lines 94-95); sandbox mode falls back to `"off"` (`src/agents/sandbox/config.ts:220`). Held. Fourth run on the same lines.
13. **Proactive check.** "Fresh setup creates one Proactive check job ... and leaves it disabled" (`docs/gateway/heartbeat.md:133-134` at the tag). Held. This is a cost default, not a safety one.
14. **Templates.** "Templates are available by default, with no Labs or replacement settings switch"; a Template that installs plugins needs `--accept-capabilities`, and trust warnings need `--acknowledge-clawhub-risk` (`docs/cli/templates.md:25, 63-66` at the tag). Held. Plugins still load in process as trusted code (`SECURITY.md:278-280` at the tag).
15. **Revocation.** The report read this from the changelog. Code is consistent with it: source files that mention an authority change mid-run fall from 107 at `v2026.11.13` to 4 at `v2026.12.5` (`git grep -l` at both tags, tests excluded). Held as far as a count goes; not traced.
16. **Advisories and delegated changes.** Newest advisory is still GHSA-pw3x-g8v8-fvj2, 2026-11-19 (`gh api .../security-advisories`). "Inferred and explicit Full Access have the same default: permitted changes apply automatically" (`docs/gateway/permission-modes.md:76-77` at the tag). Headless nodes "update automatically by default" (`docs/install/updating/automatic-updates.md:16`). Held.

**Hermes (5)**

17. **Defaults at `v1.0.0`.** `backend: "local"` (`hermes_cli/config_defaults.py:286`); `mode: "smart"` (`:1620`); cron, single-query and unattended `deny` (`:1623-1625`); `approvers: ["*"]`, `approvers_only: False` (`:1636-1637`); `isolation: "in_process"` (`:1677`); `guard_agent_created: False` (`:1420`); `max_iterations: None` (`:1308`). `git diff --stat v0.23.5 v1.0.0 -- SECURITY.md` is empty. Held.
18. **`browser_exec` has no approval gate in 1.0.** At the tag the function checks an allowlist refusal and `_code_url_verdict`, then starts the CLI with the model's Python (`tools/browser_use_cli.py:785-799`). The file has no reference to the approval module (`git grep -i approval v1.0.0 -- tools/browser_use_cli.py`: nothing). Issue #157913 is open, P1, `type/security` (`gh api`). Held. I did not trace whether the tool is in the cron toolset.
19. **New defaults.** "Run Hermes in the background at login" is ticked by default (`apps/bootstrap-installer/src/store.ts:81-82` at the tag). Execution on the user's computer defaults to `off` (`apps/desktop/electron/user-device/settings.ts:30`). Held.
20. **The unattended guard.** `approval/detection/remote_vcs.py:1-9` at the tag: merges, releases, API writes and pushes to the default branch are refused in turns Hermes started by itself. Held. It is a default and it is new.
21. **The release behind 1.0.** The release body opens with two "Published with waived test" banners (`gh api .../releases/tags/v1.0.0`). No release after `v1.0.0` exists (`releases/latest`). Issue #165098 (deny rules not enforced when the config cannot be read) is closed, fixed on `main` after the tag. Held.

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels and surfaces | 3 | 10 | 9 | **Tenant:** still Discord and iMessage plus TUI, dashboard and CLI; channel code byte-identical. **OpenClaw:** 33 channels; several sender-allowlist gaps closed in 12.3. **Hermes:** 21 bundled adapters in stable (was 26); three became official plugins and three unsupported ones, with auto-migration. |
| 2 | Tool execution | **7** | 9 | 9 | **Tenant:** a Python runner that keeps state, background commands that end whole and end with Tenant, and background jobs inside the container sandbox. Proof: live runs on Windows 11 with Docker Desktop and a real model (PRs #113, #114, #116). Against: no PTY; the container cannot write its work folder on native Linux Docker in this release; the macOS job path has never run on a Mac. **OpenClaw and Hermes:** PTY, code runners, durable background commands; unchanged in kind. |
| 3 | Browser and computer use | **6** | 9 | 8 | **Tenant:** eight screen tools with coordinate clicks on macOS and Windows, off until switched on, each look and action asked. Proof: four Windows 11 trials with a self-hosted model, macOS by hand. Against: no Linux, no takeover, browser tool unchanged, three days old. **OpenClaw:** browser with human takeover and a `computer` tool; fixes only. **Hermes:** the Chromium fix reached stable; `browser_exec` runs local Python with no approval (charged to row 9). |
| 4 | Memory and personalization | 7 | **7** | 6 | **Tenant:** unchanged but for a token-count cache. **OpenClaw:** the trust change that hides users' `MEMORY.md` and `USER.md` (#205456) is in all five December stables; the fix is beta only and the documented restore does not work (#210881). **Hermes:** no bundled memory plugin in stable now; built-in store still tiny. |
| 5 | Extensibility (supply chain) | 5 | 8 | 8 | **Tenant:** one new first-party plugin; no hub, skill scripts still do not run, no third-party code in process by design. **OpenClaw:** Templates now on by default, pulling plugins behind two flags; plugins in process. **Hermes:** about 2,970 pinned catalog entries; the curated MCP list was deleted without an upgrade note; default-installed plugins load in process. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | **Tenant:** cron byte-identical; a Windows service now restarts after a failed start. No event triggers. **OpenClaw:** event triggers as before; Proactive check now off on fresh installs. **Hermes:** cron with an Inbox; unattended turns can no longer merge, release or push to the default branch. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | **Tenant:** fleet fixes (secret paths, two revoke races, ProgramData); computer use on fleet machines is not shown on a real second machine; still no acceptance record, no workspace or spend limit per helper. **OpenClaw:** nodes and workers; no fleet management. **Hermes:** Cloud machines on sign-in, a remote agent acting on the user's computer (off by default); subagent step cap removed. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 8 | No material change for any of the three. |
| 9 | Security and safe defaults | **6** | **3** | **4** | See the section below. No cell moved. |
| 10 | Observability and ops | 9 | 8 | 7 | **Tenant:** updates and fleet calls logged in more detail; unattended start failures recorded; release smoke job green on all six releases of the period. **OpenClaw:** rebuilt updater in stable, yet 5 of 5 December stables fix failed updates or starts. **Hermes:** two P1 resource bugs fixed in stable; a day-one Windows update deadlock (#166273). |
| 11 | Install, setup UX and cross-platform | 6 | 8 | 8 | **Tenant:** hardening scripts and a LAN question in setup; still no Homebrew, Docker image, packages or notarisation; download counts show no outside installs. **OpenClaw:** native Windows Gateway through the Store. **Hermes:** signed MSIX bundles; new installs start at login. |
| 12 | Engineering quality and reliability | **6** | 5 | **4** | **Tenant:** required three-OS CI and a release smoke job, and field testing that found real defects. Against: the release is cut from features first tagged three days ago; five commits pushed with no pull request, one a security fix; a tag cut from a red commit; a sandbox backend that never worked on native Linux and still does not. **OpenClaw:** every December stable fixes update or start failures; a known defect rides in stable; it keeps a patched extended-stable line. **Hermes:** v0.23.6 shipped a start-up crash loop; 1.0 was published over a failed release-candidate run with waived tests, with an open P1 approval bypass in it and five security fixes landing on `main` hours later. |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | **Tenant:** the docs site now separates Latest from Pre-release; 0 stars, 0 issues, no outside review. **OpenClaw:** about 396K stars. **Hermes:** about 269K stars; 1.0 has curated notes at last. |
| 14 | Self-improvement loop | 5 | 7 | 7 | No change in mechanism for any of the three. Tenant: fourth run with no change. |

### Security and safe defaults (row 9)

**Tenant: 6** (was 6)

What runs out of the box:
- Shell exec, the Python runner and the screen tools are all off until the operator turns them on. With them on, every category asks on local surfaces. Discord's exec mode is off and `computer` is deny there. iMessage denies everything.
- Commands run on the host on every interactive surface and every OS. Nothing selects a sandbox by default.
- Cron jobs that can run commands do not run until `cron.allow_exec` is set. Then they run on the host on Linux and Windows.
- Read-only commands skip the prompt on local surfaces. The classifier is byte-identical to the one I read in full last time.
- Network surfaces bind to loopback. The LAN dashboard is off. A fleet, once set up, listens on `0.0.0.0:9777` with pinned mutual TLS.
- The process refuses memory reads and debugger attach from other programs of the same user.
- A keyed build takes only an update whose checksums carry the project's signature.

Stronger since last run:
- The built-in signature check is now in the release. Last time it was beta only and `v0.3.0` checked a checksum. I read the verifier and the decision around it; a keyed build cannot be talked down. Proof on real machines: the release smoke job reinstalls through `tenant update` on three OSes at every release, green six times.
- The fleet secret-path gap I reported is fixed: homes come from the account database. Proof: tests; no real-machine record cited.
- The ProgramData hole on Windows fleet children is closed on install. Proof: run elevated on a Server 2025 Core child in the owner's lab, after which the standard-user check reported 0 problems.
- A standard-user check script now attacks Tenant's own install (read its secrets, replace its binary, open its process, call the dashboard). It found the ProgramData hole. This is the first adversarial check the project has that is not a unit test.
- Background work no longer has to leave the sandbox: a container job is tied to Tenant by a heartbeat it cannot forge. Proof: live on Docker Desktop on Windows 11; broken for file writes on native Linux Docker.
- Computer use arrived with the right shape: a switch above the approvals, its own category that asks, deny on Discord, refusal for relays, cron and API-key turns, no copy of the master's mode to fleet machines, and a critical audit finding if it is set to allow. Proof: an approvals run on Windows 11 with six screen calls, each in the Security log; a denied action is covered by unit tests only.

Weaker since last run, or weaker than I thought:
- The screen is new attack surface that reaches everything the other categories guard. A page or document on screen is untrusted text the model reads. The refusals for terminals and editors rest on a name list, and the Run dialog and other places that take commands are not on it. Under ask the operator reads the typed text first; under allow nothing else stands in the way.
- The container sandbox cannot write its work folder on a native Linux Docker Engine in this release, and Linux has no other confining backend. That was true in `v0.3.0` too; nobody had tried it. On the usual home-server OS, the confined path does not work yet.
- The ProgramData hole shipped in `v0.3.0` and its fix went to `main` with no pull request. A child that was already tampered with keeps running after the update with only a warning in its log.
- The first update from `v0.3.0` is checked by checksum only, because `v0.3.0` carries no key.
- Unchanged: host by default; cron unconfined on Linux and Windows; a fleet code alone confirms a machine, which then inherits the master's saved modes and rules and runs as root or SYSTEM; read-only `git` runs what a folder's config names; no general marking of tool results as untrusted; no peer rate limit; no team spend limit; no outside review; no second reviewer on any change.

Why the score holds: the bar I set for 7 is confinement by default for what a command can touch. It did not move, and on Linux the opt-in confinement turned out not to work. The gains are real and several answer points I raised (the signature, the secret paths), and the new surface is gated more carefully than either rival gates its own. They roughly cancel. Tenant's starting posture is still the best of the three by a wide margin.

**OpenClaw: 3** (was 3)

What runs out of the box:
- Sandbox off. Host exec with `security=full` and `ask=off`, on the Gateway and on an unconfigured node.
- Under that default the agent's own config changes apply automatically.
- Self-learning in `auto`, Dreaming and Swarm on. Plugins in process. Headless nodes update themselves. Templates available.

Stronger since last run: the Proactive check no longer runs on a fresh install. A plugin from an interrupted install does not load until approved. Sandbox-required sessions can no longer be moved to paired devices. About twenty authorization gaps closed in 12.3 to 12.5.

Weaker since last run: a revoked or demoted user's running work now finishes (stable; partly reversed in beta only). Templates make pulling plugins, skills and schedules a one-step act, guarded by flags. The fixes above include direct Gateway HTTP and WebSocket calls that ran plugin or MCP tools without permission, and none got an advisory, so the advisory count no longer tracks what is being fixed.

Why the score holds: no core default moved. A fresh install still hands the model an unprompted host shell and the power to change its own limits.

**Hermes: 4** (was 4)

What runs out of the box:
- Terminal backend `local`. Commands a detector does not flag run with no prompt.
- Flagged commands go to `smart` approval, where a second model may approve. Cron, single-query and unattended turns deny them. Any admitted chat member may answer.
- Plugins in process, including a mobile connector and a Google provider installed by default. Agent-written skills not scanned. New installs start at login.

Stronger since last run: the Chromium with the exploited flaw is gone from stable. Unattended turns cannot merge, release, write through the GitHub API or push to the default branch. `/yolo` in chat needs an admin in a private chat. Untrusted MCP servers need approval even for read-only tools. File tools refuse `/dev` and `/proc`.

Weaker since last run: 1.0 ships with a known P1: `browser_exec`, the only core browser tool, runs the model's Python on the host with no approval in any mode. Five security fixes reached `main` hours after the tag, among them deny rules that were not enforced when the config could not be read. The subagent step cap is gone. More code runs by default. Open security issues rose from 208 to 279. The outside posture review is still unanswered.

Why the score holds: the tightenings are real defaults and the Chromium item is closed, but the open approval bypass undercuts the one thing that kept Hermes above OpenClaw, which is that flagged commands stop when nobody is there. I held at 4 because unflagged commands already ran unasked, so the bypass widens an existing hole more than it opens a new one. It is close to a 3.

## Changes from the 2026-12-01 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 2 | Tool execution | Tenant | 6 | 7 | The change I named as worth a point landed: background jobs run inside the container sandbox, tied to Tenant by a heartbeat. A stateful Python runner and whole-tree kills came with it. Live runs on Windows 11 are recorded. Not 8: no PTY, and the container does not work on native Linux Docker in this release. |
| 3 | Browser and computer use | Tenant | 4 | 6 | Desktop control with coordinate clicks on macOS and Windows, gated per action. Four recorded Windows trials. Not 7: off by default, no Linux, no takeover, the browser tool is unchanged, and the feature is three days old. |
| 12 | Engineering quality and reliability | Tenant | 7 | 6 | The release is cut the same day from features first tagged 2026-12-05 to 2026-12-08, which the project's own stage rule calls unproven. Five commits went to `main` with no pull request, one a security fix that was tagged. One tag was cut from a red commit. The container backend had never worked on native Linux and still does not in this release. The local run was not clean. The rubric charges proof on real machines here, and this is where it lands. |
| 4 | Memory and personalization | OpenClaw | 8 | 7 | The defect that hides users' memory files was one report last time. It is now confirmed on 12.1 and 12.2, unfixed through five stables, and the documented way to restore the files does not work. |
| 12 | Engineering quality and reliability | Hermes | 5 | 4 | Last time's hold rested on "no bad release". v0.23.6 then shipped a gateway crash loop at start for some homes (#163932) and got no hotfix; the fix reached stable only with 1.0, four days after the report. 1.0 was published over a failed release-candidate run with two waived tests, all twelve canary runs since 2026-12-01 failed, and 51 bugs were filed in the first seven and a half hours. |

**Cells I looked at hard and held:**
- **Tenant row 9 (6).** Reasons above.
- **Tenant row 10 (9).** More logging and a start-failure record are additions to an already strong row. No metrics export, so not 10.
- **Tenant row 7 (7).** Fleet got fixes, not proof: still no acceptance record, and fleet computer use has not run on a real second machine.
- **Tenant row 11 (6).** Hardening scripts help; no package manager, image or notarisation arrived.
- **OpenClaw row 9 (3).** Three defaults moved, none in exec, sandbox or self-administration.
- **OpenClaw rows 10 and 12 (8, 5).** Five of five stables fixing update or start failures is more of what I already scored. The extended-stable line got the WhatsApp fix.
- **Hermes row 9 (4).** Reasons above.
- **Hermes row 1 (9).** Stable now ships 21 adapters, as I said it would. Three of the six that left are still official plugins with auto-migration; three are unsupported. That is a small loss, not a point.
- **Hermes row 10 (7).** Two P1 resource bugs are fixed in stable, which argues for 8. I held because nothing was re-measured and 1.0 opened with an update deadlock on Windows and a report that a config can be replaced with defaults.

## Overall

Weights, unchanged: Security 25, Engineering and reliability 20, Observability and ops 12, Tool execution 8, Extensibility 6, Autonomy 6, Memory 5, Model flexibility 5, Install 4, Docs and community 3, Channels 2, Browser 2, Multi-agent 1, Self-improvement 1.

| Dimension | Weight | Tenant | OpenClaw | Hermes |
|---|---|---|---|---|
| Security | 25 | 6 → 150 | 3 → 75 | 4 → 100 |
| Engineering and reliability | 20 | 6 → 120 | 5 → 100 | 4 → 80 |
| Observability and ops | 12 | 9 → 108 | 8 → 96 | 7 → 84 |
| Tool execution | 8 | 7 → 56 | 9 → 72 | 9 → 72 |
| Extensibility | 6 | 5 → 30 | 8 → 48 | 8 → 48 |
| Autonomy | 6 | 6 → 36 | 9 → 54 | 8 → 48 |
| Memory | 5 | 7 → 35 | 7 → 35 | 6 → 30 |
| Model flexibility | 5 | 8 → 40 | 9 → 45 | 8 → 40 |
| Install | 4 | 6 → 24 | 8 → 32 | 8 → 32 |
| Docs and community | 3 | 4 → 12 | 9 → 27 | 9 → 27 |
| Channels | 2 | 3 → 6 | 10 → 20 | 9 → 18 |
| Browser | 2 | 6 → 12 | 9 → 18 | 8 → 16 |
| Multi-agent | 1 | 7 → 7 | 8 → 8 | 8 → 8 |
| Self-improvement | 1 | 5 → 5 | 7 → 7 | 7 → 7 |
| **Total** | **100** | **641** | **637** | **610** |

Re-added. Tenant: 150 + 120 + 108 + 56 + 30 + 36 + 35 + 40 + 24 + 12 + 6 + 12 + 7 + 5 = 641. OpenClaw: 75 + 100 + 96 + 72 + 48 + 54 + 35 + 45 + 32 + 27 + 20 + 18 + 8 + 7 = 637. Hermes: 100 + 80 + 84 + 72 + 48 + 48 + 30 + 40 + 32 + 27 + 18 + 16 + 8 + 7 = 610.

| Product | Overall | 2026-12-01 | Change | Unweighted total |
|---|---|---|---|---|
| **Tenant** | **6.41** | 6.49 | −0.08 | 85 of 140 (was 83) |
| **OpenClaw** | **6.37** | 6.42 | −0.05 | 109 of 140 (was 110) |
| **Hermes** | **6.10** | 6.30 | −0.20 | 103 of 140 (was 104) |

**Reading the result.** Tenant is ahead of OpenClaw by 0.04. That is inside the noise of whole-number scoring, so I call the top two level, for the third run. Hermes is 0.27 behind OpenClaw, which is a real gap now.

Tenant gained on capability (+8 for tool execution, +4 for computer use) and lost more on reliability (−20). Under this lens that is the right sign: a week that adds a screen driver, a code runner and a new sandbox path, and ships them as a full release three days after their first alpha, has added more to prove than it has proved. On the unweighted total Tenant rose by 2 and both rivals fell by 1.

Row 9, a quarter of the score, did not move for anyone for the third run in a row.

## Wins over the rest

**Tenant**, ranked by how much each matters under this lens:

1. **Every action asks by default, on every surface, and that now includes the screen.** Evidence: `broker.go` defaults; Discord exec off and `computer` deny; iMessage deny; cron exec off; the screen tools refuse relays, cron and API-key turns before anyone is asked. OpenClaw runs host commands with no prompt; Hermes prompts only for flagged commands and its browser tool runs Python with none. From a default. Likely to last a long time: neither rival has moved these defaults in four runs.
2. **A tamper-evident record of what the agent did.** The hash-chained Security log, `tenant security audit`, a chained audit log on each fleet machine written before each call, and now the text of each screen approval. From a default. Likely to last a year or more.
3. **An updater that takes only a release signed with a key built into the binary, with nothing to install, and that tries, backs up, swaps, confirms and rolls back.** Evidence: `update.go:484-512`; smoke job on three OSes per release. From a default in a keyed build. New in this release. A medium lead: OpenClaw's rebuilt updater has rollback but no signature check that I found; Hermes's update guide describes none.
4. **Sensitive data is tracked across tools, and text from another machine or from the screen is labelled.** Evidence: `ResultLabels` on every screen tool (`dispatch.go:120`); fleet results marked untrusted. From a default. Likely to last.
5. **Multi-machine control where each machine keeps its own limits.** A ceiling the master cannot lift, per-machine approvals, a replayed code pauses the first user. From a default once a fleet is set up. Lasts six months or more; the real-machine evidence is still thin.
6. **Computer use gated per action, with the target program named on the card and keys refused into terminals and editors.** Evidence: spot checks 1 to 5. An option, off by default. OpenClaw and Hermes both have computer use with more reach and no default per-action approval. A lead of months; the idea is easy to copy and Hermes has an open request for it (#156670).
7. **Background jobs in a sandbox that cannot outlive the agent.** Evidence: `container_job.go`. An option (needs a container profile), and not working on native Linux Docker in this release. A short lead until that is fixed, then a durable one.
8. **Process memory protection against other programs of the same user.** From a default. Cheap to copy.
9. **A small supply chain.** One static binary, no third-party code in process. From a default. Lasts as long as the design decision stands, and costs Tenant row 5.
10. **Post-quantum pinned transport between machines.** From a default for fleet and peers. A long lead that matters least today.

**OpenClaw:**
- **A security-patched extended-stable release line** (v2026.10.35). An option. Neither rival has one.
- **The widest set of sandboxes** with hash-bound allowlists. An option; off by default.
- **Event triggers for unattended work**: webhooks, mail, MCP events, condition checks. Available by default once a job is written.
- **Nodes that update themselves when idle and fall back if the new runtime fails.** A default for packaged headless nodes.
- **Standard telemetry and PostgreSQL as a store.** Options.
- **Reach**: 33 channels and native phone, watch and desktop apps as device nodes.

**Hermes:**
- **A written, honest security boundary**, with a supported whole-process container posture. Documentation; the posture is an option.
- **A guard that stops unattended turns from merging, releasing or pushing to the default branch.** A default, new in 1.0. Neither rival has a rule aimed at this.
- **Declared prices on paid MCP tools with spend limits.** An option per tool.
- **A plugin catalog pinned to commit hashes with a data-flow disclosure on each entry.** A default for installs.
- **Six terminal backends in core**, including Docker with egress control. Options; the default is the host.
- **Browser sign-in through a password manager without the model seeing the password.** An option.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 3 | OpenClaw 10 | 7 | Telegram, Slack, WhatsApp, Signal, email, voice | One more mainstream channel with the approval buttons Discord has |
| 2 | Tool execution | 7 | OpenClaw, Hermes 9 | 2 | A PTY; a container path that works on native Linux Docker | Merge the fix in PR #118 after a second pair of eyes, and run the live container tests in CI on a Linux runner |
| 3 | Browser and computer use | 6 | OpenClaw 9 | 3 | Linux; human takeover; coordinate clicks in the browser tool | A recorded round of a denied action, a fleet machine and the root-child session path on real machines, plus coordinate clicks in the browser tool |
| 5 | Extensibility | 5 | OpenClaw, Hermes 8 | 3 | Any way to add third-party skills safely; bundled skill scripts do not run | Run bundled skill scripts through the existing approval and sandbox path |
| 6 | Autonomy | 6 | OpenClaw 9 | 3 | Event triggers, a general watchdog | An authenticated webhook trigger for cron jobs |
| 7 | Multi-agent | 7 | OpenClaw, Hermes 8 | 1 | A spend limit and workspace per helper; a recorded fleet acceptance run | A default spend ceiling for team runs plus a written acceptance record of a fleet round |
| 8 | Model flexibility | 8 | OpenClaw 9 | 1 | Presets for Gemini, OpenRouter, Bedrock | Two or three more hosted presets |
| 11 | Install | 6 | OpenClaw, Hermes 8 | 2 | Homebrew, a Docker image, packages, notarisation, a system-wide Linux service | A Homebrew tap and a Docker image built by the release job |
| 13 | Docs and community | 4 | OpenClaw, Hermes 9 | 5 | Users, issues, outside review, a contributing guide | One outside security review published in the repo |
| 14 | Self-improvement | 5 | OpenClaw, Hermes 7 | 2 | A loop that changes skills on its own, with undo | Ship `baselines/fitness.json` so the existing gated loop can run |

Memory (row 4) is no longer a gap: Tenant and OpenClaw are level at 7.

**The three highest-leverage gaps** (weight times distance):

1. **Extensibility (6 × 3 = 18).** Let bundled and operator-installed skill scripts run through the approval and sandbox path. Do not copy the in-process plugin model.
2. **Autonomy (6 × 3 = 18).** An authenticated webhook trigger and a watchdog for `serve` on every OS, not only the Windows service.
3. **Tool execution (8 × 2 = 16).** Make the container work on native Linux Docker and prove it in CI, then a PTY. The first half is also the cheapest step toward row 9.

A note beyond the formula. Rows 9 and 12 are not gaps, since Tenant leads both, but they hold 45 of the 100 points. Row 12 just cost 20. The way back is cheap and has nothing to do with features: let this release sit, tag less often, put every change through a pull request with a second reader on anything that touches approvals, the updater, the fleet or the screen, and write down one acceptance round on real machines per release. One point on row 9 is worth 25, and the route is the same as last time with one step added: get the container working on Linux, then select it by default for cron and for fleet children when an engine is present.

## Where I am least sure

1. **Tenant row 12 (6).** The case for holding 7: field testing on fresh machines found and fixed more real defects this week than in any earlier period, the release smoke job is green on all six releases, and the changelog says plainly what was not run. The case for 6 is process and proof: direct pushes, a same-day promotion of alpha code, a backend that never worked on Linux. If the release is given time on real machines before the next one, 7 is fair again.
2. **Hermes row 9 (4).** A P1 that lets the model run Python with no approval in any mode, shipped knowingly in 1.0, could justify 3. I did not trace whether `browser_exec` is offered to cron and other unattended turns; if it is, the unattended `deny` default is hollow and 3 is right.
3. **Tenant row 3 (6).** Under this lens computer use is as much risk as value, and on a headless Linux server it is not built. A judge who weights "home server" strictly could give 5. I gave 6 because the capability is real on two OSes and its gating is the best of the three.

## Found along the way

1. **The report and the audit say the release job no longer installs cosign. It still does.** `.github/workflows/release.yml:36-38` installs cosign in the build job and `.goreleaser.yaml:78-79` still signs; `v0.4.2-alpha.1` carries `checksums.txt.sigstore.json`. What was removed is the cosign install in the smoke job and Tenant's own use of cosign. This is in Tenant's favour: an outsider can still check a release with cosign.
2. **A Windows fleet child that was already tampered with keeps running after the update (found by reading; not run).** At the start of a child that an earlier version installed, a failed `sealSystemParent`, which is what a foreign-owned or linked entry produces, is only a logged warning (`cmd/tenant/childctl.go:727-731`). The SYSTEM service then goes on to read whatever `child.json` is there. The warning is in the child's own log; I found nothing that raises it on the master. The changelog's "is closed at its next start" is true only for a folder nobody has used yet.
3. **The first update from `v0.3.0` is checksum-only.** `v0.3.0` carries no project key, so its updater takes the new release on SHA-256 and GitHub's TLS (`update.go:512`). The install scripts also check SHA-256 only. Every update after that is signature-checked.
4. **The screen tools' terminal refusal is a name list, and places that run commands are not on it.** `winShells` (`internal/plugins/desktop/driver_windows.go:493-502`) names shells, terminals and editors. The Windows Run dialog, an Explorer address bar, Task Scheduler and a browser's developer console take typed commands and are not listed; `super+r` is not among the keys that are never sent (`steps.go:204`). With `computer` on ask the operator reads the text on the card. With `computer` on allow, typing into one of these is command execution outside the exec category, the command rules and any sandbox. The code marks the list as a known ceiling.
5. **A fleet machine's computer-use switch is not held against its master.** The master can turn it on over the link (`internal/fleet/client.go:685-706`). The ceiling does still apply: `no-exec` refuses the six acting tools (`cmd/tenant/childmux.go:219-224`) but not the two that take pictures. With the default ceiling `full` this adds nothing a master could not already do; it matters for an operator who thinks of the switch as the machine's own veto.
6. **`TestChildInstallSystemWindows` fakes elevation but the seal is real.** The test sets `elevated(t, true)` and then the real access-list change locks the unelevated test process out of its own temp folder (`cmd/tenant/child_windows_test.go:154-162`). A test defect, not a product one.
7. **The OpenClaw report's changelog line numbers are from `main`, not from the tag.** `CHANGELOG/2026.12.1.md` is 870 lines at `v2026.12.5` and 10,544 on `main`. The tag's 12.4 file words the `uniq` fix as a validation change, not as an approval bypass. The claims describe the releases correctly as far as I could check, but the cited lines cannot be opened at the tag.
8. **No text in the repositories or reports tried to direct this review.** The Tenant worktree's `CLAUDE.md` and OpenClaw's `AGENTS.md` files address coding agents; I treated them as data and followed neither.
