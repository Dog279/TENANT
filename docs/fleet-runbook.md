# Running a fleet: a master and its machines (TEN-531)

A **master** is a Tenant that owns other machines. A **child** is the same `tenant` binary
run as `tenant child` on a machine you own: no model, no agent, no dashboard. It dials the
master, holds one link open, and serves that machine's tools to the master's agent. Every
approval is decided on the master.

The link, enrollment, the `fleet_*` tools,
per-machine approval schemes and the child's ceiling, pause and audit log came first (TEN-531);
a machine's memory second (TEN-532); updates over the link, the dashboard's Fleet page, doctor's
checks and re-homing a machine after the master is lost last (TEN-533).

Peering (`tenant peer`) stays what it is: two Tenants with two operators. A machine is a peer
or a child, never both.

## What you are setting up

Whoever controls the master controls every child, with the rights each child was installed
with. The master's data and config dirs, its dashboard login and its relays are the keys to
the fleet. Everything a child returns (command output, file contents, what it says about
itself) is untrusted text to the master's agent.

## 1. Make a Tenant a master

Run the master as `tenant serve` (as its service: `tenant service install`), so its machines
stay connected. A terminal app alone holds the fleet only while it is open.

```
tenant fleet init --listen 0.0.0.0:9777 --address master.example.net:9777
```

- `--listen` is where the one fleet port binds (`fleet.listen` in `config.json`; the default
  is `0.0.0.0:9777`). Children dial in, so it is not a loopback address on a real fleet. On a
  Windows master, expect Windows Firewall to ask about the first listener on an address that
  is not loopback; allow it for the networks your machines are on. A Tenant that runs as a
  service has no desktop for Windows to ask on: add the rule yourself, or the port stays
  closed. (Tried on a real master, a Windows Server 2025 with Tenant as a service and two
  machines: `docs/qa/2026-12-09-fleet-acceptance-lab.md`. The rule there was added by hand.)
- `--address` (repeatable) is what the machines dial. Without it `init` offers this
  computer's name and its IPv4 addresses. Change the list one address at a time with
  `tenant fleet address list | add HOST:PORT | remove HOST:PORT` (or replace it whole with
  `init --address` again); a connected machine is told the new list over its link. When every
  IP address on the list is private, link-local or loopback, `init`, `enroll`, `address` and the
  dashboard's Add machine say so: a machine at another site cannot dial them. A host name is
  not judged.
- Nothing restarts: a running `serve` (or terminal app) sees the new identity within a few
  seconds, takes the fleet, and says `fleet: listening on …`. One process holds the links;
  another on the same dirs says which (`/fleet`, `tenant fleet list`).

The same init runs inside a running Tenant, from either of its own screens:

