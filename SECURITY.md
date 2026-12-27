# Security Policy

## Supported Versions

| Version | Supported |
| ------- | --------- |
| 0.x.x   | Best-effort (pre-release) |

Tenant has not reached 1.0. We treat security reports seriously and will
investigate and fix them, but there are no SLAs, no back-patches, and no
guaranteed response windows until the first stable release.

## Reporting a Vulnerability

**Email:** dtaylor@findtime.net  
**Or:** GitHub's private form, [Report a vulnerability](https://github.com/Dog279/TENANT/security/advisories/new).

**Do not** file a public GitHub issue for a security vulnerability.

What to include:

- A description of the issue and its impact.
- Steps to reproduce, or a proof-of-concept, if you have one.
- The Tenant version (`tenant --version` or git commit).
- Your operating system and architecture.

What to expect:

- Acknowledgment within **48 hours**.
- An initial assessment within **5 business days**.
- Coordinated disclosure: we will work with you on a timeline and credit you
  in the advisory unless you ask otherwise.
- If we cannot reproduce the issue, we will say so and ask for more detail
  rather than closing it silently.

## Security Architecture

### Threat model

Tenant is a **single-user desktop application**. It runs with local user
privileges, stores data on the local machine, and connects to external APIs
(Anthropic Claude, Atlassian, Google Workspace, X, Discord, and configured
integration endpoints) only when the user configures them. When web access is
enabled, browser navigation can contact arbitrary HTTP(S) destinations and
keyless search can contact DuckDuckGo. The optional Jina Reader fallback is
configuration-gated and off by default because using it crosses a separate
privacy boundary. See `docs/DATAFLOW.md` for the code-level inventory.

**Who is trusted.** The local user account Tenant runs as, and every process
running as that account, is trusted. Tenant's files and tokens are that
account's to read. Where the container sandbox is used, so is the container
engine's API, and access to that API is root in the engine's VM and read/write
on every drive it shares. The execution sandbox protects the host from a
command the agent runs. It does not protect Tenant, or the engine, from the
user's other processes.

### Process protection

Tenant's files are the account's to read, but its running process no longer
is. At every start Tenant asks the operating system to refuse other programs
of the same user access to its memory (TEN-535): on Linux the dumpable flag is
turned off, which refuses `ptrace`, `/proc/<pid>/mem`, `/proc/<pid>/environ`,
`process_vm_readv`, `pidfd_getfd` and `perf_event_open` and stops crash dumps;
on Windows the access lists of the process and of every thread give the owner
only the rights to end it, wait for it, read its basic details and query its
information (for a thread: end it, wait for it, resume it, read its access
list; every thread's list is read back and checked at start), the process's
token can be read and
copied by its owner but not changed, the console host is made to open the
process again so that the handle it keeps carries those rights and no more,
the window `tenant serve` needs is owned by a helper process that holds none
of serve's secrets, and the program is excluded from Windows Error Reporting;
on macOS a later debugger attach is denied and core files are off.

This is one layer, and it is narrow. The command line stays readable on every
system, and on macOS so does the environment the process started with. The
controls are on Tenant's own process and not on the programs it starts, whose
environment the system can show to the user's other programs: the 1Password
service account token is in the environment of `op` for as long as a call to it
runs, and the `env_set` and `env_pass` values of a local MCP server are in that
server's for as long as it runs. On macOS a command in the `restricted` sandbox
can read all of these too (see "What a command can still reach").

Process protection does not stop an administrator or root, a kernel exploit, or
a program that started Tenant itself and so held access to it from the first
instant. On Windows two
routes of that kind are open and known: the starter's handle can be copied out
of the starter by another program of the same user for as long as the starter
keeps it, and a program that is already running can open Tenant in the instant
between its start and the controls. Put plainly, the Windows controls refuse a
program that starts after Tenant has finished starting; a program already
running when Tenant starts (and so one that ends Tenant and waits for it to be
started again) can still get in, through the instant before the controls or
through the full-access handle the console host holds until Tenant has joined
its console again, and what it takes then keeps working; closing that takes
Tenant being started already closed, which this version does not do. A program
of the same user can also make the Windows Error Reporting exclusion fail at
start (delete the value and deny writes to the key), so that Tenant asks at a
terminal whether to go on without it or, as a hidden serve, refuses to start.
A program of the same user can also end single threads of Tenant, which stops
work and reads nothing, and read each thread's access list. Such a program
could always read a protected Tenant's exit code, times, priority, counters,
the paths of its modules and where its memory lies and how it is protected,
and the right `taskkill /F` and `Stop-Process -Force` need to end it
(`PROCESS_QUERY_INFORMATION`; plain `Stop-Process` and Python's `os.kill` ask
for more and are still refused) adds which of its pages are resident and shared
(the working set), its handles by number, kind and rights, its mitigation
policy, and a walk of its threads that gives no more than opening each by id:
nothing of its memory's content, no handle out of it, no thread redirected.
When a control is not in force, every command that opens Tenant's data (every
command that loads a secret or runs an agent turn among them; eval's smoke
and ui subsets load neither) writes system event 2030 to the log book (`tenant logs`) at each
start, with the command, the control and the reason; serve and the TUI also
ask first. When the log book cannot take the event (its folder made
unwritable, `logbook.db` not opening), the command says so on stderr and the
record goes to the operating system's log instead. The log book itself is the
user's file: a program of the same user can delete the events from it
afterwards, and doctor's log-book checks do not notice. It does not
protect the data: the dashboard token, the credentials file, memory, logs and
run traces are plain files that a program of the same user can read, and such
a program can also stop Tenant and run its own copy against them. The Linux
and Windows controls were shown to refuse each access on a real machine. On a
Mac (macOS 26.5, Apple silicon, developer mode off) a debugger was refused,
outright on a binary with the hardened runtime, and an ordinary program of the
same user was refused the process's memory by macOS itself. Apple's own
inspection tools (`vmmap`, `sample`, `heap`, `leaks`) are not stopped there:
for any process of the same user they print the memory map, the call stacks
and the sizes of allocations. They showed no contents of writable memory
(`docs/qa/2026-12-09-macos-acceptance-macos-26.md`). There is no run-time switch; a build
made with `-tags debugattach` has no protection and says so in
`tenant version`, `tenant doctor` and `tenant security audit`.

### Secrets and credentials

- **API keys and tokens** are stored in
  `~/Library/Application Support/tenant/credentials.json` (macOS; equivalent
  OS config directories on Linux and Windows).
- Tenant centralizes credentials, the Atlassian, GitHub, X and MCP OAuth
  caches, the gsuite OAuth client, the dashboard token, the MCP gateway token,
  peering tokens, and peer private keys behind one secret-storage boundary. On Unix, files are
  verified as **0600** and their direct parent directories as **0700**. On
  Windows, inherited access is disabled and an explicit DACL grants full
  control only to the current user. Reading a cache that an older build left
  loose tightens it. One list of these files drives both `tenant doctor`,
  which fails on any that is unprotected, and the file tools, which refuse to
  read them (TEN-337).
- **No secrets are committed to the repository.** The repo is a clean template;
  `credentials.json` is in `.gitignore`.
- MCP remote connectors use **OAuth 2.1 with Dynamic Client Registration
  (DCR)**. OAuth tokens receive the same platform-specific owner-only
  protection. Run `tenant doctor` to audit the effective protection of every
  managed secret file.
- Managed secret files are currently plaintext inside that OS access-control
  boundary. Use full-disk encryption for defense against offline disk access.

### Local storage

- **SQLite** databases store memory, episodes, learned skills, usage, and
  self-improvement metadata. Wiki indexes, transcripts, archives, logs,
  screenshots, and research artifacts use files alongside those databases.
  They live in the OS data/config directories or an operator-selected path, not
  in the repo.
- Tenant creates its config/data roots with owner-only directory permissions and
  writes archives, databases, research artifacts, proposals, OAuth caches, and
  peer/identity state as owner-only files on POSIX systems, eval reports
  included. Plain `tenant doctor` only reports loose permissions and changes
  nothing; `tenant doctor --fix` removes legacy group/world permission bits. It
  opens every path without following symlinks and changes the mode through that
  descriptor, so a symlink swapped in during the repair is skipped (TEN-333).
- **Tenant does not encrypt local data at rest.** File modes are access control,
  not encryption; database, transcript, report, and credential contents remain
  plaintext to the owning account and to any process or administrator that can
  read that account. Use OS full-disk encryption for at-rest protection.
- **Backups** (`tenant backup`, TEN-305) are one file holding the config and
  data dirs. An encrypted backup (`--encrypt` passphrase via age's scrypt, or
  `--recipient` X25519 public keys) carries the credential and key files; an
  unencrypted one leaves every managed secret out, but still holds your memory,
  archive and `config.json` in plaintext. The file is written owner-only.
  Restore verifies checksums, database integrity and schema before it replaces
  anything, keeps the replaced directories, and refuses while a Tenant process
  holds the data-dir lock (`<data>/.tenant.lock`) or a dashboard answers.
  A restore also brings back the instance identity (peer key, paired peers,
  dashboard token, relay setup).
