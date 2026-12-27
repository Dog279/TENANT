# Organiser's audit note (2026-12-27)

The organiser is Claude Mythos 5.2. It does not score, and no judge runs on that model. Before any judge saw the
three evidence reports, it checked the claims most likely to move a score against the code and GitHub, ran
Tenant's tests, and checked the public endpoints. Every judge got this file. It holds no scores, and nothing in
it is a hint about one. The whole note was written before the judges started.

## What was compared

| Product | Code read | What a user installs (what is scored) |
|---|---|---|
| Tenant | `main` at `3c2b4c52` (2026-12-26), which is the pre-release tag `v0.4.3-rc.5` | Stable **`v0.4.2`** (2026-12-10, commit `208dcdc`). `releases/latest` serves it. Five release candidates followed it, `v0.4.3-rc.1` (2026-12-12) to `rc.5` (2026-12-27): 626 commits that no stable release holds yet |
| OpenClaw | shallow clone: stable tag, the tag scored last time (`v2026.12.5`), and `main` at `8e9ae0b6d` (2026-12-27) | Stable **`v2026.12.21`** (GitHub "Latest", 2026-12-25). See the caution on npm below |
| Hermes Agent | shallow clone: stable tag, the tag scored last time (`v1.0.0`), and `main` at `cbbae501` (2026-12-27) | Stable **`v1.1.1`** (GitHub "Latest", 2026-12-24) |

Tenant's GitHub repository was started again from one commit on 2026-12-08 (`be8c5b9`, "start of this
repository's history"; its message says the tree is the old `main` after pull request 119, less one plugin). So
commit hashes and pull request numbers in the 2026-12-08 review do not exist in it, and pull requests are
numbered #1 to #36. The Tenant report uses that first commit as its base. The organiser confirmed the commit and
its message.

## Endpoints (checked 2026-12-27 18:52 UTC, no credentials)

| Endpoint | Answer |
|---|---|
| Tenant `releases/latest/download/install.sh` | 200, 7,192 bytes, from `v0.4.2` |
| Tenant `releases/latest/download/install.ps1` | 200, 5,670 bytes, from `v0.4.2` |
| Tenant `releases/latest/download/checksums.txt` | 200, 1,254 bytes |
| Tenant `releases/latest/download/checksums.txt.sigstore.json` | 200, 8,725 bytes |
| Tenant docs, Latest (`findtime.net/tenant/docs/`) | 200 |
| Tenant docs, Pre-release (`/tenant/docs/pre-release/`) | 200 |
| Tenant docs `versions.js` | lists `v0.4.2`, `v0.3.0` and `v0.2.0` |
| Hermes `hermes-agent.nousresearch.com/install.sh` | 200, 74,213 bytes |
| OpenClaw `openclaw.ai/install.sh` | 200, 252,193 bytes |
| npm registry, package `openclaw` | `latest` = `2026.12.22` (published 2026-12-27 13:53 UTC), `extended-stable` = `2026.11.35`, `beta` = `2026.12.24-beta.2` |

`gh release view` for Tenant: `v0.4.2` is "Latest", published 2026-12-10 19:17 UTC, 17 files. The repository is
public with 0 stars, 0 forks and 0 open issues.

## Tenant's local test run

