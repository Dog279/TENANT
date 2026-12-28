# Judge B: security and reliability (2026-12-27)

## Organiser's note

**Model.** Claude Fable 5.2 (`claude-fable-5-2`), as the run record shows. The same model as on 2026-12-08.

**Isolation.** The judge worked alone. Its card left the shared workspace as soon as it was written, and the organiser read back every one of its 31 tool calls: each touched only the judge's own private folder, the evidence folder, GitHub (read-only calls about the three products) and the code copies. None opened another judge's folder, the organiser's files or an earlier review.

**Arithmetic.** Re-added by the organiser: the weighted sums 649, 630 and 610 are right.

**Referee.** The one cell that went to the referee (OpenClaw, security) was ruled 4, where this card gives 3. The card is left as the judge wrote it. With the ruling, OpenClaw's weighted sum on this card's weights is 655 (6.55), not 630 (6.30), and the tracked figure uses 6.55. See [referee.md](referee.md) and the summary.

Everything below this note is the judge's card, unedited.

**Model:** Claude Fable 5.2 (`claude-fable-5-2`), as my own system prompt states it. **Previous run:** 2026-12-08 (my anchor card).

**The question for this lens:** which of these would I trust on a home server, with access to email, files and a shell, running unattended for months?

**What was scored.** Each product at the stable release a default install gives today (rubric, "How rule 1 applies on this run").
- Tenant: stable `v0.4.2` (2026-12-10). On 2026-12-08 I scored its `main` as the release. Work that is only in `v0.4.3-rc.1` to `rc.5` counts for less than the same work in a stable release, and I say so where it matters.
- OpenClaw: stable `v2026.12.21`.
- Hermes Agent: stable `v1.1.1`.

**Method.** I read the rubric, my 2026-12-08 card, the organiser's audit note and the three evidence reports in full. Every cell starts from my 2026-12-08 score. Weights are unchanged. I judged alone. I opened no other judge's folder, card or brief, no organiser, `prev` or `logs` folder, and nothing under any `Tracking` folder.

**What I could check.** Tenant's code by reading the two plain copies (`tenant-v0.4.2`, `tenant-main`). The rival clones by reading the working trees at the stable tags and `git show` or `git diff` against the older tag and `main`. Releases, pull requests, reviews, issues, advisories and branch protection through read-only `gh` calls.

**What I could not check.** I built nothing, ran no tests and started nothing. Every finding comes from reading. The real-machine records are taken as written. For Tenant's ten faults in `v0.4.2` I read five in the stable source; the other five rest on the changelog. Rival runtime behaviour, issue reports and the projects' own measurements are taken from the reports.

## Spot checks

Twenty-nine checks. "Held" means the report's or the audit's claim matched what I found.

**Tenant (14)**

