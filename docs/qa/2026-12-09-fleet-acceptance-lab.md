# A fleet acceptance round on three real machines

**Date:** 2026-12-09 (22:16 to 22:31 Pacific)
**Tickets:** TEN-598 (the record), TEN-628 step 7, TEN-648
**Verdict:** passed. Enroll, remove, commands, background jobs, file edits, `fleet_call`, update
and rollback all did what the runbook says, on Windows and on Linux. One command was found
broken (TEN-656) and one message is cut short (TEN-657). An update from a signed release was
not run: there is no release yet.

This is the record of one round on one fleet. It is short: fifteen minutes of fleet work, not a
soak.

## The machines

| | |
|---|---|
| Master | Windows Server 2025 Standard with a desktop, build 26100.33822. Tenant runs as a service, as SYSTEM, and listens for its machines on every interface |
| Windows child | Windows Server 2025 Datacenter, Core, the same build. The child is the machine's own service, as SYSTEM |
| Linux child | Ubuntu Server 24.04.3, kernel 6.8.0-151. The child is the machine's own systemd unit, as root |
| Where | three virtual machines on one host, on an isolated network that reaches only a model server. All three were hardened with `scripts/hardening` |
| Start state | a checkpoint of all three holding the published `v0.4.2-alpha.1`, with both children enrolled five days before and the fleet linked |
| Tenant under test | `main` at `ab3fe79`, as two development builds made with `go run ./scripts/devbuild` for `linux/amd64` and `windows/amd64` (`0.0.0-dev.<time>.ab3fe79`; the base is 0.0.0 because the public repository has no tag) |
| Model | DeepSeek V4.1 Flash on a vLLM server, OpenAI tool format |
| Operator | a script on another computer: SSH to each machine for the commands an administrator types, and the master's REST API with the API key for the agent's turns and for answering its requests |

## What was done, and what was found

| # | Step | Found |
|---|---|---|
| 1 | **An older machine and a newer master.** The master's binary was replaced by hand with the build of `main` (stop the service, copy, start). | Both children, still on `v0.4.2-alpha.1`, were linked again within 30 seconds. The agent ran `hostname` on each through `fleet_exec`; each asked under `exec` and was answered. |
| 2 | **An update through the fleet.** `tenant child updates master` on each child, then on the master `tenant fleet update <name> --build <archive>`. | Linux (18.9 MB) and Windows (19.6 MB): "sent …; the machine checked its SHA-256 and is applying it", then "back on the new version", about three seconds each. `tenant child status` on each machine says "updated from 0.4.2-alpha.1 to …", and the old binary is kept beside the new one. |
| 3 | **A build that cannot run.** The Linux child was sent an archive whose program answers `version` as a real build would and exits with code 3 for everything else. | "rolled back to "…": "the new version stopped before it reached the master: it exited with code 3 (this build is broken on purpose)"", and `tenant fleet update` exits 1. The machine was linked again on the version it had, its status says the same sentence, and nothing of the trial was left on disk. |
| 4 | **The default rule refuses a build.** A child set back to `updates release` was sent a build. Tried twice: a child that itself runs a development build, and a child running the release `v0.4.2-alpha.1`. | Both refused before any of the archive was sent, and stayed on what they ran. The first: "this build of Tenant names no release to verify an update against". The second: "the master sent no release checksums or signature with the update, and this machine takes only an update whose release it verified". |
| 5 | **Going back by hand.** On the Linux child, with its child stopped: `tenant update --rollback`. | "rolled the binary back". The machine runs `v0.4.2-alpha.1` again and links to the newer master. Set to `updates master` once more, it took the update again. |
| 6 | **Work on each machine, by the agent.** One turn per child: a background command with `fleet_exec`, `fleet_process list`, `fleet_write`, `fleet_edit`, `fleet_read`, and `fleet_call` with `os_sysinfo`. | Every call succeeded on both. On each machine itself the background processes were running and the file held the edited text. `exec` and `write` asked each time. |
| 7 | **A background job ends.** Linux: `fleet_process kill`. Windows: the child's service was restarted while the job ran. | Linux: the shell and both of its children were gone. Windows: the job's process was gone when the service came back, and the machine was linked again. |
| 8 | **Removing a machine.** `tenant fleet remove <name> --yes` for the Linux child. | Within seconds the master had deleted its record and moved its memory to `fleet-removed`, and the machine had deleted its key, its folder, its working folder, the binary kept from the last update and its unit. The Tenant binary stayed, and the system log has the machine's last line. |
| 9 | **Enrolling a machine.** `tenant fleet enroll <name>` on the master, and the code piped to `tenant child install` on the machine. | "Enrolled as … Its master confirmed it with the enrollment code: nothing more to type." A new machine id, confirmed, linked, `exec` on ask. A command through `fleet_exec` asked and ran. |
| 10 | **A screen request through the fleet, from a script.** `fleet_call` with `desktop_look` for the Windows child, in a turn sent with the API key. | Refused on the master, before the machine was asked: "A fleet machine's screen is worked only when the request comes from the master's terminal app, or from its dashboard in a signed-in browser." |
| 11 | `tenant doctor` on the master, at the end. | 47 OK, 1 warning (commands run on the host, which is the default), 0 failed. |

The master's fleet log for the round has 21 links made, 17 calls, 22 update steps, one removal
and one enrollment. Its only warnings are the three updates that were meant not to go through:
the rollback of step 3 and the two refusals of step 4.

## What was found

1. **`tenant child desktop enable` and `disable` are refused.** The command answers "unexpected
   argument "enable"" and prints its usage, which lists `desktop [enable|disable]`. The check
   that refuses stray arguments lets one through for `updates` and for nothing else. The
   runbook, the changelog and the tool's own hint all tell an operator to run it. The master
   can still turn a machine's screen on. On every system. TEN-656.
2. **A machine's reason for refusing an update is cut in the middle of a word.** `tenant fleet
   update` printed "… (update the master's Tenant, or on this machine `tenan (-32005)". The
   reason is right as far as it goes. TEN-657.
3. **The private-data question comes before most fleet calls after the first.** "… arguments
   contain untrusted data from fleet:<machine>" was asked before `fleet_exec`, `fleet_write`,
   `fleet_edit` and `fleet_call`, because the call names the machine and the machine's earlier
   answer is framed with its name. It is the same fault as TEN-653, seen here on the fleet
   tools.

## Not run, and why

| | Why not |
|---|---|
| An update from a release, with the machine verifying the release's signature | The public repository has no release. The refusals in step 4 show the rule; the path that passes it was not run |
| A rollout to several machines a few at a time, and a master restarted in the middle of one | Two machines, and no release to send |
| Moving a machine to another master (`rehome`), and losing the master | One master |
| `fleet_copy` | Not tried |
| The screen tools on a fleet machine with a desktop | Neither child has one: both run as the machine's service. Step 10 is the refusal only. TEN-656 was found while setting this up |
| A Mac as master or as a machine | The lab's network lets its machines reach the model server and nothing else |

## What this run does not show

- **Time.** Fifteen minutes. Nothing here says how a link holds over days.
- **Load.** Two machines and one call at a time.
- **A person at the master.** Every request was answered through the REST API by a script, so
  the terminal app's and the dashboard's cards were not looked at.
- **The first listener on a Windows master.** The firewall rule for the fleet port was added by
  hand when the master was set up: a service has no desktop for Windows to ask on.
