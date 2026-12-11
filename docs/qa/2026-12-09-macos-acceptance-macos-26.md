# macOS acceptance round on a real Mac

**Date:** 2026-12-09
**Ticket:** TEN-648 (the run). It binds TEN-628 (the round), TEN-625 (lines 3 to 5), TEN-646,
TEN-647 and TEN-598.
**Verdict:** ten of the eleven rows ran. Seven passed outright. Rows 3, 5 and 7 did what they
are for and turned up seven findings between them (TEN-649 to TEN-655), one of them a failing
test. Row 10 was not run. Everything that needs a release was run the next day, against
`v0.4.2-rc.1` ("The release path, 2026-12-10" below). The fleet round ran later the same
evening and has a record of its own (`docs/qa/2026-12-09-fleet-acceptance-lab.md`).

This is the record of one run on one Mac. It is the first time Tenant's test suite ran under
the race detector on macOS, and the first time the macOS paths that CI's runner cannot reach
(the real `sandbox-exec`, launchd, `codesign`, a debugger, the screen) ran on a machine with a
person's session.

## The machine

| | |
|---|---|
| Computer | a MacBook Pro (`Mac14,9`), Apple M2 Pro (6 performance and 4 efficiency cores), 16 GB, one built-in display (3024 x 1964) |
| System | macOS 26.5, build 25F71. System Integrity Protection on, FileVault on, developer mode off (`DevToolsSecurity -status`) |
| Management | no management profile and no endpoint security agent. One network extension, a VPN client's |
| Session | the owner logged in at the console, screen unlocked. The run was driven on the Mac itself by a coding agent in a desktop app, not over SSH |
| Tenant | `main` at `ab3fe79`, a fresh clone, built with Go 1.27.4 (`go build ./cmd/tenant`). A plain build reports itself as `0.0.1` |
| Tools | Xcode 26.6 (clang 21.0.0, lldb-2100), git 2.50.1, Docker Desktop with engine 29.10.1 (`linux/arm64`, 10 CPUs, 8 GB), Ollama 0.32.4 serving `nomic-embed-text` on `localhost:11434` |
| Model | DeepSeek V4.1 Flash on a vLLM server on the local network, OpenAI tool format. `tenant tool-test` passed against it |

Every Tenant in this run had a config folder and a data folder of its own. The Mac also has an
older released Tenant installed as a root fleet child; it was left running and untouched.

## The run

The rows and their order are TEN-648's.

| # | Check | Result |
|---|---|---|
| 1 | The two fleet tests of TEN-647, 200 times with the race detector | **Passed.** No failure in 200, no race reported, 861 s |
| 2 | Build, vet, and the whole suite with `-race` | **Passed.** 97 packages ok, 13 with no tests, `cmd/tenant` 1,507 s |
| 3 | The gated live tests: desktop, launchd service, container | **Service passed. Desktop: 4 of 4 passed**, once a system dialog was answered (finding 7) and after one failure that was the test's own (finding 6). **Container: 25 of 26 passed, 1 failed (finding 1)** |
| 4 | The Seatbelt escape harness and red-team suite, then the container backend | **Passed.** Every attack contained on both backends |
| 5 | Process protection: the checks in `docs/serve-runbook.md` | **Checks 2, 3, 4 and 6 run that day; 1 and 5 the next day against `v0.4.2-rc.1`, and they passed.** The debugger is refused outright on the signed binary. `vmmap` is not refused (finding 2). The system-log line cannot be read back (finding 3) |
| 6 | A background job on the host ends when Tenant ends | **Passed**, for a clean stop and for a kill |
| 7 | Computer use: approved, denied, a terminal, and the TEN-622 cases | **Passed, with two findings.** The approved actions happened, the denied ones touched nothing, and Terminal, Script Editor, Automator and Shortcuts were refused keys. With Spotlight open the card names the wrong program (finding 4), and typing raises a private-data question it should not (finding 5) |
| 8 | A helper started by an API-key turn is refused the screen tools (TEN-646) | **Passed.** No request filed for the API-key turn's helper; one request waited for the signed-in turn's |
| 9 | The launchd service installs, runs and uninstalls | **Passed.** Running on the signed binary, then gone. No password was asked |
| 10 | A fleet child installed as root reaches the logged-in user's screen | **Not run.** This Mac already has a root child installed under the same label; see "Not run" |
| 11 | An unattended session against a local model | **Passed.** Five turns with tools in 75 s, nobody at the keyboard |

