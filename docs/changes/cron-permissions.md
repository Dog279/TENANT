# Change: permissions for scheduled jobs, and jobs on fleet machines (TEN-743 to TEN-746)

**Status:** implemented, tested, not yet released.

## What changed

- **Defaults, and settings of a job's own (TEN-744).** A job has three settings: whether it
  makes changes (`execute`), the fleet machines and groups it may reach (`fleet`), and allow or
  deny for each kind of action. Each is the job's own value or follows the default. The operator
  also sets what the agent may schedule. The terminal app sets all of it with `/cron defaults`
  and `/cron job <id>`.
- **The agent schedules within that (TEN-745).** `cron_add` takes `exec`, `kind`, `machines`
  and `runs_on`, and `cron_edit` is new. On a turn the operator started at this Tenant, the
  settings decide: done unasked, asked about, or refused with the setting named. This replaces the
  fixed refusal of TEN-670 for those turns only.
- **The Scheduled jobs page shows and sets the same (TEN-746)**, in one popup with the controls
  of Approvals & safety.
- **A job can run on a fleet machine (TEN-743).** The machine runs the command by its own clock and
  reports every run. How it works for an operator is in `docs/fleet-runbook.md`, section 3b; the
  reasons are below, under "A job on a machine".

In `config.json`: `cron.defaults` (`exec`, `fleet`, `permissions`), `cron.agent_may`, and on a
job `use_default` and `permissions`. A job on a machine is in `cron.machine_jobs`. None is written
until it is set.

## The first defaults are the old rule

| Setting | First value |
|---|---|
| `execute` | off |
| `fleet` | none |
| `exec`, `write`, `web`, `send`, `egress` | allow |
| `destructive` | deny |
| `mcp` | blocked for every job, not a setting |
| `sandbox`, `computer` | deny, and not a default: allowed for one job at a time (TEN-759) |
| the agent may schedule: `host` | ask |
| the agent may schedule: `host-exec`, `fleet`, `fleet-exec` | deny |

An update opens nothing. A job without `use_default` keeps the execute and the machines it has;
its kinds of action follow the defaults, which are what the code allowed before
(`TestFirstCronDefaultsAreTodaysRule`, `TestUpgradeLeavesJobsAlone`). So a later change to a
default for a kind of action reaches old jobs too.

Two answers did change. The old rule let an `mcp` action (`mcp_add`, `mcp_remove`, `mcp_trust`)
and a `computer` action (`desktop_*`) fall through to yes; both are now refused, the second
unless the job has the setting of its own (TEN-759). A kind of action added to
`approval.Categories` later is refused to a job until it is listed in `cronFirstModes`.

## How a run is decided

`Engine` hands out every job with the values in force, so a reader of `Job.Exec` or `Job.Fleet`
never resolves a default itself. Only the save reads what is stored. The order for a run:

1. The switch (`/cron exec`). While it is off, a job with execute and a shell job fail with
   "not run: scheduled jobs may not make changes", whatever their settings.
2. Execute. Without it a prompt job gets only the tools that are safe unattended, and its kinds of
   action do nothing.
   A shell job has no execute or fleet setting: it is a command, so it has the switch and its
   `exec` mode.
3. For each action, `cronAllows` with the job's modes.

Two kinds of call to a remote service do not need `destructive` on allow, as before this change:

- **A tool named as a read** (`get`, `list`, `search`, `fetch`, `read`, `lookup`, `find` or `query`
  first in its name) is answered yes. Only its name says that it reads.
- **A call the service's own settings let through without asking** never reaches `cronAllows`: a
  service set to Don't ask, a tool rule that allows the tool, or `--mcp-allow-write`. A tool whose
  definition changed is still refused until the operator confirms it.

There is no ask. A job runs with nobody there, so the commands refuse the word and a hand-edited
`ask` reads as deny.