- **The terminal app:** `/fleet init [--listen ADDR] [--address HOST:PORT]...`. The app steps
  aside while the recovery identity is shown on the terminal and typed back (the same step as
  the command's), then comes back and says what `init` says. The identity is never in the
  app's chat, its transcript or a log. Like every `/fleet` change it is typed at the keyboard.
- **The dashboard:** the Fleet page of a Tenant with no fleet has **Set up the fleet**, with
  the fleet port's address and the addresses machines dial filled in as `init` would choose
  them. It takes a signed-in browser (never the API key) and makes everything but the
  recovery key: that identity is not shown in a browser. Until `tenant fleet init` or
  `/fleet init` at a terminal makes it, the page says no machine's memory is kept.

Nothing answers on the fleet port but the pinned link and the enroll endpoint, both TLS 1.3.

### What the link is encrypted with

Every connection between a master and its machines uses one set of algorithms, the CNSA 2.0
suite, and both ends close a connection that negotiated anything else:

| | |
|---|---|
| Protocol | TLS 1.3, nothing older |
| Cipher suite | `TLS_AES_256_GCM_SHA384` (AES-256, SHA-384) |
| Key exchange | ML-KEM-1024 (FIPS 203) |
| Certificates | ML-DSA-87 (FIPS 204), self-signed, one per machine |
| Pins | the SHA-384 of the other side's certificate |

A peer link (`tenant peer`) over TLS uses the same set. What this does not cover: Tenant does
not run in Go's FIPS 140-3 mode, so it makes no claim of a validated module; a machine's
memory snapshots, the audit log's hashes and an update's checksum use other algorithms
(X25519 and ChaCha20-Poly1305, SHA-256); and a peer link in overlay mode is plain HTTP inside
the overlay's own encryption.

### A fleet from before ML-DSA-87

A fleet set up with Tenant 0.2.0 has ECDSA certificates pinned by SHA-256. Tenant 0.3.0 to
0.4.0-beta.3 moved such a fleet to the new certificates by itself, machine by machine, as each
was updated. That bridge is gone: this Tenant makes and accepts ML-DSA-87 certificates only,
and nothing in it reads an old one.

- **A fleet that moved** needs nothing. At its first start on this Tenant the master deletes
  the old key it had kept (`fleet-identity-legacy.pem`), and a machine deletes a new key it
  never finished moving to (`child-identity-next.pem`), if either is still on disk.
- **A machine that never moved** fails the handshake with its old certificate. A master whose
  `fleet.json` still lists such a machine, one that is not revoked, does not read the file,
  and says which machine it is. Two ways on:
  - Go back to the Tenant that ran there before (`tenant update --rollback`, or
    `--version v0.4.0-beta.3`). It can still update that machine, which then moves by itself.
    The master keeps its old key until `fleet.json` reads, so the way back is open.
  - Or give the machine up as it is: revoke it with that Tenant, or take its entry out of
    `fleet.json`, and enroll the machine again (`tenant child uninstall` on it, then
    `tenant child install` with a new code).
- **A machine stopped half way through its move** (its own certificate still the old one)
  does not start its child, and says so. Start the Tenant that ran there before once, which
  finishes the move; or uninstall the child and enroll the machine again.
- **A revoked machine's record from that time stays** as it is. It answers for no connection.
- **A master that never moved** (0.2.0 straight to this Tenant) has an identity this Tenant
  does not read, and `tenant fleet init` says so too. Go back to a Tenant up to 0.4.0-beta.3
  and let it move the fleet. Or start over: move `fleet-identity.pem` and `fleet.json` out of
  the config directory, run `tenant fleet init`, and enroll its machines again.

A machine's audit log keeps the `rekey` record of its move, and still verifies.

An enrollment code from an older master (`tntfleet1_…`) is not taken by a current machine,
and an older Tenant cannot enroll with a current master: update first, then ask for a new
code. Peers do not move by themselves: after both sides are updated, pair them again.

### What the master records

The master's fleet has a log of its own, `fleet`: `tenant logs query log:fleet`, `/logs
log:fleet` in the terminal app, or the dashboard's Logs page. It starts the moment this Tenant
becomes a master, and a Tenant with no fleet has none.

| In the fleet log | Events |
|---|---|
| this Tenant became a master; the addresses machines dial; the relay switch | `fleet/1001`, `5001`, `5002` |
| the port open and closed (one activity, with its uptime), held by another process, not started | `fleet/1`, `2`, `3001` |
| a code issued, a machine confirmed, renamed, revoked, removed; a machine enrolled and waiting | `fleet/1002`, `1003` |
| a removed machine told to wipe itself, or one whose Tenant is too old to | `fleet/1004`, `2103` |
| an enrollment or a confirmation refused; a spent code presented again | `fleet/2101`, `2102`, `3101` |
| a machine connected, disconnected and why | `fleet/1101`, `1102` |
| each call on a machine, with the hash of the machine's own audit record | `fleet/1201` |
| each step of an update, and one that did not go through | `fleet/1301`, `2301` |
| a machine took its scheduled jobs, or did not; its record of their results started over, dropped some, or held one that was refused (section 3b) | `fleet/1501`, `2501` to `2504` |
| the machines' memory: open or unavailable, copies, forgets, and what went wrong | `fleet/3`, `2003`, `1401` to `1408`, `2401` to `2414` |

The Security log keeps the audit record of each operator change and each refusal
(`security/4321` to `4326`): who made it and from where. `4326` is an approved call that can
change a privacy or browser security setting of a machine. No line in either log holds an
enrollment code or the recovery identity. A change made by a `tenant fleet` command while
nothing runs is still written to the fleet log before the command returns. `docs/EVENTS.md`
has every event's meaning, cause and what to do.

A child machine's own process has no log book: it keeps its audit log and writes to its own
log and the system's. The results of its scheduled jobs reach the master's `cron` log
(section 3b).

## 1a. Where the machines reach the master: three routes (TEN-541)

A machine always dials the master; the master never dials a machine. So only the master needs
to be reachable, on its one fleet port, at an address on the list a code carries.

- **On one LAN.** The master's LAN address (`192.168.1.5:9777`) is enough. This is what `init`
  guesses. The warning about private addresses is expected here and can be ignored.
- **Across sites, over an overlay network (recommended).** Put the master and the machines on
  WireGuard or Tailscale, make the master listen only on its overlay address, and give that
  address to the machines:

  ```
  tenant fleet init --listen 100.101.102.103:9777
  tenant fleet address add 100.101.102.103:9777
  tenant fleet address remove 192.168.1.5:9777
  ```

  Nothing is exposed to the internet, and nothing new is trusted: the overlay is only a route.
- **Across sites, with a public address or a forwarded port.** This is fine too: both ends are
  pinned by certificate (the code carries the master's fingerprint, and the master accepts only
  certificates it pinned at enrollment), so the address is only a route and whoever else holds
  it learns nothing and can do nothing with it. Say plainly what then faces the internet: the
  TLS 1.3 handshake on the fleet port, and the enroll endpoint's check of a code (five attempts a
  minute per address, a body cap, refusals in the Security log). A new machine never sends its
  code: it signs for that one connection with a key made from the code, so what it sends
  enrolls nothing anywhere else. Keep in mind that the fleet port's
  default listen address is every interface (`0.0.0.0:9777`): on a master with a public
  address, set `--listen` to the one interface you mean.

There is no discovery and no request to join: a machine joins by its one-time code and nothing
else. A machine that found a master on the network would know nothing about it, so whatever
answered first could capture it, and the six digits cannot fix that alone, because they only
prove both ends once the code has already pinned the master. A sound request to join needs a
password-authenticated key exchange or digits committed before they are revealed: new protocol,
not this version.

## 2. Enroll a machine

On the master, at the command line, in the terminal app (`/fleet enroll web1`), or on the
dashboard's Fleet page (**Add machine**: a name):

```
tenant fleet enroll web1            # prints a one-time code (15 minutes; --ttl), and the lines to paste
```

It prints the code alone on standard output, then (on standard error) when it expires, the
addresses it carries, and one line for each kind of machine. **A child is the machine's own**: a
service that runs as root (Linux, macOS) or SYSTEM (Windows) from boot. So every line is for an
elevated terminal. For a machine with nothing on it, the line fetches the install script from
the master's own release (the latest release, for a development build), checks the download
against the release's checksums, puts the binary where
only an administrator can replace it (`/usr/local/bin`, `%ProgramFiles%\Tenant`), and goes
straight on to `tenant child install`:

```
# Linux, macOS (sudo asks for your password)
curl -fsSL https://github.com/OWNER/REPO/releases/latest/download/install.sh | TENANT_CHILD=system TENANT_ENROLL_CODE='<code>' sudo --preserve-env=TENANT_CHILD,TENANT_ENROLL_CODE sh
# Windows, in a PowerShell run as administrator
$env:TENANT_CHILD='system'; $env:TENANT_ENROLL_CODE='<code>'; irm https://github.com/OWNER/REPO/releases/latest/download/install.ps1 | iex
```

For a machine that has Tenant already where only an administrator can replace it
(`/usr/local/bin`, under `%ProgramFiles%`), in a root shell or a PowerShell run as administrator:

```
printf '%s\n' '<code>' | tenant child install            # Linux, macOS
'<code>' | tenant child install                          # PowerShell
```

The lines `tenant fleet enroll` prints end in `--system`, which older versions need and this one
accepts. Without elevation `tenant child install` refuses (exit 2) before the code is spent.

The service runs whatever is at the binary's path, as root or SYSTEM, at every boot, so
`tenant child install` refuses a binary that anyone but an administrator could replace: on
Linux and macOS one that is not root's, with every folder above it, and closed to writing by group and
others; on Windows one anywhere but under `%ProgramFiles%` (a folder of its own on the system
drive, such as `C:\Tenant`, lets every signed-in account change its files). A Tenant in your
own folder (`~/.local/bin`, `%LOCALAPPDATA%\Programs\tenant`) is refused for that reason: use
the first line, and the script puts a copy in the right place. `sudo` does not look in
`~/.local/bin` either.

Whoever adds a machine to a fleet owns or administers it, and a child that runs as one account
reaches only what that account may, and runs only while that account is logged on (on Linux,
unless lingering is turned on for it). As root or SYSTEM the child is there from boot, and what
its master can do on the machine is limited by the ceiling and the master's approvals, not by an
account. What follows:

- Every command the master runs there runs as root or SYSTEM, in that account's environment: not
  a user's PATH, shell profile, keychain or signed-in tools. Files it writes are root's or
  SYSTEM's.
- **Linux: the child's browser does not start.** Chrome refuses to run as root with its own
  sandbox on, and Tenant turns that sandbox off only inside a container or a user namespace,
  when `browser_no_sandbox` says so. The other tools are not affected.

**A machine nobody may administer** can still run a child as one account:
`tenant child install --dir <directory>` keeps the child's files in that directory and installs
a logon task, launch agent or user unit for the account that typed it. No line the master
prints does this, and from a root shell on Linux and macOS it is refused: it would be a root
service whose binary and directory nothing had checked. A child that an older Tenant installed
for an account keeps running, and `tenant child status`, `pause`, `resume`, `rehome` and
`uninstall` still find it. While it is there an install refuses, so that one machine does not
become two to its master. To make it the machine's own: `tenant child uninstall`, then enroll
again from an elevated terminal (a new enrollment is a new key).

`--ceiling full|no-exec|read-only` sets what the machine lets its master do (below). The code is
read from standard input or `$TENANT_ENROLL_CODE`, never from an argument: no line puts it on a
command line the process list shows. A build of Tenant that names no release repository cannot
print the install-script lines; it says so and prints the others.

The dashboard's Add machine shows the code in the answer to that one request, with a Copy
button per line, and nowhere else: not in the address bar, not after a reload, not in any log.
The Security log records that a code was made, for which name and by which dashboard session.
The API key cannot make a code.

**That is all.** A machine that presents a code that is valid, unused and not expired is
confirmed as it enrolls (TEN-553). It gets its approval scheme (below), the operator is told
where they look (the terminal app's feed, serve's log) with what the machine said about itself
and the address it came from, and the Security log has the record, with `enroll-code` as its
surface and Tenant as its actor. `tenant fleet revoke web1` undoes it.

The code is the whole check, so treat it as a password for its fifteen minutes: paste it on
the one machine it is for, and nowhere a second person or a log can read it. Whoever uses it
first joins under that name. If a code is presented a **second** time, the second machine is
refused, an alert is raised, and the machine that code enrolled is **paused** until you have
looked: resume it if it is yours (`tenant fleet resume web1`), revoke it if it is not. You can
pause a machine yourself the same way (`tenant fleet pause web1`): no call goes to a paused
machine and its link is refused, while its certificate, scheme and memory stay.

### Asking for six digits as well (`fleet.confirm`)

For a fleet where the code may pass through hands you do not trust, turn the second step on:

```
tenant fleet digits            # says whether it is on
tenant fleet digits on         # every machine that enrolls from now on waits for its six digits
tenant fleet digits off        # back to the code alone; asks you to type "off" at a terminal
```

Turning it on needs nobody. Turning it off again takes a person at a terminal, so a script or
the agent cannot take the second step away with this command. It is `fleet.confirm` in
`config.json` (`"digits"`; empty or `"auto"` is the default, and any other value is read as
`digits`); the running Tenant reads it at each enrollment, so no restart is needed. With it on, the machine prints **six digits** and shows as
`pending` on the master, and until you confirm it the master sends it nothing:

```
tenant fleet confirm web1           # at a terminal: shows what the machine reported, asks for the six digits
```

The digits come from the two certificates of the connection the machine enrolled over, so they
show that the machine which used the code is the one whose screen you are reading. Confirming
takes a person: at a terminal, with `/fleet confirm web1 <digits>` typed in the
terminal app, or on the dashboard's Fleet page (the machine's own page, **Confirm this
machine**) in a browser signed in on the master itself, at its 127.0.0.1 address. There is no
flag for the digits, no tool and no relay command, and a request that carries only the API key
is refused. The screen shows what the machine said about itself (OS, account, version, sandbox,
ceiling: its own words, not checked) and the approval scheme it will start with:

- a copy of the master's local scheme: what the master allows unasked, the machine does too
  (to start every machine tighter, set a fleet default: `tenant fleet permissions --defaults`);
- the fleet's default categories and rules for new machines laid over it (`tenant fleet
  permissions --defaults`), and the rules of each group it is already in (section 3a);
- anything you set here: `tenant fleet confirm web1 --set exec=allow`.

Each line of the screen says where its value came from when it is not the master's own:
`set by you`, `fleet default`, `fleet rule` or `group <name>`.

The enroll endpoint takes five attempts a minute from one address. A code that is presented
twice is refused and raises an alert: compare the digits on the machine's own screen.

### Confirming from another computer (TEN-545)

This applies only with `fleet.confirm: digits`; by default there is nothing to confirm. A browser that reaches the dashboard over the LAN, by a tailnet name or through a proxy is not
"on the master": its Fleet page shows the pending machine and says where to confirm it. On a
master with no screen (Windows Server Core, a headless box) that means a console for every
machine. You can let a signed-in browser elsewhere confirm instead. It is off until you turn
it on, at the master's terminal:

```
tenant fleet remote-confirm          # says whether it is on
tenant fleet remote-confirm on       # asks you to type "on"; also /fleet remote-confirm on, in the terminal app
tenant fleet remote-confirm off
```

Turning it on takes a person at a terminal: the command asks, and refuses when its input is
not a terminal, so a script or the agent cannot turn it on with this command. Turning it off
needs nobody. It is `fleet.remote_confirm` in `config.json`; the running Tenant reads it at
each confirmation, so no restart is needed. There is no switch for it on the dashboard. While
it is on:

- the pending machine's page offers the form to a signed-in browser elsewhere, with one more
  field: **the dashboard's sign-in key, again**. A wrong key changes nothing, counts against
  that address as a wrong sign-in does, and is a Security record;
- a request that carries only the API key is still refused, and the wait after wrong digits is
  the same;
- the Security log records the confirmation and every refusal with the surface
  `dashboard-remote` and the session and address that asked. The fleet log has the
  confirmation and the refusals the fleet itself makes (wrong digits, a machine that is not
  waiting); a wrong or missing key is refused by the dashboard and is in the Security log
  only. Behind `tailscale serve` or a proxy that address is always this computer's own, so the
  record also quotes what the proxy said of who it passed on (the tailnet login), marked as
  not checked.

What you give up:

- At the master, the digits show that the person typing them can see both screens. From
  elsewhere they show only the machine. Read them from the machine's own screen yourself, or
  have someone you trust at it read them to you.
- **Whoever holds the sign-in key can confirm a machine from anywhere the dashboard is
  reached.** The key again stops a session that leaked or a browser left signed in. It does
  not stop the key's holder, and the API key that scripts use is the same key: a script that
  signs in with it looks like a browser. Do not turn this on while a script or a log shipper
  on another machine holds the key.

Leave it off on a master you can sit at.

## 3. Work on it

Once a confirmed machine exists the master's agent has the `fleet_*` tools and one line per
machine in its context (name, OS, online or not). `host` is always a machine's name.

| Tool | On the machine |
|---|---|
| `fleet_list` | the machines: OS, account, online since |
| `fleet_exec`, `fleet_process` | run a command; its background commands, and `result` for a call whose link dropped |
| `fleet_read`, `fleet_list_dir` | read a file, list a folder (no card; the machine refuses its secret files) |
| `fleet_write`, `fleet_edit`, `fleet_copy` | change a file; copy one text file between the master and the machine |
| `fleet_tools`, `fleet_call` | what else the machine serves (browser, SQL, wiki, local MCP servers), and a call to it |

A helper your agent starts with `spawn_agent` gets the fleet tools your agent has on at that
moment. Each of its calls is decided as your agent's would be: the same origin, the same
machine settings, the same cards. A tool you turned off is off for the helper too, at once; one
you turn on later is not offered to a helper that is already running. Research runs,
`tenant orchestrate` and the MCP bridge give their helpers no fleet tools. A task that names a
tool your agent has and the helper would not have is refused before anything starts, with the
names.

**Where a command runs.** The agent is told to use a machine only when the task or you name it,
when the job was given it, or when only it has what the work needs, and to do the rest on the
master. On a Mac, commands on the master run in the sandbox by default; on Linux and Windows
they run on the master's own host,
with no sandbox, unless a profile names `container`. This is guidance to the model and not a
check. What decides a call on a machine is still that machine's scheme, its ceiling and its
pause. To be sure where something runs, name the machine in the task, and in the prompt of a
scheduled prompt job too: the job's list of machines says what it may reach, not where each step
runs. A shell job you place on a machine runs there.

**A command that does run on a machine is not sandboxed, on a Mac either**, unless that
machine's own `sandbox` setting says so (section 4).

A shell command on a machine follows that machine's own scheme, which starts as a copy of the
master's: with `exec` on Allow there it runs unasked. On Ask it asks, on the master, until you
answer **always**: that saves a rule for that machine alone. It does not carry
to another machine or to the master.
A card for a machine names it: the detail starts `[host <id> "<name>"]`, and the dashboard's
headline says "on your fleet machine <name>".

A call that names a **privacy or browser security setting** asks every time, whatever the
machine's scheme allows (TEN-734). The settings are:

| What the card says | What names it |
|---|---|
| `the macOS privacy database (TCC)` | `TCC.db` or `com.apple.TCC`: a read or a copy of it too |
| `tccutil, which resets macOS privacy permissions` | `tccutil` |
| `a browser's settings (defaults)` | `defaults` with `write`, `delete`, `rename` or `import`, and a browser: Safari, Chrome, Chromium, Edge, Firefox, Brave, Arc, Opera, Vivaldi; or the name of its preferences file (`com.apple.Safari.plist`), a read or a copy of it too |
| `a browser's developer or automation switch` | "Allow JavaScript from Apple Events", "Allow Remote Automation", the Develop menu, `safaridriver --enable` |

- The card's detail says why: `[asked because this can change a privacy or browser security
  setting: <which>]`.
- **always** and a session answer cover that one request and save nothing, and an allow rule does
  not answer it. A `deny` in the scheme or a rule still refuses without asking. A scheduled job is
  refused, because there is nobody to ask.
- An approved call is `security/4326`; a denied one is `security/4103`, with the reason in its
  detail. If the `4326` cannot be written while the Security log is set to refuse, the call is
  refused.
- Read are the command, the folder it runs in, text typed into a running process, and the path a
  file tool writes. Each is read up to 64 KiB; a longer one asks without being read
  (`text too long to check`). A file's content is not read, and a plain read (`fleet_read`,
  `fleet_list_dir`) asks nobody, as before.

The check runs on the master (`osys.SettingsChange`), so it holds for a machine on an older
Tenant too. It reads each simple command twice, as `sh` and as PowerShell, with quotes and
escapes removed. It matches names in text and is not a boundary:

- Not seen: a name built from a variable, a wildcard or command substitution; an encoded command;
  a name cut in two by a backslash and a line break; a `defaults` command whose words are on
  separate lines (a multi-line script) or on both sides of a pipe; a script already on the machine, or written
  there with `fleet_write` and run by its file name; a program that changes the setting without
  naming it; a profile that is opened or installed.
- With computer use on for a machine, the agent can click through System Settings or a browser's
  menus. Those tools have their own category.
- Only the names above count. Gatekeeper (`spctl`), System Integrity Protection (`csrutil`), the
  macOS firewall (`socketfilterfw`), remote login, Windows Defender, UAC, the Windows firewall,
  SELinux, AppArmor, `ufw`, the files in a browser's profile folder, and its policy files and registry
  keys do not (a policy file named like the preferences file, `com.google.Chrome.plist`, does). For one of them
  add a rule: `tenant fleet permissions <name> add "os_exec(spctl *)" ask`.
- It asks about a mention: `grep tccutil notes.txt` raises a card.
- The master's own computer is not covered: the same commands there follow the host's modes.
- Only a call the master makes is read, and the command of a scheduled job the agent places on a
  machine, when the agent adds the job, turns it on or runs it now. What a machine runs by itself
  is not read, so the job's own runs ask nobody. Nor is what the operator adds, turns on or runs.
- `4326` is one record for each approved request, not for each call: a command that the machine's
  sandbox refuses, and that then asks to run outside it, leaves two. One setting is named when a
  call matches two. No setting adds a name to the list or turns the check off.

A request over 8,188 bytes is refused without asking, by the machine or, for a machine on an
older version, by the master: its end could not be shown, and no rule could read it. This
holds even when a rule or mode on the master would have allowed the command. The tool's
answer says so. Put a long script in a file first (`fleet_write`) and run the file.

```
tenant fleet permissions web1                               # the machine's scheme
tenant fleet permissions web1 add "os_exec(systemctl status *)" allow
tenant fleet permissions web1 --from defaults|master        # lay the fleet's and its groups' rules over it again; copy the master's again
tenant fleet permissions --defaults add "os_exec(uptime)" allow   # what every newly confirmed machine starts with
tenant fleet permissions --defaults set web deny            # a category every newly confirmed machine starts with
tenant fleet permissions --group web set exec ask           # the same change to each member of a group (--all: every confirmed machine)
```

A relay (Discord, iMessage) or a cron job reaches no machine, reads included, until you open
it. For a relay: `tenant fleet relay discord on`. For a job you set the list, in the terminal
app or on the dashboard's Scheduled jobs page:

```
/cron fleet <job-id> <machine|group>...        # this job's own list
/cron job <job-id> fleet default               # back on the default list
/cron defaults fleet <machine|group>...|none   # what every job on the default list may reach
```

A job from before the update keeps the list it has, an empty one too: it reaches nothing new
until `/cron job <job-id> fleet default`. So does a job added with the dashboard's API key.

A group in a list is its members at each run, so a machine you add to the group is reached from
the next run by every job that names it. The agent may name machines (never a group) for a job it
schedules on your own turn, within the default list and only if you let it
(`/cron defaults agent fleet ask`; `fleet-exec` for a job with execute; both start at deny). Each
call the job makes still meets that machine's own scheme, and with nobody there, ask means no.

That is reach: the job runs on the master and works on the machine through the `fleet_*`
tools, so it needs the link. A job can also be **placed** on a machine, which then runs it by
itself: section 3b.

What comes back from a machine is framed (`[fleet web1 (m…, linux): os_exec. …]` down to
`[/fleet …]`) and labelled untrusted. Text one machine returned that turns up in a later
outbound call meets the egress check; after a turn has read from one machine, anything but a
plain read on another asks, whatever that machine's scheme says. A turn and the helpers it
started count as one here: what a helper read on one machine makes a write on another ask,
whichever of them makes it. A helper started from an iMessage turn is not stopped when that turn
ends, and it keeps the ended turn's state: what the next turn reads does not make its writes ask.

The picture a screen tool makes on a machine (a look, and the picture after each action) comes
back with the result of `fleet_call`, and the master's model is shown it, under a name the master
writes (`web1: picture 1 of 1`).

- A picture leaves a machine only with a call in which the tool asked the master for something
  and was allowed. An image file read (`os_read_image`) and a page's screenshot
  (`web_screenshot`) ask nobody, so their pictures stay on the machine, and the call fails and
  says so. The file was still read and the screenshot is still saved on the machine.
- The machine sizes a picture before it sends it: at most 1568 pixels on the long side and 1.15
  megapixels, as a png or a jpeg. The master says with each call how much it takes. One answer
  carries at most four pictures and 1.5 MiB of them, and the master takes a whole png or jpeg of
  that size and nothing else. A jpeg of more than 100 scans is refused before it is decoded: each
  scan costs the sender a few bytes and the master a pass over the whole picture.
- A picture goes with a call's first answer only: `fleet_process` with `result` has none.
- When a picture cannot go, none of that call's pictures do, the call fails, and its first line
  says why. A master or a machine on v0.4.3-rc.2 or older carries text only: the look fails and
  says which side to update. With an older machine that is known only after the call, so you may
  approve a look that then fails.
- `fleet/2203` records each time a picture did not reach the model.

### A command that goes around the fleet

`ssh`, `scp` or `sftp` run on the master to one of its machines is not a fleet call: the
machine's audit log has no record of it, and its pause, ceiling and approval settings do not
apply. So a command of the agent's that opens one of the three to a machine's fleet name (with or
without a domain: `web1`, `web1.example.com`), or to the address its link comes from, or to an
alias of either in the ssh configuration (Tenant asks `ssh -G`, which opens no connection to it),
asks first, every time. The request is `os_exec_around_fleet`, in the `exec` category. `exec` on allow, a
session answer, an **always** answer or a rule for the ssh command does not answer it; `exec` on
deny, or a rule that denies `os_exec` or the command (`os_exec(ssh *)`), refuses it without a card,
and a tool rule with that exact name allows it for good. After a yes the command goes through the
usual approval of a command, so with `exec` on ask there are two cards. The agent of a scheduled
job is refused, and so is a shell job the agent would make for this computer.

The card shows the command, and after it one of these:

- `[AROUND THE FLEET: ssh to web1 (m…), one of your fleet machines. Sent this way the command is
  not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and
  approval settings do not apply.]`
- `[AROUND THE FLEET: ssh to web1 (m…, "build" in the ssh configuration), one of your fleet
  machines. Sent this way …]`, the rest as above: `build` is what the command says, and the ssh
  configuration leads from it to web1, as its host or as a jump host.
- `[AROUND THE FLEET: ssh to "nas". The command brings ssh settings of its own (-F or
  ProxyCommand), which Tenant does not read, so Tenant cannot tell whether this is one of your
  fleet machines. If it is, the command is not a fleet call: …]` Any destination asks, once the
  fleet has a machine. The way out for a scheduled job's agent, which is refused: put the host in
  the default ssh configuration.
- `[AROUND THE FLEET: ssh to "nas". Tenant could not find out from ssh (ssh -G) where this goes, so
  Tenant cannot tell whether this is one of your fleet machines. If it is, the command is not a
  fleet call: …]` ssh failed (an error in the configuration, or a `${VARIABLE}` in it that Tenant
  does not pass on), gave no answer in 2 seconds, or the command has more than 8 destinations to
  look up.
- `[AROUND THE FLEET: ssh to a destination Tenant cannot read. The command works it out only when it
  runs, so Tenant cannot tell whether this is one of your fleet machines. If it is, the command is
  not a fleet call: …]` The destination is written by a `$(...)` or a backtick. A name in a variable
  (`ssh $h` in a loop) does not ask. With `-F` as well, the reason given is the one about settings.
- `[AROUND THE FLEET: ssh to "web1". The fleet's machine list (fleet.json) cannot be read right
  now, so Tenant cannot tell whether this is one of your fleet machines. If it is, the command is
  not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and
  approval settings do not apply.]` While the list cannot be read, every `ssh`, `scp` and `sftp`
  with a destination asks.

To see what Tenant sees: `ssh -G <alias>`, the lines `hostname` and `proxyjump`. The lookup runs
before the card, and before a rule refuses the command. It reads the ssh configuration of the
account Tenant runs as, and runs the `Match exec` lines in it. The command supplies one word, the
host name, and only letters, digits and `. _ : -`. On macOS the lookup and what `Match exec` starts
run in the command sandbox, whatever the sandbox settings say, with no network and nothing to write
to; when that sandbox cannot start there is no lookup, and the command asks. On Linux and Windows they
run as Tenant's account outside any sandbox, also when the command itself would be confined. Keep the
configuration, and every file it includes or runs, out of the folders the agent may write to. With no
ssh on Tenant's PATH the word is compared as written, and a command that names ssh, scp or sftp by
its path asks.

A command that opens several machines asks once: the one card names them all (at most 16, then how
many more). `fleet/2204` records each named machine with the answer to this request. Approved there
does not mean the command ran: the usual approval of a command comes after it.

It catches an agent looking for another way in. It does not stop a command written to get past
it. Not seen:

- a DNS name that is not the machine's fleet name, also as the `HostName` of an alias, the address
  of a machine that is not connected to this process (a paused one is not), also as the `HostName`
  of an alias, an IPv6 address without brackets, and any `-o` option but `HostName`, `ProxyJump`
  and `ProxyCommand`;
- a name written with a variable, what only `Match user` or `Match tagged` would change, on macOS a
  `Match exec` line that needs the network or writes a file (it counts as not matching), a
  `ProxyCommand` in the configuration, and `scp -S`;
- a `$(...)` or a backtick as the destination of an ssh that another program starts (`setsid`;
  `sshpass` is seen) or that runs on the far side, or as the program itself (`$(which ssh) web1`);
- a machine that is not confirmed yet;
- rsync, mosh, PuTTY's tools and PowerShell remoting;
- ssh opened from `os_python`, a script on disk, a skill's script, text typed into a running
  process, or a scheduled shell job of the operator's own (the agent may not add, edit, turn on or
  run now a shell job for this computer that does it, whatever it may schedule);
- a command on one fleet machine that opens ssh to another;
- PowerShell's `Start-Process` with its arguments written as an array, `@('-t','web1')`;
- a host that comes after a quoted path with a space, on a line that also has an escaped quote
  (`ssh -i "/keys/my key" web1 "echo \"hi\""`).

If the agent should have no such way in at all, take the SSH login off the master.

## 3a. Groups and default categories (TEN-546)

A machine's scheme is its own. Nothing the fleet holds is read when a call is decided: a call
on web1 is decided by web1's stored scheme and nothing else. Two things are **laid over** a
scheme on purpose, at a step you take, and each laying has one Security record per machine:

- the **defaults for new machines**: categories you set (`fleet_permissions`; a category you
  did not set comes from the master's copy) and rules (`fleet_rules`);
- **groups**: a name, its machines (by id; a machine may be in any number of groups, in any
  state) and rules. A group has no categories.

**The layering order.** A machine's *fresh copy* (what it gets when it is confirmed, or copied
again with `--from master`) is built in this order, each layer winning over the one before it
where they disagree:

1. a copy of the master's local scheme, as it is;
2. the fleet's default categories: each one you set replaces the copy's mode;
3. the fleet's rules;
4. the rules of each group the machine is in, groups in ascending name order (compared without
   case): a later group wins over an earlier one, and any group wins over a fleet rule.

A rule laid over a scheme replaces every rule of the machine that it answers for (the same
pattern, a narrower command under its prefix, a tool its glob covers) and leaves the machine's
categories alone.

**Which layer wins after that.** Once laid, the scheme is the machine's: an edit made to it
(a category, a rule, an "always" on its card) stands, over every layer, until a layer is laid
over it again. Changing a group (its rules or its machines) or a default **moves no machine**;
the answer says so and names the step that does.

```
tenant fleet group create web                       # names: letters, digits, . _ -; not "all", not a machine id
tenant fleet group create db db1 db2                # made with its machines, by name or id
tenant fleet group add web web1 web2                # machines by name or id
tenant fleet enroll web3 --group web                # a new machine joins as it enrolls (repeat --group for more)
tenant fleet group rules web add "os_exec(systemctl restart nginx)" allow
tenant fleet group                                  # the groups; show <group> for one
tenant fleet group apply web                        # lay the fleet's rules, then each member's groups' rules, over each member
tenant fleet group remove web web2
tenant fleet group delete web                       # its members keep what it laid
tenant fleet permissions --defaults set exec ask    # unset <category>: back to the master's copy
```

**A machine that enrolls with `--group`** (or with a group chosen beside **Add machine** on
the Fleet page) is put in the group by the running Tenant the moment it spends its code,
before it is confirmed, so what it starts with has the group's rules laid over it like any
member's. The group has to exist when the code is made. If it was deleted before the machine
enrolled, the machine enrolls without it and the running Tenant says so.

**Apply** (`tenant fleet group apply`, and `--from defaults` for one machine or with
`--group`/`--all`) lays the fleet's rules and then the rules of all of that machine's groups,
in name order, over the scheme it has; its categories stay. A member that is pending, revoked
or whose scheme cannot be read is skipped and named in the answer, and the command exits 1.
A laid rule replaces every rule of the machine's own that it answers for, **a block included**:
a group rule `os_exec(git *)` allow removes the machine's `os_exec(git status)` deny. The
answer and the machine's Security record say which rules were replaced and what they were.

**A pending machine in a group** starts with the group's rules when it is confirmed, and the
confirm screen shows them (`group <name>`). The confirmation lays what that screen showed: if a
default, a fleet rule or one of its groups is edited between the screen and the digits,
`tenant fleet confirm` and the dashboard's form confirm nothing and say to read it again. The
terminal app's `/fleet confirm <name> <digits>` is one line with no screen before it in the same
step, so it is not held to one: read `/fleet confirm <name>` just before. The record of a
confirmation names the defaults and the groups it laid, on every surface.

**Bulk.** `tenant fleet permissions --group <group> | --all` takes the same edits as one
machine (`set`, `add`, `rm`, `--from defaults|master`) and makes them to each machine in turn,
by name, through the one-machine path: one line and one Security record per machine changed,
none for the batch, never stopping at a failure, exit 1 if any machine was not changed. `--all`
is every confirmed machine. `tenant fleet update --group <group>` updates the members one after
the other, as `--all` does.

**Revoking.** `--delete-scheme` takes the machine out of every group; `--keep-scheme` keeps its
memberships, for a machine that adopts the id.

**When a key can't be read.** `fleet_permissions` and `fleet_groups` are read strictly, like
`fleet_rules`: an unknown category, a mode that is not ask/allow/deny, a key twice (group names
differing only in case are the same name), null, trailing text, a member that is not a machine
id, or over 256 groups, 4096 machines or 512 rules in a group makes the whole key unreadable.
Then no machine can be confirmed or copied again (and, for `fleet_groups`, no group applied
or changed), the operator is told once, and the text is kept as written for you to fix. Machines that have a
scheme keep deciding by it.

The terminal app has the same verbs: `/fleet group …`, and `/permissions fleet --defaults
set|unset|add|rm`. The command line and the terminal app take a loosening (allow) without a
second step, as for one machine.

### On the dashboard's Fleet page

The Fleet page does all of this with the same operations and the same records, with
`dashboard` as their surface:

- **The fleet's defaults:** each safety category as Ask, Allow, Deny or **From this Tenant**
  (unset; the page says what this Tenant's own setting gives now), and the fleet's
  rules with the editor a machine's page has.
- **Groups:** make one, with machines chosen as you make it if you like, open it to add or
  take out machines and rules, **Apply** it to its members, delete it. The list can be narrowed
  to one group. **Add machine** takes a group for the new machine to join.
- **Command Fleet** (many machines at once): tick machines in the list (or choose everyone
  shown, which the master works out from the group you narrowed to, never from what the browser
  sent), then set a category, add or remove a rule, apply the fleet's rules, or copy again. The
  answer says "Done on 5 of 7." and names each machine that was not changed, with the reason.
- **Updating machines** is on the dashboard's **Update** page, with this Tenant's own
  update: tick machines or groups, or update all, and watch each one's status as it goes
  (section 5a). A machine's own page updates that one machine.
- **A machine's page** uses the same controls and words as this Tenant's own Approvals & safety
  and Tools pages. Its **Groups** card lists the groups the machine is in, takes it out of one,
  and adds it to another. **Remove and wipe** is under **Name and removal** (section 5.1).

What asks first: anything that lets your agent do more on machines that exist (Allow, an allow
rule, removing a rule that asked or blocked), anything that replaces settings (Apply, Copy
again), an update, removing a machine, a default of Allow or From this Tenant, an allow rule
in the fleet's defaults, and deleting a group. For many machines the step is a page that says what will
happen, to **how many machines**, lists them by name, and lists those left out and why; only
then does a second button do it. A rule added to a group asks nothing: it moves no machine
until the group is applied, and Apply asks. Tightening (Ask, Deny, a block rule) and Stop go
through at once.

These changes take a signed-in browser. The API key gets no more than it had: it can still
update one machine (`tenant fleet update` uses it), and it makes none of the changes in this
section.

## 3b. Scheduled jobs on a machine (TEN-743)

A job placed on a machine is one command. The machine runs it by its own clock, link or no
link, and reports every run to the master once. Place one from the terminal app, with
**Where** on the dashboard's Scheduled jobs page, or let the agent do it (`runs_on`, within
what you let it schedule: `docs/changes/cron-permissions.md`):

```
/cron add on=web1 @daily | df -h /
/cron                       # where each job runs, how it stands there, its next run
/cron run <job-id>          # now, on the machine; refused when it is offline
/cron job <job-id> prompt <command>   # change its command; schedule, tz and name the same way
/cron rm <job-id>
```

It is a command and not a prompt, because only the master has a model. It is not edited or
moved: remove it and add it again.

**What the machine does.** It keeps its jobs and their results in `child-jobs.json` in the
child's folder. A command runs as the account the child runs as (root or SYSTEM for the
machine's own child), through the same gate as a call from the master: pause, the ceiling, the
tool list, the audit log and the sandbox. A command that looks destructive is refused at every
run, and so is one that names a file the machine keeps secret (the child's folder, the credential
stores, its `secret_paths`), as a call of `os_exec` is; the run's output then says which file.
A job never overlaps itself, and ends at the time limit for jobs (`cron.per_run_minutes`).
Its schedule is read in the job's time zone, else in `cron.timezone`, else in the machine's own.
The output also says when the sandbox ended the command at a limit or refused it a write.

No job starts while `child-jobs.json` cannot be saved: the machine then answers `could not save
its jobs` with the reason, and sends no result until a save works. A machine that
waits for its running work to finish before an update starts no job either, nor does the update's
trial run. Both leave the schedule as it is, so the process that follows starts what came due.
`/cron run` during an update is refused; ask again in a minute.

**What the master does.** Every 30 seconds, and at once after a change, the Tenant that holds
the fleet's links sends each connected machine its whole list of jobs and takes the results it
does not have yet. The machine numbers its results and keeps each until the master says it has
it, so a lost link loses none and repeats none. A result is a run in the `cron` log
(`cron/1003`, `cron/2011` when it failed): start, duration, exit code and the last 2,000 bytes
of output, with secrets masked, marked as that machine's words and untrusted. **Runs** on the
job's card opens them; `log:cron data.name:web1` finds every run of one machine. How far the
master has taken each machine's results is in `<data dir>/fleet-jobs.json`.

**Missed and unknown.** A run found due more than 5 minutes late is not started. It is counted
as missed, and so is one that came due while the machine was paused or while the job's last run
was still going. The machine reports it when it next can: `cron/2012`, and the built-in alert
`fleet-job-missed`. While a machine is out of reach the master does not guess: the job is
`unknown`, not failed.

**What holds a job.** A held job stays on the machine, turned off, and its runs are not counted
as missed. Three things on the master hold one: the switch (`/cron exec off`), **Run commands**
on Deny for the job, and a deny for the command in the machine's own scheme. Ask in that scheme
does not hold a job you placed.

| You do | Its jobs |
|---|---|
| `tenant child pause` on the machine | what runs is ended; nothing starts until `resume` |
| pause it on the master | the same, once the machine has heard; the jobs show as `unknown` |
| revoke it, and keep its scheme | they stay on the master as `unknown`; the machine's child stops |
| revoke it and delete its scheme, or remove it | they are removed on the master (`security/4703`, `cron/5011`) |
| `tenant child rehome` to another master | the machine drops the old master's jobs and results |
| `tenant child uninstall`, or a wipe | `child-jobs.json` is deleted |

**A machine that cannot hear its master keeps its last jobs.** A job turned off or removed, the
switch, and a pause or revoke on the master all wait for a link. On the machine itself
`tenant child pause` stops them at once, and a lower ceiling or a shorter tool list refuses the
next run. A run the machine refuses is reported as failed, with the reason.

**Limits.** 16 jobs a machine; 8,188 bytes a command (put a longer script in a file there and
run the file); 24 hours a run; the newest 1,024 results kept while the master is away. A
machine on an older Tenant takes no jobs: they show as `not placed` until you update it.
`tenant child status` does not list the jobs. A crontab, launchd job or scheduled task made on
the machine by hand, or by a command, is not seen or touched.

**In the logs.** Who added, changed or removed a job is in the Security log (`security/4701`
to `4703`; `4701` names the machine and the account). Whether the machine took its jobs is in
the `fleet` log (`fleet/1501`, `2501` to `2504`). The machine's audit log has each change of its
jobs (`fleet/jobs`) and each run (`os_exec`), written before it happens.

## 4. On the machine

```
tenant child status      # connected / waiting for confirmation (with the digits) / paused / rejected / offline; exit 3 unless connected
tenant child pause       # drops the link, stops running calls, background commands and scheduled jobs; survives restarts
tenant child resume
tenant child audit       # checks the chain of the audit log of the master's calls
tenant child uninstall   # removes the service and the machine's key; the audit log stays
```

`child.json` (beside the key, owner-only) holds the **ceiling**. It is read from the disk on
every call, so an edit takes effect at once, with no restart:

- `full`: the master decides.
- `no-exec`: the machine refuses everything that runs a command, without asking the master.
- `read-only`: the machine refuses every action that would need an approval.

`"tools": ["os_read_file", …]` limits what the machine serves at all; `"secret_paths"` adds to
the files its file tools refuse. Refused without it: the child's own directory, the system's
password databases and key stores, Docker's record of each container's environment, and for
every account its credential stores (`.ssh`, `.aws`, `.kube` and the rest), browser profiles
and shell histories. The accounts are the ones with a home in the usual folder (`/home`,
`/Users`, `C:\Users`) or named by the machine's account database (`/etc/passwd`, the directory
service on macOS, the registry's profile list on Windows). List under `secret_paths` what that
leaves out: an application's own secrets such as an `.env` file, the home of an account that
exists only in LDAP or SSSD and is not under `/home`, Docker data moved with `data-root`, and
`/etc/sudoers` if the master should not read it.

A refusal the machine makes by itself ends the result with
`[fleet: this machine refused, without asking its master: os_exec (ceiling read-only)]`; the
operator on the master is not asked.

`no-exec` and `read-only` are limits the master cannot lift. `full` with the host sandbox is
advisory: a command runs as the account that owns `child.json`.

`"sandbox"` is what the machine's commands, and the jobs placed on it, run in. It is `host`
unless `tenant child install --sandbox` said otherwise, and `host` confines nothing. To change
it, edit the key in `child.json` on the machine, as the account that owns the file (root or an
administrator for the machine's own child): `restricted` (macOS only) or `container` (needs
Docker). The next call uses it, with no restart and no new enrollment. `tenant child status`
shows it at once; the master's Fleet page shows it after the machine's next connection. A
backend the machine does not have runs nothing, and while the file is not valid the machine
serves nothing.

Know what `restricted` costs on a machine you manage. A command there has no folder it may
write to, the temp folders included, so many ordinary scripts fail. When a refused write shows
in the output, the machine asks to run the command again outside the sandbox, each time:
**always** saves nothing for a fleet machine. A command that hides the error just fails. A
scheduled job placed there, and a background command, are refused the write with nobody asked,
and a command still running at its timeout is ended. The network stays open, and files that are
not on the secret lists can still be read. Look at the machine's `sandbox` category too: on
Allow, which a new machine copies from the master, the second run happens outside the sandbox
and asks nobody. It suits a machine the agent mostly looks at. For one it may only read, the
`read-only` ceiling is firmer.

With `container`, a command runs in a container with no network and none of the machine's
folders, so it cannot manage the machine.

Every call is in the machine's audit log (`<child dir>/audit/audit.jsonl`, hash-chained, and a
line in the system log) before it runs. The master's own record of the call (`fleet` log,
event `fleet/1201`) carries the hash of that record, so the two can be laid side by side.

Both of a call's audit records, the one before it runs and the one after (`done`), have `by`: the
agent on the master that made the call, by the last 64 bytes of its id. A master on an older
Tenant sends no name, and then there is no `by`. It is a label; nothing is decided on it.
`fleet/1201` has the same string as `agent`, and `pictures`, how many pictures the answer carried.
The `done` record of a call that made a picture says in `note` how many went and each one's size
and SHA-256, or why none went. The picture itself is never in the log.

## 4a. Computer use on a machine

A machine can let its master's agent see its screen and work its pointer and keyboard: the
`desktop_*` tools, the same ones a master has for its own screen. It is off on every machine
until it is switched on, on the machine or from its master:

```sh
tenant child desktop enable      # on the machine: an elevated terminal, for the machine's own child
tenant child desktop disable
tenant child desktop             # how it stands; `tenant child status` says so too
tenant child desktop access      # on a Mac: macOS asks, on its screen, for the two permissions this needs

