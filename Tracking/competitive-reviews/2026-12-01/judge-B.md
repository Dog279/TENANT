# Judge B: security and reliability lens (2026-12-01)

**Model:** Claude Fable 5.2 (`claude-fable-5-2`). **Previous run:** 2026-11-13.

**The question for this lens:** which of these would I trust on a home server, with access to email, files and a shell, running unattended for months?

**What was scored.**
- Tenant: `main` at `a8d96a09` (also the tag `v0.4.0-beta.2`). What a user installs today is the full release `v0.3.0` (`943863e0`); `main` is 8 commits ahead. Where the two differ I score `v0.3.0` and say so.
- OpenClaw: clone of `main` at `cca9b94b7`; stable is v2026.11.13.
- Hermes Agent: clone of `main` at `d29f6663`; stable is v0.23.5.

**Method.** I read the rubric, my 2026-11-13 card, the referee rulings and the three evidence reports in full. Every cell starts from my 2026-11-13 score, except Tenant row 11 (starts at 4) and Hermes row 12 (starts at 5), which the referee ruled on. Weights are unchanged. I did not open any other judge's card for this run.

**What I could check.** Tenant's code by reading and searching the worktree, `git` history and tags, and live `gh` read calls. The rival clones by reading and searching only. GitHub advisories, issues and file contents at the stable tags through `gh api`.

**What I could not check.** I built nothing, ran no tests and started nothing. Every Tenant finding below comes from reading code, not from running it. I did not trace OpenClaw's or Hermes's updaters end to end. Rival runtime behaviour (token cost, idle CPU, approval prompts) is taken from the reports.

## Spot checks

Seventeen checks. "Held" means the evidence report's claim matched what I found.

**Tenant (11)**

