---
name: versioning
description: Decide Tenant's next version number and stage (0.MINOR.PATCH, -alpha.N / -beta.N / -rc.N) from what changed since the last tag, and cut the tag when Dylan asks. Use when asked what the next version is, to cut, tag or name a release or prerelease, or before writing a version number anywhere.
---

# Versioning Tenant releases

The number and the stage are decided here, from the commits. *When* to release is Dylan's
call every time: work out the tag and say it, and tag only when he asks.

## The shape

- A release is `v0.MINOR.PATCH`. A prerelease is `v0.MINOR.PATCH-STAGE.N`, where STAGE is
  `alpha`, `beta` or `rc` and N starts at 1.
- Nothing else goes after the dash. `tenant update` (`internal/selfupdate`, `Stage`) ranks
  alpha < beta < rc < release, and `-dev.` marks a development build. A computer on a
  prerelease follows every version at least as finished; one on a release follows releases only.
- MAJOR stays 0 until Dylan declares 1.0.
- Numbers climb with the work: each batch of new work gets its own PATCH (0.4.1, 0.4.2 …
  0.4.17), not a long `alpha.N` chain on one number.

## 1. Gather the facts

```sh
git fetch -q origin --tags
last=$(git describe --tags --abbrev=0 origin/main)                    # newest tag, any stage
release=$(git describe --tags --abbrev=0 --exclude='*-*' origin/main) # newest release
git log --no-merges --format='%h %s' "$last"..origin/main
git diff --stat "$last" origin/main
```

Read the commits *and* their diffs. The type prefix (`feat`, `fix`, `perf`, `docs`, `test`,
`chore`) is a hint. What the diff changes decides.

## 2. How big is the change?

**Breaking: bump MINOR** (0.4.x becomes 0.5.0). An existing install, or the person running
it, has to do something, or an older and a newer Tenant stop working together:

- a CLI command or flag, slash command, `config.json` key, settings field, or REST API route
  (`/api/…`) is removed, renamed, or changes meaning (`cmd/tenant/cliregistry.go`,
  `internal/tui/cmd_*.go`, `internal/config`, `internal/dashboard`). A dashboard page
  that is reworked or removed is not breaking: nothing depends on it but a person;
- data on disk that the previous version can no longer read, or a migration that needs a person;
- a fleet master and its machines, or two peers, that must be updated together: the link's
  methods or messages changed (the list in `childrehome_test.go`), or a key or certificate
  format changed;
- a default that changes what an existing install does without being asked, in a way that
  stops a working setup;
- a platform, an architecture or an install path that is no longer supported.

A commit with `!` after its type, or `BREAKING` in its body, is breaking. When in doubt,
call it breaking and say why. A line already one MINOR above the newest release (for
example 0.5.0-alpha.2 when the newest release is 0.4.x) does not bump MINOR again.

**Anything else shipped: bump PATCH.** That covers features that add something (a new
command, tool, key or page), fixes, performance work, dependency bumps, and the scripts
people run (`scripts/install.*`, `scripts/hardening/`).

**Nothing shipped: no release.** Changes only to `docs/`, tests, CI or `.claude/` need no
tag. Say so.

## 3. Which number?

- **`last` is a release X.Y.Z:** the next number is X.Y.Z bumped by step 2.
- **`last` is a prerelease of X.Y.Z, and the commits since only fix or finish what X.Y.Z
  already has** (no new command, tool, key or page): stay on X.Y.Z. Step 4 picks the stage.
- **`last` is a prerelease of X.Y.Z, and the commits since add something new:** bump from
  X.Y.Z by step 2, to X.Y.(Z+1) or X.(Y+1).0. X.Y.Z then stays a prerelease that was never
  shipped as a release, which is fine.

## 4. Which stage?

Evidence of real use, strongest first:

1. what Dylan said in the conversation;
2. "Proven on …" or "tested on …" in commit bodies and pull requests;
3. memory notes about runs on the lab fleet (`ssh lab-*`) or his machines.

CI passing proves only CI.

- **alpha**: some change has not run on a real machine outside CI. Also alpha when a change
  touches a risky area and has not been through an update round: the fleet link and
  enrollment, `tenant update` and rollback, the installers and the service, process
  protection, the sandbox, secrets and credentials, store migrations. And when Dylan asks for
  "a build to try".
- **beta**: every change has run on real machines (an update round on the lab fleet or
  Dylan's machines), with no regression open.
- **rc**: a beta of the same number that held up, with only fixes since. Meant to ship as it is.
- **release** (no suffix): an rc that held up. Or, straight after a release, a PATCH whose
  every change is low-risk (none of the risky areas above) and has been checked where it
  matters.

N is the next number for the same version and stage; a later stage starts again at 1. A
version never goes back a stage: there is no X.Y.Z-alpha.3 after an X.Y.Z-beta.1. New
features after a beta take the next number (step 3).

## 5. Say it, then tag on Dylan's word

Before any tag, state:

- the tag, and the previous tag;
- the bump and the stage, with one line of why for each;
- the commits it adds, grouped as breaking, features and fixes;
- how far the newest release is behind, if more than a few numbers have gone by. If a line
  looks ready to ship as a release, name it.

When he says to cut it:

1. `git fetch origin --tags`. Make sure the tag exists neither locally nor on `origin`, and
   tag the SHA of `origin/main` explicitly.
2. **Prerelease:** `git tag -a vX.Y.Z-stage.N -m "Tenant vX.Y.Z-stage.N" <sha>`, then
   `git push origin vX.Y.Z-stage.N`. That push alone is the release. `CHANGELOG.md` keeps
   `## Unreleased`, and the docs are not frozen.
3. **Release:** first land on `main` a commit that renames `## Unreleased` in `CHANGELOG.md`
   to `## X.Y.Z (YYYY-MM-DD)` and opens a new empty `## Unreleased` above it. Then tag that
   commit `-m "Tenant vX.Y.Z"` and push the tag. Then freeze the docs in findtime-net
   (`sh tenant-docs/snapshot.sh vX.Y.Z`, see CLAUDE.md), which also makes it the site's Latest.
4. The tag starts `.github/workflows/release.yml` (about 6 minutes, then smoke jobs on three
   systems). Check `gh release view vX.Y.Z… --json assets` against the previous release:
   17 files.
