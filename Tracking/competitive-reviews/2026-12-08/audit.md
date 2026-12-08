# Organiser's audit note (2026-12-08)

The organiser is Claude Mythos 5.2. It did not score. Before the judges saw the three evidence reports, it checked
the claims most likely to move a score against the code and GitHub, ran Tenant's tests, and checked the public
endpoints. Every judge got this file. It holds no scores.

## What was compared

| Product | Code read | What a user installs |
|---|---|---|
| Tenant | `main` at `06786d0` (2026-12-08), one commit past the tag `v0.4.2-alpha.1` | **`main` at `06786d0`, scored as the release.** The owner is cutting it as the next full release on the day of this review and asked for it to be scored. When the reports were written the newest full release was still `v0.3.0` (2026-12-01), and everything merged since was in pre-releases only: `v0.4.0-beta.3`, `v0.4.1-alpha.1` to `.4`, `v0.4.2-alpha.1`. `main` was fetched again at 20:20 UTC and had not moved |
| OpenClaw | clone of `main` at `1abac1334` (2026-12-08) | Stable **`v2026.12.5`** (2026-12-08 10:31 UTC, commit `7dea2a3e`) |
| Hermes Agent | clone of `main` at `0cc9202e` (2026-12-08) | Stable **`v1.0.0`** (2026-12-08 12:23 UTC, commit `2e0157dd`). `v0.23.6` came out on 2026-12-02, a few hours after the last review's figures were taken |

## Endpoints (checked 2026-12-08 19:56 UTC, no credentials)

| Endpoint | Answer |
|---|---|
| Tenant `releases/latest/download/install.sh` | 200, 7,192 bytes, from `v0.3.0` |
| Tenant `releases/latest/download/install.ps1` | 200, 5,670 bytes, from `v0.3.0` |
| Tenant `releases/latest/download/checksums.txt` | 200 |
| Tenant docs, Latest (`findtime.net/tenant/docs/`) | 200 |
| Tenant docs, Pre-release (`/tenant/docs/pre-release/`) | 200 (new since 2026-12-01) |
| Tenant docs `versions.js` | lists `v0.3.0` and `v0.2.0` |
| Hermes `hermes-agent.nousresearch.com/install.sh` | 200 |
| OpenClaw `openclaw.ai/install.sh` | 200 |

`gh release list` for Tenant: `v0.3.0` is still "Latest". Six pre-releases followed it between 2026-12-02 and
2026-12-08.

## Tenant's local test run

Windows 11, Go 1.27.4, started from Git Bash in a shell that was not elevated:
`go test -json -timeout 30m -p 4 ./...`. No `-race` (this machine has no C compiler). The machine was also cloning
two large repositories and running a Tenant session at the time. It took 16 minutes.

- 111 packages: 97 pass, 13 have no tests, 1 fails (`cmd/tenant`).
- Top-level tests: **4,526 pass, 103 skip, 2 fail.** With subtests: 8,424 pass, 106 skip, 3 fail. The 2026-12-01
  run counted the same way (4,389 / 89 / 2) but was started from PowerShell.