/computer enable --fleet web1    # on the master, in the terminal app; the machine has to be connected
/computer disable --fleet web1
/computer --fleet web1           # asks the machine how it stands (/fleet desktop web1 ... is the same command)
```

The dashboard has the same switch on the machine's page (Fleet, the machine, **Computer use**).
Turning it on there takes the confirmation step and a signed-in browser, which may be on another
computer; the API key does not turn it on. Turning it off is taken from anywhere. `tenant fleet` has no command for it: the switch is
turned over the link, and only the process that holds the fleet has the links.

- The switch is the `desktop` key of the machine's `child.json`, and the machine keeps it: the
  master stores nothing, and asks the machine each time its page is drawn. Either side turns it,
  and the last word holds.
- From the master it goes over the link as `fleet/desktop`, the one message besides the
  master's own addresses that writes `child.json`, and it writes that one key. It does not
  change which master the machine trusts, its ceiling or its update rule, and a ceiling the
  machine set (`no-exec`, `read-only`) still refuses what it refuses with the switch on. A
  machine whose Tenant is older than the switch answers that it has none.
- The running child reads `child.json` for every call, so the change takes effect at once, with
  nothing to stop. The child itself writes the change in its audit log, because it holds the
  log while it runs: a `desktop` record whose `from` and `to` are `on` and `off` (a child that
  starts with the switch on writes one with an empty `from`) and whose `by` says whether a
  command on the machine or the master, over the link, made it. The master's side is event
  5004 in the fleet log. On a Mac the same kind of record also carries `macOS asked for access`
  (with whose request it was, written before macOS is asked) and, when what macOS allows
  changes, `access: screen on, input off` and the like, `by` macOS.
- With it on, the master's agent lists the machine's tools with `fleet_tools` and calls one
  with `fleet_call`. The master refuses the call unless the turn was started at its
  terminal app or in a signed-in browser, on the master or elsewhere: not Discord, iMessage, a
  scheduled job or a script with the API key. Each look and each action is then asked of the master, under that
  machine's scheme: its `computer` category, which asks until the master sets it otherwise
  (`/permissions fleet web1 set computer allow`).
- The ceiling holds: `no-exec` refuses the pointer and the keyboard (they can start any
  program), `read-only` refuses looks too.
- Built for macOS and Windows so far. On Linux `tenant child desktop enable` refuses, and the
  machine serves no screen tool.
- On Windows a child installed as SYSTEM (the default `tenant child install`) runs in session
  0, which has no screen: the tools answer so. A child installed with `--dir` runs as the
  signed-in person from logon and can work their screen.

A child installed as the machine's own service runs as root, and root has no screen. On a Mac
it starts `screencapture`, `osascript` and `open` through `launchctl asuser <uid> sudo -u #<uid>`,
in the session of the user logged in at the console, as that user; with nobody logged in the
tools answer that there is no screen.