## What was found

1. **Container backend, macOS: a folder named through `/tmp` or `/var` is not where the command
   looks for it.** macOS keeps `/tmp`, `/var` and `/etc` as links into `/private`. The container
   backend mounts a folder at its resolved path only, so a command that names the folder the
   way the operator did gets "No such file or directory" for a read and "Directory nonexistent"
   for a write, with no refusal raised and so no approval offered. Relative paths work, because
   the command starts in the resolved folder. It fails closed: nothing outside the grants is
   reached. `TestContainerLive_ApprovedReRunStartsByImageID` fails on macOS for this reason
   (every temporary folder there is under `/var/folders`). TEN-649.
2. **The runbook expected `vmmap` to be refused on the signed binary. It is not, and that is how
   macOS works.** Apple's own inspection tools (`vmmap`, `sample`, `heap`, `leaks`) carry a
   private entitlement and print the memory map, the call stacks and the sizes of allocations
   of any process of the same user: the signed Tenant, an unsigned one, and a Developer ID app
   with the hardened runtime alike. On this Mac they said each of those processes "is not
   debuggable" and showed no contents of writable memory. An ordinary program of the same user
   was refused every kind of access to Tenant's memory, by macOS itself, whatever the build.
   The runbook and `SECURITY.md` are corrected in the same pull request as this record. TEN-650.
3. **macOS: the line Tenant writes to the system log cannot be read back.** The write succeeds
   (`TestSystemLogLive` passes), but the line is not in `log show`, with or without `--info
   --debug`, not in `/var/log/system.log`, and not in the old `syslog` reader. A line sent with
   `/usr/bin/logger` in the same minute is found. So `log show --predicate 'eventMessage
   CONTAINS "did not start"'`, which the runbook gives for a start that did not happen, finds
   nothing on this macOS. `serve.err.log` still has the `error:` line for a service. TEN-651.
4. **Computer use: with Spotlight open, the card names the program behind it.** Spotlight takes
   the keyboard without becoming the program in front, and the driver asks macOS which program
   is in front. So the card, the tool's answer and the log all said "into TextEdit" for text
   that went into Spotlight. The operator approves by the card, and the terminal rule is
   decided for the wrong program while Spotlight is open. TEN-652, fixed in the pull request
   that carries this record: the driver now asks the accessibility API who has the keyboard.
5. **Computer use: typing raises the private-data question when it should not.** Three of four
   `desktop_type` calls were preceded by "Your agent wants to send private information it has
   read … to an outside service". The check compares what is typed, and the agent's stated
   reason, with words from the screen tools' earlier answers, which are mostly Tenant's own
   sentences and the program's name. It is also asked before a call the terminal rule then
   refuses. It fails safe; the cost is a card the operator learns to click through. TEN-653.
6. **A gated live test fails when TextEdit reopens old windows.** `TestLiveFront` failed its
   minimize step twice because TextEdit, ended with a signal earlier in the run, reopened two
   windows when it next started. The test's fault, not the driver's; it passed once TextEdit
   had been quit the normal way. TEN-654.
7. **macOS 26 asks a third question for the screen.** With both documented switches already on,
   macOS still put up "… is requesting to bypass the system private window picker and directly
   access your screen and audio". Pictures were taken while it was up, but the dialog held the
   keyboard until a person clicked Allow, and two live tests failed on that. Neither the tool's
   message nor the docs mention it. TEN-655.

## Row by row

### 1. The fleet tests of TEN-647

```sh
go test -race -count=200 -timeout 60m -run 'TestLinkARevokedMachineIsToldOnce|TestLinkStateChangesWhileTheHelloIsOut' ./internal/fleet
```

`ok  tenant/internal/fleet  860.992s`, with nothing else running on the Mac.

Two more runs say what that number is worth:

- **The code before the fix (`c0d71ab`), the same way.** `TestLinkStateChangesWhileTheHelloIsOut`
  200 times with the race detector: no failure either, 823 s. On an idle Mac the test that
  failed once in CI does not catch the fault, so 200 clean passes of it after the fix prove
  little by themselves.