- **Retention and deletion** (`tenant privacy`, TEN-309). Every data class can
  have a retention period (`privacy.retention_days`); nothing but the relay
  inbox (30 days) is pruned until one is set. `tenant privacy forget` deletes
  rows for real, on a `secure_delete` connection, optimizes the full-text
  indexes, truncates the WAL, and rewrites archive files without the removed
  events. It also removes what was derived only from them. Facts that lose one
  of several sources record the removal in `fact_source_tombstones`. The log
  book loses the events of forgotten sessions and runs (in `security` they are
  tombstoned, keeping the chain), from `logbook.db`, its text files and its
  archives (TEN-374). It cannot reach backups already made (`privacy status`
  counts those that predate the last forget), the log book's other events
  before their own retention, or a soul you wrote; its preview says so.
- Outbound reads also disclose data: model calls send prompt/tool context;
  search sends queries; browser/Jina reads send URLs; integrations send resource
  identifiers and credentials. The complete flows are in `docs/DATAFLOW.md`.
- No data leaves the machine unless a plugin explicitly sends it (e.g., posting
  to Discord, calling an LLM API).

### Permission model

Plugins are **read-by-default**. Mutating and destructive operations are gated:

- Shell execution, file writes, destructive SQL, web interaction, and outbound
  sends use plugin-specific gates. Depending on the path, authorization is a
  per-action approval, a persisted permission mode, an `--allow-*` flag, or
  feature enablement. Ordinary SQL writes and MCP memory writes are flag-only;
  every change the agent makes to the schedule passes one gate, which allows,
  asks or refuses by what the operator set for scheduled jobs, and refuses to
  add or edit a job so that it has more than the defaults for jobs. From a chat
  relay, a scheduled job or a script with the API key it refuses, or leaves the
  change to the ordinary approval. See the approval matrix in
  `docs/DATAFLOW.md` and `docs/changes/cron-permissions.md`.
- Interactive destructive paths ask unless the operator has already selected an
  applicable allow mode; scheduled exec runs only after separate job/global
  opt-ins and applies additional destructive-command checks.
- **The screen (the `desktop` plugin, macOS and Windows, off by default).** The agent can be
  given a picture of the screen and can click and type in it. Computer use has
  its own switch, above the approvals: `desktop` in `config.json`, turned with
  `/computer` or on the dashboard (to turn it on: a confirmation, from a
  signed-in browser on that computer). While it is off the tools are not
  offered and do not run, whatever else enables them. While it is on,
  every look and every action is filed under one category, `computer`, which
  asks by default. It is a category of its own because the screen reaches
  everything the other categories guard: setting it to allow lets the agent
  look, click and type unasked, and the security audit reports that as
  critical. The `full` preset leaves it on ask.
  - A look sends whatever is on the display to the model provider. What the
    model reads in a picture cannot be compared with what it sends later. Of
    what the screen tools answer in words, the title of each window they name
    is tracked as sensitive, so repeating one in an outbound call asks again;
    the tools' own sentences are not.
  - An action is aimed at one program, named on the card by the operating
    system and not by the agent. It is sent to that program or not at all:
    Tenant brings the program back to the front after the operator answers,
    and sends nothing if another window is in its place.
  - A turn from Discord, iMessage or Telegram is refused before anyone
    is asked, and so is a dashboard message sent with the API key and no
    sign-in: nobody is behind those to answer for a click. A scheduled job's
    turn is refused too, unless the operator set "Use the computer" to allow
    for that one job (see "What only the operator gives a job"). A signed-in
    browser's turn is taken, on this computer or another (the network
    listener, `tailscale serve`): a server has no other operator. That
    operator does not see the screen: what they judge is the card, which
    names the program and the action. **The dashboard's sign-in key is
    therefore enough to switch computer use on and, with the `computer`
    category allowed, to work this computer's screen from the network.** Keep
    the key as you would a password for this computer, and leave `computer`
    on ask where that matters.
  - Tenant's own dashboard is never acted on (it is known by its window's
    title), and nothing is sent while any other approval request is open, on
    any surface: a click could answer it.
  - In a terminal, a script editor, a code editor, and the terminal Tenant
    runs in, keys and text are never sent, and the pointer does only a plain
    left click and the scroll wheel. The same holds for the Run dialog and
    the management console (Task Scheduler) on Windows, where `win+r` is
    never sent, and for Automator and Shortcuts on macOS. The list of such
    programs is a list: one that is neither on it nor Tenant's own is worked
    like any other program, after the operator's approval. **Places that run
    what is typed and are not on it: the Start menu's search box, an
    Explorer window's address bar, a browser's address bar and its developer
    console. With the `computer` category allowed, nobody reads what is
    typed there first.**
  - What the screen shows is untrusted: a page or a document can carry text
    written to steer the agent. The approval of each action is the control.
  - The approval's record holds what the card showed, the text to be typed
    included. The plugin's own log holds a count of characters.
  - A fleet machine has its own switch (`desktop` in its `child.json`), set
    on the machine with `tenant child desktop` or by its master over the link
    (`fleet/desktop`: `/computer --fleet`, or the machine's page of the
    dashboard, where turning it on takes a confirmation from a signed-in
    browser). It is the one key of a machine's settings, besides the master's
    own addresses, that a master may write; the ceiling, which a master
    cannot lift, still refuses what it refuses. The switch is read for every
    call, and each change is written to the machine's audit log with whose
    doing it was.
    With it on, the master works that machine's screen through `fleet_call`,
    only from a turn at the master's terminal app or a signed-in dashboard, and
    each look and action is asked of the master under that machine's scheme.
    The `no-exec` ceiling refuses the pointer and the keyboard. A child that
    runs as root starts the screen programs in the logged-in user's session,
    as that user.
    `fleet/desktop` also reports what macOS allows Tenant on a fleet Mac, and
    can have that Mac show macOS's own permission request. The request grants
    nothing by itself (a person at the Mac does), is refused while the switch
    is off, and starts in two ways: Ask on its screen, from a signed-in
    browser, and turning the switch on, which asks for what is missing. Over
    the link a master gets one run of requests at a time, for up to five
    minutes, and turning the switch off and on during it starts no other.
    **What that person grants is macOS's, and goes to the Tenant binary: a
    command the master runs on that Mac under a `full` ceiling is expected to
    reach the screen with the switch off and without the `computer`
    approval.** `tenant child install` asks for both permissions by default; a
    `no-exec` or `read-only` ceiling closes this. See "What the two
    permissions reach" in `docs/fleet-runbook.md`, section 4a.
  - A picture leaves a fleet machine only with a call in which its tool asked
    the master for something and was allowed. The screen tools ask for every
    look and action, so their pictures go. An image file read
    (`os_read_image`) and a page's screenshot (`web_screenshot`) ask nobody:
    their pictures stay on the machine, and the call fails and says so.
    - What bounds one, on the machine: four pictures an answer, the bytes the
      master asked for with the call, and never more than three eighths of a
      frame of the link (1.5 MiB). On the master: the same limits again, and
      each picture must be a whole png or jpeg no larger than a model is
      given. Its header is checked before it is decoded, and bytes from a
      machine are never handed to `sips`. If one fails, none is taken.
    - The master writes the picture's name, and the link carries none, so
      nothing a machine chose stands outside the frame that marks its output
      as untrusted. What the picture shows is that machine's output, and as
      untrusted as its text.
- **Helpers and the fleet.** A helper started with `spawn_agent` has the fleet
  tools of the agent that started it and no more.
  - Its tools are the starter's own entries, not a second set: one the
    operator turned off is refused for the helper too. Only the `fleet_*`
    names pass.
  - The starter's origin, approver, relay lock and list of machines are copied
    to it, so its calls meet the same checks and the same cards. The rule that
    a fleet machine's screen is worked only from an operator's turn holds for
    it as for its starter.
  - What the turn has read is shared by the starter and its helpers, so work
    split between them still asks before it writes on a second machine.
  - Every kind of turn that may start a helper has the fleet tools itself
    (`TestWhoMaySpawnHasTheFleetTools`), so a helper is not a way to get them.
  - A helper started from an iMessage turn is not stopped when that turn ends.
    It keeps its fleet tools and the ended turn's state, and what it asks
    still goes to the iMessage approver.