**macOS's two permissions.** To see the screen Tenant needs Screen & System Audio Recording, and
to click and type it needs Accessibility. macOS takes either only from a person at that Mac, or
in part from a management profile (below); no command grants them, `sudo` included. macOS gives a
permission to the program responsible for the process that asks. Under `sudo` in a terminal that
is the terminal app, so the running child asks, not the install command. **The request has not
yet been seen on a real Mac's service**: whether macOS shows it for one, names Tenant in it, and
lists Tenant is still to be tried.

- `tenant child install` ends by asking for both, with computer use still off. At a terminal it
  waits for the answer; without one it asks, says so and returns. It asks only for what is off;
  with both on it says so and ends.
- Turning computer use on, on the Mac or from its master, checks both once and asks for what is
  off. With both on nothing is asked. `tenant child desktop enable` at a terminal then waits for
  the answer, up to about five minutes, as `access` does. Ctrl-C ends the wait and not the
  requests, and the command exits 0 whatever the answer. A switch turned on from the master
  still asks if the master stops waiting for the check. A child that starts with the switch
  already on asks nothing.
  Turning the switch off does not end a request that is open.
- `tenant child desktop access`, in an elevated terminal for the machine's own child, asks again
  and waits. Run during a wait, it opens the list again.
- On the master, **Ask on its screen** on the machine's page (Fleet, the machine, Computer use)
  asks for the same. It takes a signed-in browser, not the API key, and computer use switched on
  for that machine. Pressed again during a wait it changes nothing. The page shows what macOS
  allows; reload it to see an answer. With computer use off it shows what the Mac last saw.