- **A missing mode closes.** A mode that is not exactly `allow` is deny, and an engine that was
  never given defaults executes nothing by default and denies every kind. A lost line at start-up
  must stop jobs, not widen them; `TestCronWiringIsWhole` reads `serve.go` and `commands.go` for
  those lines, because neither start-up function can be built in a test.
- **The modes ride on the context beside the approver**, to the job's fleet calls and its helpers.
  A fleet call builds its own approver, and needs the modes of the job that made it. One that
  finds an approver and no modes is refused, not given the first defaults.
- **`switchAllows` is called inside `buildCronRunner`.** It is a verified function with a list of
  its callers (`internal/archtest/cores.go`), so the switch is read in the one place every run
  goes through, not in each path that can start one.
- **What stays refused when `destructive` is allowed:** an action that asks every time (a changed
  tool server, a GitHub merge, `fleet_call`), and a request that names Tenant's own config, data or
  install folder. A command marked destructive is refused too when it is one of Tenant's own
  (`tenant fleet`, `service`, `update`, `child`), or when a path in it, once `~`, wildcards and
  environment variables are read, holds the home folder or one of those three (`~`, `$HOME`,
  `~/.config`, `/`, `.`) or is inside one of the three (the install folder's `work` folder is
  open). A relative path is read from the folder the command starts in: the call's `workdir`, or
  the home folder; in the `container` sandbox without a folder of its own, the folder Tenant runs in. For a write outside the writable folders only its target is looked at. A shell job's command that looks destructive is refused at every run. Whatever
  the modes say, a deny rule, every `cron_*` action, `ssh` past the fleet tools to a fleet machine
  (`os_exec_around_fleet`) and the rule for vault data hold.
- **A group in a list is expanded at each run**, so a machine that joins it is reached from the
  next run. A group that is gone gives no machines, and the run says so (`cron/2006`).

## What only the operator gives one job (TEN-759, TEN-760)

`sandbox` (Leave the sandbox) and `computer` (Use the computer) are job-only: `croneng.JobOnly`. Where a job starts is a third, a field of its own.

- **The engine resolves them from the job alone.** `resolved` skips both in the defaults, so one
  written into `cron.defaults.permissions` by hand opens nothing, and a job's modes hold one only
  as `allow`. Only `allow` is saved; deny removes the job's own setting.
- **`JobDef.Refuses` says which job takes which**, for the save, the run and the page alike: a shell
  job never has the screen, and a job on a fleet machine has neither.
- **`JobDef.Held` is the one answer to "does this job have a power only the person gives".** The
  agent's gate, the manager under it, `/cron` and the security audit all read it.
- **`operatorTurn` and `screenTurn` are two questions.** The cron gate, 1Password and `fleet_call`
  ask whether the operator is there; a job with the computer must not count as that. Only the
  screen plugin asks `screenTurn`.
- **`fleetOrigin` takes both out of the modes** (`cronModesHereOnly`) before a fleet call is decided.
- **Where a job starts (TEN-760)** is `outside` on the job in `config.json`, absent when it starts in
  the sandbox. The cron runner puts it on the run's context, and `runExecProfile` reads it there: the
  surface's profile with `host` as its backend. Every reader of a turn's profile goes through
  `turnExecProfile`, and the shell job through `runExecProfile`, so no caller passes it along. A
  helper takes it from its job (`inheritExecSurface`). The Python runner is kept per profile, so one
  started outside never serves a job that is inside.
- **`starts` on `cron/1001` is what the profile resolved to**, not the setting: on a computer with no
  sandbox it says `outside` for a job set to start inside.
- **A run with a power has a conversation of its own.** `cronAgents.forRun` gives a job for which
  `Held` is not empty an agent apart (`heldExec`, or `heldSafe` for one that makes no changes) and
  clears it before each run, as it does for a webhook's payload. If it cannot be cleared the run fails.
  So nothing an ordinary job read is there, and what the run read never reaches the agent the others
  share. A separate agent, and not a clear of the shared one, because the other jobs keep the
  conversation they share. `Engine.execute` holds one lock for a whole run, so runs never overlap.