- `TestChildInstallSystemWindows` fails every time on this machine, also when run alone ("the folder for the
  child's files is not safe to use ... Access is denied"). It trips the ProgramData sealing check added by
  `e4f00d2`, a security fix pushed to `main` with no pull request. CI's Windows job passes; its runner is an
  administrator.
- `TestFleetUpdateRealProcesses` failed in the full run and passed when re-run alone. The fleet machine could not
  rename `tenant.exe` ("being used by another process") and rolled back. It is a timing fault under load.
- CI on `06786d0` is green on Ubuntu (with `-race`), Windows and macOS. On `main` since 2026-12-01, 2 of 13 CI
  runs failed (`d0af3fd`, which is the tag `v0.4.1-alpha.2`, and `1d26786`).

## Claims checked

"Held" means the report's claim matched what the organiser found.

**Tenant**

| Claim | Check | Result |
|---|---|---|
| A `desktop` plugin with 8 screen tools exists, first in `v0.4.1-alpha.1`, not in `v0.3.0` | `internal/plugins/desktop/dispatch.go` names `desktop_look`, `zoom`, `click`, `drag`, `scroll`, `type`, `key`, `front`; `git ls-tree v0.3.0` has no such folder; `git tag --contains` | Held |
| Computer use is not built for Linux | `internal/plugins/desktop/driver_other.go:1-13` (`Built = false`) | Held |
| `os_python` exists, first in `v0.4.1-alpha.4`, not in `v0.3.0` | `internal/plugins/osys/dispatch.go:166`; `git show v0.3.0:...dispatch.go` has no `os_python` | Held |
| Background commands run inside the container sandbox, first in `v0.4.1-alpha.4` | `internal/sandbox/container_job.go` absent at `v0.3.0` | Held |
| Still no PTY | `go.mod` has no pty module | Held |
| A ninth approval category, `computer`, on `main` only | `internal/approval/categories.go`; `CatComputer` absent at `v0.3.0` | Held |
| 11 merged pull requests, none reviewed; 5 commits pushed to `main` with no pull request | `gh pr list`; `gh api .../commits/<sha>/pulls` returns 0 for `2b09a22`, `e4f00d2`, `e3139a0`, `b309de1`, `06786d0` | Held |
| `main` CI failed on 2 of 13 runs | `gh run list --branch main --workflow CI` | Held |
| PR #118 (container sandbox on a native Linux Docker Engine) is open | `gh pr list --state open` | Held |
| The docs site now has a Pre-release copy | endpoint table above | Held |

**OpenClaw** (at `v2026.12.5`)

| Claim | Check | Result |
|---|---|---|
| Host exec still `full` with ask `off` | `git grep` at the tag: `src/infra/exec-approvals-config.ts:94-95` | Held |
| Sandbox still off by default | `src/agents/sandbox/config.ts:220` at the tag | Held |
| 723 published advisories, none new | `gh api .../security-advisories --paginate`: 14 critical, 250 high, 390 medium, 69 low | Held |
| 10 releases since 2026-12-01: 5 stable, 1 extended-stable, 4 betas | `gh api .../releases` | Held |
| Open issues 5,806 and open pull requests 4,254 | search API an hour later: 5,808 and 4,267 | Held |
| Headless nodes update themselves by default; node exec is synchronous | `docs/install/updating/automatic-updates.md:16`, `docs/tools/exec.md:11` at the tag | Held. This corrects the 2026-12-01 summary, which said node upgrades are done by hand |

**Hermes Agent** (at `v1.0.0`)

| Claim | Check | Result |
|---|---|---|
| `terminal.backend` is `local`, approvals `smart`, plugins `in_process`, agent-written skills not scanned | `git show v1.0.0:hermes_cli/config_defaults.py` lines 286, 1620, 1677, 1420 | Held |
| Subagent step cap removed (`max_iterations: None`) | line 1308 at the tag | Held |
| `approvers_only` is new in 1.0 and off | present at `v1.0.0:1637`, absent at `v0.23.5` | Held |
| `SECURITY.md` is byte-identical to `v0.23.5` | `git diff --stat v0.23.5 v1.0.0 -- SECURITY.md` is empty | Held |
| 21 bundled adapters (26 in `v0.23.5`), 37 provider plugins, no bundled memory plugin, no in-tree MCP catalog | `git ls-tree` at both tags | Held |
| `main` is about 112 commits ahead of the tag | compare API an hour later: 113 | Held |
| Open `type/bug` 12,106 | search API an hour later: 12,110 | Held |
| P1 #157913 (`browser_exec` runs local Python with no approval gate) is open | `gh api .../issues/157913`: open, labels `type/security`, `P1` | Held |

## Cautions for the judges

- **Rule 1 and Tenant.** The Tenant report was written before the owner said `main` is being cut as a full
  release today. Where it says "pre-release only", "alpha only" or "`main` only", read "new since `v0.3.0`, and
  in the release being cut today". The rubric's section on this run says how to score it: no mark-down for being
  in a pre-release, but how well each new feature is proven on real machines still counts. The report records
  that proof feature by feature (section 12, "Real-world proof"). Two facts to keep in view: the features first
  appeared in alphas between 2026-12-05 and 2026-12-08, and PR #118, which makes the container sandbox work on a
  native Linux Docker Engine, was still open when `main` was last fetched, so it is not in what is scored.
- **Jira is not product evidence.** The Tenant report notes that two tickets still say "To Do" though their code
  merged. That is a tracking matter and should not move a score.
- **Hermes 1.0 is seven and a half hours old** in the report's live figures. Its first-day issue count says
  little yet. The report's researcher could not confirm three things: that `browser_exec` is in every platform's
  default toolset, that the `.exe` and `.dmg` installers carry 1.0, and that the redesigned layout is the default
  at the tag.
- **OpenClaw's revocation change** (12.1: authority is checked when a run starts) was read from the changelog
  only, not from code.
- The reports do not carry scores, and no judge was shown another judge's card.

## Added after the judges scored

The judges read the note above as it stood. These points came out of their own checks, and the organiser
confirmed each one in the code afterwards. No judge saw this section.

- **The Tenant report is wrong that the release job no longer installs cosign** (its section 9). The build job
  still installs it and GoReleaser still signs the checksums (`.github/workflows/release.yml:36-38`,
  `.goreleaser.yaml:76-82`), so a release still carries `checksums.txt.sigstore.json`. What was removed is the
  cosign install in the smoke job and Tenant's own use of cosign in `tenant update`. Found by Judge B.
- **`os_python` drops its state after 30 minutes unused** (`internal/plugins/osys/pyrun.go:34`). The Tenant
  report says only that it keeps variables between calls. Found by Judge A.
- **Per-action approval of computer use is not unique to Tenant.** Hermes sends each `computer_use` action
  through its approval gate as well (`tools/computer_use/tool.py` at `v1.0.0`). The difference is the default
  gate: Hermes's lets a model approve, Tenant's always asks a person. Found by Judge A.
- **The OpenClaw report's changelog line numbers are from `main`.** `CHANGELOG/2026.12.1.md` has 870 lines at
  `v2026.12.5` and 10,544 on `main`, so the cited lines cannot be opened at the tag. Two phrases it quotes from
  the 12.5 changelog are not there word for word. The claims they support held. Found by Judges B and C.
- **Why `TestChildInstallSystemWindows` fails without administrator rights:** the test fakes elevation, but the
  access-list change it then makes is real and locks the test's own process out of its temp folder
  (`cmd/tenant/child_windows_test.go:154-162`). It is a fault in the test, not in the product. Found by Judge B.
- `main` was checked once more at 20:20 UTC with `git ls-remote`: still `06786d0`, pull request #118 still open,
  `v0.3.0` still "Latest".