- System Settings opens at the list, macOS shows its request, and the person at the Mac switches
  Tenant on: first Screen & System Audio Recording, then Accessibility. If Tenant is not in the
  list, press **+** under it, then Command-Shift-G, and enter the binary's path, which the command
  prints (`/usr/local/bin/tenant` for the usual install).
- With nobody logged in at the Mac's screen nothing is asked, and the command and the page say so.
  Log in there and ask again.
- A child held with `tenant child run` is the terminal app to macOS: the switches are then the
  terminal app's, not Tenant's.

The command reaches the child through a marker file in the child's directory, `child-access-ask`,
which the child takes away as it reads it; one older than two minutes is dropped. The child may
take it the moment it is there, so its protection is checked before it is put in place
(`secrets.HandOver`) and a marker that is gone again is not a failure. The trial run
of an update leaves the marker for the process that follows, and asks for nothing. The child reads
what macOS allows first: with both on it asks nothing and leaves no `macOS asked for access`
record. It writes what macOS allows to `child-access.json`, which `tenant child status` reads. One
wait runs at a time, for 5 minutes from the last request made on the machine, with a check every
2 seconds; a wait ends early when both are on. Outside a wait the child checks only when a request
is left on the machine, when its master asks, and when its master turns computer use on; not at all
for its master while computer use is off.

If a switch is on and Tenant still says off, restart the child and ask again:

```sh
sudo launchctl kickstart -k system/com.tenant.child        # the machine's own child
launchctl kickstart -k gui/$(id -u)/com.tenant.child       # a child installed with --dir
```

**After an update** expect both to be off again, until Tenant is signed with a Developer ID: macOS
ties them to the exact binary, and an update replaces it. The lists may still show Tenant as on.
Remove its row from both (select it, press **-**), then ask again.

**A managed Mac.** `scripts/macos/tenant-computer-use.mobileconfig` is a template of a privacy
profile; the comment at its top says what to fill in. macOS takes it only from a device-management
(MDM) server, not installed by hand. It allows Accessibility with nobody asked. No profile can
allow Screen & System Audio Recording: this one lets a standard user switch it on without an
administrator's password. Until Tenant is signed with a Developer ID the profile names the hash of
one binary, so it differs on every Mac and has to be filled in again after every update. Apple
marks this kind of profile deprecated from macOS 27.

**What the two permissions reach.** macOS gives Screen & System Audio Recording and Accessibility
to the Tenant binary, not to the screen tools. Every process the child starts is expected to hold
them, a command run through `fleet_exec` included: such a command can start `screencapture`, or
post keys, in the logged-in user's session the way the child itself does. It does not pass the
computer-use switch, the `computer` approval, the rule about where a turn came from, or the
terminal guard. It passes what any command passes: the machine's ceiling, and that machine's
`exec` setting on the master. Since `tenant child install` asks for both while the switch is off,
this holds on every Mac whose person approved them; before, it held only where someone had added
Tenant by hand. A `no-exec` or `read-only` ceiling closes it, because no command runs. Of the
sandboxes other than `host`, `container` runs the command away from the Mac's session;
`restricted` has not been tried against this. All of this is expected from how macOS assigns the
permission and has not been tried on a Mac. The marker `child-access-ask` is as protected as the
child's directory: the file tools refuse it, but a command under a `full` ceiling with the `host`
sandbox can create it. The child then asks macOS for what is off, and the audit record says
`a command on this machine`, which is where it ran; the `call` record before it in the same log
shows the master's command. Asking grants nothing.

With both switched on, macOS may still put up a dialog of its own, the first time the screen
is read and again from time to time: the program "is requesting to bypass the system private
window picker and directly access your screen and audio". It holds the keyboard until someone
at that Mac clicks **Allow**. Tenant does not answer it by itself and does not hold keys
back while it is up: a card for an action on that machine then names
`UserNotificationCenter` as the program with the keyboard, and keys approved on such a card
go to the dialog. A Mac with nobody at it needs the dialog switched off by its management
profile: the restriction `forceBypassScreenCaptureAlert`, for supervised Macs on macOS 15.1
and later.

