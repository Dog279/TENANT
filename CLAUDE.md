# Tenant: notes for Claude Code sessions

Tenant is a Go-native, single-binary AI agent (see README.md and docs/ARCHITECTURE.md).
`go build ./...`, `go test ./...`, `go vet ./...` and `sh scripts/lint.sh` are the checks;
CI runs them plus the security workflow, and a CI run costs real money, so run the
equivalent locally and batch fixes before pushing.

## Coding rules: the Power of 10, as Tenant follows them

NASA's ten rules for safety-critical code (Holzmann, 2006:
https://en.wikipedia.org/wiki/The_Power_of_10:_Rules_for_Developing_Safety-Critical_Code),
read for Go and for an agent. They were written for C that flies, so two of them (3 and 9)
cannot hold here as written; each says what holds in its place. New code follows all ten.
For rules 1, 4 and 7 a check holds the tree, and what old code breaks them is on a list
that only gets shorter; the others are held by review. The code of a security decision
(approval, the sandbox, the fleet link, secrets, the verified cores of
`docs/VERIFIED-CORES.md`) gets the strict reading of every rule.

| # | The rule here | Held by |
|---|---|---|
| 1 | No new `goto`. No function that calls itself, by itself or by way of other functions: write a loop. One that must recurse is listed with what bounds its depth. | `internal/archtest/recursion.go` |
| 2 | Every loop ends on something a reader can point to: a length, a count, a named cap on retries, a deadline. A loop meant to run for the life of the process ends on its context. Where an input decides how long a loop runs (a model's reply, a remote answer, a file), the input has a size limit first. | review |
| 3 | Cannot hold: Go allocates everywhere. In its place, nothing from outside is read without a size limit (`io.LimitReader`, `http.MaxBytesReader`), and no queue, cache or history grows without a cap. | review |
| 4 | A function is at most 60 lines of code. A longer one that is already listed may only shrink: new code goes in a function of its own. | `internal/archtest/funclen.go` |
| 5 | Go has no assertions. A function checks what must be true of its arguments and returns an error when it is not; it does not panic on input. A verified core states the same as a contract. | review; `scripts/proofs.sh` |
| 6 | Declare a thing in the smallest scope that works. No new package-level variable that changes after start-up. | review |
| 7 | Every returned error is handled, or discarded in the open with `_ =`. What crosses a trust boundary (a model, a remote machine, a file, a request) is validated where it comes in. | `scripts/lint.sh` (errcheck), which does not ask about `fmt.Fprint*`, a deferred `Close` or `Rollback`, or tests; and `internal/archtest/writeclose.go`, which fails for a file opened for writing (its flags written in the call) and closed only by `defer` |
| 8 | Go has no preprocessor. The nearest things stay rare: no new kind of build tag beyond the operating system, the processor and the few test builds there are; no cgo; `unsafe` only where a system call needs it; `reflect` only where a type is not known until the program runs. | review |
| 9 | Cannot hold: every interface call in Go is a function pointer, and Tenant's tools are added while it runs. In its place, no pointer to a pointer, and the code of a security decision calls functions by name, so a reader can follow it. | review |
| 10 | `go vet`, `staticcheck` and `govulncheck` find nothing, the race detector passes and the proofs verify, on every change. | `scripts/lint.sh`, CI |

The lists, and how each gets shorter:

- `internal/archtest/testdata/funclen.golden`: the functions over 60 lines of code when the
  rule came in, and their length then. The lines of a table (a composite literal) are not
  counted; a function written inside one is. `go test ./internal/archtest -update` lowers
  the list after a function is shortened or split, and the test fails until then for one
  that is no longer over the limit. A listed function that is renamed or moved keeps its
  line under the new name; nothing else is added.
- `recursionBound` in `internal/archtest/recursion.go`: the functions that can call
  themselves, each with its bound. A new entry needs a bound a reader can check. The check
  reads syntax, one package at a time. It does not see a method called on any value but its
  receiver (`child.walk()`, or the receiver under another name), a function and a method
  that call each other, or a cycle through an interface, a function value or another
  package. It counts a cycle between files that are never built together (one for Linux,
  one for Windows) though it cannot happen. The real call graph shows what it misses:
  `go install golang.org/x/tools/cmd/callgraph@latest`, then
  `CGO_ENABLED=0 GOOS=linux callgraph -algo static ./...` (and `darwin`, `windows`); a
  cycle in what it prints is a recursion. When the rule came in, that graph showed no
  recursion the check misses, on any of the three. A bound that begins `JSON:` means
  encoding/json refuses nesting deeper than 10,000, so a walk over what it decoded is no
  deeper; `TestJSONNestingIsCapped` in `internal/archtest/recursion_test.go` holds that.
  `gotoAllowed`, in the same file, is the `goto` statements there were.
- `scripts/errcheck-baseline.txt`: the errors nobody checked when the rule came in.
  `sh scripts/lint.sh -update` drops the ones since handled. Nothing is added: handle the
  error, or discard it with `_ =`.

Go files carry no comments. The only comment-shaped lines are the ones a tool reads:
`//go:` directives (build tags, embeds); `//lint:` directives for staticcheck; a mark a
scanner reads on the line it excuses (`// NOSONAR` for SonarCloud, `// gitleaks:allow` for
gitleaks); the `// +gobra` header and the `// @` and `/*@ ... @*/` annotations of a
verified core; a generated file's `// Code generated ... DO NOT EDIT.` line; and the
`// Output:` block of an `Example` test.
Files under `testdata/` are fixtures and are left as they are. What the code cannot say for
itself (why a thing is done, what a check misses) goes in `docs/` or in the commit message.

`sh scripts/lint.sh` installs its two tools with `go install`, at pinned versions, and adds
nothing to `go.mod`.

## The public documentation lives on the website

The reference users read is https://findtime.net/tenant/docs/, built from Markdown in the
findtime-net repository (https://github.com/Dog279/findtime-net, `tenant-docs/src/`). The
site keeps a copy of the docs per version, and its version menu switches between them:

- **Latest** (`/tenant/docs/`) is the newest release's docs, so a reader is not told about
  things their Tenant does not have.
- **Pre-release** (`/tenant/docs/pre-release/`) describes this repository's `main` branch.
  It is what the Markdown builds into, so it is where every docs change lands.
- Each release (`/tenant/docs/vX.Y.Z/`) keeps the frozen copy made when it was tagged.

`docs/` in this repository is for contributors: architecture, design, runbooks, change notes.

## Rule: a change to behavior ships with its documentation change

When a pull request changes anything a user can see or type, the matching page on the site
changes in the same piece of work:

1. Check out the site next to this repository if it is not there:
   `git clone https://github.com/Dog279/findtime-net ../findtime-net`.
2. Edit the page(s) under `../findtime-net/tenant-docs/src/` (the table below says which),
   then `sh tenant-docs/build.sh && npm run check` there (pandoc: `brew install pandoc`) and commit the
   Markdown and the generated HTML together. The build writes the Pre-release copy
   (`public/tenant/docs/pre-release/`); it does not touch Latest or a frozen release.
3. Open a findtime-net pull request that references the TENANT pull request. Merge it when
   the TENANT one merges, never before: Pre-release documents `main`.
4. In this repository, update README.md if the feature is listed there, CHANGELOG.md as
   usual, and any `docs/*.md` runbook that describes the changed behavior.

Keep the docs tied to the code, not to memory: the CLI registry (`cmd/tenant/cliregistry.go`,
the command's own flags), the slash-command registry (`internal/tui/cmd_*.go`), the
configuration types (`internal/config/*.go`), the plugin descriptors
(`cmd/tenant/plugin_*.go`) and the dashboard routes (`internal/dashboard`) are the sources
of truth. A syntax example in the docs must match the registry row it documents.

### Which code maps to which page

Paths are under `tenant-docs/src/` in findtime-net.

| Changed in TENANT | Update |
|---|---|
| `cmd/tenant/cliregistry.go`; a command's flags in `cmd/tenant/*ctl.go`, `commands.go`, `serve.go` | `reference/cli.md`, plus the area page that explains the command |
| `internal/tui/cmd_*.go` (a slash command or its help row) | `reference/slash-commands.md`, plus the area page |
| `internal/config/config.go` (a `config.json` key) | `reference/config.md`, plus the page that explains the feature |
| `internal/config/providers.go` (provider kinds) | `models/providers.md`, `reference/environment.md` |
| `internal/config/route.go`, `internal/route` | `models/routing.md`, `reference/config.md` |
| `internal/config/mcp.go` (`mcp_servers`) | `mcp/local.md`, `reference/config.md` |
| `internal/config/settings.go`, `cmd/tenant/execprofiles.go`, `internal/sandbox` | `reference/settings.md`, `first-launch/sandbox.md` |
| `internal/approval`, tool rules, command rules, presets (`permissionsctl.go`) | `first-launch/permissions.md`, `mcp/trust.md`, `dashboard/approvals.md` |
| `internal/dashboard` (a page, a route, a form, the REST API) | `dashboard/pages.md`, `dashboard/api.md`, and the page's own topic |
| `cmd/tenant/plugin_*.go` (a plugin's tools, flags, keys, configure fields, doctor check) | `mcp/built-in-tools.md`, `mcp/integrations.md`, `reference/environment.md` |
| `cmd/tenant/mcp*.go`, `internal/plugins/mcpremote` | `mcp/remote.md`, `mcp/trust.md`, `mcp/memory-server.md` |
| `cmd/tenant/setup.go`, `setupctl.go`, `internal/tui/setupmenu.go` | `first-launch/setup-wizard.md` |
| `cmd/tenant/doctor*.go` | `first-launch/doctor.md` |
| `cmd/tenant/service*.go`, `update.go`, `scripts/install.*`, `.goreleaser.yaml` | `setup/service.md`, `setup/update.md`, `setup/install.md`, `setup/requirements.md` |
| `cmd/tenant/backupctl.go`, `internal/backup` | `setup/backup.md` |
| `cmd/tenant/privacyctl.go`, `internal/privacy` | `setup/privacy.md` |
| the data or config dir layout (a new file or folder) | `setup/directories.md` |
| `internal/memory/*`, `cmd/tenant/memory_*.go`, the soul | `first-launch/memory.md` |
| skills (`internal/skillpkg`, `internal/memory/skills`, `cmd/tenant/skill*.go`) | `first-launch/skills.md` |
| `internal/model` (router, fallbacks, health gating, profiles, tool formats, reasoning) | `models/switching.md`, `models/fallbacks.md`, `models/tuning.md`, `models/local.md` |
| helpers (`agentctl.go`, `builtinagents.go`, `builtinsouls/`), `internal/orchestra`, research, goal, review | `models/helpers.md`, `models/teams.md` |
| `cmd/tenant/eval*.go`, `internal/eval` | `models/eval.md` |
| `cmd/tenant/judgeloop.go`, `internal/agent/judge.go`, `internal/model/systemone` (the Judge); `cmd/tenant/qualitymodel.go` (the Quality model) | `models/judge.md`; `models/eval.md` |
| `internal/uicomp`, the `ui` host tool in `cmd/tenant/toolmux_build.go`, `internal/tui/components.go`, the component path in `internal/dashboard/ssr_chat.go` (the components the agent answers with) | `mcp/built-in-tools.md`, `dashboard/pages.md`, `first-launch/terminal-ui.md`, `models/eval.md` |
| `cmd/tenant/cronmgr.go`, `internal/cron` | `dashboard/cron.md` |
| `internal/logs`, `cmd/tenant/logs*.go`, `logctl.go`, alerts, `attach.go` | `dashboard/logs.md`, `dashboard/api.md` |
| the Discord relay, the iMessage responder | `dashboard/access.md` |
| `internal/peering`, `cmd/tenant/peer*.go` | `models/teams.md` (Peers), `reference/cli.md` |
| a new `os.Getenv` | `reference/environment.md` |
| the terminal UI's keys, timer or session commands | `first-launch/terminal-ui.md` |

A quick completeness check before opening the PR: `git diff --name-only origin/main`, map each
file through this table, and `grep -rn "<the command, flag or key>" ../findtime-net/tenant-docs/src`.

### Versions

When a release is tagged, freeze the docs for it in findtime-net:

```sh
sh tenant-docs/snapshot.sh vX.Y.Z
```

That builds the docs, writes `public/tenant/docs/vX.Y.Z/`, lists the version in
`public/tenant/docs/versions.js`, which the site's version menu reads, and makes the release
Latest: `public/tenant/docs/` becomes a copy of the frozen pages. Commit all of it. Only a
release is frozen. For a prerelease tag (`v0.4.0-beta.1`) the script refuses, because
Pre-release is what documents it.

A frozen version is never edited, except to correct a statement about what that version
actually did. After correcting the newest one, run `sh tenant-docs/latest.sh` so Latest shows
the correction.

## Other repository conventions

- `docs/ARCHITECTURE.md` carries generated repository facts (`scripts/docfacts`). Regenerate
  them from a clean, detached worktree of the commit, never from a checkout that has
  `.claude/worktrees/` inside it, or the counts are inflated and CI fails.
- Secrets never go in the repository: `config.json`, `credentials.json` and the data dir live
  in the operator's home directory. Tests use fixtures and the `echo` backend.