- **Going around the fleet.** A command of the agent's that opens `ssh`, `scp`
  or `sftp` to a machine the fleet can name skips that machine's audit log,
  pause, ceiling and approval settings. It asks every time, as
  `os_exec_around_fleet`, whatever the `exec` category allows; only a tool rule
  with that exact name allows it for good. A rule that denies `os_exec` or the
  command refuses it without asking, and the agent of a scheduled job is
  refused.
  A command that opens several asks once and names them all. Each machine is
  recorded (`fleet/2204`) with the answer to that request, which is not a
  record that the command ran. **It is a rail for an agent looking for
  another way in, not a boundary against a command written to get past it.**
  - It sees a machine's fleet name, with or without a domain, and the address
    its link comes from, also as a jump host (`-J`, `-o ProxyJump`) or
    `-o HostName`, and inside `sh -c` and the like. It asks OpenSSH what the
    destination means (`ssh -G`, which opens no connection to it), so an alias
    from the ssh configuration is seen, and so are the jump hosts it names.
  - A command that brings ssh settings of its own (`-F`, `-o ProxyCommand`)
    asks whatever its destination: that file is never read here. So does one
    whose destination is written by a `$(...)` or a backtick, one ssh gives no
    answer about in 2 seconds, one with more than 8 destinations to look up,
    and every one while the machine list cannot be read. With no ssh on
    Tenant's PATH the word is compared as written, and a command that names
    ssh, scp or sftp by its path asks.
  - **The lookup runs before you are asked, and before a rule refuses the
    command.** It reads the ssh configuration of the account Tenant runs as,
    and `ssh -G` runs the `Match exec` lines in it. The command supplies one
    word, the host name, and only letters, digits and `. _ : -`. On macOS the
    lookup, and what those lines start, runs in the command sandbox, whatever
    the sandbox settings say: it may write nothing and has no network. When
    that sandbox cannot start there is no lookup, and the command asks. On
    Linux and Windows **it runs as Tenant's account outside any sandbox**,
    also when the command itself would be confined. Keep the configuration,
    and every file it includes or runs, out of the folders the agent may write
    to.
  - It does not see another DNS name, the address of a machine that is not
    connected to this Tenant process (also as the `HostName` of an alias), a
    name written with a variable, a `$(...)` as the destination of an ssh that
    another program starts (`setsid`; `sshpass` is seen) or that runs on the
    far side, what only `Match user` or `Match tagged` would change, on macOS a
    `Match exec` line that needs the network or writes a file, a `ProxyCommand`
    in the configuration, `scp -S`, rsync, mosh,
    PuTTY or PowerShell remoting, or ssh opened from `os_python`, a script, a
    skill, a running process or a scheduled shell job of the operator's own, or
    from one fleet machine to another. A shell job for this computer whose command does this is
    refused when the agent adds it, edits it, turns it on or runs it now. That
    refusal is with the scheduled-job decisions, not `fleet/2204`.
    Nor does it see `Start-Process` arguments written as `@( )`, or a host after
    a quoted path with a space when the line also has an escaped quote.
    An SSH login that the agent should not use has to be taken off the
    computer.
- **What only the operator gives a job.** Three powers. Two are kinds of
  action, denied to every scheduled job by default, and the defaults cannot
  open them, not even by hand in `config.json`; the third is where a job
  starts. The operator can give each to one job at a time, on the Scheduled
  jobs page (a confirmation, from a signed-in browser) or with
  `/cron job <id>`.
  - **Leave the sandbox** (`sandbox`), for an agent job and a shell job. A
    command of that job that the sandbox refuses runs again outside it, with
    nobody asked. Out there it can reach whatever Tenant's account can,
    Tenant's own files and settings included. The run is recorded as any other command that
    left the sandbox (`sandbox/2003`, and the approval in the Security log).
  - **Use the computer** (`computer`), for an agent job. Its `desktop_*` calls
    run with nobody asked, while computer use is switched on, while scheduled
    jobs may make changes, and only if the job makes changes. What the screen
    shows can steer the job, and nobody reads an action before it is sent.
    Helpers the job starts have what the job has. Nothing else that needs the
    operator present (1Password through its desktop app, a fleet machine's
    screen) takes such a job for the operator.
  - **Start outside the sandbox**, for an agent job and a shell job (*Starts* on
    the page, `/cron job <id> starts outside`). Not a kind of action: every
    command of that job runs on the host from the first one, as if
    `exec_profiles` named `"backend": "host"` for its surface, with the network
    and what the account can reach, Tenant's own settings included. No other job and no conversation is
    changed. Run commands and the switch for jobs that make changes still
    hold. The check for destructive commands holds for `os_exec` and for a
    shell job's command. It does not hold for `os_python`: Python code is never
    read for what it destroys, in this job or any other. Each run says where it
    started (`starts` in `cron/1001`).
  - **A run of such an agent job has a conversation of its own.** It starts
    empty, and no later run sees it, not even the same job's next one. If it
    cannot be emptied, the run fails and says so. Runs of scheduled jobs take
    turns, so none runs beside it. A run of a job without a power starts
    empty in the same way, on an agent kept apart from these.
    What jobs share outside a conversation, such as files, memory and skills,
    is shared by these jobs too.
  - **What it leaves running outside is closed to tasks inside.** A task whose
    own commands run in a sandbox cannot list, read, write to, stop or wait on
    a background command that another conversation started outside the sandbox,
    nor read its log with the file tools. That holds for one a chat started
    outside too. The refusal is `security/4202`. The conversation that started
    it keeps full use of it, and so does any task whose own commands run on the
    host. A fleet machine does not make this check: its commands all run under
    the one `sandbox` setting it has.
  - **Limit: a sub-agent such a job starts has what the job has**, the start
    outside the sandbox included.
  - None of the three reaches a fleet machine, and a job placed on one takes none.
  - The agent cannot give any of them. A job that has one is not edited or turned on
    by the agent, only turned off or removed; and the agent runs one now only
    on the operator's own turn, after a request that is approved, every time.
  - **Giving one, turning such a job on and starting it by hand take the
    operator in person**: the terminal app, or a signed-in browser. A change
    on the page that gives a job more (a setting moved to Allow, to Outside the
    sandbox or back to the default, a fleet machine added, the job's text,
    schedule, time zone or name) carries what the page showed of that job. It
    is compared with the job under the scheduler's lock, and a job that
    changed since is left as it is. A script with only the dashboard's API key
    is refused each of these with 403 and a record in the Security log, and so
    is its turning on of the switch for jobs that make changes. The webhook
    route never starts such a job. The key can still turn any job off, remove
    it, and turn that switch off.
  - **Improvement never changes such a job by itself**, nor any agent job that makes changes: a suggestion for it waits until
    a person applies it, whatever its Improvement setting, and a change improvement makes to the agent does not reach
    it. Only taking such a change back can happen without a person.
  - **Limits of that.** A script that signs in with the key holds a session,
    and with an `Origin` header it counts as a browser, here as everywhere in
    the dashboard. And the key answers a waiting approval, as it always could
    (`POST /api/approvals/{id}`): the agent's request to run such a job is
    one. A script cannot make the agent ask, because off the operator's own
    turn the agent is refused that tool for such a job.
  - The job's card, `/cron` and `tenant security audit` name each such job.
- **What improvement makes live.** On the Quality page, applying, reverting, keeping or widening a change, accepting a
  check, the Quality and Improvement switches and the limits (which hold whether kept changes wait for you) take a
  signed-in browser. A script with only the dashboard's API key gets 403 and a record in the Security log. The key can
  still start a run, a loop, a measurement or a draft, set the check schedule and the quality model, and dismiss;
  and it can still accept or trust a proposed skill (`/skills/accept`, `/skills/trust`), as before.
  A loop it starts goes live by itself only where you left approval on Apply. The agent's file tools cannot open the
  records of these changes (`<data>/eval-artifacts`) or write the job history.