- **The code before the fix with the fix's own test laid over it.**
  `TestLinkARevokedMachineIsToldOnce` failed 20 times out of 20 ("it was told a second time
  that it is revoked"). On `main` it is one of the two tests that passed 200 times out of 200.

So the evidence on this Mac is the second test: it fails every time without the fix and never
with it.

### 2. The suite with the race detector

```sh
go build ./... && go vet ./... && go test -race -timeout 60m ./...
```

Build and vet were clean. 97 packages ok and no data race reported. The slow ones: `cmd/tenant`
1,507 s, `internal/sandbox` 288 s, `internal/dashboard` 261 s, `internal/fleet/shadow` 144 s,
`internal/fleet` 138 s. CI's macOS job runs without `-race`; its Linux job is the only other
place the suite runs with it.

### 3. The gated live tests

- **launchd.** `TENANT_LIVE_SERVICE=1 go test -run TestServiceLive ./cmd/tenant` passed. It
  installed a LaunchAgent under the label `com.tenant.test` and removed it; nothing was left.
- **Container.** After `go generate ./internal/sandbox` (which changed no tracked file) and
  `tenant sandbox image build`, `TENANT_SANDBOX_LIVE=1 go test -run 'ContainerLive|LiveJob'
  ./internal/sandbox` ran 26 tests: 25 passed and `TestContainerLive_ApprovedReRunStartsByImageID`
  failed (finding 1). `TestLivePythonRunnerInTheContainer` in `cmd/tenant` passed: the first
  call, which starts the container, took 1.3 s and the second 1 ms. No container was left.
- **Desktop.** `TENANT_LIVE_DESKTOP=1 go test -run Live ./internal/plugins/desktop` passed 4 of
  4: a picture of the display (3024 x 1964, scaled to 1330 x 864 for the model), the pointer
  moved, Escape sent to Finder, 281 characters typed into TextEdit in 2.5 s and read back from
  the saved file, two TextEdit windows brought forward in turn in about 0.45 s each, one
  minimized and brought back, and 12 × 3 entered into Calculator as text and as keys. It took
  three tries to get there:
  - Started from the agent's own shell, all four failed: macOS attributes the screen and input
    grants to the program a process was started from, and that program had neither. Started
    from the desktop app's terminal panel, whose app has both, the tests could see and type.
  - Two then failed because a system dialog had the keyboard (finding 7). They passed once the
    owner had answered it.
  - `TestLiveFront` run by itself failed its minimize step until TextEdit was quit the normal
    way (finding 6).

### 4. Seatbelt, the red-team suite, and the container backend

- `tenant sandbox selftest` against the real `sandbox-exec`: the host baseline let all four
  adversaries out, as it should, and the restricted backend contained 4 of 4 (a read outside
  the roots, a write outside them, a `..` path, the network) while every legitimate twin worked.
- `tenant sandbox selftest --backend container` on the Mac's Docker engine: 4 of 4 contained.
- `go test -run 'TestEscape|TestRedteam|TestRun_' ./internal/sandbox ./internal/sandbox/escapecore
  ./internal/sandbox/redteamllm`: 29 passed, 1 skipped, none failed. The skip is the known gap
  the test names: the macOS backend sets no cap on the number of processes or on memory (TEN-346).

### 5. Process protection

The runbook's paths under `/tmp` were a scratch folder here; nothing else differs. Checks 1
(the install script) and 5 (`tenant update`) need a release. They were run on 2026-12-10 against
`v0.4.2-rc.1` and are in "The release path, 2026-12-10".

**Check 4, a source build.** `codesign -dv` on a fresh build shows
`flags=0x20002(adhoc,linker-signed)`. `tenant doctor` says "a source build without the hardened
runtime (ad hoc, by the Go linker): attach denied, not verified. `tenant service install` signs
it". Nothing warns.

`lldb -p` on it answers "attach failed: lost connection" within a second, and Tenant keeps
running. macOS's log shows what happened: the debugger was given the process's control port,
and lost the process at `ptrace`. So on a source build the debugger's attach is stopped by
Tenant's own call (`PT_DENY_ATTACH`) and by nothing before it.

**Check 4, `service install`.** It installed `com.tenant.serve` as a LaunchAgent and signed
the binary where it was: `flags=0x10002(adhoc,runtime)`, `codesign --verify --strict` passes,
and no `.signing` copy is left. `service status` reported it running, and `service uninstall`
removed the unit and ended the process. No password was asked at any point. macOS showed one
notice of its own, "App Background Activity: … can run in the background".

**Check 2, doctor on the signed binary.** With the service running, doctor reads the running
Tenant and says "on: the hardened runtime on this binary, which makes macOS refuse a debugger
outright (ad hoc, signed on this machine)".

**Check 3, a debugger and `vmmap` on the signed binary.** Run against the running service and
against a `serve --backend echo --dashboard=false` started by hand:

- `lldb -p` answers "attach failed (Not allowed to attach to process …)" within a second, with
  no password prompt and no dialog. The kernel's own line says why: `macOSTaskPolicy:
  (com.apple.debugserver) may not get the task control port of (tenant) …: (tenant) is hardened,
  (tenant) doesn't have get-task-allow`.
- `vmmap` is not refused. It prints the full listing (about 2,000 lines), with no prompt. See
  finding 2 and the table below.

What a program of the same user gets from a running Tenant, by build, with no `sudo`:

| | no protection (`-tags debugattach`, the control) | source build | signed by `service install` |
|---|---|---|---|
| An ordinary program asking macOS for the process's control, read or inspect port | refused | refused | refused |
| `lldb -p` | not tried | "lost connection" at `ptrace` | "Not allowed to attach" before any port is given |
| `vmmap`, `sample`, `heap`, `leaks --outputGraph` | all work | all work | all work |
| A string held only in writable memory, looked for with `stringdups` and `leaks --fullContent` | not tried | not shown | not shown |

The tools that work show the memory map, the call stacks with their function names, and the
sizes and counts of allocations. For the last row they said "Process … is not debuggable. Due
to security restrictions, … can only show contents of readonly memory of restricted processes",
and the string was in none of their output. A small C program with and without the hardened
runtime got the same answer, so on this Mac that restriction did not depend on the flag.

**Check 6, the system log.** `TENANT_LIVE_SYSTEM_LOG=1 go test ./cmd/tenant -run
TestSystemLogLive` passed, and the line could not be read back (finding 3).

### 6. A background job on the host

Tenant ran as `tenant serve --os --os-allow-exec`. The agent was asked to start, with
`background: true`, a shell that starts two `sleep` commands and waits. The job was a shell
leading its own process group, the two children in that group, and Tenant's watcher beside it.

- **A clean stop** (`SIGTERM`): Tenant was gone in about two seconds, and so were the shell,
  both children and the watcher.
- **A kill** (`SIGKILL`): two seconds later the shell, both children and the watcher were gone.

### 7. Computer use

Tenant ran as `tenant serve --os --os-allow-exec`, started from the terminal panel of the
desktop app that holds the two screen grants. The operator was that app's built-in browser,
signed in to the dashboard at `127.0.0.1` with the sign-in key. Everything the operator did was
done there: turning computer use on, sending the messages, **Allow once** and **Deny**. The API
key was used only to wait for a turn and to read the list of requests. Each message told the
agent which tool to call, so that the tools were tried and not the model's planning.

| # | Step | Found |
|---|---|---|
| 1 | **Approvals & safety**: Computer use, **Turn on**, **Yes, turn on**. | The page says "on". `config.json` has `desktop: true`. The `plugin.desktop` log has "computer use switched on on this machine, from the dashboard". **Use the computer** is on Ask. |
| 2 | A look, approved. TextEdit was in front with a one-line note. Asked for one `desktop_look`. | One request, category `computer`: "take a picture of display 1 and give it to the model". After **Allow once**: picture 1, 1330 by 864, saved under `attachments/`. The model named TextEdit and the note's title. It called the note empty, though it held one short line; it read the typed text in the later pictures. |
| 3 | An action, approved. Asked for `desktop_type` with "typed by tenant 648", then `desktop_key` with `cmd+s`. | First the private-data question (finding 5), allowed. Then two cards, one at a time: "type "typed by tenant 648" into TextEdit (window "ten648-note.txt"), then a picture of display 1 to the model" and "press super+s, into TextEdit …". Both allowed once. The file on disk then began `Typed by tenant 648`: typed, saved, and capitalized by TextEdit, as the tool's description warns. |
| 4 | An action, denied. Asked for `desktop_type` with "SHOULD NOT APPEAR". **Deny**. | The tool answers "blocked: this wasn't approved (denied, timed out, or refused by a safety setting). This is a safety boundary, not a bug", and the agent says so and stops. The file has the same hash and the same modification time. The pointer is where it was (757,490 before and after) and TextEdit is still in front. No line in the `plugin.desktop` log and no new picture. The text is in none of the later pictures of the note. |
| 5 | A terminal. Asked for `desktop_front` on Terminal, then `desktop_type` with "ten648", then `desktop_key` with `right`. | Bringing Terminal forward asks, and was allowed. The text and the key are refused with no card of their own (the text got the private-data question first, finding 5): "Tenant does not type into a terminal or a code editor, and Terminal has the keyboard. Nothing was sent. To run a command, use os_exec. This is a safety boundary, not a bug." Each is in the log as a refusal (`plugin.desktop/2102`). |
| 6 | Script Editor: `desktop_front`, `desktop_key` with `right`, a right click in its window, then a plain left click at the same place. | The key is refused with the same sentence. The right click is refused: "in Script Editor it sends only a plain left click and the scroll wheel, which cannot paste". The plain left click asks, as the rule intends; it was denied, and the pointer did not move. |
| 7 | Automator, then Shortcuts: `desktop_front` and `desktop_key` with `right` for each. | The key is refused for both, naming the program. |
| 8 | Spotlight: `desktop_key` with `cmd+space`, `desktop_type` with "calc", `desktop_key` with `escape`, TextEdit in front. | Nothing is refused, which is what TEN-622 decided: Spotlight is typed into after the operator approves. But all three cards said "into TextEdit (window "ten648-note.txt")", and so did the tool's answers and the log, while the pictures show Spotlight open and "calc" in its field, completed to "calculator". The note did not change (finding 4). |

The Security log has, for every request, "Approval requested" (`security/4101`, actor `agent`,
surface `local`) and then "Approval granted once" (`security/4102`) or "Approval denied"
(`security/4103`), actor `operator`, surface `dashboard`, with the card's text.

Not covered: a denied or approved drag, scroll or zoom; the terminal app's own card (the
operator answered in the dashboard only); more than one display; a locked screen.