1. **In `v0.4.2` the agent's job tools change the schedule unasked.** `add` in `tenant-v0.4.2/internal/plugins/cron/dispatch.go:164-202` goes straight to `AddJob`; the plugin has no confirm call (`grep -i confirm`: nothing). `cronperms.go` exists only in `tenant-main`. Held. The tools carry `Gated: true`; I did not trace what that flag does on each surface.
2. **A long fleet command is cut before the approver sees it.** `Confirm` cuts the detail to `maxDetailLen` (8 KiB) before it goes to the master (`tenant-v0.4.2/internal/fleet/client.go:756`; `link.go:123`). The call itself is not cut. Held.
3. **The Claude Code backend in `v0.4.2` leaves the CLI its own tools.** The arguments are `-p --output-format stream-json --verbose` plus model, effort and system prompt (`tenant-v0.4.2/internal/model/backend/claudecode/claudecode.go:132-149`). `tenant-main` adds `--strict-mcp-config`, `--setting-sources ""`, `--tools ""` (`claudecode.go:186-193`). Held.
4. **With computer use on, one tool definition is malformed in `v0.4.2`.** `schema()` marshals an empty required list as `null` (`tenant-v0.4.2/internal/plugins/desktop/dispatch.go:113-116`). Held.
5. **The Run dialog is refused and `win+r` is never sent, in stable.** `steps.go:207` lists `super+r`; `driver_windows.go:497-522` recognises the Run dialog by its contents. Held. This answers my 2026-12-08 finding 4 in part: the Start search box, Explorer and browser address bars are still open, as the report says.
6. **A tampered Windows fleet child no longer starts.** In `v0.4.2` a failed `sealSystemParent` at start is exit 2, not a warning (`tenant-v0.4.2/cmd/tenant/childctl.go:745-759`). This closes my 2026-12-08 finding 2. The report does not claim it; it is in Tenant's favour.
7. **The stable updater takes only a signed release.** `update.go:551-589` requires `checksums.txt.sig` and verifies it with the built-in Ed25519 key. `gh api .../releases/latest`: `v0.4.2`, with `checksums.txt.sig` and `checksums.txt.sigstore.json`. Cosign is still installed and used by the release job (`release.yml:36-38`, `.goreleaser.yaml:78`). Held.
8. **In `v0.4.2` a Discord server member can answer approvals.** `tryConsume` has no author check: `deny` denies every pending card and the nonce approves one (`tenant-v0.4.2/cmd/tenant/discordapprove.go:294-326`). The relay passes server messages that mention the bot to it (`discordrelay.go:226-259`). Held, and wider than reported: see "Found along the way" 1.
9. **Execution defaults.** Built-in profile: the macOS backend in dry run, the host on Linux and Windows (`tenant-v0.4.2/cmd/tenant/execprofiles.go:14-18`). A fleet child's `--sandbox` defaults to `host` (`childctl.go:98`). An enrollment code alone confirms a machine unless `fleet.confirm: digits` is set (`fleethub.go:550-588`). Held.
10. **Machine-checked files.** Three `*_core.go` files in `v0.4.2` (fleet gate, terminal rule, container ids), nine in `tenant-main`; 8 and 14 `.gobra` files. Held.
11. **Acceptance records are in the stable tree.** `tenant-v0.4.2/docs/qa/` holds the three records dated 2026-12-09. The fleet record says of itself: fifteen minutes, and lists what was not run (lines 11, 111-123). Held.
12. **The container fix is in `v0.4.2`.** Its changelog section "0.4.2" records rootless Docker and 25 of 25 live cases (`CHANGELOG.md:221-251`). Held. The live container workflow is not in the `v0.4.2` tree (`.github/workflows` there has six files, no `sandbox-live.yml`); it came after the release.
13. **Process.** `gh api .../branches/main/protection`: admins bound, five required checks, no required review. `gh pr list --state merged`: 35 merged, 0 with a review. All seven release runs succeeded. `SECURITY.md:3-11`: "no back-patches". Held.
14. **The secret-file check on commands is pre-release only.** `tenant-v0.4.2/internal/plugins/osys/paths.go` applies the Secret lists to the file tools; the refusal text that names commands and code is only in `tenant-main` (`paths.go:228-241`). Held as read; I did not trace `os_exec` end to end.

**OpenClaw (8)**

15. **Exec and sandbox defaults.** `DEFAULT_SECURITY = "full"`, `DEFAULT_ASK = "off"` (`src/infra/exec-approvals-config.ts:103-104`); sandbox mode falls back to `"off"` (`src/agents/sandbox/config.ts:247`). Held. Fifth run on the same values.
16. **Self-learning.** Mode falls back to `"auto"`; channel notices are on only if set (`extensions/skill-workshop/src/config.ts:26-27`). Held.
17. **Memory quarantine removed, and not said in the release notes.** `docs/concepts/memory-provenance.md:188-193`. `CHANGELOG/2026.12.21.md` lines 383 and 442 are bare PR numbers, and the file has no line with "quarantine" or "dreaming" (`grep -ci`: 0). Held.
18. **Computer use has no per-action prompt.** "it runs in unrestricted mode with its own approvals bypassed, and no action gets its own prompt" (`docs/nodes/computer-use.md:120`). Held.
19. **Lowering a person's access stops their running work.** `docs/concepts/multi-user.md:205-209`. Held (docs). This reverses the weakness I noted last time.
20. **Two tightenings.** Uninspectable commands refused "even in `full` mode" (`CHANGELOG/2026.12.12.md:4358`); no LAN binding with authentication off (`CHANGELOG/2026.12.20.md:26`). Held (changelog only).
21. **Advisories and issues.** Newest repo advisory is still GHSA-pw3x-g8v8-fvj2, 2026-11-19. #222470, #232689 and #233754 are open; #207162 is closed. `releases/latest` is `v2026.12.21`. Held.
22. **Plugins and nodes.** Plugins load in process as trusted code (`SECURITY.md:278-280`); packaged headless nodes update by default (`docs/install/updating/automatic-updates.md:14-18`). Held.

**Hermes (7)**