- **A background process is marked when it starts** with the conversation that started it and whether
  it runs outside a sandbox (`osys`, `proc.owner` and `proc.outside`; a process that does not say it is
  confined counts as outside). `Service.find`, which every call with a process id goes through, and
  `ProcessList` ask `mayReach`: a task whose resolved profile is not `host` reaches one started outside
  only from the same conversation. The file tools ask too before they read a file in the folder of the
  logs. The refusal comes before any question and is `security/4202`.
- **A shell job gets an escalator only when it may leave the sandbox**, so a job that may not
  leaves the records it always left.

## The agent's changes

Every change goes through one gate (`cronGate.decide`), which sees the job as it would be.

**Whose turn.** Only an operator's own turn (`operatorTurn`: the terminal app, or Chat in a
signed-in browser) meets the settings. From a chat relay, a scheduled job or a script with the
API key the rule is TEN-670's: making, turning on or running a job that runs commands is refused,
so are an add that names a machine and every edit, and the rest goes to the ordinary approval.
A `tool_script` the agent runs is part of the turn it runs in: on an operator's turn its `cron_*`
calls meet the settings like any other call.

**The order**, on an operator's turn:

1. The cell for this job: it reaches a fleet machine or not, execute on or off. Deny refuses.
2. For a job with execute, the switch must be on. For a shell job on this computer, no rule may
   deny its command to `os_exec`, "Run commands" must not be on Block on the Permissions page, and
   the command must not open `ssh`, `scp` or `sftp` to a fleet machine, also through an alias, nor
   bring ssh settings of its own (`-F`, `ProxyCommand`) or a destination written by a `$(...)` or a backtick while the fleet has a machine. `os_exec`
   asks about that every time (`os_exec_around_fleet`), and a job has nobody to ask, so no cell and no rule allows it:
   else `host-exec` on allow would get past `fleet-exec` on deny.
3. For an add or an edit, the defaults are a ceiling: execute, `exec` for a shell job, and each
   machine must be allowed there. A shell command that looks destructive is refused here too, and
   so is one for this computer that names a file on the secret list.
4. For a job on a machine, a command that names a privacy or browser security setting turns an
   allow into ask. Then that machine's own permissions for the command: deny refuses, ask turns an
   allow into ask.
5. Allow becomes ask for a job with execute when the task has read outside content, or while a
   goal loop runs.
6. A rule that denies the tool, and a category on Block, still refuse.

The schedule and the timezone are checked before the gate, so nobody is asked about a job that
cannot be made. A refusal by a setting comes before any question, so nobody is asked about a change that the
settings refuse.

- **The two fleet cells** cover a job that may reach a machine, not only one that runs there.
  Otherwise `host-exec` on allow with `fleet-exec` on deny would still let the agent make a job
  that changes a machine every night through the fleet tools.
- **"Has read outside content" is any tool call in this task but the cron tools and the tool
  loader** (`cronOwnTools`), read from the task's own span. The span already records every call
  (starting a helper is one), and a list of what does not count fails closed for a new tool.
  `cron_run_now` is left off the list on purpose: its result is a job's output, which can hold
  text from anywhere. A turn with no span counts as having read something.
- **A goal loop turns allow into ask** because it starts each task itself, on the operator's
  context with a clean span. What one step read is not seen by the next, with nobody there.
- **Taking power away is not blocked.** Turning a job off or removing it is asked about when the
  cell is ask or deny. Three of the four cells start at deny, and a refusal would keep a job
  running that somebody wants gone.
- **`Broker.Ask` for a job with execute or machines, the old confirm for the rest.** No stored
  rule answers `Ask`. An allow rule for `cron_add` was written when the tool could make no such
  job, and must not start to cover one. `Ask` and `Verdict` read no rules, which is why step 6 is
  the gate's own.