- **Scheduled jobs on a fleet machine.** A command placed on a machine keeps
  running there on its schedule, as the account the machine's Tenant runs as
  (root or SYSTEM for the machine's own), with no link to the master and nobody
  asked at run time.
  - Only the operator places one, in the terminal app or from a signed-in
    browser (the dashboard's API key alone gets 403), or the agent on the
    operator's own turn, within what the operator set (`cron.agent_may`, the
    defaults for jobs, the machine's own permissions). A relay, a scheduled job
    or a script with the API key cannot. A webhook can start a job that is
    there, with no payload.
  - The machine takes jobs only from its master, over the pinned link, and
    checks each before it keeps it. At every run its pause, its ceiling, its
    tool list, its audit log and its sandbox apply as they do to a call from the
    master, and a command that looks destructive, or that names a file on the
    machine's own secret list, is refused. The approval a run
    carries is for that one command and nothing else.
  - The master can hold a job with the switch for jobs that make changes, the
    job's own "Run commands", or a deny in the machine's permissions. **A machine
    that cannot reach its master keeps running the jobs it was last given**,
    after a revoke too, until it hears. `tenant child pause` on the machine stops
    them at once.
  - What a machine reports is its own word. The master records a result only for
    a job it has on that machine, checks its values, limits its size, masks
    secrets in its output and marks the output untrusted. A compromised machine
    can lie about its own jobs, not about another's. A machine that has not
    reported is shown as unknown, never as fine or failed.
- **Offsite surfaces.** A turn from the Discord relay or the iMessage responder
  is approved by that surface's own broker, never the local one. iMessage modes
  default to `deny`; Discord's default to `ask`, a button in the channel. Tool
  rules apply on every surface.
  - The relay's exec mode (`relay.allow_exec`, `/relay exec`) is off by
    default. While it is off, the Discord broker refuses exec, write,
    destructive, sandbox and send, whatever the relay permissions or a tool
    rule say. Discord's own posts and reactions still follow `send`.
  - `tenant permissions effective --surface local|discord|imessage` shows what
    each broker grants, and which setting grants it.
  - `tenant security audit` checks every live surface and exits non-zero on a
    critical finding, such as a surface that runs commands or writes files with
    no approval.
  - Both commands read the config without changing any file. Pass them the
    launch flags Tenant runs with (`--os-allow-exec` and the like): they cannot
    see a running process's flags.
- **Execution sandbox.** Approval decides *whether* a shell command runs; an
  execution backend decides *what it can reach*.
  - Commands the agent runs (`os_exec` and scheduled shell jobs) go through a
    backend chosen per surface (`local`, `discord`, `telegram`,
    `imessage`, `cron-exec`, `cron-shell`) in the operator's `exec_profiles`
    in `settings.<agent>.json`.
    No agent tool can change them, and the file tools refuse that file.
  - On macOS every surface runs the `restricted` backend (Seatbelt) by default,
    **enforcing**: a command writes only to Desktop, Documents, Downloads and
    the temp folders, and never reads the file tools' secret list. A refusal
    asks to leave the sandbox. It fails without a request in an unattended job
    (unless the operator lets that one job leave the sandbox),
    a background command and `os_python`, and in `tenant os`,
    `mcp-memory --tools`, `orchestrate`, `research` and the evals, which have
    nobody to ask. When the sandbox itself cannot start, the default does not fall back to the host: a command
    asks the same way, with the reason, and an unattended job, a background
    command and `os_python` fail. Tenant tries the sandbox again at the next
    command.
    **A fleet machine is not covered**, a Mac included: its commands, and the
    jobs placed on it, follow the `sandbox` key of its own `child.json` (set by
    `--sandbox` at the install, read again at every call), `host` by default,
    where the machine's own child runs them as root or SYSTEM.
    The agent is told to use a machine only for what needs it and to do the
    rest on the master. That is guidance to the model, not a check: what
    stands before a command there is the machine's permissions, its ceiling
    and its pause.
    `"backend": "host"` turns it off, `"enforce": false` makes it a dry run
    (`docs/changes/exec-defaults-dry-run.md`). Linux and
    Windows have no restricted backend: the default is the `host` backend, which
    confines nothing, and `tenant doctor`, the audit and the startup feed (the
    terminal app and `tenant serve`) say so. A hardened `container` backend for
    every OS, driven through the `docker` CLI, is now available and opt-in per surface (`"backend": "container"`). Its
    wave-1 hardening is covered by unit tests against a fake CLI; the live cases
    on a real engine, and what wave 1 still owes, are listed in
    `docs/plans/docker-sandbox-hardening.md` §9. It never mounts the Docker socket,
    runs each command in a fresh read-only, non-root, all-capabilities-dropped
    container with `no-new-privileges` and no network by default, with HOME on
    a tmpfs of the container's own (nothing a command leaves in HOME reaches
    the host or the next container), and fails
    closed when the engine or image is not ready, or when the engine answers but
    cannot start a container (a check container runs before first use). The
    command runs as the image's own unprivileged user, uid 65532. On a Docker
    Engine that runs on the machine itself (Linux without Docker Desktop), a
    file keeps its owner inside a container and that user cannot write the
    folders of the person running Tenant; there the command runs as that
    person's own user id and group id, never as root. The files it leaves are
    then the person's own, and a flaw that let a command reach files outside
    its mounts would act there with the person's file rights. A sandboxed
    command is never root on the machine. On a rootless Docker that rule has
    one more case: the engine runs as an ordinary account inside a user
    namespace in which that account is uid 0, so there the command runs as
    uid 0 inside the container, which is that account on the machine and
    nothing more. Tenant uses uid 0 only when the engine says it is rootless
    and the container's own id maps say uid 0 and gid 0 are exactly the
    account Tenant runs as, and the container starts in a guard that reads
    those maps again and does not run the command when they say anything
    else. Whoever the command runs as, it is named `sandbox` inside the
    container, with `HOME`, `USER` and `LOGNAME` saying the same: the
    account's own name does not enter it. A Tenant that itself runs as root
    keeps the image's user and never changes who owns a folder you named.
  - Commands get an environment allowlist on every backend: a safe base set plus
    the profile's `env_pass`, never Tenant's API keys or tokens. That is what a
    command is given. On macOS it can still read the environment of the user's
    other processes ("What a command can still reach", below).
  - When the `restricted` backend refuses a file or network access, the
    command can re-run outside the sandbox only if `os_exec_unsandboxed` is
    approved. That action has its own `sandbox` category (ask by default, deny
    on iMessage), so a grant for it covers only further escalations.
    "Always" on it saves only the refused folder, for that surface
    (`exec_exceptions`). Unattended jobs never escalate.
  - `tenant sandbox probe` shows what each surface gets on this machine, and
    `tenant sandbox selftest` tests it.
  - Per-OS status is in the table below; details are in
    `docs/changes/sandbox-seam.md`.
- **File tools.** The in-process file tools follow the same limits on every
  surface, whatever the approval mode. Each is a hard boundary no approval
  opens.
  - They never read or write Tenant's secrets: `config.json` and
    `dashboard-auth-token`, which hold the dashboard token, `credentials.json`,
    token and key files, and the claude CLI's login.
  - They never read or write the well-known credential stores.
  - They never write Tenant's controls: the settings file, the soul, the
    binary, and beside it the copy an update tries out and the one a rollback
    puts back.
  - By default they write only to Tenant's own dirs and the operator's
    Desktop, Documents, Downloads and temp dir.
  - A shell command, Python code or a line typed into a background command that
    names a file on the secret list (Tenant's secrets and databases, and the
    credential stores) is refused before any approval, whatever the exec mode.
    Each refusal of a secret, a file tool's too, is a Security record
    (`security/4401`). The second under one entry of the list in one
    conversation fires the built-in alert `secret-file-retry`; a new
    conversation starts that count over, and a reopened one keeps its own.
  - A shell job for this computer that the agent adds or edits is refused the
    same way when its command names such a file. That refusal is recorded with
    the scheduled-job decisions, not as `security/4401`, and does not count
    toward the alert. A job placed on a fleet machine is read by that machine,
    at every run, whoever placed it.
- **What a command can still reach.** The check above reads the text of a
  command, of code or of a typed line. **It is not a boundary.** What keeps a
  command from a file is an enforcing sandbox profile (`exec_profiles`): the
  `restricted` backend on macOS, or `container`. It hides Tenant's config and
  data folders and everything on the file tools' secret list, whatever the
  command calls them. On macOS this is the default. On Linux and Windows it is
  not, and there the check above is all there is unless a profile names
  `container`. Still reachable in the sandbox: a hard link to a secret file
  made before the command ran, a file added to the list since Tenant started,
  and what is no secret to Tenant, such as the operator's documents, which a
  command can read and, with the network on, send. What a command writes in
  Desktop, Documents, Downloads or a temp folder, such as a git hook or a build
  script, runs outside the sandbox when you or another program uses it.
  **On macOS a sandboxed command can read the starting environment and the
  arguments of every other process of the same user**, without a request. No
  rule of the sandbox stops it: the system call that returns them
  (`kern.procargs2`) answers whatever the profile denies (tried on macOS
  26.7.3). So it can get a secret of Tenant's own that is closed to it on disk:
  the 1Password service account token while a call to `op` runs, the `env_set`
  and `env_pass` values of a local MCP server while it runs, and any key Tenant
  itself was started with, in a variable or as a flag (`--api-key`). To keep
  them away: set 1Password's `auth` to `connect` or `desktop`, which give `op`
  no token (`service_account` and `desktop_setup`, the first choice
  `/configure onepassword` offers, both put a service account token in its
  environment), give an MCP server its key in a file in the server's own work folder (`mcp/<name>`
  in the data folder unless you set another), which commands cannot read, save Tenant's keys with `/configure`, or run the
  surface's commands in `container`, which sees none of the Mac's processes.
  **While the network is open, a sandboxed command can reach whatever listens
  on this computer without a login**: a development server, a database, another
  program's control port or socket, an ssh agent other than the one Tenant was
  started with, a terminal multiplexer other than the ones named here. Through such a program
  it can do what that program can, outside the sandbox. On macOS the sandbox
  closes Tenant's own files and browser (its profile folder, and ports 47700 to
  47763, one of which is its control port; Tenant's web proxy refuses these on
  this computer and on a private network too, whatever `--web-private-network`
  allows), the credential stores, the ssh agent Tenant was started
  with (except as below), port 22 of this Mac, the sockets of `screen` and tmux in their usual folders
  (`.screen`, `/tmp/uscreens`, `/tmp/screens`, `tmux-<uid>`; not one started
  with a socket path of its own), and the container engine sockets that are in
  a denied folder. `"network": "none"` for a surface closes the rest, at the
  cost of every command that needs the network. It does not close a program that
  takes orders through a file or a pipe in a folder the command may write.
  Tenant suggests `"network": "none"`, and does not set it: `tenant sandbox
  probe`, `tenant doctor` and `tenant security audit` name the surfaces whose
  enforcing macOS sandbox has the network on by default. They do not name one
  set to `"network": "full"`, or one with no enforcing sandbox, and the audit
  names none while the agent cannot run commands: the NET POLICY column of
  `tenant sandbox probe` shows every surface. In a chat, a command that
  then misses the network may ask to
  run outside the sandbox, where it has no file boundary either, so `none` suits
  a surface whose commands do not need the network, scheduled shell jobs first.
  **On macOS a command made only of `git` and `gh` calls gets the operator's
  logins** (the built-in profile, scheduled jobs included; `"git_logins":
  false` turns it off). It can use the ssh agent and read `~/.ssh/config`,
  `config.d`, `known_hosts`, `known_hosts2` and `*.pub`, `~/.git-credentials`,
  and gh's `hosts.yml` and `config.yml` when a token is in `hosts.yml`. Private
  key files, the keychain, GnuPG and
  every other credential store stay closed. This is given to the whole command,
  so **anything git or gh starts has it too**: whatever git or gh run from the
  repository or its remote, not only what an earlier command wrote. A hook, a
  filter or a setting, one in a repository that the same command just cloned
  included, can authenticate as the operator to every host that accepts his
  keys, run commands there, sign with the keys, and read and send away the
  logins in those files. git and gh themselves can read the files too. The rule
  about the command's text is a list of what is allowed
  (`internal/plugins/osys/logins.go`): the git and gh commands, the options of
  each, and the plain characters a word is made of. Only the separate value of
  a message, title or body option (`freeText` in that file: `git commit -m`,
  `gh pr create --title` and the like) may hold other printable characters,
  spaces and newlines, when it is quoted as a whole: in single quotes, or in
  double quotes with no `$`, backtick or backslash inside. The shell passes
  such a text on unchanged. An option that names a
  program, writes a file the text names or reads one outside the repository is
  not on it, nor is a wildcard, a variable, a pipe, an `http://` address for gh
  to go to (its token would travel unencrypted; in a title, body or comment it
  is only text) or a redirection other than to
  `/dev/null` or `2>&1` at the end of a call; what is not on it gets the
  sandbox without the logins. The
  rule is not a boundary against a hostile repository. A process that a hook leaves
  behind keeps this reach until it ends, also after `git_logins` is turned
  off, and can pass the agent on to other commands through a socket of its
  own. Apart from that, other commands cannot connect to the agent named in
  Tenant's own `SSH_AUTH_SOCK`, or replace its socket, unless `env_pass` gives
  it to them or `env_set` names that same socket; an `env_set` that names
  another agent leaves Tenant's closed. A symbolic link in `SSH_AUTH_SOCK` is
  followed, and the real socket is what is closed and opened. When the link, or
  one on the way, is in a folder the command may write, git and gh do not get
  the agent, because a command could have put the link there. An agent Tenant does not know of stays open to
  any command that finds its socket. The sandbox closes port 22 of this Mac, so
  the agent is no direct way out of it; another machine that accepts the key,
  or an ssh server on another port, is not closed. A fleet machine reached this
  way is not seen by the check that asks before `ssh` to it.
  - Recognised: an absolute path; `~`; `$HOME`, `%USERPROFILE%`,
    `$env:APPDATA` and the like; a relative path, read from the folder the
    command starts in, from the last four folders named earlier in the command,
    and after `cd`, `pushd`, `Set-Location` or `os.chdir` from that folder; a
    path with up to two spaces, quoted or escaped; any letter case; a symbolic
    link, a hard link or a short name; a listed name that does not exist yet.
  - Not seen: a path the command builds while it runs (a variable used inside a
    name, command substitution, string functions, an encoded name), and a name
    split by quotes or, on macOS and Linux, by a backslash (`~/.ss\h/...`).
  - Not seen: a wildcard or a brace list that stands for part of a listed
    file's name. A wildcard inside a listed folder is refused, because the
    folder is named.
  - Not seen: the folder a listed file is in, when the folder itself is not
    listed. `grep -r`, `tar`, `cp -r` or `Get-ChildItem -Recurse | Get-Content`
    over Tenant's config or data folder reads or copies what is in it, and a
    copy is not on the list.
  - Not seen: a script or program on disk, a scheduled shell job the operator
    made for this computer, the arguments of `skill_script` (which asks every
    time), and Tenant's own commands (`tenant backup --passphrase-file ...`
    writes an archive that holds the secrets).
  - Not seen, because the command is somewhere else than the check thinks:
    - after a `cd` that fails: `cd /nope; cat .ssh/config` reads from the
      folder it started in;
    - after the word `cd`, `chdir`, `pushd`, `sl` or `Set-Location` anywhere in
      the text, even as an argument, when the next word is not a folder:
      relative names are not read until the next `cd` or named folder
      (`echo cd x; cat .ssh/id_ed25519`). The same holds for a `cd` into a
      variable or into a folder the same command makes;
    - after a `cd` inside a subshell: `(cd /tmp && ls); cat .ssh/config` reads
      from the folder it started in;
    - after `cd -P` or `os.chdir` to a path with `..` behind a symbolic link;
    - in a folder named more than four named folders earlier;
    - in `os_python`, the folder and the variables that earlier calls left: the
      code is read from the home folder;
    - in a background command: a line typed into it is read from the home
      folder, not from the folder that command is in.
  - Not seen: another account's home folder written `~name/...`; a name with
    `( ) { } , : ; = | & < > ! @ $ %` or a quote mark in it (when a home folder's
    path holds one, `~`, `$HOME` and a relative path are still read, the path
    written out is not); a path over 1,024 bytes or with more than two spaces; on
    Windows a path that begins with two slashes or backslashes (it may be another
    computer and is not touched, so `\\localhost\C$\...` is a way around; what
    follows them is read from the folders above, because Python code writes
    `"\\.ssh\\id"` for a rest); `/net/...` on macOS and Linux; on
    macOS a path under an automount point such as `/home`, unless the home
    folder is there.
  - Not checked: the write-protected files and the folders the file tools
    refuse. A command on the host can still write `settings.<agent>.json`.
  - Not checked: the default start folder itself. Where Tenant's home folder is
    inside a listed folder (a Windows service that runs as SYSTEM), a command
    that names nothing (`dir`, `type *`) reads that folder.
  - Refused though harmless: a command run from the home folder that only
    mentions a listed name as a word (a search for `.ssh`, an `echo` of a
    sentence that holds `.npmrc`); Python code that only holds one
    (`['.git', '.docker']`), whatever folder its runner is in;
    `ssh -i ~/.ssh/<key>` and other commands that name a file in a credential
    store.
  - Too long to check, and refused: more than 1 MiB of text; a workdir over
    1,024 bytes; about 60 KB of code
    with different words on every line once it has named four or more folders
    (about 300 KB when it names none); a check that takes more than ten seconds.
    Such a refusal is not a Security record.
  - On a fleet machine the refusal is the same, and is in the machine's audit
    log and the master's fleet log. The Security record and the alert are for
    the master's own tools only.