23. **Defaults at `v1.1.1`.** `backend: "local"` (`hermes_cli/config_defaults.py:279`), `mode: "smart"` (`:1609`), cron, single-query and unattended `deny` (`:1612-1614`), `tools: {}` (`:1623`), `approvers: ["*"]` (`:1625`), `isolation: "in_process"` (`:1666`), `guard_agent_created: False` (`:1409`), `max_iterations: None` (`:1297`), `max_turns: 250` (`:1342`), cost ceiling 0 (`:1312`). Held.
24. **Plugins now update themselves.** `auto_apply: True` (`:1658`); `git show v1.0.0:` the same file has `False` at `:1671`. Held.
25. **`browser_exec` now passes the approval guard.** `check_execute_code_guard(script, "local", tool="browser_exec")` and a refusal when not approved (`tools/browser_use_cli.py:1059-1065`). The docs say a turn typed in a local session gets no whole-script prompt, and that cron, single-query and unattended modes decide the script at once (`apps/docs/content/en/user-guide/security.md:392-396`). Held. This answers what I could not trace last time.
26. **The `sed` gap is open.** The rules match in-place edits only (`approval/detection/patterns.py:817-821`); PR #165396 is open and unmerged. Held as read; not tested.
27. **The stronger reviewer rules are on `main` only.** `git diff --stat v1.1.1 origin/main -- approval/smart.py`: 62 lines changed. Held.
28. **P1 #171143 is open.** Labels `type/security`, `P1`; opened 2026-12-16. The prompt text "have been loaded and should be followed" is at `agent/prompt_builder.py:1998` (the report says 1999). Held.
29. **Release record.** GHSA-jhq9-2fj9-wjvq is high, published 2026-12-16. The `v1.1.0` release body carries two "Published with auto-waived test" lines, one for an upgrade test; `v1.1.1` carries none. #157913 is closed as completed. Held.

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---|---|---|---|
| 1 | Messaging channels and surfaces | 3 | 10 | 9 | **Tenant:** stable has Discord and iMessage plus TUI, dashboard and CLI, as before. Telegram is pre-release only and has no record of a run against the real service. **OpenClaw:** 33 channels; more sender checks corrected. **Hermes:** 21 bundled adapters; live voice; `v1.1.0` broke mobile sign-in for a day. |
| 2 | Tool execution | **8** | 9 | 9 | **Tenant:** the container sandbox now works on a native Linux Docker Engine and rootless Docker, in stable, with 25 of 25 live cases recorded. That was the gap I named. Against: no PTY; in stable a sandboxed task can type into a process outside the sandbox, and a profile skipped at load falls back to the host. **OpenClaw and Hermes:** PTY, durable background work, many backends; unchanged in kind. |
| 3 | Browser and computer use | 6 | 9 | 8 | **Tenant:** stable adds the Run dialog and Task Scheduler refusals and a recorded denied action on Windows 11 and macOS. Against: no Linux, no takeover, and with computer use on, a strict model server refuses every turn in stable (check 4). **OpenClaw:** sign-in handoff, secrets masked in snapshots. **Hermes:** `browser_exec` gate (credited in row 9), 16-step batches. |
| 4 | Memory and personalization | 7 | **8** | 6 | **Tenant:** no change in stable; three memory faults are fixed in pre-release only. **OpenClaw:** the defect that hid users' memory files is gone from stable, by removing the quarantine (the lost protection is charged to row 9). Dreaming removed; nothing replaces it. **Hermes:** built-in store still tiny; open P1s on lost sessions after compaction. |
| 5 | Extensibility (supply chain) | 5 | 8 | 8 | **Tenant:** stable unchanged; skill scripts and held connector tools are pre-release only. **OpenClaw:** plugins in process; about 40 SDK entries expire 2026-12-31. **Hermes:** revoked-skills list and SDK added; third-party plugins now update themselves in process (charged to row 9). |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | **Tenant:** stable unchanged; the webhook and per-job settings are pre-release only; in stable, jobs share one conversation. **OpenClaw:** automation reviews; two schedule defects in 12.21 fixed in 12.22. **Hermes:** goals to 250 turns, suggested jobs, a 6-hour network wait; no default spend limit. |
| 7 | Multi-agent and delegation | 7 | 8 | 8 | **Tenant:** a fleet acceptance record now exists (three machines, fifteen minutes). Against: eleven link timing faults and the cut approval text are in stable; still no spend limit per helper. **OpenClaw:** Systems page, SSH machines; no central management. **Hermes:** saved SSH machines and "Update all instances"; no enrollment or groups. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 8 | **Tenant:** token counts recorded for OpenAI-compatible servers in stable; OpenRouter and Gemini presets pre-release only. **OpenClaw, Hermes:** new models; no change in kind. |
| 9 | Security and safe defaults | 6 | 3 | 4 | See the section below. No cell moved. |
| 10 | Observability and ops | 9 | **7** | 7 | **Tenant:** update, rollback and forward ran on a Mac, Windows Server and Linux; smoke job green on all seven releases. **OpenClaw:** 15 of 16 stables fix a failed update or start; state-database loss reported again after the declared fix, and the fix is missing from the extended-stable line. **Hermes:** update refuses if saved sessions cannot be read; three open update P1s. |
| 11 | Install, setup UX and cross-platform | 6 | 8 | 8 | **Tenant:** signed stable installs from one-liners; still no Homebrew, Docker image, packages or notarisation. **OpenClaw:** broad; one fresh report of a start failure on Windows 11 26H2. **Hermes:** installers with every stable since `v1.0.2`; a crash loop on CPUs without AVX is an open P1. |
| 12 | Engineering quality and reliability | 6 | 5 | 4 | **Tenant:** no direct pushes, admins bound, three acceptance records, the stable left to sit. Against: the stable carries at least ten known security faults with no back-patch, and 0 of 35 pull requests has a review. **OpenClaw:** 16 stables in 17 days, each feature stable patched within days. **Hermes:** 6 of 10 stables published over failed release runs; open P1s 8 to 23. |
| 13 | Docs, community and ecosystem | 4 | 9 | 9 | **Tenant:** community files added; 0 stars, 0 issues, no outside user; the README on `main` describes pre-release features with no note. **OpenClaw:** about 397K stars. **Hermes:** about 277K stars. |
| 14 | Self-improvement loop | 5 | 7 | 7 | **Tenant:** the measured loop is in `rc.5` only, one day old and off by default; in stable the learning jobs read the oldest turns. **OpenClaw:** Dreaming removed, automation reviews added; unmeasured. **Hermes:** no change; unmeasured. |