- **A deny rule for a command stops the agent's change, not the run.** The gate reads it when the
  agent adds, edits, turns on or runs a shell job. The run does not, because an install that
  denies `os_exec` to its agent and keeps shell jobs of its own would lose them all at the update.
- **A command that names a secret file is refused when the agent adds or edits the job**
  (`cronSecretNames`), as `os_exec` refuses it, whatever the cell says and before any question.
  Else a cell on allow would let the agent schedule `cat <config>/config.json` and read the job's
  output. Relative names are read from the folder the job runs in (`<data>/cron-work`). The check
  is on the whole job, so the agent cannot change even the schedule of an operator's job that names
  one. The refusal is the gate's record in the Security log (`[refused by the secret-file check]`),
  not `security/4401`, so it does not count toward the `secret-file-retry` alert. The run is not
  checked: the operator's own jobs may read what they like, and the agent can still turn on or run
  one of them. What the check misses is in `SECURITY.md`, "What a command can still reach".
- **A command that names a privacy or browser security setting asks when the job is for a
  machine**, as `fleet_exec` asks (`osys.SettingsChange`, TEN-734), whatever the cell and the
  machine allow. Else a cell on allow would let the agent place `tccutil reset All` there unasked.
  It is read when the agent adds the job, turns it on or runs it now, not at the machine's own
  runs. The card's detail says why; where the cell is already on ask, the question is the usual one
  without that note. The answer is the approval's own Security record (`security/4102` or `4103`),
  not `security/4326`, which is for a call. A shell job for this computer is not read for these
  settings, as `os_exec` here is not.
- **"Run commands" on Block wins over what the agent may schedule**, for a shell job on this
  computer: `cron_run_now` would else hand the agent the output of a command that `os_exec`
  refuses. Like the deny rule, it stops the agent's change and not the run. An allow rule for the
  command does not lift it here. It does not cover a prompt job with execute, whose runs follow
  the job's own modes.
- **The change is made only to the job that was judged.** A question can wait for minutes, and
  calls of one reply run at the same time. An edit, a turn on and a run now carry the job as the
  gate saw it, and the engine compares it under its own lock with the job in force (schedule,
  prompt, name, timezone, execute, machines), so a default that moved counts too. Else two edits
  that are each allowed could make a job nobody approved. Turning off and removing are not held
  to this.
- **An edit by the agent takes the job off the defaults**, at the values then in force. Else the
  agent could rewrite the prompt of a job that follows the defaults while execute is off, and that
  job would start running commands when the operator later turns the default on.
- **It also removes the job's own allows**; an own deny stays. The gate does not see them, and an
  allow the operator gave one prompt is not an allow for another. The reply and `security/4702`
  say both.

`schemeSays` reads what a machine's own permissions say about a command, for a job that runs on
one (step 4, and what holds such a job). It repeats the order of `Broker.Confirm` for
`os_exec` (deny rule, command rule, tool rule, category) because the broker can only answer by
asking. `TestSchemeSaysWhatTheMachinesBrokerDoes` holds the two together. `Fleet.Child` is not
used: its broker is locked for every action, so it would say no for every machine.

## A job on a machine

`runs_on` in `cron_add`, `/cron add on=<machine>` and **Where** on the page place a shell job on
one machine. `runs_on` goes with kind `shell` and without `machines`: a machine has no model, and
the job reaches only the machine it is on. It is a fleet job with execute on, so the agent needs
the `fleet-exec` cell, the switch, the machine in the default list, the default for `exec`, and the
machine's own permissions. `cron_edit` refuses such a job; it is removed and added again.

- **It has a list of its own, `cron.machine_jobs`.** An older Tenant ignores the key `machine` on a
  job. In `cron.jobs` it would read such a job as an ordinary shell job and run the command on the
  master. It does not know the list, so it runs nothing. A job with a `machine` that was written
  into `cron.jobs` by hand moves to the list at the next save.