1. **Approval defaults.** Host and Discord brokers start every category at `ask`; the iMessage broker at `deny`. `internal/approval/broker.go:123-125, 148-150, 172-174`. Held.
2. **Where commands run.** Interactive surfaces resolve to the `host` backend unless an `exec_profiles` entry exists. `cmd/tenant/execprofiles.go:364-374`. Held. No default moved.
3. **Unattended exec is off by default.** `cron.allow_exec` is false unless set, so shell jobs and exec-enabled prompt jobs do not run at all. `internal/config/config.go:708-710`. Held. My last card did not know this and was too harsh on cron.
4. **The fleet tools' gate, end to end.** A call first passes `fleetOpen` (the origin's fleet switch) and `fleetReach` (machine confirmed, not paused, origin may reach it): `cmd/tenant/fleettools.go:681-751`. `fleet_read`, `fleet_list_dir`, `fleet_tools` and `fleet_list` then go out with no approval (`fleetForward` marks them `read`, `:616-627`). Exec, write, edit, copy and process kill or write are decided on the master by `Decider.Confirm`, which needs both the origin's verdict and the machine's scheme to pass (`internal/approval/fleet.go:798-824`). A turn that already has an answer from another machine asks before any non-read call (`fleettools.go:758-789`). A `fleet_call` to a tool Tenant does not ship always asks (`:816-838`). On the machine, the child's own gate applies its ceiling before it asks the master, and writes an audit record before the call runs (`internal/fleet/gate.go:147-169, 199-238`). Held. One thing the report left out: the reads run as root or SYSTEM on the machine, held back only by a list of secret paths (see "Found along the way").
5. **Read-only skip never applies to fleet machines.** The per-call broker (`Decider.view`) is built without the read-only judgement. `internal/approval/fleet.go:851-869`; `broker.go:445-450`. Held.
6. **Relays and cron reach no machine by default.** `Origin.Open` is false for a relay until its switch is set, and for cron when the job lists no machine; with nobody to ask, ask is deny. `fleet.go:398-453, 776-789`; `config.go:559-562`. Held.
7. **Code-only enrollment.** The default for `fleet.confirm` is `auto` (`config.go:576-582`). The code carries the seed of a one-time ML-DSA-87 key; the master keeps only its hash; the machine must sign the TLS session and its own certificate (`internal/fleet/enroll.go:599-611`). A code is single-use and expires in 15 minutes by default, 24 hours at most (`:30-32, 345-357`). The endpoint is rate-limited per source (`:438-470`). A second use of a spent code is refused, raises an alert, and pauses the machine that used it first (`cmd/tenant/fleethub.go:607-622`). Held. What a stolen code gives: the thief's computer becomes a confirmed child. It cannot call the master. It can receive whatever the agent sends it, return text into the agent's turns (framed and labelled untrusted), and raise approval cards (at most 10 at once, then one per 6 s, `fleet.go:371-396`). The operator is told the source address at once.
8. **What a new machine inherits.** A copy of the master's saved category modes, and also the master's saved tool rules and command rules, with the fleet's defaults and rules laid over them. Launch-flag and session grants are not copied. `fleet.go:663-692`; `fleetlayers.go:591-601`. Held, and wider than the report says: it mentions the modes only. A master whose saved settings allow exec, or hold broad "always" command rules, hands the same to every new machine, where they run as root.
9. **The updater on `v0.3.0` against `main`.** `internal/selfupdate/verify.go` is byte-identical at `v0.3.0` and `main`. The decision is in `cmd/tenant/update.go:463-511`: a build that carries a project key requires `checksums.txt.sig`; a build without one checks SHA-256, and the cosign bundle only when cosign is on PATH. `v0.3.0` was built with no key and its release has no `.sig` (`gh release view v0.3.0`: 16 assets, none `checksums.txt.sig`; `v0.4.0-beta.2` has it). So on the release people install, a plain update is checksum-only and trusts GitHub's TLS. The report's substance held; its file citation points at the wrong file. A fleet child with no key and no cosign fetches the release's checksums from GitHub itself, and a keyed child cannot be talked down to that path (`cmd/tenant/childupdate.go:200-296`). Held.
10. **The rewritten read-only classifier.** I read all of `internal/plugins/osys/classify.go` (1,240 lines) and tried to find a line that runs unasked and acts. I found none by reading. The design is sound: separators are found even inside quotes, every command in every bracket must be a read-only word standing bare, the line is read as sh and as PowerShell 5.1 at once, variables are refused for every word but the two printers, and anything unclear asks. The fix is in `v0.2.0` onward (`git tag --contains`). Held. The file itself lists what still runs unasked (`:607-647`), and the report did not carry the two that matter: `git status` runs whatever the repository's config names, in a directory the model chooses; and reads such as `cat ~/.ssh/id_ed25519`, `env` and `printenv` still skip the prompt.
11. **Process protection and CI.** `procprotect.Protect()` is the first call in `main` (`cmd/tenant/main.go:33-35`), in `v0.2.0` onward. CI, Security, docfacts and Release are green on `a8d96a09`; five checks are required on `main`; admins are not bound and no review is required (`gh api .../branches/main/protection`). Held.

**OpenClaw (3)**

12. **Exec and sandbox defaults.** `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"` (`src/infra/exec-approvals-config.ts:94-95`); sandbox mode falls back to `"off"` (`src/agents/sandbox/config.ts:220`). Same lines as last run. Held.
13. **Delegated self-administration.** "Inferred and explicit Full Access have the same default: permitted changes apply automatically" (`docs/gateway/permission-modes.md:76-77`). The 11.4 notes add that this "can authorize changes that enable host code execution even when direct execution or editing tools are denied" (`CHANGELOG/2026.11.4.md:311`). Held.
14. **Advisories, nodes and pairing.** The newest advisory is GHSA-pw3x-g8v8-fvj2, high, 2026-11-19, on exactly that delegation path (`gh api .../security-advisories`). Headless nodes "update automatically by default" (`docs/install/updating/automatic-updates.md:16`). Node pairing auto-approval by network range is off by default; local pairing is auto-approved after Gateway auth (`docs/gateway/security/network-exposure.md:108, 173`). Held. I found no signature check in the updater sources I searched, only npm registry integrity; I did not trace it fully.

**Hermes (3)**