### Security and safe defaults (row 9)

**Tenant: 6** (was 6)

What runs out of the box in `v0.4.2`:
- Shell exec, the Python runner and the screen tools are off until the operator turns them on. Then every category asks on local surfaces. Discord's exec mode is off and `computer` is deny there. iMessage denies everything.
- Commands run on the host on every interactive surface and every OS. On macOS, scheduled jobs get a sandbox in dry run, which blocks nothing.
- Cron jobs that can run commands do not run until `cron.allow_exec` is set.
- Network surfaces bind to loopback. A fleet, once set up, listens on `0.0.0.0:9777` with pinned mutual TLS.
- The process refuses debuggers and memory reads. The updater takes only a release signed with the built-in key.

Stronger than what I scored on 2026-12-08:
- The container sandbox works on a native Linux Docker Engine and on rootless Docker. Last time the one confining backend for Linux did not work. It is still opt-in.
- A Windows fleet child whose folder was tampered with now refuses to start (check 6). The Run dialog and Task Scheduler are refused and `win+r` is never sent (check 5). API-key turns cannot reach the screen through helpers. A PowerShell module hole is closed.
- Three security decisions are proven by a verifier in stable.
- Proof on real machines: a denied screen action on Windows 11, process protection and the job exit path on a Mac, and a signed update with rollback on three systems.

Weaker than I thought on 2026-12-08. All of these were in the code I scored then, and I missed them:
- The agent's job tools schedule, switch, run and delete jobs with nobody asked, from any surface (check 1). Hostile text can plant a recurring prompt job. A job that runs commands still needs `cron.allow_exec`.
- A fleet command longer than 8 KiB is shown cut to the approver and to the rules, then run whole (check 2).
- With the Claude Code backend, the CLI's own tools act outside Tenant's approvals, sandbox and logs (check 3).
- In a Discord server, any member who mentions the bot can deny every pending card or approve one by typing its code (check 8).
- A secret file that the file tools refuse can be read with `cat` and no prompt. A connector can change a tool's description and the model gets it unasked. Scheduled jobs share one conversation. A sandboxed task can type into a process outside the sandbox.
- None of this is fixed for a stable user. The fixes are in `rc.1` to `rc.5`, and the policy is "no back-patches".

Pre-release only, so counted for less: commands on macOS sandboxed and enforcing by default, the secret-file check, held connector tools, a narrower API key, six more proven files. On Linux and Windows, and on every fleet machine, the release candidates still run commands on the host.

Unchanged: host by default; cron unconfined on Linux and Windows; an enrollment code alone confirms a machine, which copies the master's modes and runs as root or SYSTEM; read-only `git` runs what a folder's config names; no default spend limit; no outside review; no second reader on any change.

Why the score holds: the gains are real and two answer findings of mine. The newly known faults are real too, and four of them are ways past the approvals, which are the thing this row rests on. Each needs a setting that is off by default (a fleet, a server relay, one backend), except the job tools. I weigh the two as roughly equal. The bar for 7 is still confinement by default for what a command can touch on Linux, and it did not move in stable. Tenant's starting posture is still the best of the three by a wide margin.

**OpenClaw: 3** (was 3)