- **Held is decided on the master and sent as "off".** `fleetJobs.held` reads the switch (through
  `switchAllows`, its third caller), the job's `exec` mode and a deny in the machine's permissions.
  Ask there does not hold a job: the question was answered when the job was placed.
- **The runner on the machine tells its host instead of logging** (`JobRunnerConfig.Tell`). A
  warning logged in `internal/fleet` needs an event in the catalogue (`TestCatalogRatchet`), and a
  child has no log book for that event to be found in. The child process writes the line to its own
  log; the events are the master's, written from what the machine reports.
- **`serve` looks at what is due before it answers the master.** Else a machine whose own loop had
  stopped would keep answering, with nothing to report, and no missed run would ever show. The
  master does not work out due times itself: they are by the machine's clock, nothing measures the
  difference, and a slow clock would raise an alert at every run.
- **The machine reads a job's command for the names of its secret files at every run**
  (`childSecretNames`), after the destructive check and before its gate is asked. `os_exec` over
  the link refuses `cat <child folder>/child.json`; without this a job would be a second way to
  the same file, since its output comes back to the master. The master cannot do it: the names are
  the machine's. So the refusal comes with the first run, not when the job is placed, and it holds
  for the operator's jobs too. The run is reported as refused, with the reason, and is a failed
  `os_exec` in the machine's audit log. The master writes no `security/4401` for it. Relative names
  are read from the account's home folder, where the command starts.
- **A result is stored before it is acknowledged**, so a full disk on the master makes the machine
  send it again. The number the machine gave it stops a second record.

## Changing a setting

`setPerm` and `resetPerms` are the only way in, for the terminal app and the page. No tool reaches
them. A change is saved first, then applied, and holds for every run that has not started: a job
that waits behind another takes its settings when its turn comes, and is not run if it was removed.
A run the agent asked for is compared again then with the job that was judged. Each files `security/4706`
(a default, with the value before) or `security/4702` (a job). The kinds of action a job is added
with are in its `security/4701`.

A change to a default is saved as an edit of the file that touches one key, not as this process's
copy of the settings. The terminal app and `serve` can share one config, and a whole copy would
write back what the other had changed.

The page takes these settings from a signed-in browser only. The API key alone gets 403 and
`security/4303`, and a job it adds has its own execute (off
unless `exec` is sent), its own Deny for irreversible actions and no machines, so it does not
gain them when a default changes. Its other kinds of action follow the defaults.

The add form hides Permissions for a job that runs a command, but a browser still sends hidden
boxes. What was picked there before is dropped, so such a job starts on the defaults; its own
**Run commands** is set in its popup.

## The person's own edit (TEN-761)

`cronManager.changeJob` changes a job's text, schedule, time zone and name for the person: **Edit**
on the Scheduled jobs page, and `/cron job <id> prompt|schedule|tz|name` in the terminal app. It is
not the agent's path (`EditJob`), and differs from it on purpose:

- **It does not ask `JobDef.Held`.** A job with a power only the person gives is theirs to change.
  `EditJob` still refuses it, under a gate that refuses first.
- **It touches nothing else.** The agent's edit takes a job off the defaults and drops its own allows,
  because the agent chose the new text; the person's keeps both, with the id, the run history and
  whether the job is on.
- **It takes a job on a fleet machine**, held to the check a new one gets (`machineForJob`) when the
  command changes. The machine gets the change with the next exchange over its link.

The schedule and the zone are checked by the engine, as for a new job. A job's text is at most 8,192
bytes and its name 200, the limits the agent's tools had; they now hold for a job the person adds or
edits too. A saved job over a limit stays, and only a changed field is measured. Each edit files
`security/4702` with which fields changed, never the text.

## An older Tenant on the same config

