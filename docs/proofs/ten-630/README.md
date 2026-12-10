# Gobra spike: the id-map claims, machine-checked (TEN-630)

Date: 2026-12-09. Decision D10 in `docs/plans/docker-sandbox-hardening.md`.

**Since then.** This folder is the spike as it ended, and it is not kept up to date. The
proof now lives beside the code and CI runs it: the functions moved to
`internal/sandbox/container_idmap_core.go` with their specifications, the claims to
`internal/sandbox/container_idmap_claims.gobra`, and the gap the spike found is closed
(`idMapRow` has 32-bit fields, TEN-645). The convention is `docs/VERIFIED-CORES.md`
(TEN-631).

The three functions in `internal/sandbox/container_idmap.go` that decide whether a
command may be uid 0 inside its container each carry a `claim:` comment. This folder
holds a proof of those claims that the Gobra verifier accepts, and what it took.

**Result.** Gobra verifies all three claims, for every map of 32-bit numbers, every
account and every id. For a map with numbers past 32 bits the claim on `rootIsOnly` is
false, and a plain Go program shows it (see "What the proof found").

**Recommendation.** Go, for small decision functions like these. See the end.

## The files

| File | What it is |
|---|---|
| `container_idmap_core.gobra` | `outsideID`, `rootIsOnly` and `proveMappedRoot` with their specifications, in Gobra's own file form. |
| `container_idmap_claims.gobra` | The claims, each as a function that calls the real functions and asserts what the claim says. |

These are a record, not the shipped code. Go does not compile them (the extension), and
no test or CI job runs them. With the specifications taken out, the Go in
`container_idmap_core.gobra` differs from the shipped functions in three lines:

- `rootIsOnly` and `proveMappedRoot` name their result (`res`, `m`), so a specification
  can speak of it;
- `1<<31-1` is the named constant `maxOwnID`. Gobra works out a shift only in a
  constant declaration.

`outsideID` is the shipped function to the byte.

## How to run it

Gobra v26.09 (commit `d2c5af5450`), Z3 4.16.0, JDK 21, on Windows 11. The bundle is
`GobraToolsWin.zip` of release `v2.0.5` of `github.com/viperproject/gobra-ide`; its
jar's entry point for the command line is `viper.gobra.GobraRunner`.

```sh
Z3_EXE=<bundle>/z3/bin/z3.exe java -Xss128m -cp <bundle>/server/server.jar viper.gobra.GobraRunner \
  -i docs/proofs/ten-630/container_idmap_core.gobra docs/proofs/ten-630/container_idmap_claims.gobra
```

Output, from the repository root:

```
Gobra 0.1.0-SNAPSHOT (d2c5af5450540c502855e53f4a5af1ba7630c41f@HEAD)
(c) Copyright ETH Zurich 2012 - 2026
Verifying package ...\docs\proofs\ten-630 - sandbox [11:40:31]
Gobra found 0 errors.
```

Exit code 0, 74 seconds (78 and 79 seconds on two earlier runs). The three functions
without the claims file take 17 to 27 seconds.

## What is proven

Every function is also proven to end (`decreases`).

- **`outsideID`.** When it says yes, the result is `r.outside + (id - r.inside)` for the
  first row `r` that covers `id`. When it says no, no row covers `id` and the result
  is 0. The result fits in 64 bits, so the addition did not wrap. This is more than the
  claim asks (a row, not the first row).
- **`rootIsOnly`.** A yes implies `onlyRoot`: the account is not 0, one row maps id 0
  inside to the account and maps no other id, and no other row covers id 0 inside or
  reaches the account outside.
- **The claim on `rootIsOnly`, as its comment states it** (`claimRootIsOnly`): a yes
  implies `own != 0`, `outsideID(rows, 0) == (own, true)`, and for every id other than 0
  `outsideID(rows, id) != (own, true)`. The function calls the real `rootIsOnly` and
  `outsideID`.
- **The claim on `proveMappedRoot`** (`claimProveMappedRoot`): a non-nil result has
  `uid == ownUID != 0`, `gid == ownGID != 0`, and `onlyRoot` for the uid map and for the
  gid map. The two maps may be the same slice.

## What the proof assumes

- **Every number in a map is 0 to 2^32-1** (`rowOK`). `parseIDMap` returns no other row
  (it parses with a bit size of 32), and every production caller takes its maps from
  `parseIDMap`. That `parseIDMap` keeps this promise is not proven here: it uses `fmt`,
  `strings` and `strconv`, and Gobra's stand-in for `strconv.ParseUint` already states
  the bound, so a proof would rest on that stand-in.
- **An unsigned number is 0 to 2^64-1** (`isUint64`). Go guarantees it. Gobra does not
  know it, with or without `--overflow`, so each function is told about its inputs.
