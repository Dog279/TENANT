# Change: the execution sandbox runs by default, in dry run (TEN-345 / TEN-347)

**Status:** merged. Since the bubblewrap backends were removed (2026-09-30), `restricted` is
macOS-only, and Linux and Windows run commands on the host until the container backend ships
([docker-sandbox-plan.md](../plans/docker-sandbox-plan.md)).

> **Changed by TEN-748 (2026-12-24).** On macOS the built-in default now **enforces**, on every
> surface, `local`, `discord`, `telegram` and `imessage` included. This replaces the dry run
> described below and the host default of TEN-489. The built-in profile lets a command write to
> Desktop, Documents, Downloads, the temp folder and `/tmp`, keeps the network on (for
> `cron-shell` too), keeps the real `HOME`, and denies everything on the file tools' secret list.
> A command starts in its `workdir`, or in the home folder, without being allowed to write there.
> A refusal asks (`os_exec_unsandboxed`); an unattended job fails. `SSH_AUTH_SOCK` is passed
> only to a command made of git and gh calls (`git_logins`); the approved re-run of an interactive
> command gets it too.
> `"enforce": false` is a dry run of this same profile. An entry that says `"enforce": true` or
> names a backend keeps the stricter profile it had: no added write folders, and no network for
> `cron-shell` unless it names a backend. Linux and Windows still run on the host.
> So does a fleet machine, a Mac included, unless the `sandbox` key of its `child.json` names another
> backend (`tenant child install --sandbox` sets it, and it is read again at every call): these
> profiles do not reach it.
>
> When the sandbox cannot start, no command moves to the host by itself. Where someone can answer,
> it asks (`os_exec_unsandboxed`) and says "the sandbox could not start" and why. A scheduled job
> fails with that reason and raises the `sandbox-unattended` alert; a background command and
> `os_python` return it as an error. An entry with `"backend": "host"` is honoured, and a dry run
> runs on the host, as it blocks nothing.

> **Changed by TEN-489 (2026-10-02).** With no `exec_profiles` entry for them (or a `default`
> one), the interactive surfaces (`local`, `discord`, `imessage`) now run `os_exec` on the
> **host, behind their approvals**, like Claude Code without `/sandbox`. The dry run below ran a
> refused command twice (sandboxed, then on the host), which repeated installers and other side
> effects. Any `exec_profiles` entry for a surface opts it back into the sandbox; `cron-exec` and
> `cron-shell` keep the built-in default described here. See
> [exec-parity-plan.md](../plans/exec-parity-plan.md).

## What changed

