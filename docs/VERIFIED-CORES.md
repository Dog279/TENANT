# Verified cores

A verified core is a security decision written small enough for a machine to check it for
every input. The [Gobra](https://github.com/viperproject/gobra) verifier reads the Go code
and the claims written on it, and either proves the claims or does not. A test tries the
inputs someone thought of. A proof has no such list.

This page is the convention: what a core is, how it is checked, how to add one, and what a
proof does not say.

## The cores

| Decision | Core | Claims | Evidence |
|---|---|---|---|
| A command may be uid 0 in its container only where that is the account Tenant runs as (rootless Docker, decision D10 of `docs/plans/docker-sandbox-hardening.md`) | `internal/sandbox/container_idmap_core.go` | `internal/sandbox/container_idmap_claims.gobra` | `mappedRoot`, made only by `proveMappedRoot` |
| A fleet machine refuses by itself what its own ceiling rules out, and asks its master about the rest and nothing else | `internal/fleet/gate_core.go` | `internal/fleet/gate_claims.gobra` | `forMaster`, made only by `leaveToMaster` |
| A frame goes on to the master's other checks only of a machine `fleet.json` says is confirmed; of the calls that refuse a machine its link, the one that took the link's `told` flag tells it, and only a revoked or unknown machine that is not marked as removed | `internal/fleet/refuse_core.go` | `internal/fleet/refuse_claims.gobra` | none: `frameStep` and `refuseStep` answer with a value; only `guard.admit` may call the first, only `link.refuse` the second and `owesNotice`. The proof is of each decision on the values it is given: not of how the two callers use the answers and the flag, and not of the order in which a link's goroutines act |
| The screen tools send a terminal no keys and no text, and of the pointer only a plain left click and the wheel | `internal/plugins/desktop/terminal_core.go` | `internal/plugins/desktop/terminal_claims.gobra` | none: `ruleFor` answers with a value, and only `Target.allows` may call it |
| The wildcard match behind a tool rule: for a pattern and an action, the answer is what `*` and `?` mean | `internal/approval/glob_core.go` | `internal/approval/glob_claims.gobra` | none: `globMatch` answers with a value, and only `matchRank` may call it. The proof is that its loops agree with the definition of matching written beside them (`matchesFrom`), so that definition is what a reader checks. What `matchRank` adds around the answer is not in the proof |
| Only two kinds of turn are answered yes for the screen tools: one an operator stamped, on the `local` surface, with no relay, scheduled job or script behind it; and one of a scheduled job (`cron-exec`) whose own setting allows the computer, with no script behind it. On every surface but `cron-exec` the job's setting changes nothing; an action the relay's or the scheduled jobs' exec switch guards is answered yes only with the switch on | `cmd/tenant/origin_core.go` | `cmd/tenant/origin_claims.gobra` | none: `screenAllowed` and `switchAllows` answer with a value. Only `operatorTurn`, which leaves the job's setting out, and `screenTurn`, which reads it from the job's modes, may call the first, only the relay's lock (`relayManager.execLocked`), the cron runner (`buildCronRunner`) and the check that holds a job on a fleet machine (`fleetJobs.held`) the second. That the stamps and the job's setting are set where they should be and carried to a turn's helpers is not in the proof |
| A fleet machine's audit log checks out only as an unbroken chain: each record names the hash of the line before it and the next number, record 1 as the first line the start value; a line that is not a record is chained through | `internal/fleet/auditchain_core.go` | `internal/fleet/auditchain_claims.gobra` | none: `auditStep` answers with a value, and only `auditCheck.line` may call it. A hash is a string the caller computed: SHA-256 is taken as given, and so is the parse that says a line is a record |
| The Security log's chain checks out only unbroken: each record's hash is its link computed from the link of the record before it (from the start value, or a bundle's header), a record read again only as the copy kept of it, a closing line only naming what the chain has | `internal/logs/store/chainwalk_core.go` | `internal/logs/store/chainwalk_claims.gobra` | none: `chainStep`, `chainFrom` and `chainOpen` answer with values; only `checker.check`, `checker.record` and `checker.endSource` may call them, and `Store.Verify` and `VerifyBundle` walk every line through `checker.check`. The proof is of each line's decision, with two claims over any run of lines. A link is a string the caller computed: HMAC-SHA256 is taken as given, and so are the content check and the links the checker keeps of an overlapping archive |
| An update swaps a binary in only on a release whose signature verified with a key the build carries, on a release's checksums in a build that carries none, or under `updates master` on the archive its master named (TEN-636) | `internal/selfupdate/verdict_core.go` | `internal/selfupdate/verdict_claims.gobra` | `verdict`, made only by `Decide`, which only `updateEnv.swapIn` and `childSwap` in `cmd/tenant` may call; `MasterChecks`, which only `childUpdater.checksFor` may call, since which rule applies is the machine's own word; `Swap` refuses without one, and refuses a zero one, which Go's type inference lets another package make. What `Decide` is asked about is set only in `selfupdate`'s `checks.go`, each fact by the check it names |

The list the tests read is `cores` in `internal/archtest/cores.go`.

## What a core is

- **One Go file, named `*_core.go`**, in the package that uses it. The rest of the package
  calls it. It holds the decision and the types the decision needs, and nothing else.
- **Its first line is the Gobra header**, `// +gobra`. Gobra reads the files of a directory
  that carry the header and skips the others. It finds the header anywhere in a file, in a
  comment or a string too, so no other `.go` or `.gobra` file may contain it (tests and
  `testdata` aside, which Gobra skips).
- **It imports nothing Gobra has no stand-in for.** The allowed list is `coreImports` in
  `internal/archtest/cores.go`. A stand-in covers some functions of its package, not all.
  The id-map core imports nothing, and that is the easiest state to keep.
- **No generics.** Gobra v26.09 also refuses `for i := range 3`, the `min` builtin and the
  `slices` package. The proof run says so in a few seconds.
- **The specifications are comments in the Go file**: lines that start with `// @`, and
  text between `/*@` and `@*/`. Go ignores them.
- **An annotation inside a function does nothing a program can see.** Gobra reads the
  annotations as code and Go does not, so one that changed a variable of the function,
  returned, or wrapped a statement would make the proof be about another program than
  the one Go builds. Inside a function an annotation is a loop's `invariant` or
  `decreases`, an `assert`, a `fold` or `unfold`, a statement that begins with `ghost`, a
  call of a function declared ghost, an assignment to a variable declared ghost, or
  `with NAME` on a range loop, and nothing else. The list is in
  `internal/archtest/annotations.go`.
- **Nothing is taken on trust.** No `assume`, `inhale` or `trusted` in a core or its
  claims.
- **The claims are a `.gobra` file beside it**, with the same header and the same package
  name. Each claim is a function that calls the real functions and asserts what the claim
  says. Go never compiles this file. In a `.gobra` file the specification lines are written
  without the comment marks.
- **It names what is its alone.** A proof says something about the program only while the
  proven function is the one that decides. A core that gates an action returns evidence: a
  pointer to an unexported struct that only the core makes. The entry in `cores` lists the
  evidence types and, for each function that makes one, the functions allowed to call it.
  A function another package calls is exported, and its callers there are listed by their
  directory and name (`cmd/tenant:childSwap`).

`TestVerifiedCores` in `internal/archtest` holds the tree to all of this on every
`go test` run. It fails when:

- a file carries the header and is not a listed core, or a listed core lacks it;
- a core imports a package outside the list, or uses generics;
- any other file of the package makes a value of an evidence type, keeps one by value,
  or writes one of its fields;
- a function outside the allowed callers names a function the core restricts;
- `scripts/proofs.sh` does not verify exactly the directories that hold a core, or takes
  Gobra from an image that is not named by a release and a digest;
- an annotation inside a core's function is not one of the forms above, or a core or its
  claims take something on trust (`TestCoreAnnotations`);
- the Proofs job does not run that script, or does not start when a core changes.

## How the proofs are checked

```sh
sh scripts/proofs.sh
```

The script needs Docker with a Linux engine and nothing else. It runs Gobra from the
project's own image, `ghcr.io/viperproject/gobra` at release v26.09, named by digest. The
repository is mounted read-only and the container has no network. The id-map core takes
about a minute, each of the others under a minute,
most of it Gobra starting; the whole run about four minutes.

The Proofs job (`.github/workflows/proofs.yml`) runs the same script on the Ubuntu runner.
It starts only when a `*_core.go` file, a `.gobra` file, the script or the workflow
changes. A run pulls an 800 MB image, and CI minutes are paid for.

Two things about the result:

- **"Gobra found 0 errors"** and exit code 0 is a proof.
- **No answer is a failure.** When a claim does not hold, Gobra often prints no error: the
  solver runs until something stops it. The script stops each directory after ten minutes
  (`PROOFS_LIMIT`, in seconds) and reports it as not proven. Gobra then names the function
  it was still working on.

## Adding a core

1. Move the decision into a `*_core.go` file in its package: plain functions over numbers,
   booleans, structs and slices. Leave parsing, formatting and anything that touches the
   machine in the callers. Give each result a name, so a specification can speak of it.
2. Put the header on line one. Write what each function requires and ensures, each loop's
   invariants, and `decreases` for termination.
3. Write the claims in a `.gobra` file beside it.
4. Add the core to `cores` in `internal/archtest/cores.go`, with its evidence types and
   allowed callers, and its directory to `PACKAGES` in `scripts/proofs.sh`. Add a row for
   each proven function to "What is machine-checked" in `SECURITY.md`: the function and
   the property in one sentence. A test fails while a core's file is not named there; the
   rows themselves are yours to keep true.
5. Run `sh scripts/proofs.sh` and `go test ./internal/archtest/`.
6. Plant a bug in the Go code and run the script again. It must fail. A specification that
   accepts wrong code proves nothing. Take the bug out.
7. Keep the ordinary tests. They run on every platform on every change, and they check the
   compiled program. The proof checks the source.

## What writing a proof takes

Learned on the first core. The spike's full notes are in `docs/proofs/ten-630/`.

- **State the range of every unsigned number.** Gobra does not know that a `uint32` is 0 or
  more, or where it stops. The id-map core says it in `rowOK` and `isUint64`, and each
  function requires it of its inputs. Go's types keep that promise at every call.
- **Do not rely on `--overflow`.** It stopped with an internal error on a helper that has a
  quantifier. Show that a sum has room by the ranges instead.
- **Use a named constant for a shift.** Gobra does not work out `1<<31 - 1` inside an
  expression. It does in a constant declaration.
- **A loop forgets what was known about a slice.** Repeat the fact as an invariant.
- **A call forgets it too**, unless the caller keeps part of its access to the slice. The
  claims hold half (`acc(rows, 1/2)`) and the functions take a quarter.
- **A range loop over an empty slice leaves its index unconstrained.** Write invariants
  that hold for any index then: guard with `j < len(rows)`, not `0 <= i0`.
- **"There exists" is hard for the solver.** Promise it in one direction
  (`res ==> exists ...`), and name the witness before using it: `var k int :| P(k)`.
- **Calling a proven lemma can cost more than repeating its steps.** One claim that called
  a lemma twice got no answer in eight minutes.

To find what does not hold when there is no answer, cut the proof into pieces. Remove the
body of every function but one: a function without a body is taken on trust. Or put
`assume false` after a line of a claim: what stands before it is checked, the rest is
skipped (take it out again: the architecture test refuses one that is left in). Always run with a time limit.

## What a proof does not say

- **That Gobra tells an annotation from code.** It does not. Go reads a `// @` line and
  the text between `/*@` and `@*/` as comments; Gobra reads them as code. A statement of
  the function moved into one, or a `return` written in one, is verified as if it ran,
  and the program Go builds does without it: Gobra accepted both when tried on the rule
  matcher. `TestCoreAnnotations` is what refuses them. It reads lines, not Gobra's
  grammar, so the ordinary tests of the compiled function stay the check on the program
  Go builds. Gobra's `--eraseGhost` prints the program as it sees it without ghost code;
  what it prints is not Go (a `p++` comes out as `p += 1`), so it is for reading and
  not for an automatic comparison, and it leaves out a `return` in a ghost block.
- **That Gobra and its solver are right.** Gobra calls itself a prototype.
- **Anything about code outside the core.** The parser that feeds it, the code that acts on
  its answer and the kernel are not in the proof. The architecture test holds the callers
  to the evidence, where a core has one, and a core's listed callers to naming its
  functions. That a caller passes the right values and does what the answer says is for
  the ordinary tests.
- **Anything about the compiled binary.** The proof is about the source.
- **More than the claims say.** Read the `ensures` lines. A property nobody wrote down is
  not proven.

Each core's file says what its own proof assumes and leaves out.

## The tool version

Gobra is pinned in one place, `IMAGE` in `scripts/proofs.sh`, as `name:release@digest`. To
take a newer release, change the tag and the digest together and run the script. A newer
Gobra can reject a proof an older one accepted, or the other way round, so treat it like a
compiler upgrade and read the output.

The job does not use the `viperproject/gobra-action` wrapper. That action builds two images
on every run from parts that are not pinned (`alpine:latest`, and a package installed with
`apt-get`), so the run would be only partly pinned and slower. The script is also the same
command on a developer's machine and in CI.

The job keeps no result cache. A cached result is a claim that was not checked again, the
job runs only when a core changes, and a run costs about four minutes of proving.