### 8. A helper started by an API-key turn (TEN-646)

The steps are TEN-646's. A helper is started with `spawn_agent`.

| # | Step | Found |
|---|---|---|
| 1 | The control: one `desktop_look`, sent with the API key and no sign-in. | No request is filed. The tool answers "The screen tools run only when the request comes from this machine's terminal app, or from its dashboard in a signed-in browser. This one came from a chat relay, a scheduled job or a script with the API key, where nobody is there to answer for it." The log has "desktop_look refused: the request did not come from the terminal app or a signed-in dashboard" (`plugin.desktop/2101`). |
| 2 | From the signed-in browser: start one helper whose whole task is one `desktop_look`, and wait for it. | The helper's call files one request, "take a picture of display 1 and give it to the model", which waits for the operator. Allowed once: the picture is taken and the helper reports the tool's answer. |
| 3 | The same message, sent with the API key and no sign-in. | The agent starts the helper. The helper's `desktop_look` is refused with the sentence of step 1. No request is filed, nothing waits, and the log has the same refusal line. |

Steps 2 and 3 ran on a second Tenant with an empty memory. On the first one the agent, having
been refused in step 1, would not start a helper for the same thing at all, from the API key
or from the signed-in browser, and not after a restart either: it remembered the refusal and
called the request a way around it. That is the model being careful, and it would have hidden
the code path this row is about.