**1. Commands run under the sandbox by default, in dry run.** With no `exec_profiles` entry,
every surface (`local`, `discord`, `imessage`, `cron-exec`, `cron-shell`, and sub-agents, which
take their parent's) now uses the `restricted` backend in **dry run**. In a dry run the sandbox
runs the command first. If it refuses something (a write outside the allowed folders, a read of
a credential store, a network call where the network is off), the command runs
again **outside** the sandbox, and the refusal is logged. No approval is asked for, and nothing it
recognises is blocked; [Known limits](#known-limits) lists the refusals it can't recognise, which
still fail. `cron-shell` also defaults to **no network**. In a dry run that is only logged too.

**2. Where the sandbox can't dry-run, commands stay on the host, and every report says why.**

| OS | Built-in default | Why |
|---|---|---|
| macOS | `restricted` (Seatbelt), enforcing since TEN-748 (a dry run before) | Its refusals are recognised. Tenant runs a test command in it, again after a minute at the earliest, and after a failure at the next command. When it fails, commands ask to run outside the sandbox, or fail; they do not fall back to the host. |
| Windows | `host` (PowerShell; `cmd /C` for cron) | No restricted backend. The container backend is opt-in. |
| Linux | `host` | No restricted backend. The container backend is opt-in. |

On the host nothing is confined, as before. The reason shows at the startup of the terminal app and
`tenant serve` (a `sandbox:` line in the feed; the one-shot commands print none), in `tenant doctor`
(a WARN), in `tenant security audit` (the `execution.host` finding) and in `tenant sandbox probe`.

**3. Commands get a clean environment.** A command no longer inherits all of Tenant's
environment. The old default, which dropped only variables named like `KEY`, `TOKEN` or `SECRET`,
is gone. A command now gets a safe base set:
- everywhere: `PATH`, `HOME`, `USER`, `LOGNAME`, `USERNAME`, `SHELL`, `LANG`, `LANGUAGE`, `LC_*`,
  `TZ`, `TERM`, `TMPDIR`, `TEMP`, `TMP`;
- on Windows also: `SystemRoot`, `SystemDrive`, `windir`, `ComSpec`, `PATHEXT`, `PSModulePath`,
  `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`, `APPDATA`, `LOCALAPPDATA`, `ProgramData`,
  `ALLUSERSPROFILE`, `PUBLIC`, `ProgramFiles`, `ProgramFiles(x86)`, `ProgramW6432`, the
  `CommonProgramFiles` trio, `USERDOMAIN`, `COMPUTERNAME`, `NUMBER_OF_PROCESSORS`,
  `PROCESSOR_ARCHITECTURE` and `OS` (names match in any case).

It also gets whatever its profile lists in `env_pass`, plus `env_set`. This applies to the host
backend too, so `os_exec` on the host no longer passes API keys, tokens, database URLs or proxy
passwords to commands. Local MCP servers (`mcp_servers`) keep their own environment rules.

**4. One switch turns enforcement on.** (Since TEN-748 it is on without the switch on macOS.) Set `exec_profiles.default.enforce` to `true`. It applies
to every surface unless that surface's own entry sets `enforce` itself or names a `backend`. An
entry that names a backend keeps the rules it had before this change: enforce on, network
inherited. So a profile you already wrote does not quietly drop to a dry run.

**5. "Always" on a sandbox prompt now saves only the folder that was refused.** An enforcing
profile asks before re-running a refused command outside the sandbox (`os_exec_unsandboxed`).
Before, "always" on that prompt turned the whole `sandbox` category to allow, so every later
refusal ran outside the sandbox without asking. Now "always" approves this run and saves the
refused folder as an exception for that one surface, under `exec_exceptions`. It never switches
the backend, never opens the category, and never saves a tool rule. The prompt says in advance
what "always" will save, or why it will save nothing:
- A network refusal saves nothing: no backend can allow a single host yet.
- A refusal inside Tenant's own folders or a credential store saves nothing: no exception opens
  those.
- A refusal of your home folder itself, or anything above it, saves nothing: that would be too
  broad.
- A system folder, a filesystem, drive or volume root, or anything above one saves nothing either.
  That covers `/`, `C:\`, `/mnt/c`, `/Volumes/X`, `/etc`, `/usr`, `/tmp`, `/var`, `/Users`,
  `/home`, `C:\Windows`, `C:\Program Files` and the like. The folder offered comes from the
  command's own output, which a hostile command controls. A folder under one of them
  (`/opt/app/data`, `/var/lib/app`, `D:\projects\x`) can be saved.
- A refusal whose output names no absolute path saves nothing, and neither does a folder that
  does not exist yet.

An exception is saved as the folder's real path, with symlinks resolved. An exception that
later stops being that folder is not made writable, and `sandbox/2006` says why, once. That
covers a folder that is gone, replaced by a file, or swapped for a symlink (to your home folder,
say). An entry you write by hand through a symlink is not used either: write its real path.

No agent tool can write exceptions. The file tools refuse the settings file, and only your
decision on a prompt saves one.

**6. Presets.** `safe` denies exec, `balanced` asks, and `full` allows it, all inside the sandbox.
`full` now leaves `sandbox` on **ask**. It used to allow it too, so every refused command re-ran
outside the sandbox without asking. The audit still reports `permissions.host-exec-allow` as
critical when exec is allowed and the commands of any surface really run on the host, scheduled
jobs included, and names those surfaces. A relay counts when it is on and its own exec is allowed.
A restricted profile, dry run included, no longer triggers it.

**7. The reports show what each surface really runs under.** `tenant security audit` (the
`execution` block, now per surface), `tenant permissions effective` (`execution.profile`) and
`tenant doctor` (the new `exec sandbox` check) resolve each surface's profile the way the spawn
site does. They then ask its backend what it enforces on this machine, instead of printing
`host` / `none`. New audit warnings:
- `execution.dry-run`: the sandbox confines nothing yet;
- `execution.host`: which surfaces, and why;
- `execution.unavailable`: an enforcing profile whose backend is missing, so its commands don't
  run;
- `execution.sandbox-down`: the macOS sandbox could not start, so commands ask or fail.

`execution.network-on` is a note (severity `info`), not a warning: it names the surfaces whose
enforcing macOS sandbox has the network on by default. It counts as neither critical nor warning.

**8. Unattended violations.** Cron surfaces still never escalate. With enforcement on, a refusal
fails the job. In a dry run it is logged. The built-in `sandbox-unattended` alert rule already
puts a banner in the feed. Now every cron prompt job's summary, including the daily brief, also
starts with a line when there were violations since that job last ran:
`🛡 SANDBOX: N sandbox violation(s) since the last run …`. The count covers refusals,
would-be refusals and escalations: sandbox events 2001-2003.

**9. A dry run never blocks a command because its backend is missing.** If a dry-run profile names
a backend this machine lacks, the command runs on the host and `sandbox/2005` is logged. An
enforcing profile still fails closed, as before (`sandbox/3001`).

**10. macOS backend fixes the dry run needed.**
- With the network cut, most tools report a blocked lookup or connect as their own failure
  ("Could not resolve host"), not as "Operation not permitted". Those failures now count as
  network refusals, so they re-run (dry run) or escalate (enforcing) instead of just failing.
- In a dry run, `HOME` and `TMPDIR` are no longer pointed into the work dir, so a cron job's
  `cd ~/x` works and is not silently broken.

## Windows

Windows has no restricted backend: commands run on the host, in PowerShell, and cron shell jobs
with `cmd /C`, with the environment allowlist above. A backend that ran commands as Linux `sh`
under bubblewrap inside WSL2 was the Windows default for a day; it was removed with the Linux
one, and the planned container backend confines Windows too
([docker-sandbox-plan.md](../plans/docker-sandbox-plan.md)).

## How to read the sandbox log
The dashboard's **sandbox** tab, or `tenant logs query "log:sandbox"`:
- `sandbox/1` and `sandbox/1001`: every command, with its backend, surface and exit.
- `sandbox/2002` *Dry run: … would have refused*: the entry to read during the dry-run weeks. It
  names the surface and the refusal (`filesystem: …` or `network: …`). The
  command's own output names the file.
- `sandbox/2001` refused (enforcing), `2003` approved to run outside, `2004` an exception saved, `2006` an exception not used (gone, or a symlink now),
  `2005` backend unavailable so a dry run ran it on the host.
- `sandbox/3001` backend unavailable, and the profile enforces, so nothing ran.

`tenant logs query "log:sandbox id:2001-2003 since:7d"` lists every violation of the last week.
`tenant sandbox probe` shows each surface's profile, roots and exceptions.

## Operator how-to
All of this goes in `<config-dir>/settings.<agent>.json`. The terminal app and `tenant serve`
re-read the file within about 3 s, with no restart. An `os_python` runner that is already open is
ended at its next call when the profile it runs under changed, and the result says its variables
are gone. Every other command (`tenant mcp-memory`, `orchestrate`, `research`) reads the file once,
at its start: restart it. Before TEN-748 those three, and the evals, ignored `exec_profiles`; they
follow it now on every system.

**Give commands an environment variable** (here to every surface; use a surface key for one):
```json
"exec_profiles": { "default": { "env_pass": ["JAVA_HOME", "HTTPS_PROXY"] } }
```

**Add an exception by hand** (a folder a surface's confined commands may write to), or remove one
by deleting its line:
```json
"exec_exceptions": { "local": ["~/projects"], "cron-shell": ["C:\\Tenant\\reports"] }
```

**Let scheduled jobs write to one more folder** (they have nobody to ask):
```json
"exec_profiles": { "cron-shell": { "write_roots": ["~/reports"] } }
```

**Turn the network off** for a surface whose commands do not need it. Scheduled shell jobs are the
first to look at, if none of them fetches anything:
```json
"exec_profiles": { "cron-shell": { "network": "none" } }
```
A surface's own entry is used instead of `default`, not with it: copy the keys of `default` into it,
`deny_roots` above all. Only `git_logins`, and `enforce` unless the entry names a `backend`, still come
from `default` when the entry leaves them out. What stops working: HTTP and HTTPS, `git` with a remote, package installs,
name lookups, an ssh agent, and any server on this computer, one the command starts itself included.
Local files, pipes and local `git` go on working, and so do Tenant's own web tools, which do not run
in the sandbox. A scheduled job that needs the network then fails. In a chat the command asks to run
outside the sandbox, with no file boundary either, or fails when its message does not say that the
network was missing (`pip` can be one). It is per surface, not per job. In a dry run it blocks
nothing. Check the result with `tenant sandbox probe`: NET POLICY must say `none` for the surface.
An entry with a wrong value (`"off"`) is skipped whole and leaves the network on, and a running
Tenant may not say so. On macOS `"network": "full"` leaves the network on, as `inherit` does, and
ends the suggestion for that surface; on `container` it opens the network.

**Keep git and gh away from your logins**, for every surface or one:
```json
"exec_profiles": { "default": { "git_logins": false } }
```
They then ask each time, as `aws` does. For one surface, put `git_logins` in that surface's entry; an
entry of its own replaces the `default` one, so repeat the `deny_roots`, `write_roots`, `env_pass`,
`network` and other keys you have there. Only `git_logins`, and `enforce` unless the entry names a
`backend`, carry over from `default` by themselves.

**Turn the sandbox off** everywhere, or for one surface only. A surface with an entry of its own
needs the key there too:
```json
"exec_profiles": { "default": { "backend": "host" } }
"exec_profiles": { "local": { "backend": "host" } }
```

**Go back to a dry run**, which logs what the default would refuse and re-runs it on the host:
```json
"exec_profiles": { "default": { "enforce": false } }
```
A background command and `os_python` have no re-run, so what the sandbox refuses there stays
refused in a dry run too.

## Known limits
- **A writable folder must be a real folder.** On macOS a write root, a work folder or a local MCP
  server's folder that is a symbolic link, or is reached through one, stops the command with an
  error that names the link; it does not run on the host instead, in a dry run either. A sandboxed
  command could have put the link there to make its target writable. Links directly in `/` (`/tmp`,
  `/var`) are the system's and are followed, and so is a link that leads to the home folder or to
  Tenant's data folder. Write the real path in `write_roots`. For a Desktop, Documents or Downloads
  that is a link, put a real folder back, or set `"enforce": true` and list the real folders.
- **A command cannot change the mode, owner or access list of a write root itself, or delete it.**
  Inside it, it can. So `rsync -a src/ ~/Documents/`, or the same into a scheduled job's work folder
  itself, copies the files and then ends with exit code 23, and `cp -Rp` does the like when the modes
  differ: in a chat that asks to leave the sandbox, and a scheduled job is recorded as failed. Copy
  into a subfolder, or use `rsync -rlt`. When a folder of yours above a denied path cannot be searched (`chmod 000`),
  Tenant cannot tell whether the path is a link, so commands do not run and the error names the
  folder.
- **A scheduled shell job's folder must be a real folder too.** `cron-work` in the data folder may
  not be a link when a confining backend runs the job: the job fails and names the folder. On the
  host a link is followed, as before.
- **A foreground command still running at its timeout is ended.** On the host it is moved to the
  background instead. The timeout is 120 seconds unless the call says more, 600 at most. Start a long
  build or install with `background: true`.
- **A command has no terminal.** `/dev/tty` and every other terminal device are refused.
- **While the network is open, a sandboxed command can reach whatever listens on this computer
  without a login**: a development server, a database, another program's control port or socket, a
  terminal multiplexer other than the ones named here. Through such a program it can do what that
  program can, outside the sandbox. The sandbox closes Tenant's own files and browser, the
  credential stores, the ssh agent Tenant was started with (git and gh get it), port 22 of this Mac,
  the sockets of `screen` and tmux in their usual
  folders, and the container engine sockets it knows (those in a denied folder). `"network": "none"`
  for a surface closes the rest, at the cost of every command that needs the network.
- **On macOS a sandboxed command can read the starting environment and the arguments of the user's
  other processes.** Among them are the 1Password service account token while a call to `op` runs, the
  `env_set` and `env_pass` values of a local MCP server while it runs, and a key Tenant was started
  with. No profile rule closes it. On macOS 26.7.3 `sysctl` with `KERN_PROCARGS2` still answered under
  a deny of `sysctl-read` by name, by prefix and as a whole, of `process-info*`, and of the system
  call by number. For 1Password prefer the `connect` or `desktop` sign-in, which give `op` no token
  (`service_account` and `desktop_setup` both put a service account token in its environment), and
  give an MCP server its key in a file in its own work folder (`mcp/<name>` in the data folder), which commands cannot read.
  `SECURITY.md` has the full list.
  - *Follow-up, not done here.* Neither secret can move to a file descriptor or to standard input at
    no cost: `op` takes a service account token from its environment only, and what an MCP server
    reads is the server's own choice. What Tenant can do is warn. `system/5020` and the audit name
    the secrets in Tenant's own environment; they do not name a service account token it hands to
    `op`, a credential-like name in a server's `env_set` or `env_pass`, or a key given as a flag.
- **The files an update leaves beside the Tenant binary are closed** (`.tenant-update/`,
  `.tenant-child-update/` and `tenant.prev`), so a command cannot replace the next or the previous
  version when the binary is kept in a folder commands may write.
- **Ports 47700 to 47763 are kept for Tenant's browser on macOS.** No sandboxed command can connect
  to them on any host, and Tenant's own web proxy refuses them on this computer and on a private
  network, for a name `--web-private-network` allows too. So put a server of your own on another port.
- **`screen` and tmux do not work inside a sandboxed command**, not even a session of its own in
  the usual folder.
- **An idle `os_python` runner notices a changed profile only at its next call.** A thread the
  code left running goes on under the old profile until then, or until the runner's 30 idle
  minutes are over.
- **A dry run can still repeat side effects.** A refused command runs twice. Whatever it did
  before the refusal (a network call, an append) happens again outside the sandbox.
- **A dry run misses refusals it can't recognise, and those commands fail instead of re-running:**
  - on macOS, a command that hides its errors (`2>/dev/null`);
  - on macOS, services the sandbox blocks, such as the clipboard (`pbcopy`/`pbpaste`), `open`,
    `defaults` and `osascript`, whose tools report the block as their own failure;

  Put a surface that needs them on the host, or accept the failure.
- **Linux and Windows run on the host** unless a profile names `container`.
- **A background command and `os_python` cannot ask to leave the sandbox.** A refusal there is an
  error of the command. The same goes for every command of `tenant os`, `mcp-memory --tools`,
  `orchestrate`, `research` and the evals, which have nobody to ask.
- **git and gh keep asking when the login is in the keychain**, and so does a command with
  anything in it that is not on the list in `internal/plugins/osys/logins.go`: a pipe, a
  variable, `$(...)`, a heredoc, a wildcard, `git config`, `git lfs`, `git -c`, an `http://` address for
  gh to go to (not one in a title, body or comment), an option that is not listed, or another program. A
  quoted text with a space or a sign such as `(` or `#` is accepted only as the separate value of `-m` or
  `--message` in `git commit` (`-am` too), `git tag` and `git merge`; of `-m` in `git stash push`; of `--title` and `--body` in `gh pr create`, `gh pr edit`,
  `gh issue create` and `gh issue edit`; of `--body` in `gh pr comment`, `gh pr review` and
  `gh issue comment`; of `--subject` and `--body` in `gh pr merge`; of `--comment` in `close` and `reopen`
  of `gh pr` and `gh issue`; and of `--reason` in `gh issue close`; gh's short forms (`-t`, `-b`, `-c`,
  `-r`) count too. It is quoted as a whole, with no `$`, backtick or backslash inside double quotes and
  no tab or other control character. `--title="two words"`, `--label "two words"` and `--search "two words"` keep asking.
  `2>&1` is accepted at the end of a call. An ssh `Include` in `~/.ssh` outside `config.d` is skipped by ssh, a `ControlPath` in `~/.ssh`
  fails. A signed commit asks when no call of the command reaches a remote or GitHub (`git commit` alone).
  In `git commit -m x && git push` the commit gets the ssh agent too and can be signed with an ssh key in it,
  not with GnuPG. `-S` is not listed: set `commit.gpgsign`. When `SSH_AUTH_SOCK` is a link in a folder commands may write, or
  leads through one, git and gh do not get the agent: name the socket itself, or keep the link elsewhere.
- **In every `restricted` profile a failed ssh login of git and a failed signature count as refused**,
  also when the cause is the remote: a chat asks, a scheduled job reports a refusal, and a dry run
  runs the command again on the host.
- **Turning `git_logins` off does not reach a process that a hook left behind.** It keeps the logins
  until it ends.
- **A program other than `git` that needs the keychain** fails, usually without a request.
- **On a fleet Mac set to the `restricted` sandbox a command starts slowly** when the Mac has many
  accounts: the profile lists the credential stores of every account, system accounts included,
  and macOS takes longer than linear to load a long list (about 4 seconds for 1,700 paths).