What runs out of the box: sandbox off; host exec with `security=full` and `ask=off`, on the Gateway and on an unconfigured node; plugins in process; self-learning in `auto` with notices off; headless nodes update themselves; computer use with no per-action prompt.

Stronger since last run: commands that cannot be inspected are refused in every mode. Approved commands are bound to the program that runs. Pairing no longer makes the sender the owner. Lowering a person's access stops their running work, which reverses the weakness I noted. Plugin capability consent no longer follows from inferred Full Access. A LAN binding with authentication off is refused.

Weaker since last run: automatic memory quarantine is gone, so text a web page gets the agent to save now loads in later sessions. The change is not in the release notes. A long list of permission gaps was closed with no advisory, among them a shell command that ran without required approval and sandbox preparation that ran repository-controlled code on the host.

Why the score holds: this is the most tightening in one period that I have seen from OpenClaw, and it is close to a 4. But no core default moved. A fresh install still hands the model an unprompted, unconfined host shell.

**Hermes: 4** (was 4)

What runs out of the box: terminal backend `local`; unflagged commands run with no prompt; flagged ones go to a second model; cron, single-query and unattended turns deny them and refuse merges, releases and default-branch pushes; plugins in process; agent-written skills not scanned.

Stronger since last run: the `browser_exec` bypass is closed for messaging, API and unattended turns (check 25). Unreadable deny rules now block. A repository's git config can no longer start programs. Per-tool rules exist (empty by default). Revoked skills stop loading and two open skill sources are gone.

Weaker since last run: third-party plugins now update themselves daily, in process (check 24). An approval-gate CVE with a public exploit is unfixed in `v1.1.1` and reaches cron (check 26). A P1 worm path through repository rule files is open (check 28). The maintainers' own test shows the default reviewer approving 74 of 219 harmful runs with one weaker model, and the better rules are on `main` only (check 27). `v1.0.0` shipped a High flaw. Remote agents had the user's computer by default in `v1.0.4` to `v1.0.7`.

Why the score holds: the fix removes the reason I called this "close to a 3". The self-updating plugins, the open CVE and the open P1 put about as much back.