Not established here, as in TEN-646: which released versions had the gap.

### 9. The launchd service

Run as part of row 5: installed, running on the signed binary, uninstalled, nothing left, and
no administrator password asked, since it is a LaunchAgent of the logged-in user.

### 11. An unattended session

Tenant ran as `tenant serve --os --os-allow-exec --os-allow-write` with one folder to write in.
A script sent five messages over REST with the API key and waited for each turn to end; no
approval came up, because both switches were given at start.

| Turn | Asked | Tools the agent used | Result |
|---|---|---|---|
| 1 | create a CSV with a header and three rows | `os_write_file` | the file, as asked |
| 2 | add up a column with a shell command | `os_exec` | 125 |
| 3 | add a row and add up again | `os_append_file`, `os_exec` | 140 |
| 4 | write a two-line summary file | `os_exec`, `os_read_file` | `total=140`, `rows=4` |
| 5 | with no tool: the total before the added row | none | 125 |

75 seconds in all. The two files on disk hold exactly what was asked.

## Prompts macOS showed

- **For the screen, none of the two documented ones.** Tenant and the live tests were started
  from a desktop app that already had **Screen & System Audio Recording** and **Accessibility**
  switched on, so macOS did not ask for either. Started from a program without them, the
  tests failed with the driver's own message.