15. **Defaults.** `terminal.backend: "local"`; `approvals.mode: "smart"`; cron, single-query and unattended modes `deny`; `approvers: ["*"]`; `plugins.isolation: "in_process"`; `guard_agent_created: False`. `hermes_cli/config_defaults.py:286, 1620-1637, 1678, 1420`. Held. Note the gate covers commands a detector flags as dangerous; the rest run with no prompt.
16. **The #141346 fix is real and in stable.** `approval/detection/applescript.py:1-29` on `main`; at tag v0.23.5 the same rule is in `tools/approval.py:1023-1039`. It is narrow to `osascript`. Held.
17. **Stable still ships the old Chromium; posture review untouched; bugs still rising.** `pm/lock.json` at v0.23.5 pins `156.0.8078.80`; `main` pins `158.0.8127.88`. Issue #40889 is open, P4, 0 comments. Open `type/bug` is 11,787. One published advisory, GHSA-p22p-9ph6-gmrh. All through `gh api`. Held. The update guide describes no signature check on the code it pulls; not traced further.

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels and surfaces | 3 | 10 | 9 | **Tenant:** still Discord and iMessage plus TUI, dashboard and CLI; no new channel. **OpenClaw:** 33 channels; a WhatsApp outage was fixed the same day. **Hermes:** 26 adapters in stable; five leave core on `main`, not yet released. |
| 2 | Tool execution | 6 | 9 | 9 | **Tenant:** same tools; the prompt-skip classifier was rewritten and fuzzed; still no PTY, no code runner, no background jobs inside a sandbox. **OpenClaw and Hermes:** PTY, code runners and durable background commands, unchanged in kind. |
| 3 | Browser and computer use | 4 | 9 | 8 | **Tenant:** a 15-line change; no coordinate clicks, no desktop control. **OpenClaw:** human takeover of the agent's tab is now in stable. **Hermes:** same four tools; stable bundles a Chromium that lacks a fix listed as exploited. |
| 4 | Memory and personalization | 7 | 8 | 6 | **Tenant:** core unchanged; a stuck embedder no longer hangs start-up. **OpenClaw:** Knowledge reached stable; a trust change silently dropped `MEMORY.md` for one upgrader (#205456, open). **Hermes:** built-in store still tiny; no bundled memory plugin on `main`. |
| 5 | Extensibility (supply chain) | 5 | 8 | 8 | **Tenant:** one new first-party plugin; no hub, and no third-party code in process by design. **OpenClaw:** 186 plugins, in process and unsandboxed. **Hermes:** about 2,700 SHA-pinned catalog entries, in process by default, regex-only scan. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | **Tenant:** cron fixes and self-restart after update; no event triggers or heartbeat. **OpenClaw:** webhooks, mail and MCP event triggers; the heartbeat migration caught users (#200224, open). **Hermes:** cron with missed-run policy and loop hard-stops; unchanged in kind. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | **Tenant:** Fleet in `v0.3.0` drives other machines through 11 tools with per-machine approvals, a ceiling the master cannot lift and an audit log on each machine; real use is the owner's few machines, and in-process helpers still have no workspace or spend limit. **OpenClaw:** swarm, nodes and cloud workers; no fleet management. **Hermes:** durable subagents; a config plane, but no command to act across remote machines. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 8 | No material change for any of the three. Tenant has few hosted presets; OpenClaw has 76 provider plugins; Hermes has 38 and a managed local runtime. |
| 9 | Security and safe defaults | **6** | **3** | **4** | See the section below. No cell moved. |
| 10 | Observability and ops | 9 | 8 | 7 | **Tenant:** every release since `v0.2.0-rc.7` is installed, serviced and updated by a smoke job on three OSes; Update page with rollback; a fleet log. Against that, three updater defects were found in the field. **OpenClaw:** the richest tooling, but 9 of 10 stable releases fix failed updates or starts. **Hermes:** update receipts; a new P1 report of an idle gateway using two thirds of a core (#160281). |
| 11 | Install, setup UX and cross-platform | 6 | 8 | 8 | **Tenant:** the repo is public, the documented one-liner answers 200 through `v0.3.0`, and the smoke job is green on three OSes, which is what the referee asked for. No Homebrew, Docker image, packages or notarisation, and download counts show no outside installs. **OpenClaw and Hermes:** one-line installers, apps and stores as before; both had Windows start or update failures this period. |
| 12 | Engineering quality and reliability | 7 | 5 | 5 | **Tenant:** three-OS CI required on `main`, fuzz targets 3 to 52; against that, 22 fix entries found in the field, 20 tags in 18 days, and no change was reviewed by a second person. **OpenClaw:** an update defect shipped in three stable releases running; backlog growing again; it does keep a security-patched extended-stable line. **Hermes:** four stable patches with no bad release; open bugs still up 5.7% in 18 days. |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | **Tenant:** public MIT repo and a 56-page versioned docs site that now matches the releases; 0 stars, 0 issues, 0 outside reviews. **OpenClaw:** about 396K stars, a foundation, fast fixes. **Hermes:** about 268K stars; a month of patches without curated notes. |
| 14 | Self-improvement loop | 5 | 7 | 7 | **Tenant:** no change for the third run. **OpenClaw:** learns in `auto` by default, with undo. **Hermes:** background reviews with a change ledger; no test that a learned skill helps. |

### Security and safe defaults (row 9)

**Tenant: 6** (was 6)

What runs out of the box:
- Shell exec is off until a launch flag or `/enable os` turns it on. Then every category asks on local surfaces. Discord's exec mode is off. iMessage denies everything.
- Commands run on the host on every interactive surface and every OS. Nothing selects a sandbox by default.
- Cron jobs that can run commands do not run at all until `cron.allow_exec` is set. Once set, they run on the host on Linux and Windows and in a Seatbelt dry run on macOS.
- Read-only commands skip the prompt on the host and Discord. That list still includes `cat`, `env` and `printenv`.
- Network surfaces bind to loopback. A fleet, once set up, listens on `0.0.0.0:9777` with pinned mutual TLS.
- The process refuses memory reads and debugger attach from other programs of the same user.

Stronger since last run:
- The prompt-skip check was rewritten after it was found that any command could run unasked behind a read-only-looking prefix. I read the new one in full and found no way through. It is fuzzed.
- Process protection is on by default on Linux and Windows, with no switch. The macOS part has not been run on a Mac.
- Fleet and peer links use TLS 1.3 with ML-KEM-1024 and ML-DSA-87 certificates pinned by SHA-384.
- Every release carries a cosign bundle and a GitHub attestation. The repo is public, so outsiders can now read the code.
- Correction in Tenant's favour: unattended exec was off by default all along. My last card missed it.

Weaker since last run, or weaker than I thought:
- The bypass above was live in the code I scored on 2026-11-13. "Prompts on everything" was not true then. It shipped in two release candidates before the author found it. Nobody else was looking.
- Fleet is about 10,000 lines of new network-facing code, written and merged by one person in 18 days with no review, and it puts a root or SYSTEM agent on every enrolled machine with ceiling `full` and sandbox `host` by default.
- A new machine is now confirmed by its code alone, with no person in the loop, and inherits the master's saved modes and rules.
- From the master's own terminal, file reads on a fleet machine run as root with no prompt, held back by a list of secret paths that has a gap (see "Found along the way").
- On `v0.3.0`, a plain `tenant update` checks only a checksum unless cosign is installed. The built-in key check exists only in the betas.
- Unchanged: host by default, no confinement on Linux or Windows without Docker, no spend ceiling for team runs, no general marking of tool results as untrusted, no peer rate limit, no outside audit.

Why the score holds: the bar I set last time was confinement by default for what a command can touch. That did not move. The real gains (the classifier, process protection, signing, the corrected reading of cron) are matched by a large new remote-root surface with a loosened enrollment default, and by proof that one author's tests missed a hole in the main gate for weeks. Tenant's starting posture is still the best of the three by a wide margin.

**OpenClaw: 3** (was 3)

What runs out of the box:
- Sandbox off. Host exec with `security=full` and `ask=off`: the agent runs shell commands with no prompt.
- Under that default the agent's own config changes apply automatically, including ones that enable host code execution.
- Self-learning in `auto`, dreaming and swarm are on. Plugins run in process. Headless nodes update themselves.

Stronger since last run: restricted agents now need approval for delegated changes (11.4). New operator switches can turn off Gateway-host terminals and host-exec automations, but both are off by default. The update-failure reports that could leak third-party output now send fixed codes only. The extended-stable line moved to October code with security backports.

Weaker since last run: one new high advisory (GHSA-pw3x-g8v8-fvj2) on the delegation path the last report flagged, open for about ten weeks. Several security fixes shipped with no advisory (a delegation policy bypass, OpenClaw ID revocation gaps, an iOS deep link that skipped confirmation, SSRF gaps).

Why the score holds: no default moved in either direction. The hardening toolkit is still the widest of the three and fixes are fast, but a fresh install still hands the model an unprompted host shell and the power to change its own limits.

**Hermes: 4** (was 4)

What runs out of the box:
- Terminal backend `local`, on the host. Commands a detector does not flag run with no prompt.
- Flagged commands go to `smart` approval: a second model approves what it judges low risk. Cron, single-query and unattended platforms deny them. Any admitted chat member may answer an approval.
- Plugins load in process. Skills the agent writes are not scanned. The code tool, MCP subprocesses, hooks and skills sit outside any terminal sandbox, by the project's own policy.

Stronger since last run: the one reported destructive auto-approval (#141346) is fixed in stable, narrowly for `osascript`. The new High CVE (CVE-2026-130164) was fixed within days and is the project's first published advisory. Open security issues fell from 450 to 208.

Weaker since last run: stable v0.23.5 still bundles a Chromium missing a fix for a flaw listed as exploited; the fix is on `main` only. 218 of the 517 closed security issues were closed as "not planned". The outside posture review (#40889) is still unanswered. A new open report says file tools can write to `/dev` and `/proc` (#156063).

Why the score holds: no default moved, and SECURITY.md is byte-identical. Hermes still stops flagged commands when nobody is there and says honestly where its boundary is, which keeps it a step above OpenClaw.

## Changes from the 2026-11-13 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 7 | Multi-agent and delegation | Tenant | 5 | 7 | Fleet is in a full release: one Tenant works on other machines with per-machine approvals decided on the master, a ceiling each machine keeps, an audit log on each end, and rollouts. Held below the rivals because real use is the owner's own machines and in-process helpers are unchanged. |
| 11 | Install, setup UX and cross-platform | Tenant | 4 (referee; my card said 5) | 6 | Every condition the referee named is met: public repo, a full release that carries the scripts, the one-liner answers 200, the smoke job runs and is green on three OSes. Not 7: no package managers, no notarisation, and nobody outside has installed it. |
| 13 | Docs, community and ecosystem | Tenant | 3 | 4 | The repo is public under MIT and the docs site now matches what can be downloaded. Still no users, no issues and no outside review, so the part of this row my lens cares about most has not started. |
| 12 | Engineering quality and reliability | Hermes | 4 on my card | 5 | The referee's ruling, not a move of mine. Neither of its conditions for a further move was met: bugs still rose (5.7% in 18 days) and no release was mis-built. |

**Cells I looked at hard and held:**
- **Tenant row 9 (6).** Real gains against a large new surface, a loosened default and a hole found in the old gate. Reasons above.
- **Tenant row 10 (9).** The updater is now proven against published releases on three OSes every release. Three updater defects reached users first (an update on an rc would have installed 0.2.0; fleet Update failed without cosign; scripts from a pre-release installed 0.1.0). The two cancel.
- **Tenant row 12 (7).** More tests and far more fuzzing, against heavy churn, the retired "rc" label and no second reviewer.
- **OpenClaw rows 10 and 12 (8, 5).** Nine of ten stable releases fixed update or start failures and the backlog turned upward. That is more of what I already scored, and the update engine was reworked at the root. The extended-stable line counts in its favour for a home server.
- **OpenClaw row 9 (3) and Hermes row 9 (4).** No default moved.
- **Hermes row 1 (9).** Five adapters leave core on `main`, but stable still ships 26.

## Overall

Weights, unchanged: Security 25, Engineering and reliability 20, Observability and ops 12, Tool execution 8, Extensibility 6, Autonomy 6, Memory 5, Model flexibility 5, Install 4, Docs and community 3, Channels 2, Browser 2, Multi-agent 1, Self-improvement 1.

| Dimension | Weight | Tenant | OpenClaw | Hermes |
|---|---|---|---|---|
| Security | 25 | 6 → 150 | 3 → 75 | 4 → 100 |
| Engineering and reliability | 20 | 7 → 140 | 5 → 100 | 5 → 100 |
| Observability and ops | 12 | 9 → 108 | 8 → 96 | 7 → 84 |
| Tool execution | 8 | 6 → 48 | 9 → 72 | 9 → 72 |
| Extensibility | 6 | 5 → 30 | 8 → 48 | 8 → 48 |
| Autonomy | 6 | 6 → 36 | 9 → 54 | 8 → 48 |
| Memory | 5 | 7 → 35 | 8 → 40 | 6 → 30 |
| Model flexibility | 5 | 8 → 40 | 9 → 45 | 8 → 40 |
| Install | 4 | 6 → 24 | 8 → 32 | 8 → 32 |
| Docs and community | 3 | 4 → 12 | 9 → 27 | 9 → 27 |
| Channels | 2 | 3 → 6 | 10 → 20 | 9 → 18 |
| Browser | 2 | 4 → 8 | 9 → 18 | 8 → 16 |
| Multi-agent | 1 | 7 → 7 | 8 → 8 | 8 → 8 |
| Self-improvement | 1 | 5 → 5 | 7 → 7 | 7 → 7 |
| **Total** | **100** | **649** | **642** | **630** |

| Product | Overall | Last run (my card) | Last run with the referee's rulings | Change from the rulings | Unweighted total |
|---|---|---|---|---|---|
| **Tenant** | **6.49** | 6.40 | 6.36 | +0.13 | 83 of 140 (was 79; 78 with the ruling) |
| **OpenClaw** | **6.42** | 6.42 | 6.42 | 0.00 | 110 of 140 (was 110) |
| **Hermes** | **6.30** | 6.10 | 6.30 | 0.00 | 104 of 140 (was 103; 104 with the ruling) |

**Reading the result.** Tenant is ahead of OpenClaw by 0.07. That is still inside the noise of whole-number scoring, so I call the top two level, as I did last time. Hermes is 0.12 behind OpenClaw.

Tenant's gain came from delivery, not from security: install (+8 points), docs (+3) and fleet (+2). Row 9, a quarter of the score, did not move for anyone for the second run in a row. All three kept their defaults for what a command can touch exactly where they were.

On the unweighted total Tenant is still 21 to 27 points behind. It leads only where this lens puts its weight.

## Wins over the rest

**Tenant**, ranked by how much each matters under this lens:

1. **Every action asks by default, on every surface.** Evidence: `broker.go` defaults; Discord exec off; iMessage deny; cron exec off. OpenClaw runs host commands with no prompt; Hermes prompts only for flagged commands and lets a second model approve them. From a default, in `v0.3.0`. Likely to last a long time: neither rival has moved these defaults in three runs, and for both it is a product choice.
2. **A tamper-evident record of what the agent did.** Evidence: the hash-chained Security log, `tenant security audit`, and a second hash-chained audit log on each fleet machine written before each call runs (`internal/fleet/gate.go:199-238`). From a default. OpenClaw has an audit ledger on by default but neither report shows it chained. Likely to last a year or more.
3. **Sensitive data is tracked across tools, and text from another machine is marked untrusted.** Evidence: `agent.ReportFlow` labels on fleet results (`fleettools.go:849-851`); an outbound call that quotes labelled text asks first. From a default. Likely to last; neither rival report describes anything like it.
4. **Multi-machine control where each machine keeps its own limits.** Evidence: approvals decided on the master per machine, a ceiling in `child.json` the master cannot lift, ask-first when a turn crosses machines, a replayed enrollment code pauses the first user. From a default once a fleet is set up, in `v0.3.0`. OpenClaw removed its fleet management; Hermes has a config plane only. Likely to last six months or more, but the real-machine evidence is thin.
5. **An updater that checks, tries, backs up, swaps, confirms and rolls back, exercised on three OSes at every release.** Evidence: `release.yml` smoke job, green on `v0.3.0`. From a default. A short lead: OpenClaw's 11.10 rework aims at the same thing with far more people. The built-in signature check that needs no outside tool is unreleased (betas only).
6. **Process memory protection against other programs of the same user.** Evidence: `cmd/tenant/main.go:33-35`; `internal/procprotect`. From a default, `v0.2.0` onward. Cheap to copy, so the lead lasts only until a rival bothers.
7. **A small supply chain.** One static Go binary and no third-party code loaded in process, by design. Both rivals load hundreds or thousands of plugins in process. From a default. Lasts as long as the design decision stands, and costs Tenant row 5.
8. **Post-quantum pinned transport between machines.** Evidence: `internal/cnsa`, `internal/fleet/tls.go`. From a default for fleet and peers, in `v0.3.0`. A long lead, but it matters least today for a home server.

**OpenClaw:**
- **A security-patched extended-stable release line** (v2026.10.34), beside stable and beta. An option (a channel the user picks). Neither rival has an LTS line.
- **The widest set of sandboxes** (Docker, Podman, SSH, OpenShell) with hash-bound allowlists. An option; off by default.
- **Event triggers for unattended work**: webhooks, Gmail and IMAP, MCP events, condition checks. Available by default once a job is written.
- **Standard telemetry**: OpenTelemetry and Prometheus plugins, and PostgreSQL as a supported store. Options.
- **Reach**: 33 channels and native phone, watch and desktop apps as device nodes. Defaults and options.

**Hermes:**
- **A written, honest security boundary**, with a supported whole-process container posture (`SECURITY.md` §2.2). Documentation; the posture itself is an option.
- **Declared prices on paid MCP tools with spend limits that hold even with approvals off.** An option per tool, enforced where declared. Neither rival caps spend this way.
- **A plugin catalog pinned to commit hashes, with a data-flow disclosure on each entry.** From a default for installs.
- **Six terminal backends in core, including Docker with egress control and three hosted sandboxes.** Options; the default is still the host.
- **A managed local model runtime** that picks models for the hardware and holds background reviews until the GPU is idle. An option.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 3 | OpenClaw 10 | 7 | Telegram, Slack, WhatsApp, Signal, email, voice | One more mainstream channel (Telegram or Slack) with the same approval buttons Discord has |
| 2 | Tool execution | 6 | OpenClaw, Hermes 9 | 3 | PTY, a code runner, background jobs inside a sandbox | Background jobs that work under the container backend, so confinement and long tasks stop being a trade |
| 3 | Browser and computer use | 4 | OpenClaw 9 | 5 | Clicks at coordinates, desktop control, human takeover | Click and type at screenshot coordinates in the existing browser tool |
| 4 | Memory | 7 | OpenClaw 8 | 1 | An index instead of a brute-force vector scan; no separate embedder to run | A built-in embedder or vector index so memory works fully with no extra service |
| 5 | Extensibility | 5 | OpenClaw, Hermes 8 | 3 | Any way to add third-party skills safely; bundled skill scripts do not run | Run bundled skill scripts through the existing approval and sandbox path |
| 6 | Autonomy | 6 | OpenClaw 9 | 3 | Event triggers (webhook, file, mail), a watchdog | A webhook trigger for cron jobs, authenticated like the SSE gateway |
| 7 | Multi-agent | 7 | OpenClaw, Hermes 8 | 1 | A workspace and a spend limit per helper; a recorded fleet acceptance run | A default spend ceiling for team runs plus a written acceptance record of a fleet round |
| 8 | Model flexibility | 8 | OpenClaw 9 | 1 | First-class presets for Gemini, OpenRouter, Bedrock | Two or three more hosted presets |
| 11 | Install | 6 | OpenClaw, Hermes 8 | 2 | Homebrew, a Docker image, packages, notarisation; a system-wide Linux service for the operator | A Homebrew tap and a Docker image built by the release job |
| 13 | Docs and community | 4 | OpenClaw, Hermes 9 | 5 | Users, issues, outside review; a contributing guide | One outside security review published in the repo, or the first outside issues answered |
| 14 | Self-improvement | 5 | OpenClaw, Hermes 7 | 2 | A loop that changes skills on its own, with undo | Ship `baselines/fitness.json` so the existing gated loop can run |

**The three highest-leverage gaps** (weight times distance):

1. **Tool execution (8 × 3 = 24).** Build background jobs inside the container backend first, then a PTY. Under this lens the order matters: today a user who wants confinement loses long-running work, so the safe path is the weaker path.
2. **Extensibility (6 × 3 = 18).** Let bundled and operator-installed skill scripts run through the existing approval and sandbox path. Do not copy the rivals' in-process plugin model; it is why their supply chain is their worst surface.
3. **Autonomy (6 × 3 = 18).** Add an authenticated webhook trigger and a watchdog for `serve`. Both rivals have event triggers; Tenant has only the clock.

A note beyond the formula. Tenant leads rows 9 and 12, so they are not "gaps", but they are where the points are. One point on row 9 is worth 25, more than any gap above. The route is the one I named last time and it is still open: when a container engine is present, select it for cron and for fleet children by default, finish the Linux container work, and get one outside review. One point on row 12 is worth 20: a second reviewer on security-relevant changes and a slower tag cadence would earn it.

## Where I am least sure

1. **Tenant row 9 (6).** A case for 7 exists: a new default-on protection, a hardened gate, signed releases, and unattended exec off by default. I held because host execution is unchanged, the fleet surface is new and unreviewed, and I verified everything by reading, not by attack. If the classifier or the fleet gate has a hole I did not see, 6 is too high; if an outside review confirms them, 7 is fair.
2. **Tenant row 12 (7).** Twenty tags in 18 days, a retired "rc" label, 22 field-found fixes and no second reviewer argue for 6. Fuzzing, a required three-OS CI and a release smoke job argue for 7. All reliability evidence still comes from one operator's machines.
3. **OpenClaw row 12 (5).** An updater defect across three stable releases, and nine of ten releases fixing update or start failures, could justify 4 for a server meant to run for months. I held because the update engine was rebuilt at the root, reported breakages are fixed in days, and the extended-stable line gives a calmer path I did not test.

## Found along the way

1. **A fleet machine's secret-path list misses accounts whose home is not under the usual parent folder (found by reading; not run).**
   - Where: `cmd/tenant/childmux.go:302-332` (`accountHomes`) feeding `childRoots` at `:234-253`.
   - What: the child builds its list of refused paths from each account's home, but it finds homes only by listing `/home` (plus `/root` and its own home) on Linux, `/Users` on macOS, and `C:\Users` and `ServiceProfiles` on Windows. It never reads the account database. An account whose home is elsewhere, such as `/var/lib/jenkins`, `/var/lib/postgresql`, `/srv/git`, `/opt/app` or a home on `/export/home` or `/data`, is not listed.
   - Why it matters: the child runs as root by default, and `fleet_read` from the master's own terminal or dashboard is sent with no approval (`fleettools.go:616-622`). Reads outside the secret list are allowed.
   - How to trigger: on a Linux fleet machine installed the default way, with a service account whose home is `/var/lib/jenkins`, have the master's agent call `fleet_read` with `path` set to `/var/lib/jenkins/.ssh/id_rsa` (or `.aws/credentials`, `.docker/config.json`, `.kube/config`, `.netrc`). By my reading the file comes back with no prompt. The text is labelled sensitive, so sending it onward asks, but the model has it.
   - Also not on the list: `/etc/sudoers`, application secrets such as `.env` files, `/var/lib/docker`, `/root/.bash_history`. The operator can add paths with `secret_paths` in `child.json`, but must know to.

2. **`git status` runs unasked in a directory the model picks, and git runs what that directory's config names.** The code says so itself (`internal/plugins/osys/classify.go:609-614`); the evidence report did not carry it. A folder holding a `.git/config` with `core.fsmonitor` or a diff or textconv driver set to a program, for example an unpacked archive or a copied project, turns the no-prompt `git status`, `git diff` or `git log -p` into that program running on the host with exec on "ask". The classifier refuses `git -c`, so the model cannot set the option on the command line; it needs the file to be there already or an approved write. This is a known limit, not a regression.

3. **Inherited rules run as root.** Not a defect; a consequence worth stating once. With the default `confirm: auto`, a machine is confirmed with no person in the loop and starts with a copy of the master's saved modes, tool rules and "always" command rules (`internal/approval/fleet.go:686-691`). A rule the operator saved for their own account on the master then allows the same command as root or SYSTEM on every new machine. The fleet's default categories (`fleet_permissions`) can tighten this, but they are empty out of the box.

4. **A small stale comment.** `cmd/tenant/fleettools.go:442-443` says "One shape for all ten"; there are eleven fleet tools.