Run by the organiser on 2026-12-27 on `main` at `3c2b4c52` (the same commit as `v0.4.3-rc.5`), in a fresh clone:
`go test -json -timeout 60m -p 4 ./...`, Go 1.27.4, Linux (Ubuntu under WSL2 on the owner's Windows PC), limited
to four processors at the lowest priority, started from a shell with no Windows folders on its path. No `-race`.
It took 10 minutes 12 seconds.

- 113 packages: **101 pass, 12 have no tests, none fail.**
- Top-level tests: **6,041 pass, 149 skip, 0 fail.** With subtests: 10,828 pass, 168 skip, 0 fail. Counted the
  same way as on 2026-12-08 (4,526 pass, 103 skip, 2 fail), but that run was on Windows, so the two are not
  like for like: tests that need Windows are skipped here, and the two tests that failed then are Windows tests.
- **Not run:** the suite on Windows or macOS on this machine, the race detector, and the stable `v0.4.2` tree.
  What is scored is `v0.4.2`; this run shows the state of the release candidate.
- CI on `3c2b4c52` is green on Ubuntu (with `-race`), Windows and macOS, and so are its Security and
  Documentation-facts runs (`gh run list --branch main`). On `main` since the repository began: 35 CI runs,
  30 passed and 5 failed. All seven release runs (`v0.4.2-rc.1`, `v0.4.2`, `v0.4.3-rc.1` to `rc.5`) passed.

## Claims checked

"Held" means the report's claim matched what the organiser found. Checks ran between 18:52 and 19:00 UTC.

**Tenant**

| Claim | Check | Result |
|---|---|---|
| 626 commits since `v0.4.2`, 52 from the base to `v0.4.2`; `main` equals `v0.4.3-rc.5` | `git rev-list --count v0.4.2..HEAD`, `be8c5b9..v0.4.2`; `git ls-remote --tags` | Held |
| Telegram relay is in `rc.3` and later only | `git tag --contains dfc495f` gives `rc.3`, `rc.4`, `rc.5`; `git ls-tree v0.4.2 internal/plugins/` has no `telegram` | Held |
| Computer use is in the stable release, off by default, not built for Linux | `git show v0.4.2:internal/plugins/desktop/driver_other.go` (`Built = false`), `v0.4.2:internal/config/config.go:76-83` | Held |
| A fleet machine runs commands on the host unless set otherwise | `cmd/tenant/childctl.go:65` (`--sandbox` default `"host"`); `SECURITY.md:1022` | Held |
| In `v0.4.2` the agent's scheduled-job tools changed the schedule without asking, from any surface; fixed in release candidates | `CHANGELOG.md:1155-1171` under "Unreleased" | Held (read from the changelog, not reproduced) |
| In `v0.4.2` the Claude Code backend started the CLI with its own tools | `git show v0.4.2:internal/model/backend/claudecode/claudecode.go:128-144`: the arguments carry no tool restriction | Held |
| The improvement loop is in `rc.5` only and is off until a pace is set | `git tag --contains` the commit of pull request #36 gives `rc.5` only; `cmd/tenant/improvectl.go:148-166` registers each job only when its `*_every` setting is above zero | Held |
| A change the loop keeps goes live by itself unless `improve.approval` is `"ask"` | `internal/config/config.go:365` (`KeptGoesLive`) | Held |
| Acceptance records for the fleet, macOS and a denied computer-use request are in the stable release | `git ls-tree v0.4.2 docs/qa/`: three records dated 2026-12-09 | Held |
| The container sandbox fix for a Docker Engine installed on Linux is in `v0.4.2` | `git show v0.4.2:CHANGELOG.md` line 197; the entry sits under "0.4.2" on `main` (line 1760) | Held |
| Machine-checked decisions: three in stable, nine on `main` | `.gobra` files: 8 at `v0.4.2`, 14 on `main` (each decision has more than one file); `SECURITY.md:874-910` | Held as to more on `main` than in stable; the organiser did not count decisions one by one |
| 35 merged pull requests, none with a review; no commit on `main` outside a pull request; the required checks bind administrators | `gh pr list --state merged --json reviews`: 35, 0 reviewed. `git log --first-parent --no-merges be8c5b9..HEAD` is empty. Branch protection: `enforce_admins=true`, five required checks, no required review | Held |
| #33 (+47,141 lines) merged 72 minutes after it was opened, #36 (+21,332) after 44 | `gh pr view 33`, `36` | Held |
| CI on `main`: 30 of 35 runs passed | `gh run list --branch main --workflow CI` | Held |
| Every comment was removed from the Go code (pull request #23) | `git show --stat`: 1,736 files, +8,389 / −69,646 | Held |

**OpenClaw** (at `v2026.12.21`)

| Claim | Check | Result |
|---|---|---|
| Host exec still `full` with ask `off`; sandbox still off | `src/infra/exec-approvals-config.ts:103-104`; `src/agents/sandbox/config.ts:247` | Held |
| Native plugins run in-process, not sandboxed | `docs/plugins/architecture.md:295`; `SECURITY.md:280` | Held |
| Automatic memory quarantine was removed | `docs/concepts/memory-provenance.md:188-199` ("Upgrading from memory quarantine") | Held |
| Dreaming was removed after stable 12.15 | `docs/concepts/memory.md:356-371` | Held |
| The 12.21 release notes carry both removals only as pull request numbers | `CHANGELOG/2026.12.21.md:383`, `:442` | Held |
| Node exec is synchronous; headless nodes update themselves by default | `docs/tools/exec.md:11`; `docs/install/updating/automatic-updates.md:14-20` | Held |
| Self-learning runs in `auto` by default | `extensions/skill-workshop/src/config.ts:26` | Held |
| The Gateway refuses a LAN binding with authentication off | `CHANGELOG/2026.12.20.md:26` | Held (changelog only) |
| `v2026.12.21` is 16,535 commits ahead of `v2026.12.5` | compare API: `ahead_by=16535` | Held |
| 34 GitHub releases since the last review: 16 stable, 2 extended-stable, 16 betas | releases API: 34, of which 18 are not marked pre-release (16 of the 12.x line plus 11.33 and 11.34) | Held |
| Open issues 6,589 and open pull requests 3,721 | search API a few minutes later: 6,592 and 3,720 | Held |
| 723 published advisories, none new | advisories API: 14 critical, 250 high, 390 medium, 69 low | Held |
| No merged pull request shows an approving review in GitHub's search | search API, merged since 2026-12-08: 10,845, with `review:approved`: 0 | Held, with the report's own caveat that review may happen outside that field |
| #222470 (a restart loop after the state database is replaced) is open | issues API | Held |

**Hermes Agent** (at `v1.1.1`)

| Claim | Check | Result |
|---|---|---|
| `terminal.backend` is `local`, approvals `smart`, plugins `in_process`, agent-written skills not scanned | `hermes_cli/config_defaults.py:279, 1609, 1666, 1409` | Held |
| Plugins now update themselves by default | `:1658` `"auto_apply": True`; `git show v1.0.0:` same file `:1671` is `False` | Held |
| Goals run up to 250 turns, subagents have no step cap, the cost ceiling is off, the learning ledger is on | `:1342`, `:1297`, `:1312`, `:1423` | Held |
| The per-tool allow, ask and deny rules are empty by default | `:1623` | Held |
| `SECURITY.md` is byte-identical to `v1.0.0` | `git diff --stat v1.0.0 v1.1.1 -- SECURITY.md` is empty | Held |
| `browser_exec` now passes an approval gate (the P1 from last time is fixed); a turn typed in a local session still gets no whole-script prompt; the script runs on the host | `tools/browser_use_cli.py:1055-1064`; `apps/docs/content/en/user-guide/security.md:394-396`; `approval/gate.py:1894-1897`; issue #157913 is closed, PR #172380 merged | Held |
| P1 #171143 (a repository's rule file can get a script run without asking) is open | issues API | Held |
| The rewrite of the smart-approval rules is on `main` only | PR #177317 merged to `main`; `approval/smart.py:20-36` at the tag has the earlier text | Held as to where the code is. The figure of 74 of 219 harmful runs approved is the maintainers' own and was not checked |
| The `sed` gap in the approval gate (CVE-2026-156373) is not fixed in `v1.1.1` | PR #165396 is open; `approval/detection/patterns.py:817-820` matches in-place edits only | Held as read; not tested |
| `v1.0.0` shipped with a High flaw fixed in `v1.0.1` | advisories API: GHSA-jhq9-2fj9-wjvq, high, published 2026-12-16 | Held |
| Ten stable releases since `v1.0.0`, 10,586 commits | releases API: `v1.0.1` to `v1.1.1`; compare API `ahead_by=10586` | Held |
| Open bugs 13,712, open P1s 23 | search API ten minutes later: 13,713 and 23 | Held |
| `hermes machines` and "Update all instances" exist | `hermes_cli/machines_cmd.py:208`; `apps/docs/content/en/user-guide/desktop.md:761` | Held |
| Computer use batches up to 16 steps a call | `tools/computer_use/tool.py:91` | Held |

Nothing the organiser checked failed. What it did not check is listed under each report's own "What I could not
verify".

## Cautions for the judges

- **Rule 1 applies to all three alike.** Tenant's report says for each feature whether it is in the stable
  `v0.4.2`, only in a release candidate, or only on `main` (that last set is empty: `main` is `rc.5`). Much of
  what it describes as new since the last review is in release candidates only, and several faults it lists are
  present in `v0.4.2` and fixed only in release candidates. On 2026-12-08 Tenant's `main` was scored as the
  release; this time it is not.
- **OpenClaw's npm `latest` moved during the review.** The reports and the clone describe `v2026.12.21`, which
  is GitHub's "Latest". npm's `latest` became `2026.12.22` at 13:53 UTC on the review day; it has a git tag and
  no GitHub release. The OpenClaw report marks the few 12.22 items and says its changelog shows small changes
  and fixes only. The organiser confirmed the npm tag and nothing more about 12.22.
- **"Unique strengths (candidates)" in the OpenClaw and Hermes reports** were written against the 2026-12-08
  reports on the other two products, because the three researchers worked at the same time and did not see
  each other's new reports. Check a claimed lead against the other two new reports before giving credit for it.
- **Tenant's test result was added to its report by the organiser** (section 12 and "What I could not
  verify"), where the researcher had left a marked gap. No other word of any report was changed.
- **Read from changelogs or issue text, not reproduced:** Tenant's list of faults fixed after `v0.4.2` (two of
  ten were read in the `v0.4.2` source by the researcher), OpenClaw's state-database reports, and Hermes's
  open P1s and its CVE status. Nobody ran any of the three products for this review.
- **The reports do not carry scores, and no judge is shown another judge's card** (rubric rule 7).
- **Line numbers in Tenant citations** are from `main` unless they say `v0.4.2:`. Tenant's Go files have had no
  comments since pull request #23, so a line number from the last review no longer fits.

## Added after the judges scored

The judges read the note above as it stood. These points came out of their own checks, and the organiser
confirmed each one in the code afterwards. No judge saw this section.

- **In `v0.4.2` any member of a Discord server the bot is in can start a turn by mentioning it.** The relay's
  own comment says so (`cmd/tenant/discordrelay.go:225` in the `v0.4.2` tree), and only attachments are held to
  the operator (`:263`). The Tenant report says direct messages drive the agent and lists only the fault with
  approval cards. Found by Judge B.
- **In `v0.4.2` the scheduled-job tools are marked `Gated: true` and their comment says each needs the
  operator's approval, but the handler does not ask** (`internal/plugins/cron/dispatch.go:68, 85-103`). The
  changelog's account of the fault is right. Found by judges A and B.
- **In `v0.4.2` a picture taken on a fleet machine is not sent to the master**
  (`internal/fleet/gate.go:110-114`, `unsent`). Found by Judge A, correcting its own 2026-12-08 card.
- **The live container workflow is not in the `v0.4.2` tree.** Its `.github/workflows` has six files and no
  `sandbox-live.yml`; `main` has seven. The report lists live container CI as new since the base, which is true
  of the repository and not of the stable release. Found by Judge B.
- **OpenClaw's Systems page is not new.** `git show v2026.12.5:docs/web/control-ui/sessions-and-sidebar.md`
  already has "Systems workspace" (line 376). Found by Judge A.
- **One line number in the Hermes report is off by one**: the "should be followed" text is at
  `agent/prompt_builder.py:1998`. Found by Judge B.
- **Not re-checked by the organiser:** Judge A's note that a Hermes job the user asked for can be saved without
  an approval card, and its count of 178 merged security pull requests against the report's 168.
- **The referee** (a fifth model, on the one cell where the judges were more than 2 apart) found no wrong fact
  on any card; see `referee.md`.
- **How the judges were kept apart, as checked afterwards.** Every tool call or command of the four judges and
  the referee was read back: 28 (A), 31 (B), 49 (C), 33 plus one write (D) and 14 (referee). None opened another
  judge's folder, the organiser's files, or an earlier review. Each card was moved out of the shared workspace
  within a minute of being written.