- **Gobra and Z3 are right.** Gobra calls itself a prototype.

## What is not proven

- That `rootIsOnly` says yes whenever `onlyRoot` holds (the other direction). The solver
  gave no answer. The claim does not ask for it.
- The step from `proveMappedRoot`'s result to "uid 0 inside is the account and no other
  uid is", as one checked chain. `onlyRootMeans` proves that step for every map and
  account that have `onlyRoot`; calling it from the claim on `proveMappedRoot` got no
  answer in eight minutes. The two are joined by reading.
- That the two subtractions cannot go below zero. Each sits behind its own `>=` test in
  the code; Gobra was not asked to check it, because `--overflow` does not work here.
- Anything about `parseIDMap`, the guard line, or the code that calls these functions.

## What the proof found

The claim on `rootIsOnly` says "for every id != 0". It is false for a map with numbers
past 32 bits. With the rows `{0, 1000, 1}` and `{5, 2^64-1, 2000}` and the account 1000,
the shipped `rootIsOnly` says yes, and the shipped `outsideID` maps id 1006 inside to
1000: the addition wraps past 2^64. A Go program that copies the two functions
unchanged prints it.

No production path reaches this, because `parseIDMap` refuses a number that does not fit
in 32 bits. But the functions take any rows, the claim says "every", and
`TestMappedRoot_ClaimsHoldForEveryMap` never tries a number that large. The proof would
not go through until the 32-bit bound was written down.

Two ways to close it: give `idMapRow` 32-bit fields, so such a row cannot exist, or have
`rootIsOnly` and `outsideID` refuse a row with a larger number. Neither is done here.

## What the tool needed

The ticket's questions:

- **Where the annotations sit.** In the `.go` file as comments (`// @ requires ...`,
  `/*@ ... @*/`), which Go ignores. The same lines in a `.gobra` file must be written
  without the comment marks: there they are plain comments and Gobra skips them. A
  `.go` file and a `.gobra` file can make one package, so the claims can sit beside the
  code in a file Go never compiles.
- **Whether the functions must move to a file with no imports.** In practice, yes.
  Gobra reads every file it is given whole, and on the shipped file it stops before any
  proof on five type errors: `fmt.Errorf` (its stand-in for `fmt` is empty), `append`
  (it wants a permission as first argument), and the constant `mappedRootGuard` (string
  literals joined with `+`). Giving it the whole package was not tried: other files of
  the package import `os` and `os/exec`, for which Gobra ships no stand-in.
- **Go 1.27 syntax.** The three functions use none. Gobra v26.09 refuses a generic
  function, `for i := range 3`, the `min` builtin and the `slices` package.
- **Overflow checking.** `--overflow`. On this proof it reports a possible overflow in
  the helper functions and then stops with an internal error
  (`NoSuchElementException: key not found: k_V1`) on a helper that has a quantifier.
  The proof states the number ranges by hand instead.
- **How long a run takes.** 74 to 79 seconds for everything, 17 to 27 for the three
  functions, about 4 when it stops on a type error.

What else it cost:

- **A proof that fails often gets no answer.** The default backend (Silicon) printed an
  error message for some failures and ran without end for others. Three bugs were
  planted one at a time (an off-by-one in `outsideID`, a dropped test in `rootIsOnly`,
  the gid check dropped from `proveMappedRoot`). None passed, and none got an error
  message: the three functions alone, which pass in 17 to 27 seconds when correct, got
  no answer in 100 seconds with each bug. The second backend (Carbon) answers, counts
  errors without saying where, and reports one on the correct `outsideID`. So a failure
  is found by cutting the proof into pieces, and a CI job needs a time limit and reads a
  timeout as a failure.
- **A loop forgets what was known about the map.** A fact about a slice's contents has
  to be repeated in the loop's invariant.
- **A call forgets it too**, unless the caller keeps part of its access to the slice.
  The claims take half and the functions a quarter for that reason.
- **A range loop over an empty slice** leaves the loop's index unconstrained, so an
  invariant has to hold for any index when the slice is empty.
- **"There exists a row"** is hard for the solver. The claims name the row with Gobra's
  `var k int :| ...` statement before they use it.
- **Size.** 63 lines of specification (34 of helper definitions, 29 of annotations)
  for 41 lines of code, and a claims file of 73 lines.

## Recommendation

Go, with a narrow scope. The proof took under two hours once the tool ran, three lines
of the code changed, and it found a claim that was false as written, which 219,661
tested maps had not.

It fits a decision that is a small function over numbers, booleans, structs and slices
in a file with no imports. It does not fit code that reads strings closely, calls the
standard library, or orders side effects; and a failing proof is slow to debug. Each
remaining proof ticket should first be checked against that: can its decision be put in
such a file?