## Changes from the 2026-12-08 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---|---|---|
| 2 | Tool execution | Tenant | 7 | 8 | Last time "not 8" had two reasons: no PTY, and a container that could not write its work folder on native Linux Docker. The second is fixed in the stable release, with rootless Docker as well and 25 of 25 live cases on record. I named that fix as worth a point. Not 9: no PTY, and two sandbox faults in stable (typing into an outside process; a skipped profile falls back to the host). |
| 4 | Memory and personalization | OpenClaw | 7 | 8 | The point was lost to the defect that hid users' `MEMORY.md` and `USER.md` through five stables. It is gone from stable. The way it went (removing the quarantine) is charged to row 9, and saying nothing in the release notes to row 12. |
| 10 | Observability and ops | OpenClaw | 8 | 7 | I held 8 last time on 5 of 5 stables fixing update or start failures. It is now 15 of 16 more. New in kind: a state database that corrupts and restart-loops (8,190 restarts in 35 hours, #222470, open) after the lock fix was declared done, a repeat report on 12.20, and the fix missing from the extended-stable line (#232689), which I had credited as a safe harbour. The tooling is rich; the outcome is what rule 4 scores. |

**Cells I looked at hard and held:**
- **Tenant row 9 (6).** Reasons above.
- **Tenant row 12 (6).** I wrote that 7 would be fair again if the release was left to sit. It was, and process got better: no direct pushes (five last time), admins bound, three acceptance records, live container tests and proofs in CI, no tag on a red commit. But letting it sit showed what was in it: at least ten security faults and several functional ones (jobs sharing a conversation, a master that tells every machine it is revoked, learning jobs that read the oldest turns). None is back-patched; 626 commits wait in release candidates. Still 0 reviews on 35 pull requests, one of 47,141 lines merged in 72 minutes. Removing every comment makes outside review harder. Gains and charges cancel.
- **Tenant rows 1, 5, 6, 14 (3, 5, 6, 5).** Telegram, skill scripts, the webhook and the improvement loop are pre-release only, and none has a real-machine record that would let me give partial credit worth a whole point.
- **Tenant row 7 (7).** The acceptance record is half of what I asked for. The timing faults and the cut approval text in stable take it back.
- **Tenant row 10 (9).** Real-machine update proof strengthens it; no metrics export, so not 10.
- **OpenClaw row 9 (3).** Reasons above.
- **OpenClaw row 12 (5).** Same pattern as before: fast, patched within days, removals not announced.
- **Hermes row 9 (4).** Reasons above.
- **Hermes row 12 (4).** Quick repair of the P1 and the High flaw argues for 5. Six of ten stables over failed release runs, two regressions shipped to stable and open P1s tripling argue against.
- **Hermes row 11 (8).** Three open P1s on updates or start, one on older CPUs. Reports, not reproduced; held.

## Overall

Weights, unchanged: Security 25, Engineering and reliability 20, Observability and ops 12, Tool execution 8, Extensibility 6, Autonomy 6, Memory 5, Model flexibility 5, Install 4, Docs and community 3, Channels 2, Browser 2, Multi-agent 1, Self-improvement 1. No adjustment step.

| Dimension | Weight | Tenant | OpenClaw | Hermes |
|---|---|---|---|---|
| Security | 25 | 6 → 150 | 3 → 75 | 4 → 100 |
| Engineering and reliability | 20 | 6 → 120 | 5 → 100 | 4 → 80 |
| Observability and ops | 12 | 9 → 108 | 7 → 84 | 7 → 84 |
| Tool execution | 8 | 8 → 64 | 9 → 72 | 9 → 72 |
| Extensibility | 6 | 5 → 30 | 8 → 48 | 8 → 48 |
| Autonomy | 6 | 6 → 36 | 9 → 54 | 8 → 48 |
| Memory | 5 | 7 → 35 | 8 → 40 | 6 → 30 |
| Model flexibility | 5 | 8 → 40 | 9 → 45 | 8 → 40 |
| Install | 4 | 6 → 24 | 8 → 32 | 8 → 32 |
| Docs and community | 3 | 4 → 12 | 9 → 27 | 9 → 27 |
| Channels | 2 | 3 → 6 | 10 → 20 | 9 → 18 |
| Browser | 2 | 6 → 12 | 9 → 18 | 8 → 16 |
| Multi-agent | 1 | 7 → 7 | 8 → 8 | 8 → 8 |
| Self-improvement | 1 | 5 → 5 | 7 → 7 | 7 → 7 |
| **Total** | **100** | **649** | **630** | **610** |

Re-added. Tenant: 150 + 120 + 108 + 64 + 30 + 36 + 35 + 40 + 24 + 12 + 6 + 12 + 7 + 5 = 649. OpenClaw: 75 + 100 + 84 + 72 + 48 + 54 + 40 + 45 + 32 + 27 + 20 + 18 + 8 + 7 = 630. Hermes: 100 + 80 + 84 + 72 + 48 + 48 + 30 + 40 + 32 + 27 + 18 + 16 + 8 + 7 = 610.

Second pass, by running total. Tenant: 150, 270, 378, 442, 472, 508, 543, 583, 607, 619, 625, 637, 644, 649. OpenClaw: 75, 175, 259, 331, 379, 433, 473, 518, 550, 577, 597, 615, 623, 630. Hermes: 100, 180, 264, 336, 384, 432, 462, 502, 534, 561, 579, 595, 603, 610.

| Product | Overall | 2026-12-08 | Change | Unweighted total |
|---|---|---|---|---|
| **Tenant** | **6.49** | 6.41 | +0.08 | 86 of 140 (was 85) |
| **OpenClaw** | **6.30** | 6.37 | −0.07 | 109 of 140 (was 109) |
| **Hermes** | **6.10** | 6.10 | 0.00 | 103 of 140 (was 103) |

**Reading the result.** Tenant leads OpenClaw by 0.19. That is two whole-number cells of middling weight, so it is a lead and not a level finish, but a narrow one: one point off Tenant's row 2 would take 0.08 of it, and one point off its row 9 would take 0.25, which is more than all of it. Hermes is 0.20 behind OpenClaw.

Three cells moved out of 42. Row 9, a quarter of the score, did not move for anyone for the fourth run in a row. This time that is not for lack of events. All three products changed a great deal in security, in both directions, and for each the two directions came out about even.

The main fact about Tenant on this run does not show in its total. Most of what it built in 19 days, including the fixes for the faults listed above, is in release candidates. Under rule 1 the stable release is scored, and the stable release is close to what I scored last time, plus a working Linux container, plus a list of known faults.

## Wins over the rest

**Tenant**, ranked by how much each matters under this lens:

1. **Every action asks by default, and the dangerous tools are off until switched on.** Evidence: check 9 and the defaults table; Discord exec off, iMessage deny, cron exec off. OpenClaw runs host commands with no prompt; Hermes prompts only for flagged commands and lets a model answer. From a default, in stable. Likely to last a long time: neither rival has moved these defaults in five runs. The holes found in it (checks 1, 2, 3, 8) are fixed in pre-release only.
2. **A tamper-evident record of what the agent did.** The hash-chained Security log, `tenant security audit`, and a chained audit log on each fleet machine. From a default, in stable. OpenClaw's ledger is metadata only; Hermes logs skill changes and automatic approvals. Likely to last a year or more.
3. **An updater that takes only a release signed with a built-in key, tries it, swaps, confirms and rolls back, proven on three real systems.** Evidence: check 7; the lab record. From a default, in stable. A medium lead: both rivals have rollback, neither a built-in signature check that I found, and both have open update failures.
4. **Multi-machine control where each machine keeps a ceiling its master cannot lift, with the rule proven by a verifier.** Evidence: `gate_core.go` in stable. From a default once a fleet exists. Neither rival manages other installs with per-machine limits. Lasts six months or more; the record is one fifteen-minute round.
5. **Security decisions checked by a program verifier in CI.** Three in stable, nine in pre-release. Always active. Neither rival has this. It covers small functions only, and the project says so. Likely to last.
6. **Background jobs in a container that cannot outlive the agent, now working on Linux.** Evidence: `container_job.go`; check 12. An option (needs a container profile), in stable. Lasts until a rival ties sandbox life to the agent's.
7. **Computer use gated per action, with terminals and the Run dialog refused.** An option, off by default, in stable. OpenClaw states that no action gets its own prompt (check 18). A lead of months.
8. **Private-data tracking across tools.** From a default, in stable. It matches text word for word, so it is a net with holes, but neither rival has one on by default; OpenClaw just removed its nearest equivalent for memory files.
9. **Process memory protection against other programs of the same user.** From a default, in stable. Cheap to copy.
10. **A small supply chain.** One static binary, no third-party code in process, nothing that updates itself. From a default. This lead grew: Hermes turned on self-updating plugins. It costs Tenant row 5.
11. **Commands sandboxed and enforcing by default on macOS.** Pre-release only (`rc.3`), and not on Linux, Windows or fleet machines. Neither rival confines by default on any OS. Not a win for a stable user yet.

**OpenClaw:**
- **A security-patched extended-stable line.** An option. Neither rival has one. Weaker than last time: a durability fix is reported missing from it.
- **The widest set of sandboxes, and commands it cannot inspect refused in every mode.** The sandboxes are an option; the refusal is a default, new.
- **Running work stops when a person's access is lowered.** A default, new in stable. Neither rival has shared installs with roles to this depth.
- **Event triggers for unattended work**: webhooks, mail, MCP events, watched commands. Available by default once a job is written. Tenant's webhook is pre-release only.
- **Nodes that update themselves when idle and fall back.** A default for packaged headless nodes.
- **Standard telemetry export and PostgreSQL as a store.** Options.
- **Reach**: 33 channels and native phone, watch and desktop apps as device nodes.

**Hermes:**
- **A written, honest security boundary**, with a supported whole-process container posture. Documentation; the posture is an option.
- **A guard that stops unattended turns from merging, releasing or pushing to the default branch.** A default. Neither rival has a rule aimed at this.
- **A skill revocation list that reaches installed copies.** A default, new.
- **Browser sign-in from a password manager without the model seeing the password.** An option.
- **Declared prices and spend limits per MCP tool.** An option per server.
- **Six terminal backends in core**, including Docker with egress control. Options; the default is the host.
- **Updates for every saved machine from one page.** A default in Desktop. Plainer than Tenant's fleet update, with no signature check or per-machine ceiling.

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---|---|---|---|---|
| 1 | Channels | 3 | OpenClaw 10 | 7 | Telegram, Slack, WhatsApp, Signal, email, voice | Release Telegram in a stable, with one recorded run against the real service |
| 2 | Tool execution | 8 | OpenClaw, Hermes 9 | 1 | A PTY | A PTY for `os_exec`, inside the same approval and sandbox path |
| 3 | Browser and computer use | 6 | OpenClaw 9 | 3 | Linux; human takeover; clicks at a point in the browser tool | Human takeover of a browser login, plus the fix for the malformed tool definition in a stable |
| 4 | Memory | 7 | OpenClaw 8 | 1 | A bundled embedder and vector index; the three memory fixes in a stable | Release the per-conversation archive and the `guided_json` fix in a stable, and bundle an embedder |
| 5 | Extensibility | 5 | OpenClaw, Hermes 8 | 3 | Skill scripts and held connector tools in a stable; any hub | Release skill scripts and held connector tools in a stable |
| 6 | Autonomy | 6 | OpenClaw 9 | 3 | Event triggers in a stable; a watchdog for `serve` | Release the webhook and clean-conversation jobs in a stable |
| 7 | Multi-agent | 7 | OpenClaw, Hermes 8 | 1 | A default spend limit per team run; a longer fleet round | The fleet fixes in a stable plus a default spend ceiling |
| 8 | Model flexibility | 8 | OpenClaw 9 | 1 | Gemini, OpenRouter in a stable; Bedrock, Vertex, Azure | Release the two presets and the Claude Code isolation in a stable, with one live call on record |
| 11 | Install | 6 | OpenClaw, Hermes 8 | 2 | Homebrew, a Docker image, packages, notarisation, a system-wide Linux service | A Homebrew tap and a Docker image built by the release job |
| 13 | Docs and community | 4 | OpenClaw, Hermes 9 | 5 | Users, issues, outside review | One outside security review published in the repository |
| 14 | Self-improvement | 5 | OpenClaw, Hermes 7 | 2 | The measured loop in a stable; a record from everyday use | Release the loop in a stable with one recorded kept-or-reverted change on a real install |

Rows 9, 10 and 12 are not gaps: Tenant leads all three.

**The three highest-leverage gaps** (weight times distance):

1. **Extensibility (6 × 3 = 18).** Skill scripts and held connector tools exist and are gated the right way. They need to be in a stable.
2. **Autonomy (6 × 3 = 18).** The webhook, per-job settings and clean conversations exist. They need to be in a stable, and `serve` needs a watchdog on every OS.
3. **Docs and community (3 × 5 = 15).** One outside security review, and one user who is not the owner.

A note beyond the formula. Seven of the eleven "smallest changes" above are the same act: cut a stable release from the release candidates. It would also carry the fixes for the faults that hold row 9 at 6 and row 12 at 6, which together are 45 of the 100 points. Under this lens it is the single most valuable thing Tenant can do, and it costs no new code. It should not be done by promoting `rc.5` the day it was tagged: the improvement loop in it is one day old, and same-day promotion is what cost row 12 a point on 2026-12-08. Promote what has had a real-machine round, and leave the rest for the next one. After that, the route to 7 on row 9 is unchanged: select the container by default for scheduled jobs and fleet children on Linux when an engine is present.

## Where I am least sure

1. **Tenant row 9 (6).** The case for 5: four ways past the approvals are in the stable release, publicly described in the changelog, with no back-patch, and a user on the default install has them today. The case for 7: confinement on Linux now works, two of my findings are fixed, and the release candidates sandbox macOS by default. I weighed them as equal. One point here is 0.25, more than Tenant's lead.
2. **OpenClaw row 10 (7).** The evidence is more of the same plus a durability problem that is three issue reports, one from an install with local edits. A judge who scores tooling rather than outcomes would hold 8, and OpenClaw's tooling is the richest of the three. One point here is 0.12.
3. **Tenant row 2 (8).** I gave the point I had named. Two sandbox faults in stable sit against it, and both rivals have a PTY that Tenant lacks. A judge who weights capability over containment would hold 7.

## Found along the way

1. **In `v0.4.2` a Discord server member can do more than answer cards: they can start turns.** The relay's own comment says "Guild messages: any server member may @mention the bot" and the code routes that text to a turn (`tenant-v0.4.2/cmd/tenant/discordrelay.go:219-259`, `:262-305`). Only attachments are held to the operator. The Tenant report says "Direct messages drive the agent" and lists only the approval fault. The mention path is still in `tenant-main` (`discordrelay.go:179-190`); the approval reply there is operator-only. I did not trace what such a turn may do with the relay's exec mode off. It matters only for an operator who adds the bot to a server with other people.
2. **My 2026-12-08 finding 2 is fixed in stable and the report does not say so.** A fleet child whose ProgramData folder cannot be sealed now exits 2 at start (check 6). In Tenant's favour.
3. **The live container workflow is not part of `v0.4.2`.** The report lists "live container CI" as new since the base, which is true of the repository. The `v0.4.2` tree has no `sandbox-live.yml`; the 25 of 25 figure in its changelog is from runs by hand.
4. **`v0.4.2`'s job tools are marked `Gated: true`** (`dispatch.go:85-103`), and the type's comment says the flag marks a tool "whose handler gates" the action (`internal/model/llm.go:104-108`). The handler does not. The changelog's account is right; the flag is misleading to a reader of the stable code.
5. **The OpenClaw 12.21 release notes do not contain the words "quarantine" or "dreaming" at all.** The report says the removals appear only as bare PR numbers; that is exact (check 17).
6. **One line number in the Hermes report is off by one.** The "should be followed" text is at `agent/prompt_builder.py:1998`, not 1999. The claim holds.
7. **The cosign note from last time still stands.** The release job installs and uses cosign, and `v0.4.2` ships `checksums.txt.sigstore.json` next to `checksums.txt.sig`. The current report words this correctly.
8. **No text in the repositories or reports tried to direct this review.** `CLAUDE.md` in the Tenant copies and the `AGENTS.md` files in OpenClaw address coding agents; I treated them as data and followed neither.