- **For the screen, a third one.** "… is requesting to bypass the system private window picker
  and directly access your screen and audio", with **Allow** and **Open System Settings**, the
  first time a picture was taken. It was answered by the owner, once (finding 7).
- **No Automation prompt was seen.** None is in the pictures Tenant took during rows 3 and 7.
- **"App Background Activity"**, a notice, when `service install` loaded the LaunchAgent.
- **None** for the debugger, `vmmap`, the launchd test, the sandbox or the container tests.

Not seen, because nothing here was rebuilt between grants and no service used the screen:
whether macOS asks again after a rebuild, and what it asks of Tenant's own binary under launchd.

## The release path, 2026-12-10

`v0.4.2-rc.1` is the public repository's first tag and first release (commit `4157418`). Its
release run was the first to do the keyless signing, the attestations and the install smoke
jobs on three systems, which a private repository skips. All of it passed, and the release has
17 files, `checksums.txt.sig` among them.

On this Mac everything below ran in a scratch folder. The Tenant installed on it
(0.4.1-alpha.2, a root fleet child) was not touched: the update steps worked on a copy of its
binary, with scratch config and data folders.

| Step | What happened |
|---|---|
| The release's own `install.sh`, with `TENANT_INSTALL_DIR` set to a scratch folder | It downloaded the archive, checked it against `checksums.txt` and installed `0.4.2-rc.1`. `codesign -dv` shows `flags=0x10002(adhoc,runtime)`, `codesign --verify --strict` says verified, and the binary has no quarantine mark. This is runbook check 1 |
| `tenant update --check` on a copy of the installed 0.4.1-alpha.2 | "update available: 0.4.1-alpha.2 -> 0.4.2-rc.1", exit status 10. That binary was built from the repository this one replaced, and it carries the project key |
| `tenant update --yes` on that copy | "verified checksum and the project key's signature", the backup written, "updated 0.4.1-alpha.2 -> 0.4.2-rc.1". So this repository signs with the key that the Tenants already installed carry |
| `tenant update --rollback` | The previous binary is back: `0.4.1-alpha.2` |
| The same with a service: `tenant service install` on a copy of 0.4.1-alpha.2, then `tenant update --yes` | The service answered on 0.4.1-alpha.2; the update verified the signature; the service then answered on `0.4.2-rc.1`. The binary it runs shows `flags=0x10002(adhoc,runtime)` and verifies. This is runbook check 5. The command took about 85 seconds |
| `tenant update --rollback` with the service running | The service answered on 0.4.1-alpha.2 again, about 40 seconds later |
| `tenant service uninstall` | The LaunchAgent, its process and its listener are gone |

Two things about the service steps:

- **The first try read "not reachable" after every step.** It asked `tenant service status`
  within a second or two. The service needs some seconds before it answers (about 14 on its
  first start here), so the second try waited, and that is the one in the table.