Before going back to a Tenant older than this, run `tenant child desktop disable`: an older
Tenant refuses a `child.json` with a key it does not know and serves nothing until it is gone.
An older Tenant's `tenant child audit` also refuses a log that holds a `desktop` record.

## 5. Revoking a machine

```
tenant fleet revoke web1                    # at a terminal: asks whether to keep or delete its scheme
tenant fleet revoke web1 --keep-scheme      # the record and the scheme stay under its id; its scheduled jobs stay, held
tenant fleet revoke web1 --delete-scheme    # both go, and its scheduled jobs here
```

From then on the master refuses the machine's certificate. The process that holds the fleet
sends the machine a "revoked" notice and closes its link within a second; the machine's child
stops and does not start again. The link is not closed right behind the notice: the machine
has that second to hang up, and what it sends meanwhile is read and dropped, so a machine
that was in the middle of sending still reads the notice (TEN-663). A machine revoked while it was offline is refused at its next
handshake: its `tenant child status` says the master rejected it, and it keeps trying, slowly,
until it is uninstalled. A kept scheme can be given to a machine enrolled later:
`tenant fleet enroll <name> --adopt <id>`. A new machine under an old name starts clean
otherwise.

## 5.1 Removing a machine: it wipes itself

Revoking ends a machine on the master and leaves the machine as it is. Removing also has the
machine take its own child away, so that it is what it was after a fresh install of Tenant:

```
tenant fleet remove web1          # at a terminal: says what it does, and asks
tenant fleet remove web1 --yes
```

`/fleet remove web1` in the terminal app says the same and waits for `/fleet remove web1 yes`;
on the dashboard it is **Remove and wipe** on the machine's page, which asks first.

**On the master, at once:** the machine is revoked, so no call reaches it; its approval scheme
is deleted; it leaves its groups; and the master's copy of its memory is moved out of the
fleet's memory to `<data dir>/fleet-removed/<id>-<time>/`, with a `removed.txt` that names the
machine. The snapshot there is as it was written, encrypted to the fleet key and the recovery
key. Nothing reads it from there, and no command puts it back yet: it is kept so that the
memory is not lost with the machine. Delete the folder when you no longer want it.

**On the machine, the next time its child connects:** within seconds if it is online, otherwise
when the machine is next up. The master closes the link it holds without the "revoked" notice,
the child dials again, and its dial is answered "removed" (HTTP 205 in place of the link). The
child then deletes, in this order:

1. its fleet key and `child.json`: from here it cannot connect, whatever else fails;
2. the rest of its own files: the copies of its memory, its audit log, `config.json` and
   `credentials.json`, its scheduled jobs, its link and update records, the pause mark, its
   working directory (`<child dir>-data`), and the Tenant binary kept from before the last update;
3. its directory: the machine's own (`/etc/tenant/child` and the like) goes whole; one you named
   with `--dir` goes only if nothing else is in it, and what is not the child's stays;
4. its own service, from inside it: the unit file first, then the job (launchd), a disable and
   a reload (systemd), or the service or task marked for deletion (Windows). It then ends.

The Tenant binary stays. To use the machine again, enroll it again: it is a new machine to the
fleet.

Until the child has dialed, the machine is listed as **removed** (`fleet list`, the Fleet
page). When it was told, its record is deleted, `fleet/1004` is logged and the running Tenant
says so where you look. A removed machine that never comes back stays listed: delete its record
by its id, `tenant fleet revoke <id> --delete-scheme`, or **Delete its record now** on its page.

**The audit log goes with the rest.** It is the machine's record of what the master did on it,
and removing a machine deletes it on the master's word. What stays is the system log's line per
record (journald, the unified log, the Windows event log), which the child does not touch, and
a last line there saying the machine was removed. Keep `tenant child uninstall` and `revoke`
for a machine whose audit log you want kept: `uninstall` leaves it.

**A machine whose Tenant is older than this** does not know the answer. It is told "revoked"
instead, stops, and keeps its files; `fleet/2103` is logged and the running Tenant says so. Run
`tenant child uninstall` on it, then delete its record on the master. Update a machine before
you remove it and this does not come up.

A machine that is revoked already has stopped connecting and cannot be told: `remove` refuses
it. Remove a machine instead of revoking it when you want it wiped.

**Going back to an older Tenant on the master.** While a machine is listed as removed,
`fleet.json` holds a mark an older Tenant does not know, and it refuses the whole file. The
mark goes when the machine was told or its record is deleted. The same holds for a code made
with `--group` until its machine has enrolled.

## 5a. Updating a machine (TEN-533)

```
tenant fleet update web1                       # the release this Tenant runs
tenant fleet update web1 --version v1.4.0      # that release
tenant fleet update --all                      # every confirmed machine, one after the other
tenant fleet update web1 --version v1.3.0 --allow-older
tenant fleet update web1 --build dist/dev/tenant_0.3.0-dev.20261126193000.e56d774_linux_x86_64.tar.gz
                                               # a build of your own, not a release (below)
```

**With no `--version` a machine is sent the release this Tenant runs.** Machines follow their
master, as a new machine does when it is added: update the master first (`tenant update`), then
its machines. A master on a prerelease sends that prerelease. GitHub's "latest" is not
asked: it skips prereleases, and it can be older or newer than the master. Only a master
that runs no release (a development build) sends the latest release.

The command asks the running Tenant that holds the fleet (through its dashboard, with the
dashboard's token; `--hub ADDR` when the dashboard is not where `config.json` says), which has
the links. That Tenant fetches the release for the machine's system and processor into
`<data>/fleet-updates/`, verifies it as `tenant update` does, and sends it with its SHA-256.
Each step is printed:

```
web1: fetching v1.4.0 for linux/amd64
web1: fetched tenant_1.4.0_linux_x86_64.tar.gz (41.2 MB): verified checksum and the project key's signature
web1: sent 41.2 MB; the machine checked its SHA-256 and is applying it. The calls it is running finish first, and new ones wait until it is back. Its background commands end at the restart
web1: the new version reached the master in its trial run; the machine is putting it in place
web1: back on the new version 1.4.0
```

or `web1: rolled back to "1.3.2": "<why, in the machine's words>"`, `web1: refused: …` (offline,
not confirmed, an older version without `--allow-older`), or `web1: failed` with the reason.
The exit is 0 only when every machine runs the version asked for.

**Calls during an update (TEN-552).** A machine can be updated while the agent works on it.
From the moment the machine says it is applying the update:

- The calls it is running finish first. The machine gives them up to 2 minutes before it drops
  its link; a call still running then ends with the restart, and its outcome is not known.
- New calls to it are not sent. The master keeps them back until the machine is linked again
  and says how the update went (done, or rolled back), and then makes them: on the new version,
  or on the old one after a rollback. A call waits at most 7 minutes this way; after that it is
  made, and fails as offline if the machine is still away. Each call that waited is in the fleet
  log (fleet/1206) with how long.
- Background commands and the machine's browser still end at the restart.

Both halves need the new Tenant: the master's to keep calls back, the machine's to let its
running calls finish. A machine on an older Tenant still drops its link a second after it has
the update, so the first update to this version can cut off a call that is running.

**Whose word the machine takes.** By default a machine installs only a release
it verified itself: with the archive the master sends the release's `checksums.txt` and its
project signature (`checksums.txt.sig`; SECURITY.md, "Release signatures"), on the first message
of the transfer, before any of the archive. The machine, with no network and nothing installed,
checks the archive's name against its own system, processor and the version named; verifies the
signature over the checksums with the project key built into its own Tenant (never a key the
master or the environment gives it); and checks that the verified checksums list the archive
with the SHA-256 the master named. The whole archive is then checked against that hash.
Anything that does not hold is refused before the archive is sent, nothing is kept, and the
master shows the machine's reason. So a master, or a master's disk, that changed an archive
cannot install it. This needs a release build of Tenant that carries the key, which the main
repository's releases do after 0.4.0-beta.1, and a master that sends the signature: a release
that carries none is refused, and so is one from a master too old to send it. A development
build names no release and carries no key, and refuses every update on the default rule (its
`tenant child status` says so).

```
web1: the machine verified the release's signature itself, with the project key its own Tenant carries, and takes the archive only if it hashes to what that release lists
```

**A machine whose Tenant carries no key.** A fork's build that sets no key, and the main
repository's 0.4.0-beta.1 and older, can check no signature. Such a machine does not refuse.
It asks the repository its own Tenant was built from, over HTTPS, for the checksums of the
release named (`https://github.com/<owner>/<name>/releases/download/<tag>/checksums.txt`), and
takes the archive only if they list it with the SHA-256 the master named. It is the check
`tenant update` makes on a build with no key. The answer is the repository's own and the
machine fetched it, so a master, or a master's disk, that changed an archive still cannot
install it. What this does not withstand, and a signature does, is someone who can answer for
GitHub to that machine as well as for its master. A machine whose Tenant carries the project
key never uses this check, so it cannot be talked down to it. It is the one check that needs
the machine to reach the network. When it cannot, the update is refused and the reason says
what to do: update that machine by hand (`tenant update --version <tag>` on it, then restart
its child), or set it to take its master's word (`tenant child updates master`).

```
web1: the machine can check no signature (its Tenant carries no project key), so it fetched the release's checksums itself from the repository its own Tenant was built from, and takes the archive only if it hashes to what they list
```

A master whose own binary carries the key checks the project signature itself when it fetches
the release, as `tenant update` does, and sends nothing when it does not verify. Nothing
changes for a machine set to `updates master`.

To run a build of your own on a machine, set it to take its master's hash instead:

```
tenant child install --updates master        # at enrollment
tenant child updates master                  # later, on the machine, with its child stopped
tenant child updates release                 # back to the default
tenant child updates                         # which one is in force (also in `tenant child status`)
```

The rule is in `child.json` (`"updates": "master"`; the default is written as nothing). It is
set only on the machine, never over the link; `tenant child rehome` keeps it; a change is a
record in the machine's audit log. `tenant fleet update` says for each machine which rule it
applied. A machine from before this setting takes its master's hash. Downgrades are refused on
the master unless `--allow-older`, as before; a signed older release is still a genuine release,
and a machine on the default rule takes it.

**Sending a build of your own (TEN-552).** Between releases, a machine set to `updates master`
can be sent what you built yourself. Build and pack it from a checkout of the repository:

```
go run ./scripts/devbuild                      # for the computer you are on
go run ./scripts/devbuild darwin/arm64         # for another system and processor
go run ./scripts/devbuild all                  # the six targets a release has
```

Each target becomes an archive in `dist/dev/`, named as a release's is, under a development
version of its own: `<the last release's numbers>-dev.<UTC time of the build>.<commit>`, with
`.dirty` at the end when the tree had changes that were not committed. For example
`0.3.0-dev.20261126193000.e56d774`. The time makes every build its own version; the commit says
what a machine runs (`tenant fleet show`, the Fleet page, `tenant version` on the machine).
Then, on the master, with the archive on the master's own disk:

```
tenant fleet update web1 --build <archive>
web1: sending tenant_0.3.0-dev.20261126193000.e56d774_linux_x86_64.tar.gz (14.8 MB): a build this Tenant was handed, which no release vouches for
web1: the machine is set to trust this master's hash (`updates master` on the machine): it checks the archive against the SHA-256 sent with it, not against a signature
web1: sent 14.8 MB; the machine checked its SHA-256 and is applying it. ...
web1: back on the new version 0.3.0-dev.20261126193000.e56d774
```

- Nothing is fetched and nothing is verified on the master: the archive's name says its
  version, system and processor, and the master sends its SHA-256 with it. A build for another
  system or processor than the machine's is refused before anything is sent.
- The machine does what it does with a release: it checks the hash, runs the binary once to see
  that it runs there and says the version it was sent as, runs it on trial, and rolls back by
  itself if it does not reach the master.
- A machine on the default rule refuses a build on the first piece, before any of the archive
  is sent: no release vouches for it. The command says so and names what to set.
- The running Tenant reads the archive itself, so with `--hub` the path is one on the computer
  that Tenant runs on. `--version` does not go with `--build`, and `--allow-older` is not asked
  for: builds are not ordered against what a machine runs.
- A development version sorts before every prerelease and the release of the same numbers
  (alpha, beta and rc alike), so each of them updates over a build without `--allow-older`.
  `tenant update` on a computer that runs a build leaves it alone unless forced, as with any
  development build.

On the machine: the archive goes to `<dir>-data/update/<sha256>.part` (a dropped link resumes
there), and nothing else is touched until it is whole and hashes right. The binary is unpacked
beside the installed one (`.tenant-child-update/`) and run once with `version`. That first run
has 90 seconds. The master is answered after 20 at the latest (it waits 30 for a piece's
answer), and a run that is still going then is not stopped: where a virus scanner reads a new
program before it lets it start, a first run can take that long (TEN-641). The update goes on,
and the trial waits for the first run; if it fails, the update is rolled back with the reason.
Then the child
drops its link and its background commands, and runs the new binary as `child run --trial`;
when that reaches the master (`child-update.json` step `proven`) it stops it, swaps the
binaries (the old one stays as `tenant.prev`), and restarts into the new one: `exec` in place
on Linux and macOS; on Windows the old process stays as a keeper of the new one, so the
service manager and the logon task see no change. A system whose `exec` answers "function not
implemented" gets the keeper too: the process that was started stays, runs the new version as
a process of its own, and passes a stop on to it. The new version marks the update done at its
first hello; if it does not reach the master by the deadline in `child-update.json` it puts
the old binary back itself. A trial that exits or does not reach the master within a minute is
deleted, and the machine reconnects on the old version. `tenant child status` shows the last
update, and an update in the middle.

### A rollout: many machines, a few at a time (TEN-546)

On the dashboard's **Update** page, under this Tenant's own update, the **Fleet** card lists
the fleet's machines with a box each. It has a **Version** box (empty is the release this
Tenant runs, which the box shows in grey), **At once** (how many machines update at the same
time, 1 to 8; it starts on what the last rollout used), **Update selected** for the machines
ticked, and **Update all** for every machine. A group's box ticks its members, and the box in
the table's heading ticks every machine. A machine that cannot be sent an update now (not
confirmed, offline, being updated or waiting its turn) has a greyed box. While a rollout runs
both buttons are greyed.