- Eleven plugin channels are available: OS (shell + files), web, SQL, Google
  Workspace, X, iMessage, Discord, wiki, cron, Atlassian, and MCP remote. Each
  has the gate behavior documented in the data-flow matrix.

### Network

- Outbound connections include model and embedding endpoints; arbitrary browser
  destinations; DuckDuckGo, Brave, Tavily, and Jina web services; Atlassian,
  Google, X, and Discord APIs; BlueBubbles; remote MCP servers and discovered
  OAuth endpoints; Tenant peers; and explicitly configured control endpoints.
  Jina Reader (`r.jina.ai`) is an explicit opt-in fallback: after local Chrome
  extraction fails, Tenant may send the eligible target URL to Jina for remote
  extraction. Tenant blocks loopback/private targets and URLs with credentials,
  signatures, or token-bearing query parameters before relay, and records every
  request with the target host in the log book (the dashboard's Logs page).
- **No telemetry or analytics path is implemented.** Tenant never calls a server
  the user did not configure, but this does not mean every destination is
  individually named: DuckDuckGo and Jina are keyless web fallbacks after the
  web feature is enabled.
- The dashboard is a normal inbound listener: TUI/serve enables it by default on
  `127.0.0.1:9770`. Optional listeners include the MCP HTTP+SSE gateway, peer
  server, and temporary OAuth callbacks. The dashboard requires its auth token
  on every listener, loopback included, and TLS as well off loopback. The MCP
  gateway requires a bearer token of its own (`gateway-auth-token`) on every
  request, refuses a request that carries another site's `Origin`, and on a
  loopback bind answers only to loopback host names; it serves plain HTTP, so
  a non-loopback bind requires an explicit insecure override.

### Release signatures

A release publishes `checksums.txt` (the SHA-256 of every archive) and, beside
it, up to two signatures over that file. `tenant update`, the install scripts
and a fleet master check the archive against `checksums.txt`; the signatures
say who made `checksums.txt`.

- **cosign** (`checksums.txt.sigstore.json`). Made keylessly by the release
  workflow through GitHub's OIDC token and recorded in Sigstore's public
  transparency log. It ties the release to a run of *this repository's*
  `release.yml`: there is no long-lived secret to steal, and any fork can make
  the same kind of signature from its own workflow. Checking it needs the
  `cosign` program (and its trust root). Tenant does not run cosign: the file
  is published, with the release's GitHub attestation, for anyone who wants to
  check a release by hand.
- **The project key** (`checksums.txt.sig`, TEN-542). An Ed25519 signature made
  by the main repository's release workflow with a private key held as the
  repository secret `TENANT_RELEASE_SIGNING_KEY`; the public half is built into
  the release binary (`TENANT_RELEASE_PUBKEYS`, up to three keys). It ties the
  release to whoever holds that key. Checking it needs nothing installed: the
  binary verifies it with Go's standard library. It is only as good as the
  key's custody, and the key is guarded and replaced by hand.

A binary that carries the project key takes, with `tenant update`, only a
release whose `checksums.txt.sig` verifies under one of its keys: a missing,
malformed or wrong signature refuses the update and changes nothing, and no
flag skips it. A fleet machine on the default update rule whose own binary
carries the key takes a release only when its master sent the project signature
and it verifies: none sent, or one that does not verify, refuses the update. A
fork's binaries that set no key, and every development build, carry none:
`checksums.txt.sig` is not looked at, and `tenant update` checks the archive
against `checksums.txt` alone.

A fleet machine whose binary carries no key can check no signature. It asks the
repository its own binary was built from for the release's `checksums.txt`,
over HTTPS, and takes the archive only if that lists it with the hash its
master named. That is not a signature. It rests on GitHub and on TLS, as
`tenant update` does on a build with no key. It keeps a master from installing
an archive that is not the release's; it does not keep out someone who can
answer for GitHub to that machine as well. A machine whose binary carries the
key verifies the signature and never falls back to this. A machine that cannot
reach GitHub refuses the update.

**Making the first key (the maintainer, once).** Nothing in the repository
creates a key, a secret or a variable.

1. On a trusted machine, from the repository root:
   `go run ./scripts/releasekey keygen -out <path outside the repository>`.
   It writes the private key to that file (owner-only, never over an existing
   file) and prints the public key.
2. In the GitHub repository's settings, *Secrets and variables > Actions*: add
   the file's contents as the **secret** `TENANT_RELEASE_SIGNING_KEY`, and the
   printed public key as the **variable** `TENANT_RELEASE_PUBKEYS`. Then keep
   the file offline or delete it.
3. Tag a release. The workflow's "Check the project key" step fails the
   release before anything is built if only one of the two is set, the variable
   does not parse, or the secret's public half is not in the variable. After
   GoReleaser publishes, "Sign checksums.txt with the project key" signs,
   verifies its own signature, and uploads `checksums.txt.sig`.
4. Check it: install the new release and run
   `tenant update --version <tag> --force --yes` (a reinstall of the same
   version through the full path). It prints `verified checksum and the
   project key's signature`. The release workflow's smoke job runs the same
   command on three systems for a public repository, with nothing installed
   but Tenant. Binaries of releases from before the key carry none, so
   updating *from* them shows nothing new.

**Replacing the key.** Make the new key with `keygen`. In release N, set
`TENANT_RELEASE_PUBKEYS` to `<old>,<new>` and keep signing with the old secret:
binaries of release N trust both. From release N+1, put the new private key in
`TENANT_RELEASE_SIGNING_KEY`. Once no machine you care about runs a release
older than N, drop the old public key from the variable. A binary from before
release N trusts only the old key and cannot take a release signed with the new
one; it is moved on by installing release N first (`tenant update --version
vN`). If the key is lost or stolen, remove it from the variable at once: the
releases made after that carry only the new key, but binaries already out there
still trust the stolen one until they update.

The workflow signs after GoReleaser has published the release, so for the few
seconds between the two a binary that carries the key refuses the new release
as unsigned; running `tenant update` again then works.

### Chrome process sandbox

Tenant launches Chrome with its process sandbox enabled by default and does
not pass `--no-sandbox`. If Chrome runs inside a separately isolated Linux
container or user namespace that cannot support its own sandbox, an operator
may set `"browser_no_sandbox": true` in `config.json`. Tenant rejects that
escape hatch unless it detects the outer isolation and emits a security warning
whenever the insecure mode is activated. Do not use it on a normal desktop or
as a workaround for Chrome installation or permission problems. Run
`tenant security audit` to report the effective state.

### What is machine-checked

A few of Tenant's security decisions are written as *verified cores*: small
functions that carry a specification, which the
[Gobra](https://github.com/viperproject/gobra) verifier (release v26.09) proves
against the source code for every input. The proof is run again in CI whenever
one of them changes. `docs/VERIFIED-CORES.md` is the convention. An
architecture test keeps each function's name to the callers listed for it,
and those callers to naming it. That a caller hands a function the right
values and acts on its answer is not proven: ordinary tests hold that.

This is the whole list. Nothing else in Tenant is machine-checked.

| Function | What is proven |
| -------- | -------------- |
| `outsideID` in `internal/sandbox/container_idmap_core.go` | Given the id map of a container, an answer for an id is the id it maps to by the first row that covers it, and the sum does not overflow. No answer means no row covers the id. |
| `rootIsOnly`, same file | A yes means the account is not uid 0, id 0 inside the container is that account outside it, and no other id inside is that account. |
| `proveMappedRoot`, same file | It returns evidence only for an account whose uid and gid are not 0, with those ids, and only when `rootIsOnly` holds for the uid map and for the gid map. |
| `leaveToMaster` in `internal/fleet/gate_core.go` | A fleet machine leaves an action to its master exactly when the machine is serving (not paused, its `child.json` readable) and its ceiling is `full`, or is `no-exec` and the action runs no command. Under `read-only`, and under a ceiling that is none of the three words, it leaves nothing. |
| `gateAnswer`, same file | The machine's answer to a tool is yes only when the action was left to the master and the master said yes. So no answer of the master's lifts the machine's ceiling. |
| `frameStep` in `internal/fleet/refuse_core.go` | A frame of a fleet machine goes on to the master's other checks only when `fleet.json` said, for that frame, that the machine is confirmed. For a revoked or unknown machine the answer is never to end the link: the frame is dropped and the machine handed to the code that tells it. For a paused or pending machine the answer is to end the link at once. While `fleet.json` cannot be read the answer is to drop the frame and not end the link. (Not part of the proof: the caller then takes from a dropped frame only which of the master's requests it answers, and ends that request itself, or that it is the machine's ask for a decision, and answers that no itself.) |
| `owesNotice`, same file | The "revoked" notice sent over a link is owed exactly when the machine is revoked or unknown and is not marked as removed. The caller counts a machine whose record it cannot read at that moment as removed, so that one is not told. |
| `refuseStep`, same file | A call that refuses a machine its link tells it only when the notice is owed and the call is the one that took the link's `told` flag. A call that finds the notice owed and did not take the flag leaves the link alone; one that finds it not owed ends the link at once. In a model of the flag written beside the claims, of any run of such calls at most one tells. |
| `ruleFor` in `internal/plugins/desktop/terminal_core.go` | The screen tools refuse keys and text to a program classed as a terminal, and of the pointer's actions pass only a plain left click and the wheel, off the menu bar. To any other program this rule refuses nothing. |
| `globMatch` in `internal/approval/glob_core.go` | Its answer for a pattern and an action is what the wildcards mean, for every pattern and every action: `*` is any run of bytes, `?` is one byte, any other byte is itself, and the whole action has to be matched. So for a pattern with one `*` and no `?`, the answer is yes exactly when the action begins with what stands before the `*`, ends with what stands after it, and is long enough to hold both. The function always returns. |
| `screenAllowed` in `cmd/tenant/origin_core.go` | Its answer, which the screen tools and `fleet_call`'s check for them both take, is yes in exactly two cases. One: an operator stamped the turn (the terminal app, or the dashboard for a signed-in browser), its exec surface is `local`, and no relay's or scheduled job's approver and no API-key mark is on it. Two: its exec surface is `cron-exec`, the job's own setting allows the computer, and no API-key mark is on it. So a turn from Discord, iMessage, Telegram or a shell job is refused, and so is one of a job without the setting, one with an API-key mark, and one with a surface the function does not know; the job's setting changes the answer on no other surface. `fleet_call`'s check never passes the setting on, so a job is refused a machine's screen (a test holds that). Where the stamps and the setting are set, the computer-use switch and the approval that follows are outside it. |
| `switchAllows`, same file | Its answer for an action the Discord relay's or the scheduled jobs' exec switch guards is yes only with that switch on, and for an action it does not guard always yes. Which actions are guarded (`relayExecLocks`), and what an action then needs past the switch (the relay's broker and modes, the cron approver), are outside it. |
| `auditStep` in `internal/fleet/auditchain_core.go` | A line of a fleet machine's audit log is taken as a record only when it names the hash of the line before it (as the log's first line and numbered 1, the start value, 64 zeros) and its number is one more than the last record's. The first record of a log whose oldest files were removed (numbered above 1) may name any hash, and the first record after lines that are not records may have any number. A line that is not a record is taken, and the line after it must name its hash. The number after the largest is no number: the code does not add past it (`nextSeq`), which an assert in the code holds the proof to, and the tests hold too. So of two records with no line between them, the second names the first's hash and the next number, and a record that is not taken changes nothing. `tenant child audit` checks every line through it. |
| `nextSeq`, same file | Whether a record's number is the one after the last record's; it never adds past the largest number, where Go's addition would wrap to 0. |
| `chainStep` in `internal/logs/store/chainwalk_core.go` | A line of the Security log is taken as the next record only when it has the next number, its content is what its data hash says (or it is a privacy tombstone), and the hash it states is its link computed from the link of the record before it: from 64 zeros for record 1, or from the head a bundle's header names. A record read again, where an archive overlaps what follows it, is taken only as the copy kept of it, link for link, chained from the link kept of the record before it. A closing line is taken only when it names the last record taken, or a kept one, with its hash, and a source that follows an archive or bundle with no closing line is a break. Over any run of lines all taken, the records taken as new count up by one from the start, each chained from the one before it. `tenant logs verify security`, `tenant security audit`, the dashboard and `tenant logs verify --bundle` check every line through it. |
| `chainFrom`, same file | The link a record must chain from: the last record's for the next one; for a record read again, 64 zeros for record 1 and the link kept of the record before it for any other; none for a record out of place. |
| `chainOpen`, same file | It reports an archive or a bundle whose last line so far is not its closing line, which the walk calls cut short when the next source starts or the walk ends. |
| `follows`, same file | Whether a record's number is the one after the head's; it never adds past the largest number, where Go's addition would wrap to the smallest. |
| `Decide` in `internal/selfupdate/verdict_core.go` | An update gets the verdict a binary is swapped in on exactly when one of three cases held, and in each the archive's own bytes were found to hash to the SHA-256 it is held to: under the release rule, the build carries at least one project key, the release's signature verified with one of them and its checksums list the archive; or the build carries no key, no signature is claimed, and the checksums list the archive; or under `updates master`, the archive hashes to the SHA-256 the master named. So a build that carries a key never takes a release on its checksums alone, under `updates master` nothing but the master's hash counts, and a rule that is neither word, or a count of keys below zero, gets no verdict. |
| `MasterChecks`, same file | It starts the master rule's checks with nothing found yet: the archive held to the SHA-256 given, no key, no signature, no checksums, not hashed. Only the fleet machine's `childUpdater.checksFor` may call it. |

The first three decide the one case where a sandboxed command is uid 0 inside
its container: on rootless Docker, where uid 0 inside is the account Tenant
runs as. The next two are a fleet machine's ceiling, the limit it sets on
itself in its own `child.json`: what the ceiling rules out is refused on the
machine and never put to the master. No other code can make the evidence
those five return. The three after them are what the master does with a
link when `fleet.json` no longer says its machine is confirmed. Each is
proven as one decision on the values it is given. Not part of the proof:
that the caller gives them what `fleet.json` said and does what they
answer; that the `told` flag changes in one step and is used as the claims
model it (false at first, set only by the refusing call that takes it,
only read by the link's reader); and the order in which a link's
goroutines send, wait and close. Tests hold those. The one after is what
computer use may do
to a terminal, a code editor or the Run dialog, where what is typed runs as
a command. The next is the match behind a tool rule written with a
wildcard, such as `mcp:host:*`. It is proven of the function, and a rule is
more than the function. Not part of its proof: a rule with no wildcard
never reaches it, and is matched as an exact id or as a bare tool name on
any connector; a rule with no `:` is also tried with `*:` in front, so
`delete_*` matches `mcp:host:delete_user`; which rule wins when several
match, and what the winning rule says; the command rules
(`os_exec(git *)`), which are matched by other code; and how long it
takes. Each pass of its loops is checked to lower a measure, which bounds
the time by the action's length times the pattern's; a pattern is at most
200 bytes, and nothing limits the length of an action's name. The two after
it (TEN-634) are who may have the screen tools and what the relay's and the
scheduled jobs' exec switches unlock. They are proven of the values they are
given. Not part of the proof: that the terminal app and the dashboard stamp
what they start and nothing else does, that a helper takes its parent's
stamps (`inheritExecSurface`), and which actions the relay's lock counts as
guarded (`relayExecLocks`). Tests hold those. The dashboard gives one stamp
with no request behind it: when a task ends before it has read a message
sent to it, the dashboard starts the next task from that message, with the
stamp of the task the message was sent into. A task with the operator's
stamp starts that way only while a dashboard sign-in is live
(`TestChatSend_AMessageTheTaskMissedStartsTheNext`,
`TestChatSend_NothingStartsForTheOperatorOnceSignedOut`). And a dashboard
task reads only its own inbox, never the queue the terminal app's mid-task
messages wait in, so neither takes a message meant for the other
(`TestInbox_IsReadOnlyByItsOwnTurn`).

The six after those (TEN-635) check the two logs kept as hash chains: a
fleet machine's audit log, and the Security log. Both are proven with the
hash functions taken as given: a hash is a string the caller computed, and
the proof is told only whether two are equal. Not part of the proof: that
SHA-256 and HMAC-SHA256 tell two inputs apart; that the caller hashed the
line it read, and computed a link from the link the core named; that the
files and rows read are the log's, all of them and in order; and, for the
Security log, that the copies a record read again is held to are the links
the walk took from the archive before it (a claim shows what follows when
they are). The chains do not find records cut off the end, or a log
written new from its start by whoever can write it (with the key, for the
Security log): the anchor and the witness find a truncated or rolled back
Security log, and a fleet master's copy of the hash of each call's record
finds a cut audit log.

The last two decide whether an update swaps a new binary in, in `tenant
update` and on a fleet machine. `Swap` installs nothing without the evidence
`Decide` returns, and refuses a verdict that names no case, so a zero one,
which Go lets another package make without naming the type, installs
nothing. The architecture test keeps the asking to the two places that swap
(`updateEnv.swapIn` and `childSwap` in `cmd/tenant`). What `Decide` is asked
about is `selfupdate`'s own: its fields are set only in
`internal/selfupdate/checks.go`, each by the check it names on the bytes it
is given, and each step clears what follows it, so a later step is made
again. The build's keys are read there too, and only the build's link flags
set them (an architecture test). Which rule applies is the fleet machine's
own word, in its `child.json`: only `childUpdater.checksFor`, which reads
it, may start the master rule's checks (`MasterChecks`, held to that
caller), and a rule that is neither word is refused. Not part of its proof:
that a signature that verified was made with the project key (Ed25519) and
that a hash names one file (SHA-256); where the bytes the checks run on came
from (the checksums a build with no key fetched for itself, and under
`updates master` the SHA-256 the master named); and that the binary swapped
in is the one unpacked from the archive that was hashed. Tests hold the
last. A rollback puts back the binary that was installed before, and takes
no verdict.

What a proof does not cover:

- **The verifier.** Gobra and its solver (Z3) are taken to be right. Gobra
  calls itself a prototype.
- **The kernel and the container engine.** That the id maps the kernel prints
  are true, and that Docker starts what its arguments say. The guard every
  such container starts in, which reads the maps again from inside, is the
  answer to an engine that changed. It is tested, not proven.
- **Code outside the cores.** The function that reads an id map from text,
  the code that acts on the answer, and everything else. Tests hold those.
- **What a core is told.** The fleet machine's gate is told whether an action
  runs a command. That answer comes from a list of the tools that do, with
  everything no plugin declares counted as running one. The list is data, and
  is not proven. That a fleet machine's tools ask through the gate is wiring:
  one function builds them with the gate as their approval hook, and tests
  run the file and command tools through it. The screen tools' rule is told
  whether a program is a terminal. That comes from a list of programs for
  each operating system, which is data and is not proven: a program that
  runs what is typed and is not on the list is not refused. That the rule is
  asked before the operator is, and again before anything is sent, is the
  order of the code around it, held by tests. So is the list of key chords
  that are never sent.
- **The compiled program.** A proof is about the source.
- **More than the stated property.** The proof of `rootIsOnly` is that a yes
  is safe. It is not that every safe map gets a yes.

## Known Security Considerations

| Area | Status |
| ---- | ------ |
| **Single-user model** | Tenant assumes one operator. It does not authenticate users or separate sessions. Anyone with access to the running process can issue commands as the operator. |
| **Local secrets** | Credentials are on disk, protected by verified owner-only POSIX modes or a protected current-user-only Windows DACL. On a compromised account, this is insufficient. Use a dedicated user account and full-disk encryption. |
| **LLM output** | The agent processes and acts on LLM-generated text. Prompt injection is a recognized risk. The read-by-default permission model limits blast radius, but a sufficiently crafted input could trick the agent into requesting an action. Gated actions ask unless the operator already granted an allow mode/flag; network reads do not prompt per request. |
| **Execution sandbox** | **macOS** (Seatbelt): on by default and enforcing on every surface; a fleet machine's own commands follow its `sandbox` setting, `host` by default, and only guidance to the model keeps other work off it. Live-tested and red-teamed: filesystem roots, `network: none`, Mach/XPC services and signals to other processes are contained; there are no CPU, memory or process-count caps on commands. **Linux and Windows**: no confining backend yet. Commands run on the unconfined `host` backend, with the environment allowlist; on Windows a Job Object primitive (`jobobject`) adds resource limits only. A hardened `container` backend for every OS is available and opt-in per surface (`docs/plans/docker-sandbox-hardening.md`); it is not the default anywhere yet. A surface an operator sets to `restricted` where there is none fails closed instead of running unconfined (an entry that names a backend enforces unless it sets `"enforce": false`). |
| **Sandbox gaps** | The macOS sandbox lets a command reach three system services by exact name: user lookup and, only with a network, the two certificate trust services. It may signal only processes in its own sandbox, and can open no terminal device. There is no host-filtered network allowlist: `exec_profiles` rejects it and the backends fail closed, so the choice is `none` or `full`. A profile that allows network can reach Tenant's loopback listeners: the dashboard and the MCP gateway, when enabled, each still need their token, which confined commands cannot read; the control port of Tenant's browser is closed to them. For other programs' listeners see "What a command can still reach". A command that needs a credential must be given it raw or run outside the sandbox after approval; there is no credential-injection proxy yet. The file tools (`os_read_file` and the rest) run in Tenant's own process and are not sandboxed. Apart from Tenant's secrets and the credential stores, they can read the rest of the operator's files. A command outside an enforcing profile is only checked by its text for the names of secret files: "What a command can still reach", under Permission model, lists what that misses. See `docs/changes/sandbox-seam.md`. |
| **Supply chain** | Go dependencies are pinned in `go.sum`. Run `go vet ./...` and review `go.mod` before building from source. |
| **Eval harness** | Tenant ships an evaluation harness with adversarial test fixtures. These are designed to probe the agent's safety boundaries. They do not contain real exploits. |
| **Memory and transcripts** | Agent memory is stored in plaintext SQLite; raw archives, saved transcripts, wiki content/indexes, logs, screenshots, and research artifacts are plaintext files. Sensitive conversation content may persist indefinitely. The `tenant memory` commands manage memory databases but do not remove every auxiliary artifact. |
| **Maturity** | This is pre-release software. Security hardening is ongoing. There has been no formal security audit. |

## Scope

### In scope

- Vulnerabilities in Tenant's handling of secrets, credentials, and OAuth
  tokens.
- Privilege escalation within the application (e.g., bypassing the permission
  gates on destructive actions).
- Remote code execution via plugin input or LLM output.
- Data exfiltration through unintended channels.
- Authentication or authorization flaws in MCP remote connector setup.

### Out of scope

- Vulnerabilities in third-party services Tenant connects to (Anthropic,
  Atlassian, Google, X, Discord, BlueBubbles, Jina). Report those to the
  respective vendor.
- Vulnerabilities in the user's Go toolchain, operating system, or network.
- Issues that require physical access to the machine *and* an already-compromised
  user account (the single-user model assumes the local account is trusted).
- Social engineering attacks against the operator.
- Denial-of-service against locally-running services.
- Theoretical prompt injection that does not demonstrate a concrete security
  impact beyond what the permission model already guards against.

## Security Document Changelog

- 2026-12-24 (TEN-748): on macOS a command of only git and gh may use the ssh
  agent and the logins kept in files; what a hook gains by it is written down.
  The agent is closed to every other command of that profile, and this Mac's
  ssh port to every sandboxed command.
- 2026-12-24 (TEN-748): commands on macOS are confined by default, and the sandbox
  denies the file tools' whole secret list. Renaming or cloning a folder above a
  denied file no longer opens it, a socket inside a denied folder cannot be
  reached, and the profile is no longer a file another command could change. A
  writable folder or a work folder that is a symbolic link stops the command, and
  a command cannot replace such a folder by a link, or change its mode, owner or
  access list. A sandbox that cannot start no longer means the host: commands ask
  or fail. A command can open no terminal, and the claude CLI's files of a call
  are in the data folder, which commands cannot read.
- 2026-12-24 (TEN-748): added to the Permission model the check that refuses a
  command, code or a typed line that names a secret file, its Security record
  and alert, and what a command can still reach. The Sandbox gaps row points
  there. The same check reads a shell job the agent adds or edits, and a fleet
  machine reads the jobs it runs with it.
- 2026-12-24 (TEN-729, TEN-747): added to the Permission model which pictures
  may leave a fleet machine and what bounds them, what a helper has of its
  starter's fleet access, and the check on `ssh`, `scp` and `sftp` to a fleet
  machine, with what that check does not see.
- 2026-12-12 (TEN-635): added to What is machine-checked the functions that
  check the fleet audit log's chain and the Security log's, and what their
  proof leaves out: the hash functions, what the callers read and compute,
  and what a chain cannot show.
- 2026-12-12 (TEN-636): added to What is machine-checked the function that
  decides whether an update may swap a binary in, and what its proof leaves
  out: the signature and hash algorithms, how its callers set what they
  checked, and that the binary is the one they checked.
- 2026-12-12 (TEN-664): the `frameStep` row says the dropped frame leaves
  the link up, and, apart from what is proven, that the caller now answers a
  machine's ask for a decision no while `fleet.json` cannot be read.
- 2026-12-12 (TEN-634): added to What is machine-checked who may have the
  screen tools and what the exec switches unlock. A turn nobody stamped no
  longer counts as the operator's.
- 2026-12-11: added to What is machine-checked the function that matches a
  tool rule's wildcards, and what its proof leaves out: what a rule matches
  beyond what the function answers, and how long the function takes.
- 2026-12-11 (TEN-664): added to What is machine-checked the three functions
  that decide what the master does with a link whose machine is no longer
  confirmed, and what their proof leaves out: how their callers use them,
  the `told` flag's one step and its use, and the order in which a link's
  goroutines act. Said what the architecture test does and does not hold
  callers to. The table's rows are one table again: blank lines between
  them had left all but the first three outside it.
- 2026-12-09 (TEN-637): added What is machine-checked: the three functions
  behind uid 0 on rootless Docker, the property proven of each, and what a
  proof does not cover. Added the two functions of a fleet machine's ceiling
  (TEN-632) and the screen tools' rule for a terminal (TEN-633).
- 2026-12-03 (TEN-562): Tenant no longer runs cosign. A binary that carries
  the project key checks that signature and no other; a build with no key
  checks the release's checksums. The release still publishes its cosign
  signature and its attestation, for checking by hand.
- 2026-12-01 (TEN-542): the main repository has its project key: releases after
  0.4.0-beta.1 carry `checksums.txt.sig` and their binaries the public key. A
  binary that verified the project signature no longer suggests installing
  cosign.
- 2026-11-19 (TEN-542): added Release signatures: what cosign and the project
  key each prove, what a binary that carries the key refuses, what a fork
  gets, and how the maintainer makes and replaces the key.
- 2026-11-18 (TEN-535): Process protection on Windows now covers the console
  host's handle and code loaded through a window, and states what is still
  open: the starter's handle, the instant before the controls, and ending
  single threads.
- 2026-11-18 (TEN-535): added Process protection. The running process is no
  longer readable by the account's other programs on Linux and Windows; the
  files on disk still are, and the trust statement above stands for them.
- 2026-11-10: stated who is trusted (the local user account and its processes;
  the container sandbox protects the host from a command, not from them). The
  container sandbox's HOME is a tmpfs of the container's own, its image is
  built from a pinned `debian:trixie-slim`, and a `cpu_seconds` limit is a
  per-process cap there.
- 2026-11-10: the MCP HTTP+SSE gateway is no longer unauthenticated. It requires
  a bearer token (`<config>/gateway-auth-token`, a managed secret), checks Host
  and Origin, and accepts only JSON messages in the stream's own session.
- 2026-07-17 (TEN-317): corrected the inbound-listener description; added Jina
  Reader, arbitrary web destinations, search/model/embedding/MCP/peer outbound
  boundaries; and aligned storage and approval claims with the code inventory in
  `docs/DATAFLOW.md`.