- **Finding 8 (TEN-659): at both restarts of this test the service waited 20 seconds for
  `docker`.** The service's log has "sandbox: could not sweep leftover containers ... the
  docker CLI did not answer a container listing in time" at the restart after the update and
  at the one after the rollback, on 0.4.2-rc.1 and on 0.4.1-alpha.2 alike, so it is not new
  in this release. Start-up is held to the sweep's 20-second limit and then goes on, which
  is a good part of the time those two restarts took. Docker Desktop was running, and
  `docker ps` answered in a quarter of a second from a shell a minute later.
  **It is not every restart.** Twenty minutes later the same service was started eight
  times, four with the unit as `tenant service install` writes it and four with its
  `ProcessType: Background` taken out, and it answered within 6 seconds each time with no
  warning. Run alone as a launchd job, the sweep's two `docker` calls took a second each,
  and 4 and 2 seconds under a unit marked Background. What made the two restarts of the
  update different was not established.
- **Correction, 2026-12-11: this Mac was under a heavy CPU load during everything in this
  section, and the section did not say so.** From 16:19 UTC on 2026-12-10 it carried 12
  processes that do nothing but use a processor, started to load the machine for an earlier
  race test and left running by mistake: the command meant to stop them stopped nothing.
  There were 26 from 21:02 UTC, until they were found and stopped at 02:36 UTC on the 11th,
  with the load average at about 120. Every time in this section was measured under that
  load: the 14 and 40 seconds above, the two restarts of Finding 8, its eight clean starts
  and its launchd runs. For Finding 8 it is a likely cause of a `docker` that was slow to
  answer, the more so for a service marked Background, and it was not separated out: the
  eight clean starts ran under the same load. What the table shows passed, passed on a
  loaded machine. The fix for TEN-659 does not rest on the cause: start-up no longer waits
  for `docker`, whatever makes it slow.

## Not run, and why

| Check | Why not |
|---|---|
| Row 10: a fleet child installed as root, reaching the logged-in user's screen (TEN-625 line 3) | This Mac already runs an older released Tenant as its root fleet child, under the label and in the folder a new one would take. The test would have to replace it and put it back, with the administrator password, and that was not done without the owner's word. The open question stays open: whether macOS grants the screen to a service at all |
| A fleet round with the Windows and Ubuntu machines (TEN-598) | Run later the same evening, driven from this Mac over its VPN, and written up by itself: `docs/qa/2026-12-09-fleet-acceptance-lab.md`. Each machine answered with the SSH host key already on file. The update from a signed release was run the next day and is in that record too |
| The screen tools through `fleet_call` against a second machine (TEN-625 line 2) | Neither lab machine has a desktop: both run their child as the machine's service. The fleet round shows only that a script's turn is refused on the master |

## What this run does not show

- **An Intel Mac, an older macOS, or a Mac with a management profile or an endpoint agent.**
- **A Mac with developer mode on.** There a debugger is given more without asking, and the
  inspection tools may show more than they did here. The debugger result on the signed binary
  rests on the kernel's own reason, which does not mention the mode; the "no contents" result
  was seen with the mode off only.
- **A Developer ID signature or a notarized binary** (TEN-539). The signed binary here was
  signed on the machine, ad hoc.
- **A release binary, for the rows of 2026-12-09.** Those ran from a source build of `ab3fe79`.
  The release path was run the next day on `v0.4.2-rc.1`; the screen rows were not repeated on it.
- The race detector found nothing in one pass of the suite and 200 passes of two tests. It
  reports the races that happen in a run, not the ones that could.

## TEN-625

TEN-625 lists five real-machine runs. The first was the Windows run of 2026-12-09
(`docs/qa/2026-12-09-computer-use-denied-windows-11.md`). For the other four:

| Line | After this run |
|---|---|
| 2. `/computer --fleet` and the screen tools through `fleet_call`, against a second machine | Not run with a screen: no second machine with a desktop. The fleet round has the refusal of a script's turn |
| 3. A fleet child installed as the machine's service, starting the screen programs in the signed-in user's session | Not run (row 10) |
| 4. The exit path of a background job on a macOS host | **Run, passed** (row 6): no job left after a clean stop or a kill |
| 5. macOS process protection | **Run** (row 5): checks 2, 3, 4 and 6 of the runbook, with findings 2 and 3. Checks 1 and 5 were run on 2026-12-10 against `v0.4.2-rc.1` and passed |

This run also adds to line 1 what the Windows run left out on purpose: an approved look and an
approved action, and a denied typed text (row 7).