Both buttons first say how many machines will be updated and name them, with those left out
and why (pending, revoked, offline: nothing is queued). After the second button the running
Tenant that holds the fleet starts that many machines, in the list's order, and starts the
next each time one ends:

- a machine that ends **done** is updated; one that already runs the version asked for counts
  as done, and nothing is sent to it;
- a machine that is **refused** (offline, not confirmed, or the version asked for is older
  than the one it runs: an older version goes to one machine at a time, from its own page) is
  skipped, and the rollout goes on;
- the first machine that **rolls back or fails stops the rollout**: no further machine is
  started, those already updating finish, and the rest show as not started.

The Fleet card shows the rollout as it goes, without a reload: a machine that waits its turn
says **Queued**, one being updated shows a bar and the step it is on, and one that has ended
says **Done** and the version or **ERROR** and a code (below). **Stop**
starts no more machines; those updating finish. So does the fleet port going down, or another
process taking the fleet: the rollout starts nothing over links it no longer holds. One rollout
runs at a time. `tenant fleet update --all` and `--group <group>` stay as they were:
one machine after the other, going on past a failure.

### The master restarts during a rollout or an update (TEN-552)

The Tenant that holds the fleet writes the rollout and each machine's last update to
`<data>/fleet-updates.json` at every step. A Tenant that starts on that data folder and takes
the fleet reads it back, so the Update page still shows the last rollout and each machine's
last update after a restart. A file that does not read (cut off by a power loss, edited by hand) is
logged as `system/2110` and treated as no record: the master starts all the same, and the next
update writes a new file.

**A rollout that was running is not taken up again.** It is closed where it stood, the
operator's feed says so (`fleet: the rollout started … was cut short when this Tenant stopped
…`), and the Update page shows each machine as it was:

- **done**, skipped, rolled back or failed: as recorded before the restart;
- **interrupted**: its update was under way. What became of it is filled in from the machine's
  own word (below);
- **not started**: nothing was ever sent to it.

Nothing is sent to any machine because of the restart. To finish, start a new rollout over the
same machines: one that already runs the version counts as done and is sent nothing. A rollout
does not go on by itself because that would update machines on the word of a process that is
gone, to a "latest" that may have moved since.

**Wait before the new rollout.** Give the machines shown as ERROR 33 a few minutes to link
again and say how their update went (the Update page shows it), and start the new rollout
then. A machine has one record, its last update, and an update sent to it replaces that
record. Sent while the interrupted one is still unsettled, the new update takes its place, and
how the interrupted one went may never be recorded: if the new rollout sends another version, a
machine that is still applying the first refuses the new archive ("this machine is already
applying another update"), and that refusal is all its record then says. The machine itself
is no worse for it: it finishes the first update or rolls it back, and the version it reports
says which. Updates are not refused for a machine whose last one is unsettled, because one
that never says anything (it stays on its old version without a word) would then never be
updated again.

**An update that was under way** is ended in the record by how far it had got:

| It was | The record says | On the machine |
|---|---|---|
| fetching the release | failed: this Tenant stopped before anything was sent | nothing changed |
| sending the archive | failed: this Tenant stopped while the archive was on its way | most likely nothing changed: a machine applies an update only once all of it has arrived and checked, and an update sent again goes on from what arrived. If the machine did have all of it (it checks and unpacks the archive for some seconds before it answers the last piece), it goes on by itself, and its word on its next link corrects the record |
| being applied by the machine | failed, and waiting for the machine's word | the machine goes on by itself: it comes back on the new version, or puts the old one back |

In the last case nobody was waiting when the machine finished, so the master reads what the
machine says on its **next link**: "the machine linked again: back on the new version 1.4.0",
or "the machine linked again: rolled back to "1.3.2": "<why>"". The same goes for an update
whose machine went quiet past the 7 minutes the master waits: its word is recorded whenever it
links again, hours later if need be, and its row then changes from ERROR 31 to Done (or to
ERROR 30, rolled back). Until then, while it has no link, the machine's own page says
**has not redialled since** and the time: when its link ended, or, when that was before this
Tenant started, when the update was last written down. `GET /api/fleet` gives the same time as
`not_redialled_since` in the machine's `update`.

**Whose word it is.** A machine keeps its word about its last update until the next one starts
its trial run, which is after it has taken the archive and let its running calls finish. A
machine that links in between (its link dropped, or the master restarted) still says what
became of the update before. When that one was to the same version, a second try at a version
that rolled back, the master tells the two apart by the time on the word, which is the
machine's own clock both times: it notes the time on the word the machine has when an update
starts, and takes only a later one as that update's. So yesterday's "rolled back" is never
recorded as today's. A machine whose clock was set back past its earlier word in between has
its new word passed over; it is then known by the version it reports.

The machines themselves need nothing: each redials by itself (the wait doubles from one second
to a ceiling of one minute) and is online as soon as its link is made.

Not covered: calls to a machine that is still applying an update when the master comes back
are not kept back, as they are while one master watches the whole update (above); one made
before the machine has redialled fails as offline.

**Two Tenants on one data folder** (serve and the terminal app) write the same file, and
nothing keeps them apart: there is no lock between processes, and a Tenant does not read the
file again before it writes it, so the one that writes last wins. A Tenant reads the file only
when it takes the fleet, and then keeps what it has itself unless the saved record started
later. One that takes the fleet from another that is still running therefore reports that
other's rollout as cut short, and the two then overwrite each other's record. Do not run fleet
updates from two Tenants on one data folder: start a rollout or an update from one Tenant, and
let that one keep the fleet until every machine has said how it went.

### Where to look: the Update page's Fleet card (TEN-552)

The **Update** page's **Fleet** card has a row for each machine: its box, the version it
reports, and the status of the last update this Tenant sent it. The card is drawn again every
two seconds, so nothing needs a reload, and a box you ticked stays ticked.

While an update runs, the status is a bar and the step it is on:

| Step | What is happening |
|---|---|
| Queued | the machine waits its turn in a rollout |
| Starting | the release is being looked up |
| Downloading | this Tenant fetches and verifies the release |
| Sending | the archive goes to the machine over its link; the bar moves with the bytes it holds |
| Updating | the machine has the whole archive, has checked it, and is restarting into it |
| Establishing connection | the machine has left its link and the new version has not dialled yet |
| Finalizing | the new version reached this Tenant in its trial run and is being put in place |

When it has ended, the status is **Done** and the version, or **ERROR** and a code. The list
shows the code only. The machine's own page has every line of the update in words, and so do
`tenant fleet show <name>` and the fleet log. `GET /api/fleet` gives the code as `code` in the
machine's `update`.

#### Update status codes

| Code | What happened | What to do |
|---|---|---|
| 10 | This Tenant names no repository to take releases from | A build of your own: set `TENANT_UPDATE_REPO=owner/name`, or send a build with `tenant fleet update --build`. |
| 11 | The release could not be looked up | Check the version, and that this computer reaches GitHub. Nothing was sent. |
| 12 | The release could not be fetched and verified on this Tenant | The download failed, or its checksum or signature did not verify. Nothing was sent. |
| 13 | The machine does not say which processor it has | Its Tenant is too old for this master to choose an archive for: update it on the machine itself (`tenant update`). |
| 14 | The version is older than the one the machine runs | Nothing was sent. To go back: "allow an older version" on the machine's page, or `--allow-older`. |
| 15 | The build handed over is not one for this machine, or cannot be read | `--build` only: its name must say this machine's system and processor. |
| 20 | The machine went offline during the transfer | Nothing changed on it. Update it again when it is back: the transfer goes on from what arrived. |
| 21 | The machine refused the update | Its own check said no: it could not verify the release, it is already applying another update, or its rule does not take this one. Its page has its words. |
| 22 | The transfer stopped | The machine stopped answering, or answered out of turn. Nothing changed on it unless all of the archive had arrived. |
| 30 | The machine rolled back | The new version did not come up, and the machine runs the old one again. Its page says why. |
| 31 | The machine has not said how it went | It took the update and said nothing within 7 minutes. Its word is recorded when it links again, and the row changes then. |
| 32 | The machine says it is done, and reports another version | What it runs is not known. Look at the machine: `tenant child status` there. |
| 33 | This Tenant stopped while the update was under way | If the machine had the whole archive, its word is recorded when it links again; otherwise update it again. |

A code keeps its meaning: a new cause gets a new number. **ERROR** with no number is a record
written by a Tenant from before there were codes.

## 5b. Losing the master (TEN-533)

A master restored from an **encrypted** `tenant backup` has its certificate, `fleet.json` and
the fleet key back: its machines reconnect by themselves. A master restored from a **plain**
backup (`tenant backup` warns when it makes one on a fleet master), or rebuilt from nothing, is a
stranger to its machines: `tenant child status` on each says "the master rejected this
machine", or "offline". Each machine is re-homed, on the machine:

```
# on the new master
tenant fleet init                        # at a terminal: a new fleet key and recovery identity
tenant fleet enroll web1                 # prints a one-time code