It ignores a job's `permissions` and runs the job under the old fixed rule. A setting that
follows the default is stored empty, so it reads such a job as one with no execute and no
machines. It drops the new keys at its next save.

It does not see a job on a machine, so it never runs one. Its next save drops `cron.machine_jobs`.
The machines keep running the jobs they were given until this Tenant, or a later one, holds their
links again and takes the jobs off. Results from that time are logged as `fleet/2504`, not as runs.

## Known limits

- **The guard for Tenant's folders reads the text of a command marked destructive, and no more.**
  An indirect command is not caught: a script that deletes, a variable the command sets itself,
  `~name`, a relative path after `cd`, a path from another command, a write to a raw disk, a command
  that empties the folder it starts in without naming it. A command
  that is not marked destructive is not read for paths at all. For a fleet machine the paths are
  compared with this Tenant's folders, not the machine's own. The sandbox is the wall there.
- **A command marked destructive that starts inside one of Tenant's folders is always refused.** On a
  Mac, a job's command starts where Tenant runs, which for the service is the data folder.
- **A due job turned off while it waits behind another still runs that once.**
- **Two processes that save `config.json` at the same moment can still lose one change.** Within one
  process saves take turns.
- **Settings are read at start.** A second Tenant process on the same config keeps its own copy
  of the defaults, the jobs and the switch until it restarts. The list of jobs is still saved
  whole by the process that changes it.
- **Outside content is tracked per task.** Text read in an earlier task and still in the
  conversation, in memory, in a file or in a job's prompt can steer a later, clean task. Ask is
  the only setting that always shows a person the job.
- **Only a job with execute drops from allow to ask.** With `host` on allow, a task that has read
  something can make a job without execute unasked.
- **For the agent to make one job with execute, the default `execute` must be on**, and every job
  that follows the default then executes.
- **The first change to a list on Default, made on the page, starts from a copy of the default
  list.** Later changes to the default do not reach that job until Default puts it back. There is
  no word for "every machine".
- **A tool rule set to ask does not stop a job**; only deny rules do.
- **A shell job that is already there is not stopped by a deny rule added later.**
- **The goal-loop rule knows the terminal app's `/goal` only.** Anything else that starts tasks on
  the operator's context must be given to `cronInLoop`.
- **An edit by the agent costs a job its own allows** even when only the schedule moved.
- **The API key can still add a command job and turn the switch off**, as before. Turning the
  switch on takes the operator: `/cron exec on`, or the page in a signed-in browser.
- **The agent cannot** name a group or set a job's kinds of action. A card records the asker as
  `tenant`. A refusal on a relay's turn is not in the Security log.
- **`tenant permissions` does not show these settings.** `tenant security audit` lists every job that
  holds a power (leaves the sandbox, uses the computer, starts outside), and none of the other settings.
- **A sub-agent a job starts has what the job has**, its powers and its start outside the sandbox
  included.
- **A job with a power still shares files, memory and skills with the other jobs.** Only the
  conversation is its own.
- **The check for destructive commands does not read Python.** It holds for `os_exec` and a shell job's
  command, not for `os_python`, wherever the job starts.
- **While the fleet's machines or groups cannot be read**, the page refuses a change to a list of
  machines, and says why. Every other setting can still be changed.
- **A hand edit that cannot be read closes without a message.** `/cron defaults` and the page show
  what is in force.
- **What the machine will not take is found after the card.** Its ceiling, a 17th job and a command
  over 8,188 bytes are checked when the job is placed, so a refusal there can follow a question.
- **Nothing stops a crontab made with `fleet_exec`.** The tool's description points the agent to
  `runs_on`. Schedules Tenant did not make are not listed.
- **A machine's Tenant that hangs while it runs its jobs** does not answer: the page says
  `not placed` and `fleet/2501` is logged, with no alert for a missed run.
- **A crash of the master can record results twice**, only if it falls between storing them and
  saving `fleet-jobs.json`, and the run history was shortened in between.
