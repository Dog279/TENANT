# A fleet acceptance round on three real machines

**Date:** 2026-12-09 (22:16 to 22:31 Pacific)
**Tickets:** TEN-598 (the record), TEN-628 step 7, TEN-648
**Verdict:** passed. Enroll, remove, commands, background jobs, file edits, `fleet_call`, update
and rollback all did what the runbook says, on Windows and on Linux. One command was found
broken (TEN-656) and one message is cut short (TEN-657). An update from a signed release was
run the next day, against `v0.4.2-rc.1`, and passed ("The update from a signed release,
2026-12-10" below).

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

## The update from a signed release, 2026-12-10

`v0.4.2-rc.1` is the public repository's first release. The three machines were put back on
their checkpoint first (all on the release `0.4.2-alpha.1`, fleet linked), and the attack agent
that shares the lab was checked to be idle before anything moved: no model call since the day
before.

The lab has no internet. An update needs the master to fetch from GitHub and to hold its links
at the same moment, since `tenant fleet update` fetches when it sends. So the machines' network
adapters were moved to a network with internet for ten and a half minutes (17:30 to 17:41 UTC)
and then back. The master's address there was added first with `tenant fleet address add`, the
machines were told it over their links, and both dialled it by themselves once the lab address
stopped answering. It was taken off the list again afterwards.

| Step | What happened |
|---|---|
| `tenant update --check` on the master | "update available: 0.4.2-alpha.1 -> 0.4.2-rc.1". A prerelease takes the newest version at least as finished as itself, and nothing was named |
| `tenant update --yes` on the master (a Windows service as SYSTEM, from an administrator's SSH session) | "verified checksum and the project key's signature", the backup written, "updated 0.4.2-alpha.1 -> 0.4.2-rc.1" in nine seconds. The service runs the new version and both machines linked again within half a minute |
| `tenant fleet update --all` | For each machine: the master fetched the release for the machine's system and verified it; "the machine verified the release's signature itself, with the project key its own Tenant carries"; "back on the new version 0.4.2-rc.1". Linux 18.3 MB, Windows 18.9 MB, about 45 seconds for the two |
| `tenant update --rollback` on the master | The service runs `0.4.2-alpha.1` again |
| `tenant update --rollback` on the Linux machine, and its service restarted | It runs `0.4.2-alpha.1` and links to the master, which is then one version behind the Windows machine and level with this one |
| Forward again: `tenant update --yes` on the master, then `tenant fleet update --all` | The master and the Linux machine are back on `0.4.2-rc.1`, each with the signature verified. For the Windows machine: "already runs 0.4.2-rc.1, by its own account: nothing was sent" |
| The release's `install.sh` on the Linux machine and `install.ps1` on the Windows machine, each into a throwaway folder | Both installed `0.4.2-rc.1` after the checksum check. The Windows binary has no zone mark. The folders were removed and the Windows account's PATH put back |
| Back in the lab | The three machines have their lab addresses, GitHub does not answer from any of them, the links are on the lab address, and the list of addresses is as it was |
| `tenant doctor` on the master | 47 OK, 1 WARN (the exec sandbox is the host, the default), 0 FAIL, as before the update. Both machines "online; runs 0.4.2-rc.1, as this master does; memory in step" |

### Before and after

The point of the comparison is whether an update done the ordinary way leaves a machine weaker.

| Check | Before | After |
|---|---|---|
| `scripts/hardening/check-windows.ps1` and `check-linux.sh`, as the standard account | 0 problems on all three | 0 problems on all three |
| Every TCP port, scanned from the lab's attack machine | master 22, 9771, 9777; each machine 22 | the same |
| Services, scheduled tasks, firewall rules, accounts, administrators, start-up entries, the machine's PATH | recorded | no difference |
| The install folder | the binary | the binary and the previous one (`tenant.prev`). On the master also `tenant.new.exe`, left by the rollback (TEN-658) |
| The pre-update backup, read as the standard account | | refused: the file and its folder |
| Permissions on the Windows binary | administrators and SYSTEM only: it had been moved in by hand | the folder's own, so a standard user may read and run it, and still cannot write it (TEN-660) |

**TEN-642 on the released builds.** The same planted module, the same command (`grep`, with
the planted folder as its working directory), asked of the Windows machine through the
master's agent. On `0.4.2-alpha.1`: "PLANTED-MODULE-RAN", and the marker file says "module ran
as nt authority\system". On `0.4.2-rc.1`: "grep : The term 'grep' is not recognized", and no
marker. The planted folder was removed.

The round left the three machines on `0.4.2-rc.1`, updated the ordinary way, behind the lab's
wall.

## Not run, and why

| | Why not |
|---|---|
| A rollout to several machines a few at a time, and a master restarted in the middle of one | Two machines. `tenant fleet update --all` on 2026-12-10 goes one machine after the other and is not a rollout |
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