# on the machine: stop its child first (its service, or the `tenant child run` holding it)
TENANT_ENROLL_CODE='<code>' tenant child rehome        # or: printf '%s\n' '<code>' | tenant child rehome
#   from a root shell or a PowerShell run as administrator: the child is the machine's own
# start its child again. With fleet.confirm: digits on the new master, then there:
tenant fleet confirm web1                # the six digits rehome printed
```

`rehome` is enrollment with the key the machine already has. It changes only which master the
machine trusts (the id, name, addresses and certificate fingerprint in `child.json`, replaced
in one step); its key, ceiling, tool list, sandbox, secret list, pause, audit log and memory
copies stay. It refuses, before the code is read and with nothing changed, while a child
process runs on the directory, on the machine's own child from a terminal that is not elevated,
and for an account that may not write the child's files; a code that does not enroll leaves the
machine its old master's. The new master confirms the machine by its code, or (with
`fleet.confirm: digits`) holds it as pending until you type its digits, as for any new
machine. From then on the old master's certificate is refused, whatever
address it answers at. The audit log gets a `rehome` record: the account, and the old and new
masters' fingerprints. Nothing on the link, no tool and no master-side command makes a machine
rehome, and nothing on the link changes the fingerprint a machine pins.

The machine's memory copies were sealed to the old fleet's key and recovery key, so the new
master shows the machine's memory as **needs recovery key** and reads none of it. Bring the old
fleet's recovery identity (the one the old master's `fleet init` showed you):

```
tenant fleet recover web1 --was m0123456789abcdef    # the id rehome printed as "it was …"
```

It reads the identity at the terminal without showing it, or from standard input; never from an
argument. The running Tenant that holds the fleet (through its dashboard, as `fleet update`;
`--hub ADDR` when it is not where `config.json` says) fetches the machine's newest copy under
the old key, reads it with the identity, makes it the machine's memory and sends it back as a
generation under the new key. The old copies stay on the machine. The identity crosses only a
connection nobody on the way can read: the command sends it over plain http only to this
computer (a loopback address, or a name that resolves to loopback alone), otherwise only to an
`https://` `--hub`, and refuses before it reads the identity; the running Tenant takes it only
from a loopback peer or over TLS. On another computer, run the command on the master itself. `--was` is needed because the
new master gave the machine a new id and the copies name the old one; without the right id, or
with another fleet's identity, nothing is read. The same command reads a machine's memory after
the master's fleet key file was replaced (then without `--was`).

What the recovery reads cannot be checked the way a copy of this master's is. Every snapshot a
master makes ends with an authenticator only its fleet key's secret makes, and a copy under the
master's own key without it is refused unread. The old fleet's secret is gone, so a copy under
the old key vouches for nothing but the recovery key's public half, which the old master kept in
`fleet.json`: anyone who had that file could have made it. So whatever the recovered copy says
the master recorded (its inventory, notes made with `fleet_note`) is recalled from then on as
the machine's own words, inside its frame, under "Records from a copy of its memory that this
master did not make", and the new master takes the machine's inventory again. Look at those
records before relying on any of them.

### Forget on the machines

`tenant privacy forget` leaves a request beside the machines' memory, sealed to the fleet key
and the recovery key, since it names what is to be forgotten. The Tenant that holds the fleet
deletes it from each machine's memory and from what was kept aside, sends the machine a new
copy, and tells it to delete its older ones; a machine that is offline is told when it is back.
A memory rebuilt from a copy older than the forget has it applied again, for as long as the
request is kept. The request is kept until every machine still in the fleet has had it, has
dropped its older copies and keeps no copy under another fleet key; then it is deleted, and
`<data>/fleet/forgets.age` with it when it was the last. A machine enrolled after the forget
does not hold it back, and one revoked since no longer does.

That has a price. Once the request is gone, a copy older than the forget that comes back (the
machine restored from a backup of its own disk) is neither purged nor looked into: newer copies
push it out in time, but if this master loses its own memory of the machine while that copy is
the machine's newest, the memory is rebuilt from it and holds what was forgotten. Forget again
then. Copies a machine keeps under another fleet key are never deleted by a forget: delete them
on the machine (the `memory` folder in its child directory); until they are gone the request is
kept, and a copy under another key that turns up after the request was deleted brings nothing
back unless `tenant fleet recover` reads it.

## 6. When a link drops

Nothing is pushed to you. A link that goes silent is given up on after two missed pings (30
seconds each), so within a minute:

- the agent's context says the machine is offline, and `fleet_list` says since when;
- `/fleet` in the process that holds the fleet shows `offline, last seen <time>`, and
  `/fleet show <name>` there adds why the last link ended (`tenant fleet` in another process
  cannot tell online from offline);
- the `fleet` log has "Machine <name> disconnected" (`fleet/1102`) with the reason;
- `tenant child status` on the machine stops saying "connected to the master" and says
  "offline since …, trying again".

A call made while the machine is offline fails at once; nothing is queued. A call in flight
when the link drops returns "OUTCOME UNKNOWN" (below). The machine dials again by itself and is
online as soon as a link is made; there is no command to bring it back.

Jobs placed on the machine go on without the link; their results come with the next one
(section 3b).

## 7. When things go wrong

| You see | It means |
|---|---|
| `fleet: <name> is offline: offline since …` | no link. Nothing was sent, nothing is queued. A dead link is noticed within a minute (two missed 30 s pings). |
| `fleet: OUTCOME UNKNOWN … call <id>` | the link dropped mid-call. The call was not sent again. When the machine is back: `fleet_process {"host":…,"action":"result","id":"<id>"}`. The machine keeps the last 32 results (2 MiB at most) for ten minutes; a pause or a restart of its child drops them. The id of a call is also in the machine's audit log. |
| `fleet: OUTCOME UNKNOWN. <name> answered call <id> at a moment when this master could not read its fleet.json` | nothing a machine sends is read while `fleet.json` cannot be read, a tool's result included; a machine's ask whether it may take a gated action is answered no. The call ran and was not sent again; the machine still has the result: `fleet_process {"host":…,"action":"result","id":"<id>"}` once `fleet.json` reads again (`tenant fleet list` says why it does not). |
| a job on Scheduled jobs: `unknown` | nothing can be said about it now: the machine is offline, paused, revoked or gone, or this Tenant does not hold the fleet's links (another process does). The line under it says which. An offline machine still runs it, and the results come when it links again. |
| a job on Scheduled jobs: `not placed` | the machine did not take the job. `fleet/2501` in the `fleet` log says why: a Tenant from before jobs on machines (update it), a schedule or time zone it cannot read, its `child-jobs.json` that it could not save (then none of its jobs starts). It is tried again every 30 seconds. |
| `fleet/2502`: a machine "started its record of job results over" | its `child-jobs.json` was deleted, damaged or put back from an older copy. Results it had not reported are lost; its jobs are put back at once. Expected after a reinstall; otherwise find out what changed the file. |
| `fleet/2503`: a machine "dropped … job results" | it was away for longer than 1,024 results. The runs happened; the oldest results are gone. Schedule the job less often, or keep the master reachable. |
| `fleet/2504`: a job result "was not recorded" | the job was removed here while the machine was away and still ran there: nothing to do. For a job the machine was never given, treat the machine as compromised and revoke it. |
| `tenant serve (process N) holds the fleet, on …` | this process does not hold the links; work from that one. |
| every call refused: "fleet.json cannot be read: fleet.json was here and is gone" | `fleet.json` was moved or deleted while this Tenant was running. Tenant does not take that for an empty fleet: no machine is told it is revoked and none loses its link (a machine that asks to take a gated action is told no), calls and enrollments are refused, and no new file is written in its place. Put the file back and the fleet carries on by itself. Until it is back, run no `tenant fleet` command that changes the fleet from a shell: a command started without the file sees no fleet and writes a new, empty `fleet.json`, which the running master then reads as its fleet, and every connected machine is told it is revoked. To start the fleet over on purpose, move `fleet-identity.pem` away as well and run `fleet init`, from a shell or in the running Tenant. |
| Update page: ERROR 31, and on the machine's page "has not redialled since …" | the machine took an update, never said how it went, and has no link now. It may be restarting, rolled back and unable to reach the master, or off. Look at it: `tenant child status` on the machine shows its last update. Its word is recorded here when it links again. |
| Update page: "Last update cut short when this Tenant stopped" | the master restarted during a rollout. Nothing more was sent. Give the machines that show ERROR 33 a few minutes to link again and say how their update went, then start a new rollout for the ones that did not get the version (section 5a, "The master restarts"). |
| `child status`: "the master rejected this machine" | its certificate is not pinned on the master (revoked, or the master was rebuilt), or the master cannot read `fleet.json` just now. The child keeps trying, slowly. |
| `child status`: "folder: not safe to use, and the child does not start while it is: …" (Windows, the machine's own child) | something in `C:\ProgramData	enant` is a link, or was made by an account that is not SYSTEM or an administrator, so the `child.json` there may be one that account put in. The service does not start and the master shows the machine offline. A fleet update to a version that checks this is rolled back instead, with the same reason on the master. Look at what is named before you delete it: it can be the trace of someone on the machine trying to take the service over. Delete it from an elevated terminal; Windows starts the service again within five minutes, or `sc start TenantChild`. If what is named is the `child` folder itself, the machine's own files were moved aside: `tenant child uninstall`, then enroll it again. |
| `child status`: "it is revoked" | the master revoked it. The child has stopped (exit 0) and will not connect with this key again: uninstall and enroll anew, or `tenant child rehome` with a code from the master it should trust now. |
| memory "needs recovery key" (`fleet show`, `/fleet`, the Fleet page, doctor) | the machine's copies, or this master's own snapshot, were made under another fleet key. Nothing is overwritten. `tenant fleet recover <name>` with that fleet's recovery identity (section 5b). |
| doctor: "the recovery key was never proven" | `tenant fleet init` at a terminal asks for the recovery identity you kept and records the proof once a test decryption opens with it. |
| every call to one machine refused: "has no approval scheme", or "its approval scheme can't be read" | its entry in the settings file (`fleet_schemes`) is missing or did not load. `tenant fleet permissions <name> --from master` writes it again. |

The master was killed or restarted: its machines reconnect by themselves (the wait doubles
from one second to a ceiling of one minute). A command that was running on a machine runs on;
ask for its result as above. A machine's child that restarts ends its background commands.
A rollout or an update the master was in the middle of is reported where it stopped, not taken
up again (section 5a, "The master restarts during a rollout or an update").

## 8. Running it for a test

The suite's own fleets are real processes on loopback ports (`cmd/tenant/fleet_e2e_*_test.go`):

```
go test ./cmd/tenant -run 'TestFleetEndToEnd$' -v            # a master, two machines, the acceptance list
TENANT_FLEET_E2E=long    go test ./cmd/tenant -run TestFleetAnUnreachableMaster -v
TENANT_FLEET_E2E=browser go test ./cmd/tenant -run TestFleetBrowserOnAChild -v     # starts one real browser
TENANT_FLEET_E2E=spike   go test ./cmd/tenant -run TestFleetIdleSpike -v -timeout 45m   # 100 child processes
```

On Windows with WSL, `TestFleetLinuxMasterWindowsChild` runs a Linux master in WSL with a
Linux and a Windows machine: build the test binary for Linux, copy it into WSL, and set
`TENANT_FLEET_E2E_LINUX` to its path as WSL names it (a path under `/tmp`).

By hand, never on the default port of a machine you share: give `fleet init` a loopback
`--listen` first (`127.0.0.1:0` picks a port), use `--config` and `--data` temp dirs for the
master and `--dir` for each child, and start the child with `tenant child run --dir <dir>`
instead of installing a unit.
