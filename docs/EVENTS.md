# Event reference

<!-- Generated from the event catalog: go test ./cmd/tenant -run TestEventsDoc -update. Do not edit by hand. -->

Every catalogued event Tenant writes: what it means, why it happens and what to
do about it. The definitions live in the code, in `internal/logs/catalog` and in
each package that declares a provider. This file, the dashboard's Help tab and
`tenant logs catalog` are all rendered from them. To declare an event, see
[LOGGING.md](LOGGING.md#event-ids-the-reference-and-coverage).

IDs are unique within their provider and never reused: a retired ID stays
here, marked retired. They are assigned in blocks: 1–999 lifecycle, 1000s
operations, 2000s warnings, 3000s errors, 4000s security and audit, 5000s
configuration, 9000s diagnostics.

## alerts

Writes the `alerts` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#alerts-1001) | warning | Alert | `Alert {rule}: {source} {source_level}: {message}` |
| [3001](#alerts-3001) | error | Alert | `Alert {rule} was not sent by {action}: {err}` |
| [3002](#alerts-3002) | error | Rule | `Alert rule {rule} is skipped: {err}` |

### alerts 1001

`Alert {rule}: {source} {source_level}: {message}`

- **Level:** warning · **Channel:** operational · **Task:** Alert · **Log:** alerts
- **Fields:** `rule`, `action`, `seq`, `source`, `source_level`, `message`, `count`
- **Find it:** `provider:alerts id:1001`

**What it means.** An alert rule matched an event and fired: its banner went to the status feed, the dashboard's Overview counts it for a day, and a discord, imessage or cron action was sent, or an investigation asked for (alerts 3001 when it could not be). seq is the event's number, source its provider and ID; count is how many matched within a threshold's window.

**Why it happens.** The event matched the rule's filter, as often as its threshold asks, and the rule had not fired within its throttle window.

**What to do.** Open the event on the dashboard (/logs/event/<seq>): its Help tab says what it means. If the rule is noise, change or disable it in logs.alerts.

### alerts 3001

`Alert {rule} was not sent by {action}: {err}`

- **Level:** error · **Channel:** operational · **Task:** Alert · **Log:** alerts
- **Fields:** `rule`, `action`, `seq`, `err`
- **Find it:** `provider:alerts id:3001`

**What it means.** An alert fired, but its Discord, iMessage or cron action failed, or its investigation could not be asked for. The alert itself is still in the alerts log.

**Why it happens.** The Discord relay has no bot or operator, imessage.operator is unset or Messages can't send from this process, no cron scheduler or agent runs in the process that evaluates the rules, or another investigation is still running or waiting for approval.

**What to do.** Fix what the error names, or point the rule at another action in logs.alerts.

### alerts 3002

`Alert rule {rule} is skipped: {err}`

- **Level:** error · **Channel:** operational · **Task:** Rule · **Log:** alerts
- **Fields:** `rule`, `err`
- **Find it:** `provider:alerts id:3002`

**What it means.** An entry of logs.alerts could not be used, so it never fires. The other rules still run.

**Why it happens.** Its filter does not parse, a duration or the action is not valid, or two entries share a name.

**What to do.** Correct the entry in logs.alerts (tenant logs alerts add, or config.json); the next evaluation picks it up.

## backup

Writes the `backup` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#backup-1001) | info | Backup | `Back up to {path}` |
| [1002](#backup-1002) | info | Backup | `Backup written to {path}: {files} files, {bytes} bytes` |
| [1003](#backup-1003) | info | Verify | `Verify backup {path}` |
| [1004](#backup-1004) | info | Verify | `Backup {path} checks out: {files} files, made {created} by Tenant {version}` |
| [1005](#backup-1005) | info | Restore | `Restore backup {path}` |
| [1006](#backup-1006) | info | Restore | `Restored backup {path}` |
| [2001](#backup-2001) | warning | Backup | `Backup {path}: {warning}` |
| [3001](#backup-3001) | error | Verify | `Backup {path} failed verification with {count} problems, the first: {problem}` |

### backup 1001

`Back up to {path}`

- **Level:** info · **Channel:** operational · **Task:** Backup · **Log:** backup
- **Fields:** `path`
- **Find it:** `provider:backup id:1001`

**What it means.** A backup of the config and data directories: its start, then its stop with the duration, or its failure with the error.

**Why it happens.** The operator ran tenant backup create.

**What to do.** None when it stops. On a failure, read the error; nothing is left at the path.

### backup 1002

`Backup written to {path}: {files} files, {bytes} bytes`

- **Level:** info · **Channel:** operational · **Task:** Backup · **Log:** backup
- **Fields:** `path`, `bytes`, `files`, `databases`, `logs`, `secrets`, `skipped`, `encrypted`, `version`
- **Find it:** `provider:backup id:1002`

**What it means.** A backup file was written. skipped counts what was left out, such as credentials in an unencrypted backup.

**Why it happens.** A backup finished.

**What to do.** Check it now and then with tenant backup verify, and keep it somewhere other than this machine.

### backup 1003

`Verify backup {path}`

- **Level:** info · **Channel:** operational · **Task:** Verify · **Log:** backup
- **Fields:** `path`
- **Find it:** `provider:backup id:1003`

**What it means.** A backup file was checked: its start, then its stop with the duration, or its failure with the error. Its findings follow as their own event.

**Why it happens.** The operator ran tenant backup verify.

**What to do.** None when it stops. A failure means the file could not be read at all: a wrong path, or a missing or wrong passphrase or key.

### backup 1004

`Backup {path} checks out: {files} files, made {created} by Tenant {version}`

- **Level:** info · **Channel:** operational · **Task:** Verify · **Log:** backup
- **Fields:** `path`, `files`, `created`, `version`, `encrypted`, `newer`, `notes`
- **Find it:** `provider:backup id:1004`

**What it means.** Every checksum in the backup matches, every database passes its integrity check and every log parses. newer counts schema from a newer Tenant, which a restore refuses unless forced.

**Why it happens.** A verify or a restore read the backup.

**What to do.** None.

### backup 1005

`Restore backup {path}`

- **Level:** info · **Channel:** operational · **Task:** Restore · **Log:** backup
- **Fields:** `path`, `dry_run`
- **Find it:** `provider:backup id:1005`

**What it means.** A restore of a backup over the config and data directories: its start, then its stop with the duration, or its failure with the error. A dry run only verifies.

**Why it happens.** The operator ran tenant backup restore.

**What to do.** None when it stops. On a failure nothing was changed; read the error.

### backup 1006

`Restored backup {path}`

- **Level:** info · **Channel:** operational · **Task:** Restore · **Log:** backup
- **Fields:** `path`, `aside`, `kept_secrets`
- **Find it:** `provider:backup id:1006`

**What it means.** The backup replaced the config and data directories. aside names where the previous ones are kept.

**Why it happens.** A restore finished.

**What to do.** Start Tenant and check it; delete the directories named in aside once you are happy. Don't run this install alongside the machine the backup came from.

### backup 2001

`Backup {path}: {warning}`

- **Level:** warning · **Channel:** operational · **Task:** Backup · **Log:** backup
- **Fields:** `path`, `warning`
- **Find it:** `provider:backup id:2001`

**What it means.** A backup was written, but something about it needs attention.

**Why it happens.** Usually the destination cannot restrict access to the file (a FAT or exFAT drive), and the backup is not encrypted.

**What to do.** Keep the file somewhere private, or back up again with --encrypt.

### backup 3001

`Backup {path} failed verification with {count} problems, the first: {problem}`

- **Level:** error · **Channel:** operational · **Task:** Verify · **Log:** backup
- **Fields:** `path`, `count`, `problem`, `problems`
- **Find it:** `provider:backup id:3001`

**What it means.** The backup is damaged: a checksum does not match, the file is cut short, a database fails its integrity check or a log does not parse. It cannot be restored.

**Why it happens.** The file was changed or cut short after it was written, or the disk or the copy damaged it.

**What to do.** Use another backup, and make a fresh one with tenant backup create.

## browser

Writes the `browser` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [2001](#browser-2001) | warning | Sandbox | `Chrome's process sandbox is disabled ({outer})` |
| [3001](#browser-3001) | error | DevTools | `chromedp: {err}` |

### browser 2001

`Chrome's process sandbox is disabled ({outer})`

- **Level:** warning · **Channel:** operational · **Task:** Sandbox · **Log:** browser
- **Fields:** `outer`
- **Keywords:** `security`
- **Find it:** `provider:browser id:2001`

**What it means.** Chrome runs without its own process sandbox, because browser_no_sandbox is set.

**Why it happens.** The operator turned it off for an environment where Chrome's sandbox can't start; Tenant detected the named outer sandbox.

**What to do.** Keep it only inside that outer sandbox; turn browser_no_sandbox off anywhere else.

### browser 3001

`chromedp: {err}`

- **Level:** error · **Channel:** operational · **Task:** DevTools · **Log:** browser
- **Fields:** `err`
- **Find it:** `provider:browser id:3001`

**What it means.** The browser automation library reported an error talking to Chrome.

**Why it happens.** Chrome sent something chromedp could not handle, or the tab went away mid-command.

**What to do.** Usually harmless once; if it repeats, check the browser plugin's recent tool results and restart the browser with /disable web then /enable web.

## cron

Writes the `cron` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#cron-1) | info | Scheduler | `Scheduler started with {jobs} jobs, {enabled} enabled` |
| [1001](#cron-1001) | info | Job run | `Run of job {job}` |
| [1002](#cron-1002) | info | Schedule | `Job {job} missed its run at {due}; it runs once now` |
| [1003](#cron-1003) | info | Job run | `Job {job} ran on {name} in {took}` |
| [2001](#cron-2001) | warning | Schedule | `Job {job} can't be scheduled and stays disabled: {err}` |
| [2002](#cron-2002) | warning | Schedule | `Job {job} missed its run at {due}: {reason}` |
| [2003](#cron-2003) | warning | Run history | `The run of job {job} was not saved to the run history: {err}` |
| [2004](#cron-2004) | warning | Run history | `The run history could not be read, so missed runs aren't caught up: {err}` |
| [2005](#cron-2005) | warning | Job run | `Job {job} names tools it is not offered: {tools}` |
| [2006](#cron-2006) | warning | Job run | `Job {job} may reach fleet group {groups}, which is not there` |
| [2011](#cron-2011) | warning | Job run | `Job {job} failed on {name}: {err}` |
| [2012](#cron-2012) | warning | Schedule | `Job {job} missed {count} run(s) on {name}, due from {first}: {reason}` |
| [5001](#cron-5001) | info | Job | `Job {job} added: {spec}` |
| [5002](#cron-5002) | info | Job | `Job {job} {state}` |
| [5003](#cron-5003) | info | Job | `Job {job} removed` |
| [5004](#cron-5004) | info | Job | `cron-exec turned {state}` |
| [5011](#cron-5011) | info | Job | `Job {job} removed with its machine {name}` |
| [9001](#cron-9001) | verbose | Job run | `Job {job} printed {bytes} bytes` |

### cron 1

`Scheduler started with {jobs} jobs, {enabled} enabled`

- **Level:** info · **Channel:** operational · **Task:** Scheduler · **Log:** cron
- **Fields:** `jobs`, `enabled`, `tz`, `catchup`
- **Find it:** `provider:cron id:1`

**What it means.** The cron scheduler loaded its jobs and started checking for due runs.

**Why it happens.** Serve or the TUI started with cron available.

**What to do.** None. A job that can't be scheduled is reported on its own (cron/2001).

### cron 1001

`Run of job {job}`

- **Level:** info · **Channel:** operational · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `id`, `kind`, `exec`, `starts`
- **Find it:** `provider:cron id:1001`

**What it means.** A scheduled job ran: start, then stop with its duration, or fail with its error. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes. starts is there for such a job: inside when its commands start in the sandbox, outside when they start on the host, because the job is set to or because this computer or its exec_profiles has no sandbox for it.

**Why it happens.** Its schedule came due, catch-up fired it, or someone ran it now (cron_run, /cron run, the dashboard).

**What to do.** On a failure, read the error; for a prompt job, open its turn (the trace) to see what it did.

### cron 1002

`Job {job} missed its run at {due}; it runs once now`

- **Level:** info · **Channel:** operational · **Task:** Schedule · **Log:** cron
- **Fields:** `job`, `id`, `due`
- **Find it:** `provider:cron id:1002`

**What it means.** A job's run came due while Tenant was down or the job was disabled, and catch-up runs it once.

**Why it happens.** cron.catchup is on, and the job is a prompt job without exec.

**What to do.** None. Turn cron.catchup off to skip missed runs instead.

### cron 1003

`Job {job} ran on {name} in {took}`

- **Level:** info · **Channel:** operational · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `id`, `name`, `machine`, `started`, `took`, `exit`, `run`, `manual`, `output` (sensitive, masked: `output`)
- **Find it:** `provider:cron id:1003`

**What it means.** A job that lives on a fleet machine ran there and its command ended with exit code 0. The machine ran it by its own clock, with or without a link, and this Tenant recorded it when the machine next reported: started is the machine's time, and the event's own time is when the report arrived. output is the end of what the command printed, at most 2,000 bytes: that machine's words, untrusted.

**Why it happens.** The job's schedule came due on the machine, or someone ran it now (manual is true).

**What to do.** None.

### cron 2001

`Job {job} can't be scheduled and stays disabled: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Schedule · **Log:** cron
- **Fields:** `job`, `id`, `err`
- **Find it:** `provider:cron id:2001`

**What it means.** A saved job has a schedule or timezone that no longer parses, so it is kept but never runs.

**Why it happens.** config.json was edited by hand, or the timezone database changed.

**What to do.** Fix the job's spec or tz (/cron, the dashboard), or remove it.

### cron 2002

`Job {job} missed its run at {due}: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Schedule · **Log:** cron
- **Fields:** `job`, `id`, `due`, `reason`
- **Find it:** `provider:cron id:2002`

**What it means.** A job's run came due while Tenant was down or the job was disabled, and it was skipped.

**Why it happens.** Catch-up is off (it is held off while the model is degraded at start-up), or the job is a shell or exec job, which never catch up so a destructive job can't fire unexpectedly.

**What to do.** Run it now if the missed run matters (/cron run). Turn cron.catchup on to catch up prompt jobs.

### cron 2003

`The run of job {job} was not saved to the run history: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Run history · **Log:** cron
- **Fields:** `job`, `id`, `err`
- **Find it:** `provider:cron id:2003`

**What it means.** A job ran, but its record did not reach cron-history.json.

**Why it happens.** The data directory is full, unwritable or locked.

**What to do.** Check the data directory's disk space and permissions. The run's events in this log still hold its outcome. A result from a fleet machine is not lost: the machine keeps it and is asked for it again, so this repeats until it is saved.

### cron 2004

`The run history could not be read, so missed runs aren't caught up: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Run history · **Log:** cron
- **Fields:** `err`
- **Find it:** `provider:cron id:2004`

**What it means.** cron-history.json could not be read at start-up, so no job knows when it last ran.

**Why it happens.** The file is unreadable or locked by another process.

**What to do.** Check the file's permissions in the data directory; the next run writes a new record.

### cron 2005

`Job {job} names tools it is not offered: {tools}`

- **Level:** warning · **Channel:** operational · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `id`, `tools`
- **Find it:** `provider:cron id:2005`

**What it means.** A prompt job's prompt names tools that exist but that this job is not offered, so its run cannot use them. The run goes on, and the same line opens its summary in the run history.

**Why it happens.** A job without exec is offered only tools that need no approval: an MCP tool needs approval unless its server marks it read-only and Tenant trusts that server's marks (--mcp-trust-annotations, or trust_annotations on a local server in mcp_servers). A held tool, cron and connector tools are never offered to a job.

**What to do.** Give the job exec if it must use them, or trust the server's read-only marks if the tools are marked read-only (mcp/1001 says how many of a server's tools need approval). A held tool waits for the owner to confirm it.

### cron 2006

`Job {job} may reach fleet group {groups}, which is not there`

- **Level:** warning · **Channel:** operational · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `id`, `groups`
- **Find it:** `provider:cron id:2006`

**What it means.** A job's fleet list, or the default it follows, names a fleet group that no longer exists, or the fleet's groups cannot be read, so this run reaches none of that group's machines.

**Why it happens.** The group was deleted or renamed after the job or the default was set.

**What to do.** Give the job or the default machines or a group that exists: /cron job <id> fleet, /cron defaults fleet, or the Scheduled jobs page.

### cron 2011

`Job {job} failed on {name}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `id`, `name`, `machine`, `started`, `took`, `exit`, `err`, `run`, `manual`, `output` (sensitive, masked: `output`)
- **Find it:** `provider:cron id:2011`

**What it means.** A job that lives on a fleet machine did not end well there: its command exited with another code than 0, ran past the job's time limit and was ended, was cut short when the machine's Tenant stopped or was paused, could not be started, or was refused by the machine itself (its ceiling, its tool list, its audit log or its sandbox). err says which. output is the end of what the command printed, or the machine's reason for refusing: that machine's words, untrusted.

**Why it happens.** The command failed, or the machine's own limits do not let its master run it.

**What to do.** Read err and output. A refusal is decided by the machine's own settings: tenant child status on the machine shows its ceiling. Run the job now (/cron run, the Scheduled jobs page) to try again.

### cron 2012

`Job {job} missed {count} run(s) on {name}, due from {first}: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Schedule · **Log:** cron
- **Fields:** `job`, `id`, `name`, `machine`, `count`, `first`, `last`, `reason`, `run`
- **Find it:** `provider:cron id:2012`

**What it means.** Runs of a job that lives on a fleet machine came due there and did not happen. The machine counted them and reported them when it next could. first and last are when the first and the last of them were due, by the machine's clock.

**Why it happens.** The machine's Tenant was not running or the machine was asleep; the machine was paused, on itself or by its master; or the job's last run was still going. A run found due more than five minutes late is not started.

**What to do.** Run the job now if the missed run matters (/cron run, the Scheduled jobs page). The built-in alert rule fleet-job-missed fires on this event.

### cron 5001

`Job {job} added: {spec}`

- **Level:** info · **Channel:** operational · **Task:** Job · **Log:** cron
- **Fields:** `job`, `id`, `spec`, `kind`, `exec`, `tz`, `enabled`, `machine`
- **Find it:** `provider:cron id:5001`

**What it means.** A cron job was created. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes.

**Why it happens.** The agent (cron_add), /cron add or the dashboard added it, or with a machine: on that fleet machine.

**What to do.** None.

### cron 5002

`Job {job} {state}`

- **Level:** info · **Channel:** operational · **Task:** Job · **Log:** cron
- **Fields:** `job`, `id`, `state`
- **Find it:** `provider:cron id:5002`

**What it means.** A cron job was enabled or disabled.

**Why it happens.** The agent, /cron or the dashboard changed it.

**What to do.** None.

### cron 5003

`Job {job} removed`

- **Level:** info · **Channel:** operational · **Task:** Job · **Log:** cron
- **Fields:** `job`, `id`
- **Find it:** `provider:cron id:5003`

**What it means.** A cron job was deleted.

**Why it happens.** The agent, /cron remove or the dashboard removed it.

**What to do.** None.

### cron 5004

`cron-exec turned {state}`

- **Level:** info · **Channel:** operational · **Task:** Job · **Log:** cron
- **Fields:** `state`
- **Find it:** `provider:cron id:5004`

**What it means.** The global cron-exec switch changed: while off, shell jobs and exec prompt jobs fail instead of running.

**Why it happens.** /cron exec or the dashboard flipped it.

**What to do.** None when intended.

### cron 5011

`Job {job} removed with its machine {name}`

- **Level:** info · **Channel:** operational · **Task:** Job · **Log:** cron
- **Fields:** `job`, `id`, `name`, `machine`
- **Find it:** `provider:cron id:5011`

**What it means.** A job that lived on a fleet machine was deleted because the machine left the fleet.

**Why it happens.** The machine was removed (tenant fleet remove, /fleet remove, Remove and wipe), or its record was deleted (revoke with delete).

**What to do.** None when intended. Add the job again for another machine if it is still needed.

### cron 9001

`Job {job} printed {bytes} bytes`

- **Level:** verbose · **Channel:** diagnostic · **Task:** Job run · **Log:** cron
- **Fields:** `job`, `bytes`, `output` (sensitive, masked: `output`)
- **Find it:** `provider:cron id:9001`

**What it means.** The output of a shell job's command.

**Why it happens.** A shell job ran.

**What to do.** None. The output is masked in viewers; it can hold anything the command printed.

## dashboard

Writes the `dashboard` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#dashboard-1) | info | Server | `Dashboard on {addr}` |
| [1001](#dashboard-1001) | info | Stream | `Live {stream} stream to {remote}` |
| [2001](#dashboard-2001) | warning | Server | `HTTP server: {err}` |
| [2002](#dashboard-2002) | warning | Stream | `Live {stream} stream to {remote} fell behind` |
| [2003](#dashboard-2003) | warning | Stream | `WebSocket handshake from {remote} failed: {err}` |
| [2101](#dashboard-2101) | warning | Access | `Request for unrecognized host {host} rejected: {method} {route}` |
| [2102](#dashboard-2102) | warning | Access | `Cross-origin request from {origin} rejected: {method} {route}` |
| [2103](#dashboard-2103) | warning | Access | `Request without a valid token rejected: {method} {route}` |
| [2104](#dashboard-2104) | warning | Access | `Browser change without a matching Origin rejected: {method} {route}` |
| [2105](#dashboard-2105) | warning | Access | `Sign-in with a wrong token from {remote}` |
| [2106](#dashboard-2106) | warning | Access | `Request from {remote} outside the local network rejected: {method} {route}` |
| [2201](#dashboard-2201) | warning | Action | `Dashboard action {action} failed: {err}` |
| [2202](#dashboard-2202) | warning | Action | `API key {cred} was not {op}` |
| [2203](#dashboard-2203) | warning | Action | `API key {cred} was sent in the URL and refused` |
| [2204](#dashboard-2204) | warning | Action | `Integration {integration} test failed: {err}` |
| [2205](#dashboard-2205) | warning | Action | `A remote service was not connected: {err}` |
| [2206](#dashboard-2206) | warning | Chat | `Chat turn failed: {err}` |
| [3001](#dashboard-3001) | error | Page | `Page {page} could not be rendered: {err}` |
| [9001](#dashboard-9001) | info | Request | `{method} {route}` |

### dashboard 1

`Dashboard on {addr}`

- **Level:** info · **Channel:** operational · **Task:** Server · **Log:** dashboard
- **Fields:** `addr`, `tls`
- **Find it:** `provider:dashboard id:1`

**What it means.** The dashboard's web server: start, then stop with its uptime, or fail with the error that stopped it.

**Why it happens.** dashboard.enabled is on, or /dashboard on started it; it stops at shutdown or on /dashboard off.

**What to do.** On a failure, read the error: usually the address is taken or the TLS certificate can't be read. /dashboard on starts it again.

### dashboard 1001

`Live {stream} stream to {remote}`

- **Level:** info · **Channel:** operational · **Task:** Stream · **Log:** dashboard
- **Fields:** `stream`, `remote`
- **Find it:** `provider:dashboard id:1001`

**What it means.** A browser page subscribed to a live feed (chat and the approval queue, or the log book): start when it connects, stop when it leaves.

**Why it happens.** A dashboard page with a live feed was opened, reloaded or closed.

**What to do.** None.

### dashboard 2001

`HTTP server: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Server · **Log:** dashboard
- **Fields:** `err`, `stack`
- **Find it:** `provider:dashboard id:2001`

**What it means.** Go's HTTP server reported a problem it handled on its own, such as a failed TLS handshake or a handler that panicked.

**Why it happens.** A client that doesn't speak TLS (or doesn't trust the certificate), a scanner, a dropped connection, or a bug in a page's handler.

**What to do.** A handshake error from an unknown address is usually noise. A panic is a bug: report it with its stack.

### dashboard 2002

`Live {stream} stream to {remote} fell behind`

- **Level:** warning · **Channel:** operational · **Task:** Stream · **Log:** dashboard
- **Fields:** `stream`, `remote`, `missed`
- **Find it:** `provider:dashboard id:2002`

**What it means.** A page read its live feed more slowly than events arrived, and its buffer filled, so events were dropped for it (missed counts them where known): the page no longer shows all of them.

**Why it happens.** A slow or suspended browser tab, a slow network, or a burst of events (a long tool run streams many).

**What to do.** Reload the page to redraw it. The events themselves are still in the log book.

### dashboard 2003

`WebSocket handshake from {remote} failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Stream · **Log:** dashboard
- **Fields:** `remote`, `err`
- **Find it:** `provider:dashboard id:2003`

**What it means.** A client asked for the chat WebSocket, but its handshake was malformed; it got an HTTP error instead.

**Why it happens.** A client or proxy that doesn't speak WebSocket, or a proxy that strips the Upgrade headers.

**What to do.** Use the dashboard in a browser directly, or make the proxy pass WebSocket upgrades through.

### dashboard 2101

`Request for unrecognized host {host} rejected: {method} {route}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `host`, `method`, `route`, `remote`
- **Find it:** `provider:dashboard id:2101`

**What it means.** A request named a Host the dashboard doesn't answer to, and got 403.

**Why it happens.** The dashboard was reached under a name or address it doesn't know (a reverse proxy, a LAN name, a new tailnet name), or a DNS-rebinding attempt.

**What to do.** If the name is yours, add it to dashboard.allowed_hosts. Otherwise nothing: the request was refused.

### dashboard 2102

`Cross-origin request from {origin} rejected: {method} {route}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `origin`, `method`, `route`, `remote`
- **Find it:** `provider:dashboard id:2102`

**What it means.** A browser request came from a page on another site, and got 403.

**Why it happens.** A web page on another origin tried to call the dashboard, or the dashboard is open under two different addresses.

**What to do.** Open the dashboard at one address. If you don't recognize the origin, a site you visited tried to reach it; it was refused.

### dashboard 2103

`Request without a valid token rejected: {method} {route}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `method`, `route`, `remote`, `credential`
- **Find it:** `provider:dashboard id:2103`

**What it means.** A request carried no dashboard token, a wrong one, or the sign-in cookie on a request another site started (credential says which: missing, invalid, cross-site cookie), and got 401.

**Why it happens.** A browser that hasn't signed in, a token that changed since sign-in, a script with an old token, or someone guessing. A cross-site cookie means a page on another site, or another port on this computer, embedded a dashboard address (an image, a script, a fetch): the browser sent the cookie along and the dashboard refused it (TEN-415).

**What to do.** Sign in at /settings with the token in <config>/dashboard-auth-token. Many wrong tokens from an address you don't know mean someone is guessing: keep the dashboard off public networks.

### dashboard 2104

`Browser change without a matching Origin rejected: {method} {route}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `method`, `route`, `remote`
- **Find it:** `provider:dashboard id:2104`

**What it means.** A change (a POST) authenticated by the sign-in cookie didn't prove it came from a dashboard page, and got 403.

**Why it happens.** A page on another site submitted a form to the dashboard, or an old browser or extension stripped the Origin header.

**What to do.** Make the change from the dashboard page itself, or call the API with an Authorization: Bearer token.

### dashboard 2105

`Sign-in with a wrong token from {remote}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `remote`
- **Find it:** `provider:dashboard id:2105`

**What it means.** The sign-in form was sent a token that doesn't match the dashboard's, and got 403.

**Why it happens.** A typo, a token from before it changed, or someone guessing.

**What to do.** Use the token in <config>/dashboard-auth-token (or dashboard.auth). Many failures from an address you don't know mean someone is guessing.

### dashboard 2106

`Request from {remote} outside the local network rejected: {method} {route}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** dashboard
- **Fields:** `remote`, `method`, `route`
- **Find it:** `provider:dashboard id:2106`

**What it means.** A request reached the dashboard's LAN listener from an address that is not this computer, a private or link-local address, or a network in dashboard.lan.allow, and got 403.

**Why it happens.** The LAN listener is reachable from a wider network than the local one (a public address, a VPN or overlay range), or someone outside is probing it.

**What to do.** If the network is yours, add it to dashboard.lan.allow. Otherwise nothing: the request was refused. Bind the listener to one address (/dashboard serve lan ADDR) to keep it off the other interfaces.

### dashboard 2201

`Dashboard action {action} failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Action · **Log:** dashboard
- **Fields:** `action`, `target`, `err`
- **Find it:** `provider:dashboard id:2201`

**What it means.** A change or command made on a dashboard page didn't apply. The page showed the operator a plain message; this event has the error.

**Why it happens.** The value was refused (an unknown category or mode, a bad schedule, a job or fact that no longer exists), or the change couldn't be saved: config.json or a store is unwritable or locked, or the subsystem isn't running.

**What to do.** Read the error. Fix the value and try again; if saving failed, check the data directory's permissions and free space.

### dashboard 2202

`API key {cred} was not {op}`

- **Level:** warning · **Channel:** operational · **Task:** Action · **Log:** dashboard
- **Fields:** `cred`, `op`, `err` (sensitive, masked: `err`)
- **Find it:** `provider:dashboard id:2202`

**What it means.** Storing or removing an API key from the Keys page failed. The page said so without the reason, which can quote the key.

**Why it happens.** The credential store is unwritable or locked, or the key's ID is unknown.

**What to do.** Check the config directory's permissions, then try again. The reason is kept, masked, in this event.

### dashboard 2203

`API key {cred} was sent in the URL and refused`

- **Level:** warning · **Channel:** operational · **Task:** Action · **Log:** dashboard
- **Fields:** `cred`
- **Find it:** `provider:dashboard id:2203`

**What it means.** A request sent an API key, an integration's setting or the dashboard's sign-in key in the URL's query string, where browser history and proxy logs keep it. It was refused before anything used it.

**Why it happens.** A script or bookmark that puts the key in the URL instead of the form's body.

**What to do.** Rotate that key: it may now sit in a history or a log. For the sign-in key, delete the file dashboard-auth-token and restart Tenant. Submit keys through the page's form.

### dashboard 2204

`Integration {integration} test failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Action · **Log:** dashboard
- **Fields:** `integration`, `err`
- **Find it:** `provider:dashboard id:2204`

**What it means.** The Test button's check of an integration ran in the background and failed; the page shows the result on refresh.

**Why it happens.** The integration's credentials are missing or expired, its sign-in on the computer running Tenant wasn't finished, or its service is unreachable.

**What to do.** Finish any sign-in on the computer running Tenant, fix the integration's settings, and test again.

### dashboard 2205

`A remote service was not connected: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Action · **Log:** dashboard
- **Fields:** `url`, `err` (sensitive, masked: `url`)
- **Find it:** `provider:dashboard id:2205`

**What it means.** Connecting a remote MCP service from the MCP page ran in the background and failed.

**Why it happens.** The URL isn't an MCP endpoint, the service is unreachable, or its sign-in on the computer running Tenant wasn't approved.

**What to do.** Check the URL, approve the sign-in window on the computer running Tenant, and connect again. The mcp log has the details.

### dashboard 2206

`Chat turn failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Chat · **Log:** dashboard
- **Fields:** `err`
- **Find it:** `provider:dashboard id:2206`

**What it means.** A message sent from the Chat page didn't get an answer; the chat shows the error.

**Why it happens.** The turn gate refused it, the model is unreachable, or the agent failed before its loop started.

**What to do.** Read the error. For the model, see the model log; then send the message again.

### dashboard 3001

`Page {page} could not be rendered: {err}`

- **Level:** error · **Channel:** operational · **Task:** Page · **Log:** dashboard
- **Fields:** `page`, `err`
- **Find it:** `provider:dashboard id:3001`

**What it means.** A dashboard page's template failed, and the browser got a 500.

**Why it happens.** A bug: the page's data doesn't fit its template.

**What to do.** Report it with the error. Other pages keep working.

### dashboard 9001

`{method} {route}`

- **Level:** info · **Channel:** diagnostic · **Task:** Request · **Log:** dashboard
- **Fields:** `method`, `route`, `status`
- **Find it:** `provider:dashboard id:9001`

**What it means.** One request to the dashboard: start, then stop with its status and duration, or fail on a 5xx.

**Why it happens.** A browser page, the dashboard API or a live stream.

**What to do.** None. For slow or failing pages, compare durations and statuses by route.

## discord

Writes the `discord` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#discord-1) | info | Connection | `Discord gateway connection` |
| [2](#discord-2) | info | Connection | `Gateway session ready ({mode})` |
| [3](#discord-3) | info | Connection | `Discord asked the gateway to reconnect; {next}` |
| [1001](#discord-1001) | info | Message | `Message {message} from {author} in channel {channel}` |
| [1002](#discord-1002) | info | Relay turn | `Relay turn in channel {channel} (approvals: {approvals})` |
| [1003](#discord-1003) | info | Delivery | `Message to channel {channel}` |
| [1004](#discord-1004) | info | Message | `Caught up {n} message(s) missed in channel {channel}` |
| [1201](#discord-1201) | info | Approval card | `Approval card {message} posted in channel {channel} ({layout})` |
| [2001](#discord-2001) | warning | Connection | `Gateway session ended; {next}: {err}` |
| [2002](#discord-2002) | warning | Connection | `Gateway could not connect ({step}); retrying: {err}` |
| [2003](#discord-2003) | warning | Connection | `Gateway heartbeat failed: {err}` |
| [2004](#discord-2004) | warning | Connection | `Gateway heartbeat not acknowledged; dropping the connection` |
| [2005](#discord-2005) | warning | Connection | `Undecodable {payload} from the gateway; {effect}: {err}` |
| [2101](#discord-2101) | warning | Message | `Messages from {author} are coming too fast; told them to slow down` |
| [2102](#discord-2102) | warning | Delivery | `Discord rate-limited a {method} on {resource}; retry after {retry_after}` |
| [2103](#discord-2103) | warning | Message | `An attachment could not be downloaded: {err}` |
| [2104](#discord-2104) | warning | Relay inbox | `The relay inbox retention sweep is incomplete: {err}` |
| [2105](#discord-2105) | warning | Message | `Messages missed in channel {channel} could not be fetched: {err}` |
| [2201](#discord-2201) | warning | Approval card | `Approval card fell back to {fallback} in channel {channel}: {err}` |
| [2202](#discord-2202) | warning | Approval card | `Approval for {action} denied: no operator channel to post the card in` |
| [2203](#discord-2203) | warning | Approval card | `Approval card {message} could not be updated to {verdict}: {err}` |
| [2204](#discord-2204) | warning | Approval card | `A button click ({click}) could not be acknowledged: {err}` |

### discord 1

`Discord gateway connection`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Find it:** `provider:discord id:1`

**What it means.** The relay's connection to the Discord gateway, from the relay starting to it stopping. Drops in between are resumed or re-identified inside it; it fails only when Discord refuses the bot for good.

**Why it happens.** Start: the relay was turned on. Stop: it was turned off, its token was swapped, or Tenant stopped. Fail: Discord closed with a fatal code (4004 bad token, 4013/4014 intents the bot may not use).

**What to do.** On a fail, check the bot token (/skill configure discord) and that the Message Content intent is enabled in the Discord Developer Portal, then turn the relay on again (/relay on).

### discord 2

`Gateway session ready ({mode})`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `mode`, `bot`
- **Find it:** `provider:discord id:2`

**What it means.** The gateway accepted the bot: a new session (identified) or the previous one picked up where it left off (resumed).

**Why it happens.** The relay connected, or reconnected after a drop.

**What to do.** None. After a drop, a resumed session missed no messages; an identified one may have.

### discord 3

`Discord asked the gateway to reconnect; {next}`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `next`
- **Find it:** `provider:discord id:3`

**What it means.** Discord asked the relay to reconnect (opcode 7), and it did.

**Why it happens.** Routine: Discord moves sessions between servers.

**What to do.** None.

### discord 1001

`Message {message} from {author} in channel {channel}`

- **Level:** info · **Channel:** operational · **Task:** Message · **Log:** discord
- **Fields:** `message`, `channel`, `guild`, `author`, `bytes`, `attachments`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:discord id:1001`

**What it means.** The relay accepted a message: a DM from the operator, or a server message that mentions the bot.

**Why it happens.** Someone wrote to the bot.

**What to do.** None. Messages from anyone else, and server messages that don't mention the bot, are ignored without an event.

### discord 1002

`Relay turn in channel {channel} (approvals: {approvals})`

- **Level:** info · **Channel:** operational · **Task:** Relay turn · **Log:** discord
- **Fields:** `channel`, `approvals`
- **Find it:** `provider:discord id:1002`

**What it means.** A turn of the Discord agent, from the message that started it until its answer is ready. Approvals says where its gated actions ask: the broker (relay.permissions), the approver (buttons) or none.

**Why it happens.** The operator or a server member asked the bot something. A fail is a turn that ended with an error, which the relay also replies in Discord; a stopped turn is not a fail.

**What to do.** On a fail, read the error and the turns log for the same trace.

### discord 1003

`Message to channel {channel}`

- **Level:** info · **Channel:** operational · **Task:** Delivery · **Log:** discord
- **Fields:** `channel`, `bytes`
- **Find it:** `provider:discord id:1003`

**What it means.** The bot posting one message to a channel or DM: a relay answer, a notice, an operator DM or an agent's discord_send.

**Why it happens.** A fail is a message Discord did not accept: the bot lacks access to the channel (50001), the message is empty or too long, Discord rate-limited it, or the network failed.

**What to do.** On a fail, check the error: grant the bot access to the channel, or check the host's network. The message was not sent and is not retried.

### discord 1004

`Caught up {n} message(s) missed in channel {channel}`

- **Level:** info · **Channel:** operational · **Task:** Message · **Log:** discord
- **Fields:** `channel`, `n`
- **Find it:** `provider:discord id:1004`

**What it means.** After the gateway session was identified anew (a restart, or a drop that could not resume), the relay read the channel back and routed the DMs it had missed, oldest first, as if they had just arrived (TEN-499).

**Why it happens.** The operator wrote while Tenant was down or disconnected.

**What to do.** None. Each message gets its answer; a message that carried a file is routed without the file.

### discord 1201

`Approval card {message} posted in channel {channel} ({layout})`

- **Level:** info · **Channel:** operational · **Task:** Approval card · **Log:** discord
- **Fields:** `message`, `channel`, `layout`, `action`
- **Find it:** `provider:discord id:1201`

**What it means.** An approval card for a gated action reached Discord, in the v2 (Components) or legacy layout.

**Why it happens.** A Discord-driven turn reached an action whose category asks for approval.

**What to do.** Approve or deny it on the card.

### discord 2001

`Gateway session ended; {next}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `next`, `err`
- **Find it:** `provider:discord id:2001`

**What it means.** A gateway session ended unexpectedly, and the relay is reconnecting: resuming the same session, or identifying a new one.

**Why it happens.** The network dropped, Discord closed the connection, a RESUME or IDENTIFY could not be sent, Discord invalidated the session, or a heartbeat went unanswered.

**What to do.** None when it is rare: the relay reconnects by itself with backoff. If it repeats, check the host's network; a new session (re-identifying) may have missed messages sent meanwhile.

### discord 2002

`Gateway could not connect ({step}); retrying: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `step`, `err`
- **Find it:** `provider:discord id:2002`

**What it means.** The relay could not reach the Discord gateway, and retries with backoff (up to a minute apart).

**Why it happens.** The host is offline, DNS or a proxy fails, or Discord is down; fetching the gateway URL also fails with a revoked bot token.

**What to do.** Check the host's network and discordstatus.com. If the error is 401, the bot token was revoked: configure a new one (/skill configure discord).

### discord 2003

`Gateway heartbeat failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `err`
- **Find it:** `provider:discord id:2003`

**What it means.** A heartbeat could not be sent to the gateway. When the timed heartbeat fails, the relay drops the connection and reconnects.

**Why it happens.** The connection broke under the relay: a network drop or a closed socket.

**What to do.** None when it is rare; the session-ended event that follows says how the relay reconnects.

### discord 2004

`Gateway heartbeat not acknowledged; dropping the connection`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Find it:** `provider:discord id:2004`

**What it means.** Discord did not acknowledge the last heartbeat before the next was due, so the connection is a zombie: the relay closes it and reconnects.

**Why it happens.** The connection stalled: a half-open socket, a sleeping host, or network loss that the socket has not noticed yet.

**What to do.** None when it is rare. If it repeats, check for the host sleeping or a flaky network.

### discord 2005

`Undecodable {payload} from the gateway; {effect}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** discord
- **Fields:** `payload`, `effect`, `err`
- **Find it:** `provider:discord id:2005`

**What it means.** The gateway sent a payload the relay could not decode. The effect says what happened instead: a message or click dropped, a session that cannot resume.

**Why it happens.** Discord changed a payload's shape, or the frame was corrupted.

**What to do.** If it repeats, report it with the error: Tenant's gateway client needs updating.

### discord 2101

`Messages from {author} are coming too fast; told them to slow down`

- **Level:** warning · **Channel:** operational · **Task:** Message · **Log:** discord
- **Fields:** `author`, `channel`
- **Find it:** `provider:discord id:2101`

**What it means.** The relay dropped a message because its sender is over the relay's rate limit (about 6 messages in 30 seconds).

**Why it happens.** Someone is sending messages faster than the limit: a burst, a paste split into many messages, or a flood in a server.

**What to do.** Wait and send again. If it is a flood from a server member, remove the bot from that server or restrict who can mention it.

### discord 2102

`Discord rate-limited a {method} on {resource}; retry after {retry_after}`

- **Level:** warning · **Channel:** operational · **Task:** Delivery · **Log:** discord
- **Fields:** `method`, `resource`, `retry_after`
- **Find it:** `provider:discord id:2102`

**What it means.** Discord refused a request with 429 Too Many Requests. The request is not retried; the event after it says what failed.

**Why it happens.** The bot sent too many requests in a short time: a long answer in many chunks, a burst of approval cards, or another program using the same bot token.

**What to do.** None when it is rare. If it repeats, make sure no other program uses this bot's token.

### discord 2103

`An attachment could not be downloaded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Message · **Log:** discord
- **Fields:** `file`, `err` (sensitive, masked: `file`)
- **Find it:** `provider:discord id:2103`

**What it means.** A file the operator sent could not be saved to the relay inbox; the turn goes ahead without it and the operator is told.

**Why it happens.** Discord's CDN link expired or failed, the file is bigger than it claimed, or the inbox folder could not be written.

**What to do.** Send the file again. If it repeats, check free disk space and the permissions of <data>/relay-inbox.

### discord 2104

`The relay inbox retention sweep is incomplete: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Relay inbox · **Log:** discord
- **Fields:** `dir`, `failures`, `err`
- **Find it:** `provider:discord id:2104`

**What it means.** Files in the relay inbox past their retention (privacy.retention_days.relay_inbox) could not all be deleted, so they are kept longer than configured.

**Why it happens.** The inbox folder or a file in it could not be read or deleted: permissions, a file held open, or a disk error.

**What to do.** Check the permissions of <data>/relay-inbox and delete the old files by hand if needed. The sweep runs again with the first attachment after the relay restarts.

### discord 2105

`Messages missed in channel {channel} could not be fetched: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Message · **Log:** discord
- **Fields:** `channel`, `err`
- **Find it:** `provider:discord id:2105`

**What it means.** After a new gateway session the relay could not read a DM channel back, so a message sent while Tenant was down may stay unanswered (TEN-499).

**Why it happens.** Discord refused or did not answer the read within 10 seconds: the network, a rate limit, or the bot lost access to the channel.

**What to do.** Check the host's network, or send the message again. The next new session tries again from the same cursor.

### discord 2201

`Approval card fell back to {fallback} in channel {channel}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** discord
- **Fields:** `fallback`, `channel`, `err`
- **Find it:** `provider:discord id:2201`

**What it means.** Discord rejected an approval card, so the relay posted it in a simpler form: legacy buttons, or a text prompt the operator answers with APPROVE-<nonce> or deny.

**Why it happens.** Discord did not accept the card's layout (an older API surface, a missing permission), or could not be reached.

**What to do.** None when it is rare; the prompt still reached the operator. If every card falls back, set relay.card_style to legacy; if the text prompt fails too, the action is denied when the card times out.

### discord 2202

`Approval for {action} denied: no operator channel to post the card in`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** discord
- **Fields:** `action`
- **Find it:** `provider:discord id:2202`

**What it means.** A gated action was denied without asking, because the relay had no channel to ask the operator in.

**Why it happens.** The action came from a Discord-driven turn after the relay lost its channel, or the relay is not fully configured.

**What to do.** Turn the relay on (/relay on) with the operator set (/relay allow <id>), and ask again from Discord.

### discord 2203

`Approval card {message} could not be updated to {verdict}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** discord
- **Fields:** `message`, `verdict`, `err`
- **Find it:** `provider:discord id:2203`

**What it means.** An approval card was resolved, but its message in Discord still shows live buttons. The verdict applies anyway; a later click only gets a "resolved" reply.

**Why it happens.** Discord refused the edit: the message was deleted, the bot lost access to the channel, or the network failed.

**What to do.** None: the decision stands. Delete the stale card if it confuses.

### discord 2204

`A button click ({click}) could not be acknowledged: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** discord
- **Fields:** `click`, `err`
- **Find it:** `provider:discord id:2204`

**What it means.** Discord was not told that a button click was handled, so the clicker sees "This interaction failed". For a verdict click, the verdict still applies.

**Why it happens.** The acknowledgement missed Discord's 3-second window (a slow network or a busy host), or Discord rejected it.

**What to do.** None when it is rare. Check the card or the relay's reply to see what was decided.

## eval

Writes the `eval` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#eval-1001) | info | Run | `Eval run of {subset}, {tasks} tasks` |
| [1002](#eval-1002) | info | Task | `Eval task {task}` |
| [1003](#eval-1003) | info | Trend | `Eval trend: {subset} scored {overall}, {passed}/{total} passed` |
| [2001](#eval-2001) | warning | Task | `Eval task {task} was not graded ({class}): {reason}` |
| [2002](#eval-2002) | warning | Regression | `No eval baseline at {path}: regressions are not checked` |
| [2003](#eval-2003) | warning | Regression | `Eval {subset} regressed against its baseline: Δ {delta}, 95% CI upper bound {ci_high}` |
| [2004](#eval-2004) | warning | Regression | `Eval baseline {path} could not be read: {err}` |
| [2005](#eval-2005) | warning | Run | `Eval {record} was not saved: {err}` |
| [2006](#eval-2006) | warning | Schedule | `Schedule {value} is malformed and ignored: {effect}` |
| [3001](#eval-3001) | error | Task | `The route classifier panicked in an eval task: {panic}` |
| [3002](#eval-3002) | error | Run | `Eval {subset} was not scored: {ungraded} tasks were not graded and {graded} were ({classes})` |

### eval 1001

`Eval run of {subset}, {tasks} tasks`

- **Level:** info · **Channel:** operational · **Task:** Run · **Log:** eval
- **Fields:** `subset`, `tasks`, `overall`, `passed`, `failed`, `ungraded`, `skipped`
- **Find it:** `provider:eval id:1001`

**What it means.** An eval run: start, then stop with its overall score and counts, or fail when it was cancelled.

**Why it happens.** The nightly schedule (improve.eval_every or eval_at) came due, someone ran it now (the dashboard, /eval), `tenant eval` ran, or the soul nudge scored a candidate.

**What to do.** None. Compare overall across runs in the trend (`tenant eval --trend`); a regression is reported on its own (eval/2003).

### eval 1002

`Eval task {task}`

- **Level:** info · **Channel:** operational · **Task:** Task · **Log:** eval
- **Fields:** `task`, `category`, `mode`, `result`, `score`
- **Find it:** `provider:eval id:1002`

**What it means.** One task of an eval run: start, then stop with its result (pass, fail, ungraded or skipped) and score.

**Why it happens.** Its run reached it.

**What to do.** For a failing task, open its report in <data>/eval-artifacts, or run `tenant eval --baseline-diff` for the movers.

### eval 1003

`Eval trend: {subset} scored {overall}, {passed}/{total} passed`

- **Level:** info · **Channel:** operational · **Task:** Trend · **Log:** eval
- **Fields:** `subset`, `overall`, `passed`, `total`, `regressed`, `delta`, `artifact`
- **Find it:** `provider:eval id:1003`

**What it means.** A finished run's line was added to the trend (trend.jsonl), with its verdict against the baseline.

**Why it happens.** A nightly run finished, or `tenant eval --append-trend` ran.

**What to do.** None. `tenant eval --trend` shows the series.

### eval 2001

`Eval task {task} was not graded ({class}): {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Task · **Log:** eval
- **Fields:** `task`, `class`, `reason`
- **Find it:** `provider:eval id:2001`

**What it means.** A task was left out of the score because the harness, the model provider or the Quality model failed, not the agent.

**Why it happens.** class says which: harness (the task's agent couldn't be built), quota, endpoint, ratelimit or provider (the model), or judge (the Quality model, the grader, was unusable after its retry).

**What to do.** Fix the named piece (a provider's quota or endpoint, the Quality model) and run again. Many ungraded tasks make a run's score unreliable.

### eval 2002

`No eval baseline at {path}: regressions are not checked`

- **Level:** warning · **Channel:** operational · **Task:** Regression · **Log:** eval
- **Fields:** `path`
- **Find it:** `provider:eval id:2002`

**What it means.** A run finished with no baseline to compare against, so the regression gate is off.

**Why it happens.** No baseline was ever captured, or it lives somewhere the run doesn't look.

**What to do.** Capture one from a good run: `tenant eval --baseline-from <data>/eval-artifacts/eval-<time>.json`.

### eval 2003

`Eval {subset} regressed against its baseline: Δ {delta}, 95% CI upper bound {ci_high}`

- **Level:** warning · **Channel:** operational · **Task:** Regression · **Log:** eval
- **Fields:** `subset`, `delta`, `ci_high`, `overall`, `artifact`
- **Find it:** `provider:eval id:2003`

**What it means.** A run scored worse than its baseline, beyond chance (the paired bootstrap's 95% interval is below zero).

**Why it happens.** A change to the prompt, the model, routing, the tools or memory made the agent worse, or the environment lost something tasks need.

**What to do.** Run `tenant eval --baseline-diff` to see which tasks moved and why; fix the cause, or capture a new baseline if the change is intended.

### eval 2004

`Eval baseline {path} could not be read: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Regression · **Log:** eval
- **Fields:** `path`, `err`
- **Find it:** `provider:eval id:2004`

**What it means.** The baseline exists but doesn't parse, so this run has no regression verdict.

**Why it happens.** The file was edited by hand, truncated, or written by an incompatible version.

**What to do.** Capture it again: `tenant eval --baseline-from <a good artifact>`.

### eval 2005

`Eval {record} was not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Run · **Log:** eval
- **Fields:** `record`, `path`, `err`
- **Find it:** `provider:eval id:2005`

**What it means.** A run finished, but its report artifact or its trend line didn't reach <data>/eval-artifacts.

**Why it happens.** The data directory is full, unwritable or locked.

**What to do.** Check the data directory's free space and permissions. The run's scores are still in this log (eval/1001).

### eval 2006

`Schedule {value} is malformed and ignored: {effect}`

- **Level:** warning · **Channel:** operational · **Task:** Schedule · **Log:** eval
- **Fields:** `value`, `effect`, `err`
- **Find it:** `provider:eval id:2006`

**What it means.** An eval cadence setting didn't parse, so it was ignored rather than guessed at.

**Why it happens.** improve.eval_at is not HH:MM, or an improve.*_every duration is not like 24h.

**What to do.** Set it again with /eval every <duration> or /eval at HH:MM (applies live), or fix it in config.json.

### eval 3001

`The route classifier panicked in an eval task: {panic}`

- **Level:** error · **Channel:** operational · **Task:** Task · **Log:** eval
- **Fields:** `panic`, `stack`
- **Find it:** `provider:eval id:3001`

**What it means.** A bug in the route classifier was caught while a route task measured it; that sample counts as a failed classification.

**Why it happens.** A programming error in the classifier.

**What to do.** Report it with the stack. The rest of the run goes on.

### eval 3002

`Eval {subset} was not scored: {ungraded} tasks were not graded and {graded} were ({classes})`

- **Level:** error · **Channel:** operational · **Task:** Run · **Log:** eval
- **Fields:** `subset`, `ungraded`, `graded`, `classes`, `artifact`
- **Find it:** `provider:eval id:3002`

**What it means.** A run finished with more than a third as many tasks ungraded as graded. Its overall is the score of the few tasks that needed no grader, so it says nothing about the agent: the Quality page shows the run as not scored and leaves it off the chart.

**Why it happens.** The Quality model could not be reached or does not serve the model named (classes says judge or judge-provider), or the model provider was down or out of quota for most of the run.

**What to do.** Read one of the run's eval/2001 events for the reason. For the Quality model, set it again on the Quality page or with /eval model set: a model that does not answer is refused there. Then run a check.

## fleet

Writes the `fleet` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#fleet-1) | info | Listener | `Fleet port on {addr}` |
| [2](#fleet-2) | info | Listener | `The fleet is held by another Tenant ({holder}); this one serves no machine` |
| [3](#fleet-3) | info | Memory | `The machines' memory is open` |
| [1001](#fleet-1001) | info | Setup | `This Tenant became a fleet master` |
| [1002](#fleet-1002) | info | Setup | `Fleet machine {name}: {change}` |
| [1003](#fleet-1003) | info | Setup | `Machine {name} enrolled from {remote} with its one-time code` |
| [1004](#fleet-1004) | info | Setup | `Removed machine {name} was told to wipe itself, and its record is deleted` |
| [1101](#fleet-1101) | info | Link | `Machine {name} connected from {remote}` |
| [1102](#fleet-1102) | info | Link | `Machine {name} disconnected: {why}` |
| [1103](#fleet-1103) | verbose | Link | `A connection from {remote} for {machine} did not become a link: {err}` |
| [1104](#fleet-1104) | info (retired) | Link | `Machine {name} is moving to a new certificate` |
| [1105](#fleet-1105) | info (retired) | Link | `Machine {name} moved to its new certificate` |
| [1201](#fleet-1201) | info | Call | `Call {tool} on {name}: {outcome}` |
| [1202](#fleet-1202) | info | Call | `The rest of call {call}'s result on {name} was read` |
| [1203](#fleet-1203) | info | Call | `A call of {tool} on {name} asks first: this turn has read from {read_from}` |
| [1204](#fleet-1204) | info | Call | `A note of this turn's work on {name} was kept for its memory` |
| [1205](#fleet-1205) | info | Call | `This turn's work went into the memory of {hosts}` |
| [1206](#fleet-1206) | info | Call | `A call to {name} waited {waited} for the machine's update to {to}` |
| [1301](#fleet-1301) | info | Update | `Update of {name}: {line}` |
| [1302](#fleet-1302) | info | Update | `Rollout of {version} to {machines} machines` |
| [1303](#fleet-1303) | info | Update | `Rollout: {name} {status}` |
| [1401](#fleet-1401) | info | Memory | `Memory of machine {machine} was {what} a copy (generation {generation})` |
| [1402](#fleet-1402) | info | Memory | `A forget was applied to the memory of machine {machine}` |
| [1403](#fleet-1403) | info | Memory | `A forget was applied again to the memory of machine {machine}, rebuilt from an older copy` |
| [1404](#fleet-1404) | info | Memory | `Machine {machine} dropped the copies of its memory older than a forget` |
| [1405](#fleet-1405) | info | Memory | `Forgets with nothing left to do were dropped from the record` |
| [1406](#fleet-1406) | info | Memory | `The inventory of machine {machine} was recorded in its memory` |
| [1407](#fleet-1407) | info | Memory | `The memory of revoked machine {machine} was deleted` |
| [1408](#fleet-1408) | info | Memory | `The memory of removed machine {machine} was moved to {dir}` |
| [1409](#fleet-1409) | info | Memory | `Memory of machine {machine} is {state}: {detail}` |
| [1501](#fleet-1501) | info | Jobs | `Machine {name} holds its scheduled jobs: {jobs}` |
| [2001](#fleet-2001) | warning | Listener | `Fleet port: {err}` |
| [2002](#fleet-2002) | warning | Listener | `Could not record who holds the fleet: {err}` |
| [2003](#fleet-2003) | warning | Memory | `The machines' memory is unavailable: {why}` |
| [2101](#fleet-2101) | warning | Setup | `Enrollment from {remote} refused: {reason}` |
| [2102](#fleet-2102) | warning | Setup | `Machine {name} was not confirmed: {reason}` |
| [2103](#fleet-2103) | warning | Setup | `Removed machine {name} cannot wipe itself: its Tenant is too old. It is revoked` |
| [2111](#fleet-2111) | warning | Link | `Machine {name} sent what the link does not allow: {what}` |
| [2112](#fleet-2112) | warning | Link | `What machine {name} reports about itself was not recorded: {err}` |
| [2113](#fleet-2113) | warning | Link | `Machine {name} did not take the master's addresses: {err}` |
| [2114](#fleet-2114) | warning (retired) | Link | `Machine {name} was not moved to a new certificate: {err}` |
| [2201](#fleet-2201) | warning | Call | `This turn's work on machine {host} did not go into its memory: {err}` |
| [2202](#fleet-2202) | warning | Call | `A call of {tool} to {name} was not made: {reason}` |
| [2203](#fleet-2203) | warning | Call | `A picture from {name} did not reach the model: {why}` |
| [2204](#fleet-2204) | warning | Call | `A command asked to go around the fleet to {name} by {program}: {outcome}` |
| [2301](#fleet-2301) | warning | Update | `Update of {name} {stage}: {line}` |
| [2302](#fleet-2302) | warning | Update | `The rollout started {started} was cut short when this Tenant stopped` |
| [2401](#fleet-2401) | warning | Memory | `The fleet key is held in memory that is not locked against the swap file: {why}` |
| [2402](#fleet-2402) | warning | Memory | `The memory of machine {machine} could not be written out: {err}` |
| [2403](#fleet-2403) | warning | Memory | `The machines' memory did not close cleanly: {err}` |
| [2404](#fleet-2404) | warning | Memory | `No new generation of the memory of machine {machine}: {err}` |
| [2405](#fleet-2405) | warning | Memory | `The memory of machine {machine} needs the recovery key` |
| [2406](#fleet-2406) | warning | Memory | `Machine {machine}'s copy of its memory did not come whole (generation {generation}): {err}` |
| [2407](#fleet-2407) | warning | Memory | `Machine {machine}'s copy of its memory did not verify (generation {generation}): {err}` |
| [2408](#fleet-2408) | warning | Memory | `The memory of machine {machine} and the master's copy diverged; the machine's stands` |
| [2409](#fleet-2409) | warning | Memory | `The rebuilt memory of machine {machine} was not re-embedded: {err}` |
| [2410](#fleet-2410) | warning | Memory | `The record of forgets cannot be read; it was moved aside to {file}` |
| [2411](#fleet-2411) | warning | Memory | `A forget could not be recorded: {err}` |
| [2412](#fleet-2412) | warning | Memory | `A forget could not be applied again to the rebuilt memory of machine {machine}: {err}` |
| [2413](#fleet-2413) | warning | Memory | `Machine {machine} was not told to drop its older copies after a forget: {err}` |
| [2414](#fleet-2414) | warning | Memory | `A forget left for the machines' memory cannot be read; it was moved aside to {file}` |
| [2415](#fleet-2415) | warning | Memory | `The memory of machine {machine} could not be compared: {detail}` |
| [2501](#fleet-2501) | warning | Jobs | `Machine {name} did not take its scheduled jobs: {why}` |
| [2502](#fleet-2502) | warning | Jobs | `Machine {name} started its record of job results over` |
| [2503](#fleet-2503) | warning | Jobs | `Machine {name} dropped {count} job results before it could report them` |
| [2504](#fleet-2504) | warning | Jobs | `A job result from machine {name} was not recorded: {why}` |
| [3001](#fleet-3001) | error | Listener | `Fleet port on {addr} did not start: {err}` |
| [3101](#fleet-3101) | error | Setup | `A spent enrollment code for {name} was presented again from {remote}` |
| [5001](#fleet-5001) | info | Setup | `The addresses machines dial are now {addresses}` |
| [5002](#fleet-5002) | info | Setup | `Turns from the {relay} relay may {state} the fleet` |
| [5003](#fleet-5003) | info | Setup | `Fleet {what}: {change}` |
| [5004](#fleet-5004) | info | Setup | `Computer use on {name} switched {state} from the master, {by}` |
| [5005](#fleet-5005) | info | Setup | `macOS on {name} was asked to allow computer use, from the master, {by}` |

### fleet 1

`Fleet port on {addr}`

- **Level:** info · **Channel:** operational · **Task:** Listener · **Log:** fleet
- **Fields:** `addr`, `role`
- **Find it:** `provider:fleet id:1`

**What it means.** This process holds the fleet and its port is open for the fleet's machines: start, then stop with its uptime when the process stops, the fleet's identity goes, or the port moves.

**Why it happens.** This Tenant is a fleet master (tenant fleet init, /fleet init or the Fleet page's Set up the fleet) and no other Tenant process on the same config holds the fleet. role is serve or tui.

**What to do.** None. A terminal app holds the fleet only while it is open: run tenant serve as a service for machines that should stay connected.

### fleet 2

`The fleet is held by another Tenant ({holder}); this one serves no machine`

- **Level:** info · **Channel:** operational · **Task:** Listener · **Log:** fleet
- **Fields:** `holder`
- **Find it:** `provider:fleet id:2`

**What it means.** Another Tenant process on the same config directory holds the fleet's links, so this one opened no port. It can still list machines and change the fleet; calls to machines are made by the holder.

**Why it happens.** tenant serve and a terminal app run on the same config at once: the first to start holds the fleet.

**What to do.** None when intended. To move the fleet here, stop the other process.

### fleet 3

`The machines' memory is open`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machines`
- **Find it:** `provider:fleet id:3`

**What it means.** The process that holds the fleet opened the fleet key and the machines' memory, so each machine's memory is kept and compared with its own copy from now on.

**Why it happens.** The fleet has a fleet key and a recovery key, and this process holds the fleet.

**What to do.** None.

### fleet 1001

`This Tenant became a fleet master`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `certificate`, `listen`, `addresses`
- **Find it:** `provider:fleet id:1001`

**What it means.** This Tenant now has a fleet: its certificate and fleet key were made. Its port opens within a few seconds in the running Tenant.

**Why it happens.** tenant fleet init or enroll, /fleet init in the terminal app, or Set up the fleet on the dashboard's Fleet page (surface says which).

**What to do.** Add a machine: tenant fleet enroll <name>, /fleet enroll, or Add machine on the Fleet page. Make the recovery key at a terminal if init did not.

### fleet 1002

`Fleet machine {name}: {change}`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `change`, `detail`
- **Find it:** `provider:fleet id:1002`

**What it means.** The operator changed the fleet: change is code issued, confirmed, renamed, revoked, settings copied again, and the like. The same change is in the Security log (security/4323) with who made it.

**Why it happens.** tenant fleet enroll, confirm, rename, revoke or permissions --from; the same in the terminal app; or the dashboard's Fleet page.

**What to do.** None when intended.

### fleet 1003

`Machine {name} enrolled from {remote} with its one-time code`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `remote`, `certificate`
- **Find it:** `provider:fleet id:1003`

**What it means.** A machine spent its one-time code and is now pending: it shows six digits on its own screen and the master will not call it until they are typed here.

**Why it happens.** The line from tenant fleet enroll (or Add machine) was pasted on the machine.

**What to do.** Compare the six digits on the machine's own screen, then tenant fleet confirm <name>, /fleet confirm, or the Fleet page in a browser on this computer.

### fleet 1004

`Removed machine {name} was told to wipe itself, and its record is deleted`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `remote`
- **Find it:** `provider:fleet id:1004`

**What it means.** A machine the operator removed dialed, and was answered that it is removed. Its child deletes its fleet key, child.json, the copies of its memory, its audit log, its working files and its own service, and leaves the Tenant binary. The master's record of it is gone.

**Why it happens.** tenant fleet remove, /fleet remove or Remove and wipe on the Fleet page, and then the machine's next dial: within seconds if it was online, else when it next starts.

**What to do.** None. To use the machine again, enroll it again: it is a new machine to the fleet.

### fleet 1101

`Machine {name} connected from {remote}`

- **Level:** info · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `remote`, `link`
- **Find it:** `provider:fleet id:1101`

**What it means.** A machine's link to the master is up. A confirmed machine can be called from now on; a pending one only waits. link is the link version it speaks.

**Why it happens.** The machine's Tenant child started, or its network came back.

**What to do.** None.

### fleet 1102

`Machine {name} disconnected: {why}`

- **Level:** info · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `remote`, `why`
- **Find it:** `provider:fleet id:1102`

**What it means.** A machine's link ended. Calls in flight on it end with their outcome unknown, and it cannot be called until it connects again.

**Why it happens.** The machine stopped or restarted, its network dropped, it connected again (the older link is given up), or the master closed the link: a revoke, a pause, or its own shutdown.

**What to do.** None when expected. A machine that keeps dropping: read why, and tenant child status on the machine.

### fleet 1103

`A connection from {remote} for {machine} did not become a link: {err}`

- **Level:** verbose · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `machine`, `remote`, `err`
- **Find it:** `provider:fleet id:1103`

**What it means.** A machine reached the fleet port with its certificate, and the connection ended before the link was set up.

**Why it happens.** The machine went away mid-handshake, or something between the two closed the connection.

**What to do.** None: the machine tries again by itself.

### fleet 1104

`Machine {name} is moving to a new certificate`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `certificate`
- **Find it:** `provider:fleet id:1104`

**What it means.** A machine enrolled before Tenant moved to ML-DSA-87 certificates sent the new certificate it has made for itself, and the master pinned it beside the old one. The machine connects again with it by itself.

**Why it happens.** The machine's Tenant was updated to one that knows the new certificates, and it connected with its old one.

**What to do.** None. Until it has moved, the machine can be updated and nothing else.

### fleet 1105

`Machine {name} moved to its new certificate`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `certificate`
- **Find it:** `provider:fleet id:1105`

**What it means.** A machine connected with the new certificate it had sent, and the master dropped the old one. The machine is on ML-DSA-87 from now on and can be called again.

**Why it happens.** The step after the machine sent its new certificate.

**What to do.** None.

### fleet 1201

`Call {tool} on {name}: {outcome}`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `tool`, `what`, `call`, `origin`, `agent`, `outcome`, `took`, `audit`, `pictures`
- **Find it:** `provider:fleet id:1201`

**What it means.** The agent made one tool call on a fleet machine. what is the command, the path or the process the call acts on, cut to 300 bytes (never a file's content; the turn's own record has the whole arguments). host is the machine's id, origin where the turn came from, and audit the hash of the record the machine wrote of the same call in its own audit log, so the two logs can be laid side by side. pictures is how many pictures the answer carried (a look at the machine's screen); the machine's audit record has each one's size and SHA-256. agent is the agent that made the call: the main agent, a scheduled job's agent, or a sub-agent by its id (the last 64 bytes of it, in letters, digits and - _ . : @). A machine on this version writes the same name in its audit record, as by.

**Why it happens.** A turn used one of the fleet tools on this machine, and the machine's approval settings let it.

**What to do.** None. For a call that was not done or a tool that failed, outcome says why, in the machine's words.

### fleet 1202

`The rest of call {call}'s result on {name} was read`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `call`, `origin`, `agent`, `audit`
- **Find it:** `provider:fleet id:1202`

**What it means.** The agent read a further page of a call's result that the machine kept for it. agent is the agent that read it.

**Why it happens.** A call returned more than one answer holds, and the turn asked for the rest.

**What to do.** None.

### fleet 1203

`A call of {tool} on {name} asks first: this turn has read from {read_from}`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `tool`, `read_from`
- **Find it:** `provider:fleet id:1203`

**What it means.** A call that would have run without asking is asked about instead, because earlier in the same turn the agent read from another machine: what one machine said must not steer work on the next without the operator seeing it.

**Why it happens.** One turn touched more than one machine, and this call is not a read.

**What to do.** Answer the approval card. To avoid it, keep a turn to one machine.

### fleet 1204

`A note of this turn's work on {name} was kept for its memory`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `origin`, `agent`
- **Find it:** `provider:fleet id:1204`

**What it means.** The agent wrote a fact about a machine into the memory kept for that machine. Nothing was sent to the machine, so its audit log has no record of it. agent is the agent that wrote it.

**Why it happens.** The agent used fleet_note.

**What to do.** None.

### fleet 1205

`This turn's work went into the memory of {hosts}`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `hosts`
- **Find it:** `provider:fleet id:1205`

**What it means.** After a turn that worked on fleet machines, what it did on each was written into that machine's memory. A machine it could not be written for has its own event (fleet/2201).

**Why it happens.** A turn made calls on one or more machines.

**What to do.** None.

### fleet 1206

`A call to {name} waited {waited} for the machine's update to {to}`

- **Level:** info · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `name`, `machine`, `to`, `waited`
- **Find it:** `provider:fleet id:1206`

**What it means.** A call for a machine that was applying an update was kept back, unsent, until the machine said how the update went or the wait's limit passed. It was then made as any call is.

**Why it happens.** A turn called a machine between the moment it said it was applying an update and its first link after it: the machine restarts into the new version in between, and a call sent then would have ended with the process that had it.

**What to do.** None. A wait of several minutes means the machine did not say how its update went: tenant fleet show NAME says where it stands.

### fleet 1301

`Update of {name}: {line}`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** fleet
- **Fields:** `name`, `machine`, `stage`, `line`, `from`, `to`
- **Find it:** `provider:fleet id:1301`

**What it means.** A step of sending a machine a newer Tenant over its link: fetching the release, sending it, the machine applying it, done. stage is fetching, sending, applying or done.

**Why it happens.** tenant fleet update, or Update this machine on the Fleet page.

**What to do.** None.

### fleet 1302

`Rollout of {version} to {machines} machines`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** fleet
- **Fields:** `version`, `machines`, `limit`, `names`, `done`, `skipped`, `failed`, `not_started`, `stopped`
- **Find it:** `provider:fleet id:1302`

**What it means.** A rollout: start with the version it aims at, its machines and how many are updated at once; stop with how many ended done, skipped, failed and never started, and in stopped why it ended early when it did. It fails when a machine's update failed or was rolled back, which stops the rollout there.

**Why it happens.** Update selected or Update all on the dashboard's Update page. (tenant fleet update --all and --group update one machine after the other and are not rollouts.)

**What to do.** None for a stop. For a failure, read the failing machine's update (fleet/2301), then start a new rollout: it sends nothing to a machine that already runs the version.

### fleet 1303

`Rollout: {name} {status}`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** fleet
- **Fields:** `name`, `machine`, `status`, `reason`
- **Find it:** `provider:fleet id:1303`

**What it means.** How one machine of a rollout ended: done, skipped (its update was refused, at the start or by the machine), rolled_back, failed, or not_started (the rollout stopped before its turn). reason is the line that says why.

**Why it happens.** The rollout reached the machine, or stopped before it did.

**What to do.** None for done. For the rest, reason says what to put right before the next rollout.

### fleet 1401

`Memory of machine {machine} was {what} a copy (generation {generation})`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `what`, `generation`, `aside`
- **Find it:** `provider:fleet id:1401`

**What it means.** The master's copy of a machine's memory was rebuilt from, or replaced by, the copy the machine holds. The other way, a new generation reaching the machine, is the state changing to in_step (fleet/1409).

**Why it happens.** The machine connected, or the regular comparison ran, and the machine's copy was the one to keep.

**What to do.** None.

### fleet 1402

`A forget was applied to the memory of machine {machine}`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `removed`, `generation`
- **Find it:** `provider:fleet id:1402`

**What it means.** Something the operator asked to be forgotten was removed from a machine's memory, and a new generation of it was made.

**Why it happens.** A forget on the master that also names what a machine remembers.

**What to do.** None.

### fleet 1403

`A forget was applied again to the memory of machine {machine}, rebuilt from an older copy`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `from`
- **Find it:** `provider:fleet id:1403`

**What it means.** A machine's memory was rebuilt from a copy made before a forget, so the forget was applied to it again: what was forgotten stays forgotten.

**Why it happens.** The master's copy was lost or replaced, and the machine's older copy took its place.

**What to do.** None.

### fleet 1404

`Machine {machine} dropped the copies of its memory older than a forget`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `kept`
- **Find it:** `provider:fleet id:1404`

**What it means.** After a forget, the machine deleted the older encrypted copies of its memory it still held, which contained what was forgotten.

**Why it happens.** A forget was applied and the machine was told the oldest generation it may keep.

**What to do.** None.

### fleet 1405

`Forgets with nothing left to do were dropped from the record`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `dropped`, `left`
- **Find it:** `provider:fleet id:1405`

**What it means.** Entries in the master's record of forgets that every machine has applied, and no older copy can undo, were removed.

**Why it happens.** Routine upkeep of the record.

**What to do.** None.

### fleet 1406

`The inventory of machine {machine} was recorded in its memory`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`
- **Find it:** `provider:fleet id:1406`

**What it means.** What a machine reports about itself was written into its memory, so the agent knows the machine it is working on.

**Why it happens.** The machine connected, or what it reports changed.

**What to do.** None.

### fleet 1407

`The memory of revoked machine {machine} was deleted`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`
- **Find it:** `provider:fleet id:1407`

**What it means.** A machine was revoked with its record deleted, and the master's copy of its memory was removed.

**Why it happens.** tenant fleet revoke --delete-scheme, /fleet revoke delete, or Delete its record on the Fleet page.

**What to do.** None when intended. It cannot be brought back.

### fleet 1408

`The memory of removed machine {machine} was moved to {dir}`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `dir`
- **Find it:** `provider:fleet id:1408`

**What it means.** A machine was removed, and the master's copy of its memory was moved out of the fleet's memory into the archive folder, still encrypted to the fleet key and the recovery key. No machine reads it there.

**Why it happens.** tenant fleet remove, /fleet remove or Remove and wipe on the Fleet page.

**What to do.** None. Delete the folder when you no longer want the memory kept.

### fleet 1409

`Memory of machine {machine} is {state}: {detail}`

- **Level:** info · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `state`, `detail`
- **Find it:** `provider:fleet id:1409`

**What it means.** Where a machine's memory stands changed, as the Fleet page's memory column shows it. in_step: the machine holds the master's newest generation (the master sent it, or nothing had changed). behind: the master has a generation the machine does not hold yet, and detail says why: the machine is offline, or the copy could not be sent or fetched.

**Why it happens.** The master made a new generation (a turn worked on the machine, a note, a forget), the machine connected, or the regular comparison ran.

**What to do.** None for in_step. behind puts itself right when the machine is next online; if it stays, read detail.

### fleet 1501

`Machine {name} holds its scheduled jobs: {jobs}`

- **Level:** info · **Channel:** operational · **Task:** Jobs · **Log:** fleet
- **Fields:** `name`, `machine`, `jobs`, `enabled`
- **Find it:** `provider:fleet id:1501`

**What it means.** A machine took the scheduled jobs its master has for it, after they changed or after this Tenant started. It runs them by its own clock from now on, link or no link, and keeps each result until the master has it. jobs is how many, enabled how many of them are on.

**Why it happens.** A job on the machine was added, changed, turned on or off or removed; the switch for jobs that make changes was turned; or this Tenant started.

**What to do.** None.

### fleet 2001

`Fleet port: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Listener · **Log:** fleet
- **Fields:** `err`
- **Find it:** `provider:fleet id:2001`

**What it means.** Go's HTTP server reported a problem on the fleet port that it handled on its own, most often a TLS handshake that was refused.

**Why it happens.** Something that is not one of the fleet's machines connected to the port, or a machine presented a certificate the master does not know.

**What to do.** None for the odd one. Many from an address you don't know mean the port is being probed: keep it off public networks.

### fleet 2002

`Could not record who holds the fleet: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Listener · **Log:** fleet
- **Fields:** `err`
- **Find it:** `provider:fleet id:2002`

**What it means.** This process holds the fleet, but could not write down that it does. Other processes then cannot say which process holds it.

**Why it happens.** The config directory is not writable, or its disk is full.

**What to do.** Check the config directory's permissions and free space.

### fleet 2003

`The machines' memory is unavailable: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `why`
- **Find it:** `provider:fleet id:2003`

**What it means.** The fleet works, but no machine's memory is kept or read in this process. It is tried again when the fleet's keys change.

**Why it happens.** The fleet has no recovery key yet, its fleet key is missing or does not open, or another process holds the memory.

**What to do.** For a missing recovery key, run tenant fleet init (or /fleet init) at a terminal and save the identity it shows. Otherwise read why.

### fleet 2101

`Enrollment from {remote} refused: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `reason`, `remote`, `name`, `machine`
- **Find it:** `provider:fleet id:2101`

**What it means.** The fleet's enroll endpoint turned an attempt away, and nothing was added. The audit record is security/4321.

**Why it happens.** A code that was mistyped or has expired, a machine enrolled twice, or something on the network probing the fleet port.

**What to do.** For a machine of yours, make a new code with tenant fleet enroll. Many from an address you don't know mean someone is guessing.

### fleet 2102

`Machine {name} was not confirmed: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `reason`
- **Find it:** `provider:fleet id:2102`

**What it means.** A confirmation of a pending machine was refused, and it stays pending. The audit record is security/4324.

**Why it happens.** The six digits typed were not the ones the machine shows, or the machine is not waiting to be confirmed.

**What to do.** Read the six digits from the machine's own screen and try again. If they never match, the pending machine is not yours: revoke it.

### fleet 2103

`Removed machine {name} cannot wipe itself: its Tenant is too old. It is revoked`

- **Level:** warning · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`
- **Find it:** `provider:fleet id:2103`

**What it means.** A machine the operator removed dialed with a Tenant from before a child could be told to wipe itself. It was told it is revoked, so it stops dialing, and it keeps its files. Its record stays, as a revoked machine's.

**Why it happens.** The machine was not updated before it was removed.

**What to do.** On the machine, in an elevated terminal: tenant child uninstall, then delete what it says it kept. On the master, delete the machine's record by its id: tenant fleet revoke <id> --delete-scheme, or Delete its record on the Fleet page.

### fleet 2111

`Machine {name} sent what the link does not allow: {what}`

- **Level:** warning · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `what`
- **Find it:** `provider:fleet id:2111`

**What it means.** A machine sent a message a child never sends to its master, or more of them than the link takes, and it was dropped. A machine that keeps on is disconnected.

**Why it happens.** A machine running a different or modified Tenant, or one that has been taken over.

**What to do.** If it is not a version mismatch, treat the machine as compromised: tenant fleet revoke it.

### fleet 2112

`What machine {name} reports about itself was not recorded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `err`
- **Find it:** `provider:fleet id:2112`

**What it means.** A machine said what system, account, version and sandbox it has, and the master could not save it. The Fleet page and tenant fleet show keep showing what was recorded before.

**Why it happens.** fleet.json is not writable, or is locked by another process.

**What to do.** Check the config directory's permissions and free space.

### fleet 2113

`Machine {name} did not take the master's addresses: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `err`
- **Find it:** `provider:fleet id:2113`

**What it means.** The master sent a connected machine its current list of addresses and the machine did not acknowledge it. The machine keeps dialling the addresses it has.

**Why it happens.** The link dropped as the list was sent, or the machine runs a Tenant too old to take it.

**What to do.** None for a dropped link: the list is sent again when the machine connects. For an old Tenant, update the machine.

### fleet 2114

`Machine {name} was not moved to a new certificate: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** warning · **Channel:** operational · **Task:** Link · **Log:** fleet
- **Fields:** `name`, `machine`, `err`
- **Find it:** `provider:fleet id:2114`

**What it means.** A machine on its old certificate sent a new one and the master did not pin it. The machine stays on the old one, where it can be updated and nothing else, and tries again when it next connects.

**Why it happens.** What it sent is not an ML-DSA-87 certificate, is another machine's, or fleet.json could not be saved.

**What to do.** Read err. For a file that cannot be saved, check the config directory. If it keeps on, revoke the machine and enroll it again.

### fleet 2201

`This turn's work on machine {host} did not go into its memory: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `err`
- **Find it:** `provider:fleet id:2201`

**What it means.** The turn's notes about a machine could not be added to that machine's memory. The work was done; only the memory of it is missing.

**Why it happens.** The machine's memory is unavailable (no recovery key, or held by another process), or its store could not be written.

**What to do.** Check the Fleet page's memory column for the machine, and tenant doctor.

### fleet 2202

`A call of {tool} to {name} was not made: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `name`, `tool`, `origin`, `agent`, `reason`
- **Find it:** `provider:fleet id:2202`

**What it means.** The agent tried a fleet tool and was turned away before anything went to a machine. name is the machine as the agent named it, in quotes: it may be no machine of the fleet. agent is the agent that tried.

**Why it happens.** The machine is paused or waits to be confirmed, no machine has that name, the turn's origin is not opened for the fleet, the machine's settings do not let this origin reach it, the call was not approved, or another Tenant process holds the fleet's links.

**What to do.** None when intended. reason says which; an approval that was denied or timed out is in the Security log.

### fleet 2203

`A picture from {name} did not reach the model: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `tool`, `call`, `origin`, `why`
- **Find it:** `provider:fleet id:2203`

**What it means.** A tool on a fleet machine made a picture and the master's model was not shown it. The call was handed to the model as a failure whose first line says so, so the model does not take the picture as seen.

**Why it happens.** The tool that made the picture asks nobody before it runs (an image file read, a page's screenshot: a picture leaves a machine only with a call its master approved), the master or the machine runs a Tenant from before pictures travelled over the link, the picture could not be sized or was too large for one answer, the answer was read again later (a picture goes with a call's first answer only), or what arrived was not a whole png or jpeg of the size a model is given.

**What to do.** Read why. A tool that asks nobody: none, the picture stays on the machine by design. An older Tenant: update that side (tenant fleet update NAME for a machine). Too large: have the agent look at a smaller part of the screen. Something that is not a picture, from a machine that should send one: the machine runs a different or modified Tenant, as in fleet/2111.

### fleet 2204

`A command asked to go around the fleet to {name} by {program}: {outcome}`

- **Level:** warning · **Channel:** operational · **Task:** Call · **Log:** fleet
- **Fields:** `host`, `name`, `program`, `what`, `origin`, `agent`, `outcome`
- **Find it:** `provider:fleet id:2204`

**What it means.** The agent asked to run a command on this computer that opens ssh, scp or sftp to one of the fleet's machines, by its name, the address of its link or an alias from the ssh configuration. That is not a fleet call: the machine's audit log has no record of it, and the machine's pause, ceiling and approval settings do not apply to it. The operator is asked each time; outcome is approved or not approved, and approved is the answer to this request, not a sign that the command ran: the usual approval of a command comes after it. A command that opens several machines asks once and is recorded once for each. what is the command, scrubbed and cut to 300 bytes. With no host, Tenant could not tell whether the destination is one of the machines, and name is the destination as the command gave it: the fleet's machine list could not be read, the command brought ssh settings of its own (-F or ProxyCommand), ssh did not say where it goes, or the command works the destination out only when it runs (name then says that Tenant cannot read it).

**Why it happens.** The agent looked for another way onto a machine: its link was down, it was paused, or a sub-agent was told to use tools it did not have.

**What to do.** If it was not meant, take the SSH login the command used off this computer. The approval, with the whole command, is in the Security log.

### fleet 2301

`Update of {name} {stage}: {line}`

- **Level:** warning · **Channel:** operational · **Task:** Update · **Log:** fleet
- **Fields:** `name`, `machine`, `stage`, `line`, `from`, `to`
- **Find it:** `provider:fleet id:2301`

**What it means.** An update of a machine did not go through. stage is refused (it never started), failed, or rolled_back (the machine put its old version back because the new one did not reach the master within a minute).

**Why it happens.** The release could not be fetched or verified, the machine is offline or refuses the update under its own rule, the link dropped, or the new version did not start.

**What to do.** Read line. The machine runs what it ran before; tenant fleet update <name> tries again.

### fleet 2302

`The rollout started {started} was cut short when this Tenant stopped`

- **Level:** warning · **Channel:** operational · **Task:** Update · **Log:** fleet
- **Fields:** `started`, `version`, `machines`, `ended`, `interrupted`, `not_started`
- **Find it:** `provider:fleet id:2302`

**What it means.** The Tenant that ran a rollout stopped in the middle of it, and the rollout is not taken up again: it is closed where it stood. interrupted names the machines whose update was under way; how each went is its own update's record once it links again.

**Why it happens.** Tenant was restarted or updated itself while a rollout ran.

**What to do.** Give the interrupted machines a few minutes to link again, then start a new rollout: it sends nothing to a machine that already runs the version.

### fleet 2401

`The fleet key is held in memory that is not locked against the swap file: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `why`
- **Find it:** `provider:fleet id:2401`

**What it means.** While Tenant runs, the fleet key is in memory the system could write to its swap file. Tenant runs all the same.

**Why it happens.** This system or this account does not allow locking memory.

**What to do.** See tenant doctor. On Linux, raise the locked-memory limit for the account that runs Tenant.

### fleet 2402

`The memory of machine {machine} could not be written out: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `err`
- **Find it:** `provider:fleet id:2402`

**What it means.** The master could not save its copy of a machine's memory. What is in memory is still used, and it is tried again.

**Why it happens.** The data directory is not writable, or its disk is full.

**What to do.** Check the data directory's permissions and free space.

### fleet 2403

`The machines' memory did not close cleanly: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `err`
- **Find it:** `provider:fleet id:2403`

**What it means.** As this process let go of the fleet, a machine's memory could not be closed properly. The last changes to it may not be on disk.

**Why it happens.** A store could not be written as the process stopped.

**What to do.** Check the data directory's free space. The next comparison with the machine's own copy puts it right.

### fleet 2404

`No new generation of the memory of machine {machine}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `err`
- **Find it:** `provider:fleet id:2404`

**What it means.** The master could not make a new encrypted copy of a machine's memory to send it. The machine keeps the copies it has.

**Why it happens.** The memory could not be read, or the fleet key could not seal it.

**What to do.** Read err, and see tenant doctor's fleet checks.

### fleet 2405

`The memory of machine {machine} needs the recovery key`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`
- **Find it:** `provider:fleet id:2405`

**What it means.** The machine holds copies of its memory made under another fleet key, which this master cannot read. Nothing is overwritten until the operator brings the recovery identity.

**Why it happens.** This master was rebuilt from nothing or restored from a plain backup, so its fleet key is new.

**What to do.** tenant fleet recover <name>, with the recovery identity the first init showed.

### fleet 2406

`Machine {machine}'s copy of its memory did not come whole (generation {generation}): {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `generation`, `err`
- **Find it:** `provider:fleet id:2406`

**What it means.** The master asked a machine for its copy of its memory and did not get all of it. Nothing was replaced.

**Why it happens.** The link dropped during the transfer, or the machine's file is damaged.

**What to do.** None for a dropped link: it is asked again. If it repeats, check the machine's disk.

### fleet 2407

`Machine {machine}'s copy of its memory did not verify (generation {generation}): {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `generation`, `err`
- **Find it:** `provider:fleet id:2407`

**What it means.** A copy a machine sent back is not one this master made, or has been changed. It was not used.

**Why it happens.** The file on the machine was damaged or tampered with, or was made under another fleet key.

**What to do.** If the master was rebuilt, tenant fleet recover. Otherwise treat the machine's disk as suspect.

### fleet 2408

`The memory of machine {machine} and the master's copy diverged; the machine's stands`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `generation`, `aside`
- **Find it:** `provider:fleet id:2408`

**What it means.** Both the master's copy and the machine's copy of its memory moved on from the same generation. The machine's is kept, and the master's is set aside (aside says where) rather than deleted.

**Why it happens.** The master was restored from an older backup, or two masters wrote to one machine.

**What to do.** None if the machine's is right. To look at what was set aside, see the path in aside.

### fleet 2409

`The rebuilt memory of machine {machine} was not re-embedded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `err`
- **Find it:** `provider:fleet id:2409`

**What it means.** A machine's memory was rebuilt from its copy but its search vectors were not made again, so similarity recall on it is incomplete. It is tried again at the next comparison.

**Why it happens.** The embedding model is unreachable.

**What to do.** Check the embedding model (tenant doctor).

### fleet 2410

`The record of forgets cannot be read; it was moved aside to {file}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `file`, `err`
- **Find it:** `provider:fleet id:2410`

**What it means.** The master's record of what was forgotten on its machines is damaged. It was set aside and a new one started, so forgets made before are no longer applied again to a memory rebuilt from an older copy.

**Why it happens.** The file was cut short by a crash or a full disk, or edited by hand.

**What to do.** Keep the file that was set aside. Forget again anything that must stay forgotten.

### fleet 2411

`A forget could not be recorded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `err`
- **Find it:** `provider:fleet id:2411`

**What it means.** A forget was not written to the master's record, or the record was not saved. It is tried again.

**Why it happens.** The data directory is not writable, or its disk is full.

**What to do.** Check the data directory's permissions and free space.

### fleet 2412

`A forget could not be applied again to the rebuilt memory of machine {machine}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `err`
- **Find it:** `provider:fleet id:2412`

**What it means.** A machine's memory was rebuilt from a copy made before a forget, and the forget could not be applied to it again yet. It is tried again.

**Why it happens.** The machine's memory could not be written.

**What to do.** Check the data directory's free space. Until it succeeds, what was forgotten may be in that machine's memory again.

### fleet 2413

`Machine {machine} was not told to drop its older copies after a forget: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `err`
- **Find it:** `provider:fleet id:2413`

**What it means.** After a forget, the machine still holds older encrypted copies of its memory that contain what was forgotten. It is told at the next comparison.

**Why it happens.** The machine is offline, or the link dropped.

**What to do.** None: it is told when it connects. The copies are encrypted, and only the master can read them.

### fleet 2414

`A forget left for the machines' memory cannot be read; it was moved aside to {file}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `file`, `err`
- **Find it:** `provider:fleet id:2414`

**What it means.** tenant privacy forget left a request for the running Tenant to apply to its machines' memory, and the request cannot be read. It was set aside and nothing was forgotten on the machines.

**Why it happens.** The file was cut short, or was sealed under another fleet key.

**What to do.** Run the forget again: tenant privacy forget.

### fleet 2415

`The memory of machine {machine} could not be compared: {detail}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** fleet
- **Fields:** `machine`, `detail`
- **Find it:** `provider:fleet id:2415`

**What it means.** The master could not bring its copy of a machine's memory and the machine's own in step, and does not know where the two stand. Nothing was overwritten.

**Why it happens.** The master's copy cannot be read or is damaged with no copy left on either side, the machine's copy could not be rebuilt from, the machine's Tenant is too old to keep a copy, or the comparison did not settle.

**What to do.** Read detail. It is tried again every five minutes; for an old Tenant, update the machine.

### fleet 2501

`Machine {name} did not take its scheduled jobs: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Jobs · **Log:** fleet
- **Fields:** `name`, `machine`, `why`
- **Find it:** `provider:fleet id:2501`

**What it means.** This Tenant could not put its scheduled jobs for a machine on that machine, so the machine keeps the jobs it had before, or none. Logged once for each cause.

**Why it happens.** The machine runs a Tenant from before jobs on machines, could not write its audit record or its job file, or could not read a job's schedule or time zone.

**What to do.** For an older Tenant, update the machine (tenant fleet update). Otherwise read why; it is tried again every 30 seconds.

### fleet 2502

`Machine {name} started its record of job results over`

- **Level:** warning · **Channel:** operational · **Task:** Jobs · **Log:** fleet
- **Fields:** `name`, `machine`
- **Find it:** `provider:fleet id:2502`

**What it means.** A machine numbers the results of its scheduled jobs so that its master takes each one once. This machine began a new numbering: results it had not yet reported under the old one are lost, and its jobs are put back at once.

**Why it happens.** The machine's job file (child-jobs.json) was deleted, damaged or put back from an older copy, or the machine was given this master anew.

**What to do.** None for a machine that was reinstalled. Otherwise find out what changed the file on the machine.

### fleet 2503

`Machine {name} dropped {count} job results before it could report them`

- **Level:** warning · **Channel:** operational · **Task:** Jobs · **Log:** fleet
- **Fields:** `name`, `machine`, `count`
- **Find it:** `provider:fleet id:2503`

**What it means.** A machine keeps the results of its scheduled jobs until its master has them, the newest 1,024. It was out of reach for so long that older ones were dropped to make room. Those runs happened; their results are gone.

**Why it happens.** The link was down, or this Tenant was stopped, for longer than the machine's jobs take to make 1,024 results.

**What to do.** None. A job that runs every minute makes that many in 17 hours: schedule it less often, or keep the master reachable.

### fleet 2504

`A job result from machine {name} was not recorded: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Jobs · **Log:** fleet
- **Fields:** `name`, `machine`, `why`, `job`, `run`, `started`, `exit`
- **Find it:** `provider:fleet id:2504`

**What it means.** A machine reported a result that was not recorded as a run: it is for a job this Tenant does not have on that machine, or one of its values is out of range. It was dropped, and the machine told so, so it is not sent again.

**Why it happens.** The job was removed here while the machine was out of reach and ran there meanwhile; or the machine runs a different or modified Tenant.

**What to do.** None for a job you removed. A machine that reports jobs it was never given should be treated as compromised: tenant fleet revoke it.

### fleet 3001

`Fleet port on {addr} did not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Listener · **Log:** fleet
- **Fields:** `addr`, `err`
- **Find it:** `provider:fleet id:3001`

**What it means.** The fleet port could not be opened, so no machine can connect. It is tried again every few seconds; this is logged once per cause.

**Why it happens.** The address is in use, is not one of this computer's, or the fleet's identity file cannot be read.

**What to do.** Fix what the error names, or move the port: tenant fleet init --listen HOST:PORT. Nothing needs a restart.

### fleet 3101

`A spent enrollment code for {name} was presented again from {remote}`

- **Level:** error · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `remote`
- **Find it:** `provider:fleet id:3101`

**What it means.** A one-time code that already enrolled a machine was used a second time, and refused. Someone other than that machine has the code, or had it first. The audit record is security/4322.

**Why it happens.** The paste line was run on two machines, or the code leaked.

**What to do.** Check the pending machine before you confirm it: compare the six digits on its own screen. If in doubt, revoke it and enroll it again.

### fleet 5001

`The addresses machines dial are now {addresses}`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `addresses`
- **Find it:** `provider:fleet id:5001`

**What it means.** The list of host:port addresses a new code tells a machine to dial was replaced. Connected machines are told the new list over their links.

**Why it happens.** tenant fleet init --address, tenant fleet address add or remove, or Set up the fleet on the dashboard.

**What to do.** None when intended. A machine at another site needs an address it can reach.

### fleet 5002

`Turns from the {relay} relay may {state} the fleet`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `relay`, `state`
- **Find it:** `provider:fleet id:5002`

**What it means.** Whether a turn that came from a relay (Discord or iMessage) may use the fleet's tools at all was switched. state is reach or not reach.

**Why it happens.** tenant fleet relay or /fleet relay.

**What to do.** None when intended. It is off by default.

### fleet 5003

`Fleet {what}: {change}`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `what`, `change`, `detail`
- **Find it:** `provider:fleet id:5003`

**What it means.** A group of machines, or the defaults new machines start with, changed: what names which. No machine moved: a group's rules reach its members when it is applied, and the defaults when a machine is confirmed or copied again. The same change is in the Security log (security/4325) with who made it.

**Why it happens.** tenant fleet group, tenant fleet permissions --defaults set|unset|add|rm, /fleet group in the terminal app, or the dashboard's Fleet page.

**What to do.** None when intended. To lay a group's rules over its members: tenant fleet group apply <group>.

### fleet 5004

`Computer use on {name} switched {state} from the master, {by}`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `state`, `by`
- **Find it:** `provider:fleet id:5004`

**What it means.** The operator turned a machine's switch for computer use from the master. On, the master's agent may be shown that machine's screen and may click and type on it, each look and action still asked of the master; off, the machine serves no screen tool. The machine saved the switch in its own child.json and wrote the change in its audit log.

**Why it happens.** /fleet desktop in the terminal app, or Computer use on the machine's page of the dashboard. The same switch is turned on the machine itself with tenant child desktop.

**What to do.** None when intended. If it was not you, switch it off, and find out who has the master's terminal or dashboard.

### fleet 5005

`macOS on {name} was asked to allow computer use, from the master, {by}`

- **Level:** info · **Channel:** operational · **Task:** Setup · **Log:** fleet
- **Fields:** `name`, `machine`, `by`
- **Find it:** `provider:fleet id:5005`

**What it means.** The operator had a fleet Mac show macOS's own request for Screen & System Audio Recording and for Accessibility, and open System Settings at each list. Nothing is allowed until a person at that Mac switches Tenant on.

**Why it happens.** Ask on its screen, under Computer use on the machine's page of the dashboard, or computer use was switched on from the master while macOS did not allow both.

**What to do.** None. Reload the machine's page to see when both are on.

## imessage

Writes the `imessage` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#imessage-1) | info | Responder | `iMessage responder, polling every {interval}` |
| [1001](#imessage-1001) | info | Message | `Message {row} received ({bytes} bytes)` |
| [1002](#imessage-1002) | info | Turn | `iMessage turn` |
| [1003](#imessage-1003) | info | Delivery | `iMessage of {bytes} bytes` |
| [1004](#imessage-1004) | info | Observed | `Message {row} observed ({reason})` |
| [2001](#imessage-2001) | warning | Poll | `The responder cannot read new messages: {err}` |
| [9001](#imessage-9001) | verbose | Poll | `Poll for new iMessages` |

### imessage 1

`iMessage responder, polling every {interval}`

- **Level:** info · **Channel:** operational · **Task:** Responder · **Log:** imessage
- **Fields:** `interval`
- **Find it:** `provider:imessage id:1`

**What it means.** The iMessage responder: it polls Messages for new texts and answers them with the iMessage agent.

**Why it happens.** Start: /imessage on, or Tenant started with it on. Stop: /imessage off, or Tenant stopped.

**What to do.** None.

### imessage 1001

`Message {row} received ({bytes} bytes)`

- **Level:** info · **Channel:** operational · **Task:** Message · **Log:** imessage
- **Fields:** `row`, `bytes`, `from`, `chat`, `text` (sensitive, masked: `from`, `chat`, `text`)
- **Find it:** `provider:imessage id:1001`

**What it means.** The responder picked up a text that may drive the agent: an approval reply, or a message it will answer.

**Why it happens.** Someone on the allowlist (/imessage allow), or the operator, texted this Mac 1:1 over iMessage while the responder answers.

**What to do.** None. Every other text is recorded as observed, and this Mac's own are skipped without an event.

### imessage 1002

`iMessage turn`

- **Level:** info · **Channel:** operational · **Task:** Turn · **Log:** imessage
- **Fields:** `chat` (sensitive, masked: `chat`)
- **Find it:** `provider:imessage id:1002`

**What it means.** A turn of the iMessage agent, from the text that started it until its answer is ready. A fail is a turn that ended with an error; the texter is told to try again. A stopped responder's turn is not a fail.

**Why it happens.** An allowed handle texted a message that is not an approval reply.

**What to do.** On a fail, read the error and the turns log for the same trace.

### imessage 1003

`iMessage of {bytes} bytes`

- **Level:** info · **Channel:** operational · **Task:** Delivery · **Log:** imessage
- **Fields:** `bytes`, `chat` (sensitive, masked: `chat`)
- **Find it:** `provider:imessage id:1003`

**What it means.** The responder sending one iMessage: an answer, a busy or unavailable notice, or an approval prompt.

**Why it happens.** A fail is a text Messages did not send: osascript failed, Messages is not signed in, or Tenant lacks the Automation permission for Messages.

**What to do.** On a fail, open Messages and check it is signed in, and allow Tenant (or its terminal) under System Settings > Privacy & Security > Automation. The text is not retried.

### imessage 1004

`Message {row} observed ({reason})`

- **Level:** info · **Channel:** operational · **Task:** Observed · **Log:** imessage
- **Fields:** `row`, `reason`, `from`, `name`, `chat`, `text` (sensitive, masked: `from`, `name`, `chat`, `text`)
- **Find it:** `provider:imessage id:1004`

**What it means.** The responder read a text it will not answer. name is the sender's name in Contacts, when there is one. reason is passive (the responder only reads), not_allowed (the sender is not on the allowlist), group (group chats never drive) or not_imessage (SMS or RCS).

**Why it happens.** Anyone texted this Mac. Log alerts on the imessage log can act on it.

**What to do.** None. To let a sender drive the agent, /imessage allow them and /imessage respond.

### imessage 2001

`The responder cannot read new messages: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Poll · **Log:** imessage
- **Fields:** `err`
- **Find it:** `provider:imessage id:2001`

**What it means.** Polling Messages for new texts failed, so the responder is not answering. It keeps polling every few seconds and records this again only when the error changes.

**Why it happens.** Tenant lacks Full Disk Access (needed to read ~/Library/Messages/chat.db), the database is locked or moved, or the cursor could not be saved.

**What to do.** Grant Full Disk Access to Tenant (or its terminal) under System Settings > Privacy & Security, then /imessage off and on.

### imessage 9001

`Poll for new iMessages`

- **Level:** verbose · **Channel:** diagnostic · **Task:** Poll · **Log:** imessage
- **Find it:** `provider:imessage id:9001`

**What it means.** One poll of Messages for new texts, with how long it took.

**Why it happens.** The responder polls every few seconds while it is on.

**What to do.** None. A failed poll also records the responder's poll warning, once per error.

## improve

Writes the `improve` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#improve-1001) | info | Job run | `Self-improvement job {job}` |
| [1002](#improve-1002) | info | Job run | `{job}: {summary}` |
| [2001](#improve-2001) | warning | Job run | `{job}: {step} failed; the run went on: {err}` |
| [2002](#improve-2002) | warning | Consolidation | `Consolidation could not tell which facts are protected, so it may merge any of {facts} facts: {err}` |
| [2003](#improve-2003) | warning | Reflection | `Reflection wrote nothing: the synthesis failed: {err}` |
| [2004](#improve-2004) | warning | Reflection | `Reflection cut SME section {section} to {cap} tokens; it was about {tokens}` |
| [2005](#improve-2005) | warning | Soul nudge | `Soul nudge proposed nothing: the candidate could not be scored: {err}` |
| [2006](#improve-2006) | warning | Configuration | `improve.profile {profile} is not usable, so the jobs stay on the main model: {reason}` |

### improve 1001

`Self-improvement job {job}`

- **Level:** info · **Channel:** operational · **Task:** Job run · **Log:** improve
- **Fields:** `job`
- **Find it:** `provider:improve id:1001`

**What it means.** A self-improvement job ran: its start, then its stop with the duration, or its failure with the error.

**Why it happens.** The scheduler found it due (serve, or the TUI with self-improvement on), or the operator asked for a run.

**What to do.** None when it stops. On a failure, read the error, and the job's warnings under the same activity.

### improve 1002

`{job}: {summary}`

- **Level:** info · **Channel:** operational · **Task:** Job run · **Log:** improve
- **Fields:** `job`, `summary`, `changed`, `source_runs`
- **Find it:** `provider:improve id:1002`

**What it means.** What one run of a self-improvement job did. source_runs are the turns (runs.db trace ids) it learned from.

**Why it happens.** Every run that does not fail reports its result, whether it changed anything or not.

**What to do.** None. To see what a run wrote, follow its activity to the memory and skills events it caused.

### improve 2001

`{job}: {step} failed; the run went on: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Job run · **Log:** improve
- **Fields:** `job`, `step`, `err`, `fact_id`, `section`, `size`
- **Find it:** `provider:improve id:2001`

**What it means.** A best-effort step of a self-improvement job failed, and the job skipped it.

**Why it happens.** The model, or a memory database the step writes to, returned an error.

**What to do.** None if it is rare: the next run tries again. If it repeats, check the model and the memory databases with tenant doctor.

### improve 2002

`Consolidation could not tell which facts are protected, so it may merge any of {facts} facts: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Consolidation · **Log:** improve
- **Fields:** `facts`, `err`
- **Find it:** `provider:improve id:2002`

**What it means.** Consolidation ran without leaving out pinned and protected facts, so one of them may be merged into a broader fact.

**Why it happens.** The fact signals table in facts.db could not be read.

**What to do.** Check facts.db with tenant doctor. A fact merged by mistake can be restored from its page in the dashboard.

### improve 2003

`Reflection wrote nothing: the synthesis failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Reflection · **Log:** improve
- **Fields:** `err`
- **Find it:** `provider:improve id:2003`

**What it means.** The reflection job did not update the project's SME document; the previous version stays in use.

**Why it happens.** The proposer model failed, or answered with something that is not the expected JSON.

**What to do.** Check the model set by improve.profile (or the main model). The next run tries again.

### improve 2004

`Reflection cut SME section {section} to {cap} tokens; it was about {tokens}`

- **Level:** warning · **Channel:** operational · **Task:** Reflection · **Log:** improve
- **Fields:** `section`, `tokens`, `cap`
- **Find it:** `provider:improve id:2004`

**What it means.** A section of the SME document was longer than its cap, so its end was cut off.

**Why it happens.** The model wrote more than the per-section limit allows.

**What to do.** None usually. If details go missing from the section, raise its token cap.

### improve 2005

`Soul nudge proposed nothing: the candidate could not be scored: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Soul nudge · **Log:** improve
- **Fields:** `err`
- **Find it:** `provider:improve id:2005`

**What it means.** The soul-nudge job had a candidate, but could not run the fitness check that must pass before it is proposed.

**Why it happens.** There is no fitness baseline yet, or the eval run failed.

**What to do.** Capture a fitness baseline (tenant eval) if there is none; otherwise read the error. Nothing is proposed until it passes.

### improve 2006

`improve.profile {profile} is not usable, so the jobs stay on the main model: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** improve
- **Fields:** `profile`, `reason`, `err`
- **Find it:** `provider:improve id:2006`

**What it means.** The self-improvement jobs run on the main model instead of the profile improve.profile names.

**Why it happens.** The profile is not in config.json, or its model could not be set up.

**What to do.** Fix the profile's entry in config.json, or clear improve.profile.

## investigate

Writes the `security` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [4001](#investigate-4001) | info | Investigation | `Investigation of alert {rule} started as turn {trace}, approved by the operator` |
| [4002](#investigate-4002) | warning | Investigation | `Investigation of alert {rule} not started: {reason}` |
| [4003](#investigate-4003) | info | Investigation | `Investigation {trace} of alert {rule} {outcome}: {steps} steps, {tool_calls} tool calls, {tokens} tokens` |

### investigate 4001

`Investigation of alert {rule} started as turn {trace}, approved by the operator`

- **Level:** info · **Channel:** operational · **Task:** Investigation · **Log:** security
- **Fields:** `rule`, `seq`, `trace`
- **Keywords:** `audit.success`
- **Find it:** `provider:investigate id:4001`

**What it means.** The operator approved an alert rule's investigate action, and an agent turn began looking into the event: read-only tools, within its budget, the log text labelled untrusted. seq is the alert's event.

**Why it happens.** An alert rule with action.kind investigate fired, and the operator approved the request.

**What to do.** None. trace:<trace> follows the turn; investigate 4003 is its result.

### investigate 4002

`Investigation of alert {rule} not started: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Investigation · **Log:** security
- **Fields:** `rule`, `seq`, `reason`
- **Find it:** `provider:investigate id:4002`

**What it means.** An alert rule's investigate action asked the operator to approve an agent investigation, and no turn ran.

**Why it happens.** The operator denied it, nobody answered in time, Tenant stopped first, no surface could ask the operator, or the event could not be read.

**What to do.** None when intended. To be asked less often, raise the rule's throttle or narrow its filter in logs.alerts.

### investigate 4003

`Investigation {trace} of alert {rule} {outcome}: {steps} steps, {tool_calls} tool calls, {tokens} tokens`

- **Level:** info · **Channel:** operational · **Task:** Investigation · **Log:** security
- **Fields:** `rule`, `seq`, `trace`, `outcome`, `steps`, `tool_calls`, `tokens`, `result` (sensitive, masked: `result`)
- **Find it:** `provider:investigate id:4003`

**What it means.** An alert's investigation ended. result is the agent's report, masked until revealed: it is written from log text anyone can write, and may quote memory. The same report is on the status feed and, when the rule names one, its channel, unless it quotes sensitive data.

**Why it happens.** An approved investigation finished, reached its budget or step limit, or failed.

**What to do.** Read the result, and check what it claims against the events (trace:<trace>, and the alert's event, seq): it can be wrong, or steered by a crafted log line.

## logbook

Writes the `logbook` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#logbook-1) | info | Lifecycle | `The log book opened: logbook.db holds {bytes} bytes, schema version {schema}, store {store}` |
| [2](#logbook-2) | critical | Lifecycle | `logbook.db can't be written; the log book runs on its text files alone: {err}` |
| [3](#logbook-3) | info | Lifecycle | `logbook.db is written again after {outage} on the text files alone` |
| [4](#logbook-4) | critical | Lifecycle | `logbook.db was corrupt; it was moved aside to {file} and a new store {store} started` |
| [5](#logbook-5) | critical | Lifecycle | `logbook.db is corrupt, and other Tenant processes have it open; this process runs on the text files alone: {err}` |
| [1001](#logbook-1001) | info | Recovery | `Imported {count} lines the text files took while logbook.db was down` |
| [1002](#logbook-1002) | info | Integrity | `logbook.db passed its integrity check in {took}` |
| [1003](#logbook-1003) | info | Retention | `The oldest records were archived to {file}` |
| [1004](#logbook-1004) | info | Retention | `Log {log} was full; its oldest {count} events were deleted` |
| [1005](#logbook-1005) | info | Retention | `The WAL passed its checkpoint threshold at {wal_mb} MB; checkpointing it` |
| [1006](#logbook-1006) | info | Disk | `Disk space recovered ({free_mb} MB free); every event is written again` |
| [1007](#logbook-1007) | info | Housekeeping | `This process now does the log book's housekeeping` |
| [1008](#logbook-1008) | info | Housekeeping | `This process no longer does the log book's housekeeping` |
| [1101](#logbook-1101) | info | Intake | `Imported {lines} lines of v1 history from {files} files` |
| [1102](#logbook-1102) | warning | Intake | `{lines} lines of spool file {file} were not filed: {err}` |
| [2001](#logbook-2001) | warning | Write path | `The log book's queue reached {depth} of {cap} events in the last {window}` |
| [2002](#logbook-2002) | warning | Write path | `Suppressed {count} × {provider} {event} in the last {window}` |
| [2003](#logbook-2003) | warning | Write path | `Dropped {count} events of {provider} in the last {window}` |
| [2004](#logbook-2004) | warning | Retention | `Log {log} is at {percent}% of its size limit` |
| [2005](#logbook-2005) | warning | Retention | `Log {log} is past its size limit; its policy keeps every record, so nothing is deleted` |
| [2006](#logbook-2006) | warning | Disk | `Low disk space ({free_mb} MB free); diagnostic events are not written until space is freed` |
| [2007](#logbook-2007) | warning | Disk | `Very low disk space ({free_mb} MB free); only warnings, errors and the security log are written until space is freed` |
| [2008](#logbook-2008) | warning | Boot records | `No boot record for this process; an unexpected exit will go unreported: {err}` |
| [3001](#logbook-3001) | error | Write path | `logbook.db could not commit {count} events (attempt {attempt}): {err}` |
| [3002](#logbook-3002) | error | Write path | `The text files could not be written: {err}` |
| [3003](#logbook-3003) | critical | Retention | `The log book is over its disk budget, and only records retention may not delete are left` |
| [3004](#logbook-3004) | critical | Integrity | `logbook.db failed its integrity check: {err}` |
| [3005](#logbook-3005) | error | Housekeeping | `Housekeeping task {task} failed: {err}` |
| [3006](#logbook-3006) | error | Recovery | `The text files' lines from the outage were not imported: {err}` |

### logbook 1

`The log book opened: logbook.db holds {bytes} bytes, schema version {schema}, store {store}`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** logbook
- **Fields:** `bytes`, `schema`, `store`
- **Find it:** `provider:logbook id:1`

**What it means.** This process opened logbook.db, the system of record.

**Why it happens.** Serve or the TUI started.

**What to do.** None.

### logbook 2

`logbook.db can't be written; the log book runs on its text files alone: {err}`

- **Level:** critical · **Channel:** operational · **Task:** Lifecycle · **Log:** logbook
- **Fields:** `err`, `since`
- **Find it:** `provider:logbook id:2`

**What it means.** Events are written to the text files only. Nothing is lost: the text files are written before the store.

**Why it happens.** logbook.db did not open, or three commits in a row failed: a full disk, a lock held past its timeout, an I/O error.

**What to do.** Fix the cause the error names. The process keeps retrying; once a commit succeeds, the text files' lines from the outage are imported.

### logbook 3

`logbook.db is written again after {outage} on the text files alone`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** logbook
- **Fields:** `outage`, `from`, `to`
- **Find it:** `provider:logbook id:3`

**What it means.** The store accepts commits again.

**Why it happens.** Whatever failed the commits cleared.

**What to do.** None; the outage's lines are imported next.

### logbook 4

`logbook.db was corrupt; it was moved aside to {file} and a new store {store} started`

- **Level:** critical · **Channel:** operational · **Task:** Lifecycle · **Log:** logbook
- **Fields:** `file`, `store`, `err`
- **Find it:** `provider:logbook id:4`

**What it means.** The database was damaged, so it and its -wal and -shm files were moved aside and an empty store started. Cursors held by viewers restart.

**Why it happens.** A crash of the machine or the disk, a bad sector, or the file was changed by another program.

**What to do.** Run tenant logs recover to copy what can still be read into the new store.

### logbook 5

`logbook.db is corrupt, and other Tenant processes have it open; this process runs on the text files alone: {err}`

- **Level:** critical · **Channel:** operational · **Task:** Lifecycle · **Log:** logbook
- **Fields:** `err`
- **Find it:** `provider:logbook id:5`

**What it means.** The database is damaged, but it can only be moved aside while no other process has it open.

**Why it happens.** Moving a database other processes have open fails on Windows and corrupts it on POSIX.

**What to do.** Stop every Tenant process, then start one again: it moves the file aside. Or run tenant logs recover.

### logbook 1001

`Imported {count} lines the text files took while logbook.db was down`

- **Level:** info · **Channel:** operational · **Task:** Recovery · **Log:** logbook
- **Fields:** `count`, `from`, `to`
- **Keywords:** `recovered`
- **Find it:** `provider:logbook id:1001`

**What it means.** The events written only to the text files during an outage are in the store now, keyword recovered.

**Why it happens.** logbook.db accepted commits again after running on the text files alone.

**What to do.** None.

### logbook 1002

`logbook.db passed its integrity check in {took}`

- **Level:** info · **Channel:** operational · **Task:** Integrity · **Log:** logbook
- **Fields:** `took`
- **Find it:** `provider:logbook id:1002`

**What it means.** The daily quick_check found no damage.

**Why it happens.** The housekeeper checks the database once a day.

**What to do.** None.

### logbook 1003

`The oldest records were archived to {file}`

- **Level:** info · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `file`
- **Find it:** `provider:logbook id:1003`

**What it means.** A log past its size or age limit had its oldest records moved to an archive file before they were deleted.

**Why it happens.** The log's policy is archive (the Security log's always is).

**What to do.** None; the archive is gzip, one JSON object per line.

### logbook 1004

`Log {log} was full; its oldest {count} events were deleted`

- **Level:** info · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `log`, `count`
- **Find it:** `provider:logbook id:1004`

**What it means.** A log reached its size limit and its oldest events were deleted to make room.

**Why it happens.** The log's policy is overwrite.

**What to do.** Raise the log's max_mb, or set on_full to archive, if these events matter.

### logbook 1005

`The WAL passed its checkpoint threshold at {wal_mb} MB; checkpointing it`

- **Level:** info · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `wal_mb`
- **Find it:** `provider:logbook id:1005`

**What it means.** logbook.db's write-ahead log grew past 64 MB and is copied into the database.

**Why it happens.** Heavy writing, or a reader kept a checkpoint from finishing.

**What to do.** None.

### logbook 1006

`Disk space recovered ({free_mb} MB free); every event is written again`

- **Level:** info · **Channel:** operational · **Task:** Disk · **Log:** logbook
- **Fields:** `free_mb`
- **Find it:** `provider:logbook id:1006`

**What it means.** The data volume has room again, so no events are shed.

**Why it happens.** Space was freed.

**What to do.** None.

### logbook 1007

`This process now does the log book's housekeeping`

- **Level:** info · **Channel:** operational · **Task:** Housekeeping · **Log:** logbook
- **Fields:** `boot`
- **Find it:** `provider:logbook id:1007`

**What it means.** This process holds the housekeeper lease: retention, checkpoints, imports and the dead-process check run here.

**Why it happens.** It started first, or the previous holder stopped or died.

**What to do.** None.

### logbook 1008

`This process no longer does the log book's housekeeping`

- **Level:** info · **Channel:** operational · **Task:** Housekeeping · **Log:** logbook
- **Fields:** `boot`, `err`
- **Find it:** `provider:logbook id:1008`

**What it means.** Another process holds the housekeeper lease now.

**Why it happens.** This process could not renew it in time, or the store failed.

**What to do.** None, unless err names a failure.

### logbook 1101

`Imported {lines} lines of v1 history from {files} files`

- **Level:** info · **Channel:** operational · **Task:** Intake · **Log:** logbook
- **Fields:** `lines`, `files`
- **Find it:** `provider:logbook id:1101`

**What it means.** The log book filed the text files Tenant wrote before it kept logbook.db, once; the lines are tagged imported.

**Why it happens.** The first run with the store found v1 log files in the logs folders.

**What to do.** None. The text files are left as they were.

### logbook 1102

`{lines} lines of spool file {file} were not filed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Intake · **Log:** logbook
- **Fields:** `file`, `lines`, `err`
- **Find it:** `provider:logbook id:1102`

**What it means.** Lines of a spool file were dropped: they were not an event, or they named one of Tenant's own logs or providers.

**Why it happens.** A writer outside Tenant spooled a malformed line, or one claiming a log only Tenant writes (security, tenant.*, a built-in).

**What to do.** Fix the writer: one JSON event per line, into a log of its own.

### logbook 2001

`The log book's queue reached {depth} of {cap} events in the last {window}`

- **Level:** warning · **Channel:** operational · **Task:** Write path · **Log:** logbook
- **Fields:** `depth`, `cap`, `window`
- **Find it:** `provider:logbook id:2001`

**What it means.** The writer fell behind; events wait in memory before they are committed.

**Why it happens.** A burst of events, or slow commits (a busy disk, another process holding the write lock).

**What to do.** If it recurs, find the chatty provider in the logbook log's suppressed and dropped reports.

### logbook 2002

`Suppressed {count} × {provider} {event} in the last {window}`

- **Level:** warning · **Channel:** operational · **Task:** Write path · **Log:** logbook
- **Fields:** `count`, `provider`, `event`, `log`, `window`
- **Find it:** `provider:logbook id:2002`

**What it means.** A provider wrote one event faster than its rate limit, so the extra ones were not kept.

**Why it happens.** Each provider and event ID may write 100 a second, in bursts of 500 (logs.rate_limit); an uncatalogued line counts by its text with the numbers and quoted values taken out.

**What to do.** Find why the provider repeats the event; raise logs.rate_limit only if every copy matters.

### logbook 2003

`Dropped {count} events of {provider} in the last {window}`

- **Level:** warning · **Channel:** operational · **Task:** Write path · **Log:** logbook
- **Fields:** `count`, `provider`, `log`, `window`
- **Find it:** `provider:logbook id:2003`

**What it means.** Events were not written.

**Why it happens.** The queue was full (64k events), or the disk is low and less important events are shed.

**What to do.** Free disk space, or find what floods the log book.

### logbook 2004

`Log {log} is at {percent}% of its size limit`

- **Level:** warning · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `log`, `percent`, `limit_mb`
- **Find it:** `provider:logbook id:2004`

**What it means.** A log is close to its max_mb; at the limit its policy overwrites, archives or keeps its oldest records.

**Why it happens.** The log is busy, or its limit is small.

**What to do.** None if its policy is what you want; otherwise raise its max_mb.

### logbook 2005

`Log {log} is past its size limit; its policy keeps every record, so nothing is deleted`

- **Level:** warning · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `log`
- **Find it:** `provider:logbook id:2005`

**What it means.** A log whose policy is keep grew past its max_mb.

**Why it happens.** Its policy is keep, so retention never deletes from it.

**What to do.** Raise its max_mb, clear it, or change its policy.

### logbook 2006

`Low disk space ({free_mb} MB free); diagnostic events are not written until space is freed`

- **Level:** warning · **Channel:** operational · **Task:** Disk · **Log:** logbook
- **Fields:** `free_mb`
- **Find it:** `provider:logbook id:2006`

**What it means.** Diagnostic events are shed to save space.

**Why it happens.** Under 1 GB, or 5%, is free on the data volume.

**What to do.** Free disk space.

### logbook 2007

`Very low disk space ({free_mb} MB free); only warnings, errors and the security log are written until space is freed`

- **Level:** warning · **Channel:** operational · **Task:** Disk · **Log:** logbook
- **Fields:** `free_mb`
- **Find it:** `provider:logbook id:2007`

**What it means.** Informational and diagnostic events are shed.

**Why it happens.** Under 256 MB is free on the data volume.

**What to do.** Free disk space now.

### logbook 2008

`No boot record for this process; an unexpected exit will go unreported: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Boot records · **Log:** logbook
- **Fields:** `err`
- **Find it:** `provider:logbook id:2008`

**What it means.** This process could not start its boot record, so a crash or kill would not be reported later.

**Why it happens.** The boots folder or logbook.db could not be written.

**What to do.** Check the log root's permissions and free space.

### logbook 3001

`logbook.db could not commit {count} events (attempt {attempt}): {err}`

- **Level:** error · **Channel:** operational · **Task:** Write path · **Log:** logbook
- **Fields:** `count`, `attempt`, `err`
- **Find it:** `provider:logbook id:3001`

**What it means.** A batch failed to commit; the text files have it. After three failures in a row the log book runs on the text files alone.

**Why it happens.** A full disk, a lock held past its timeout, or an I/O error.

**What to do.** Fix the cause the error names.

### logbook 3002

`The text files could not be written: {err}`

- **Level:** error · **Channel:** operational · **Task:** Write path · **Log:** logbook
- **Fields:** `err`
- **Find it:** `provider:logbook id:3002`

**What it means.** Lines meant for the text files were lost; logbook.db still has the events.

**Why it happens.** A full disk, a permission change, or the log root is gone.

**What to do.** Fix the cause the error names.

### logbook 3003

`The log book is over its disk budget, and only records retention may not delete are left`

- **Level:** critical · **Channel:** operational · **Task:** Retention · **Log:** logbook
- **Fields:** `size_mb`, `budget_mb`
- **Find it:** `provider:logbook id:3003`

**What it means.** logbook.db and its WAL are past logs.budget_mb, and what is left is the Security log, archived logs and kept logs.

**Why it happens.** Those logs are never shed to meet the budget.

**What to do.** Raise budget_mb, or clear or re-policy a kept log.

### logbook 3004

`logbook.db failed its integrity check: {err}`

- **Level:** critical · **Channel:** operational · **Task:** Integrity · **Log:** logbook
- **Fields:** `err`
- **Find it:** `provider:logbook id:3004`

**What it means.** The database is damaged: err names the whole file, or only its search index.

**Why it happens.** A crash of the machine or the disk, a bad sector, or a Tenant from before TEN-701 that lost its lock on the file while another program had it open.

**What to do.** When err says only the search index is damaged, run tenant doctor --fix: it sets a copy aside and rebuilds the index from the events. Otherwise stop every Tenant process and run tenant logs recover.

### logbook 3005

`Housekeeping task {task} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Housekeeping · **Log:** logbook
- **Fields:** `task`, `err`
- **Find it:** `provider:logbook id:3005`

**What it means.** One of the log book's housekeeping tasks failed; the next run tries again.

**Why it happens.** The store failed, or the task's own work did.

**What to do.** Read the error; repeated failures need the cause fixed.

### logbook 3006

`The text files' lines from the outage were not imported: {err}`

- **Level:** error · **Channel:** operational · **Task:** Recovery · **Log:** logbook
- **Fields:** `err`, `from`, `to`
- **Find it:** `provider:logbook id:3006`

**What it means.** After an outage, the lines written only to the text files could not be imported into logbook.db.

**Why it happens.** The import failed; the text files still have them.

**What to do.** Read the error; the lines stay in the text files.

## mcp

Writes the `mcp` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#mcp-1) | info | Connection | `Connection to {server}` |
| [2](#mcp-2) | info | Server | `Local server {server} under the {backend} sandbox` |
| [1001](#mcp-1001) | info | Connection | `Connected to {server}: {tools} tools, {gated} need approval` |
| [1002](#mcp-1002) | info | Connection | `{server} changed its tools: new {added}; changed {changed}; gone {dropped}` |
| [1003](#mcp-1003) | info | Connection | `{server} has no saved sign-in; it stays off until /enable signs in` |
| [1004](#mcp-1004) | warning | Connection | `Reading {server}'s tool list again failed: {err}` |
| [1101](#mcp-1101) | info | Sign-in | `Signed in to {server}` |
| [1102](#mcp-1102) | info | Sign-in | `Token for {server} refreshed` |
| [1103](#mcp-1103) | info | Sign-in | `{server} is authorized again` |
| [2001](#mcp-2001) | warning | Sign-in | `Open this URL in a browser to sign in to {server}: {url}` |
| [2101](#mcp-2101) | warning | Sign-in | `Token refresh for {server} failed; the current token is still valid: {err}` |
| [2102](#mcp-2102) | warning | Sign-in | `Could not save {what} for {server}: {err}` |
| [2103](#mcp-2103) | warning | Sign-in | `The operator was not told about {server}'s sign-in: {err}` |
| [2104](#mcp-2104) | warning | Sign-in | `Token refresh for {server} failed and is tried again on the next call: {err}` |
| [2105](#mcp-2105) | warning | Sign-in | `Could not lock the saved sign-in for {server}; refreshing without the lock: {err}` |
| [2106](#mcp-2106) | warning | Connection | `The tools accepted from {server} were not saved: {err}` |
| [2107](#mcp-2107) | warning | Connection | `The tools accepted from {server} could not be read, so all its tools are held: {err}` |
| [2201](#mcp-2201) | warning | Server | `Local server {server} did not exit when asked, and was killed after {grace}` |
| [2202](#mcp-2202) | warning | Server | `Local server {server} skipped: {err}` |
| [2301](#mcp-2301) | warning | Connector | `Connector {server} stays at trust ask; setting {trust} failed: {err}` |
| [3001](#mcp-3001) | error | Tool call | `Tool {tool} on {server} failed: {err}` |
| [3101](#mcp-3101) | error | Sign-in | `{server} needs re-authorization: its token could not be refreshed: {err}` |
| [3102](#mcp-3102) | error | Sign-in | `The refreshed token for {server} was not saved: {err}` |
| [5001](#mcp-5001) | info | Connector | `Connector {server} added: {url}` |
| [5002](#mcp-5002) | info | Connector | `Connector {server} removed` |
| [5003](#mcp-5003) | info | Connector | `Connector {server} trust set to {trust}` |
| [5004](#mcp-5004) | warning | Connector | `Connector {server} trusted: its tools run without per-call approval` |

### mcp 1

`Connection to {server}`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `url`, `interactive` (sensitive, masked: `url`)
- **Find it:** `provider:mcp id:1`

**What it means.** A session with an MCP server: start when Tenant connects, stop when it closes the session (a shutdown, a dropped duplicate), with its duration; fail when it could not connect. A remote connector reconnecting at launch from its saved sign-in has interactive=false.

**Why it happens.** A connector was enabled or added, reconnected at launch, or a local server started.

**What to do.** On a fail, read the error: the server is down or unreachable, refused the sign-in, or did not answer the MCP handshake. Its tools stay a stub until `/enable <label>` connects again.

### mcp 2

`Local server {server} under the {backend} sandbox`

- **Level:** info · **Channel:** operational · **Task:** Server · **Log:** mcp
- **Fields:** `server`, `backend`, `limits`, `command`
- **Find it:** `provider:mcp id:2`

**What it means.** A local MCP server's process: start when Tenant starts it, with its sandbox backend and limits; stop when it exits after Tenant closed it, or at shutdown; fail when it could not start, or exited on its own.

**Why it happens.** The server is configured in mcp_servers, and Tenant started or /enable started it.

**What to do.** On a fail, read the error and the server's stderr lines before it: a missing command, a sandbox that refused what it needs, or a crash. Fix it in config.json (mcp_servers); /enable retries a server that never started, and a restart of Tenant one that exited.

### mcp 1001

`Connected to {server}: {tools} tools, {gated} need approval`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `tools`, `gated`, `names`
- **Find it:** `provider:mcp id:1001`

**What it means.** A session is up and the server's tools are listed (names). They come live gated by the connector's trust. gated counts the tools that need approval: every tool the server does not mark read-only, and every tool when its marks are not trusted (--mcp-trust-annotations, or trust_annotations on a local server). A scheduled job without exec is offered none of them.

**Why it happens.** A connection succeeded.

**What to do.** None. A tool missing from names is missing on the server's side. If a scheduled job needs a tool that is counted in gated, give the job exec, or trust the server's read-only marks if the tool is marked read-only.

### mcp 1002

`{server} changed its tools: new {added}; changed {changed}; gone {dropped}`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `added`, `changed`, `dropped`
- **Find it:** `provider:mcp id:1002`

**What it means.** Tenant read the server's tool list again, because the server said it changed or the list's freshness hint ran out, or it connected (a restart of Tenant, the reconnect at launch, /enable) and compared the list with the definitions the owner accepted before. The agent has the new list from its next turn. A new or changed tool (its description, its arguments, its output schema, or its gating) is held: the agent keeps seeing the definition the owner accepted (a new tool only a placeholder), and each call asks the owner, whatever its annotations, its trust or a rule for it say, until the owner approves the new definition; a gone tool is removed.

**Why it happens.** The server was updated, it enables tools at run time, or the owner changed how Tenant trusts its read-only marks.

**What to do.** None if the change is expected: approve the tool when it asks, or accept the held tools (/mcp held <label> shows them, /mcp confirm <label> [tool[@mark]…], Accept on the dashboard's Remote services page, or /mcp add <url> again for a remote connector). If it is not expected, deny the prompt and set the connector to deny (/mcp trust <label> deny) or remove it.

### mcp 1003

`{server} has no saved sign-in; it stays off until /enable signs in`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `url` (sensitive, masked: `url`)
- **Find it:** `provider:mcp id:1003`

**What it means.** A connector could not reconnect at launch because it needs a browser sign-in, which launch never opens.

**Why it happens.** It was never signed in from this config directory, or its saved sign-in was removed.

**What to do.** `/enable <label>`, or the dashboard's Remote services page, signs in.

### mcp 1004

`Reading {server}'s tool list again failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:1004`

**What it means.** Tenant could not read the server's tool list again, after the server said it changed or the list's freshness hint ran out. The agent keeps the list it had.

**Why it happens.** The server or the network failed for a moment.

**What to do.** None if it passes: Tenant tries again when the hint next runs out or the server next says its tools changed. Otherwise reconnect the connector.

### mcp 1101

`Signed in to {server}`

- **Level:** info · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`
- **Find it:** `provider:mcp id:1101`

**What it means.** A browser sign-in to a remote connector finished, and its token is saved, so it reconnects after a restart without a browser.

**Why it happens.** The server asked for a sign-in when it was added or enabled.

**What to do.** None.

### mcp 1102

`Token for {server} refreshed`

- **Level:** info · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `expires`
- **Find it:** `provider:mcp id:1102`

**What it means.** A remote connector's access token was renewed from its refresh token, ahead of its expiry, and saved.

**Why it happens.** The token was within 5 minutes of expiring when a request needed it.

**What to do.** None.

### mcp 1103

`{server} is authorized again`

- **Level:** info · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`
- **Find it:** `provider:mcp id:1103`

**What it means.** A connector that had lost its sign-in has a working token again, and its tools run.

**Why it happens.** The operator reconnected it (`tenant mcp connect`, the dashboard), or its token refreshed after all.

**What to do.** None.

### mcp 2001

`Open this URL in a browser to sign in to {server}: {url}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `url`
- **Find it:** `provider:mcp id:2001`

**What it means.** A remote connector needs a browser sign-in, and no browser could be opened for it.

**Why it happens.** Tenant runs headless (a server, SSH), or opening the browser failed.

**What to do.** Open the URL in a browser on this machine: the sign-in returns to a callback on localhost. Elsewhere, run `tenant mcp connect <url> --config <config dir>` at the host, with the config dir of the Tenant that uses the connector.

### mcp 2101

`Token refresh for {server} failed; the current token is still valid: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2101`

**What it means.** An early token refresh failed, so the connector keeps using its current token, and tries again on its next request.

**Why it happens.** The authorization server was unreachable or refused the refresh.

**What to do.** None if a later refresh succeeds (mcp 1102). If the token expires first, the connector needs re-authorization (mcp 3101).

### mcp 2102

`Could not save {what} for {server}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `what`, `err`
- **Find it:** `provider:mcp id:2102`

**What it means.** Part of a connector's saved sign-in could not be written: its client registration, or whether it needs re-authorization. It applies now, but not after a restart.

**Why it happens.** The config directory's mcp folder can't be written: permissions, a full disk, or the secret store is locked.

**What to do.** Fix what the error names. A registration that was not saved is only redone at the next sign-in.

### mcp 2103

`The operator was not told about {server}'s sign-in: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2103`

**What it means.** A connector's sign-in died or came back, and the direct message to the operator could not be sent. The status feed, the status pages and tenant doctor still show it.

**Why it happens.** The Discord relay is down, or has no operator to message.

**What to do.** Check the relay in the discord log.

### mcp 2104

`Token refresh for {server} failed and is tried again on the next call: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2104`

**What it means.** A connector's access token expired and renewing it failed for a reason that can pass, so the call that needed it failed. The sign-in is kept and nobody is asked to re-authorize.

**Why it happens.** The authorization server was unreachable, answered with a server error, or took longer than 30 seconds; or another Tenant process held the saved sign-in's lock for longer than a refresh can take.

**What to do.** None if a later refresh succeeds (mcp 1102). If it keeps failing, check the network path to the authorization server.

### mcp 2105

`Could not lock the saved sign-in for {server}; refreshing without the lock: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2105`

**What it means.** Every Tenant process that uses a connector (serve, the TUI, tenant mcp connect) locks its saved sign-in before renewing the token, so no two spend the same single-use refresh token. This one could not, so it renews unlocked. Written once per connection.

**Why it happens.** Another account created the lock file beside the sign-in and this one can't open it (serve running as SYSTEM beside an administrator's session).

**What to do.** Run every Tenant that uses the connector as the same account and with the same --config. Two renewals at the same moment without the lock can lose the sign-in (mcp 3101).

### mcp 2106

`The tools accepted from {server} were not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2106`

**What it means.** Tenant keeps, per connector, the tool definitions the owner accepted, so a restart can tell a changed or new tool from one the owner took. This record could not be written. The hold works for this connection, but the next connect compares against the record as it was.

**Why it happens.** The config directory's mcp folder can't be written: permissions or a full disk.

**What to do.** Fix what the error names; the next change to the accepted tools saves again.

### mcp 2107

`The tools accepted from {server} could not be read, so all its tools are held: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2107`

**What it means.** The record of the tool definitions the owner accepted from this connector is there but could not be read, so Tenant takes none of the server's tools as accepted: each is held, the model sees only a placeholder for it, and its first call asks the owner.

**Why it happens.** The file in the config directory's mcp folder is damaged, was edited by hand, or can't be opened.

**What to do.** Accept the server's tools: /mcp confirm <label>, Accept on the dashboard's Remote services page, or /mcp add <url> again for a remote connector. That writes the record again.

### mcp 2201

`Local server {server} did not exit when asked, and was killed after {grace}`

- **Level:** warning · **Channel:** operational · **Task:** Server · **Log:** mcp
- **Fields:** `server`, `pid`, `grace`
- **Find it:** `provider:mcp id:2201`

**What it means.** Tenant closed a local server's stdin to stop it, and it was still running after the grace period, so it was killed.

**Why it happens.** The server ignores its stdin closing, or was busy with a call.

**What to do.** Nothing is lost for Tenant. If it happens every time, report it to the server's authors: MCP servers should exit when their input closes.

### mcp 2202

`Local server {server} skipped: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Server · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:2202`

**What it means.** A local server in mcp_servers was not registered, so it has no tools.

**Why it happens.** Its entry is invalid (a bad name, no command, an unknown sandbox or network, a relative path), or its name is taken by another connector or plugin.

**What to do.** Fix the entry in config.json (mcp_servers) as the error says, then restart Tenant.

### mcp 2301

`Connector {server} stays at trust ask; setting {trust} failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connector · **Log:** mcp
- **Fields:** `server`, `trust`, `err`
- **Find it:** `provider:mcp id:2301`

**What it means.** The agent added a connector and the operator approved trusting it, but the trust change failed, so its tools still ask for each gated call.

**Why it happens.** The trust could not be saved to config.json, or the connector went away in between.

**What to do.** Set it again with /mcp trust <label> allow, or on the dashboard's Remote services page, once the error is fixed.

### mcp 3001

`Tool {tool} on {server} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Tool call · **Log:** mcp
- **Fields:** `server`, `tool`, `err`
- **Find it:** `provider:mcp id:3001`

**What it means.** A call to one of the server's tools did not complete: the model got the error. A tool that ran and reported an error is not this event; it is the tool's result.

**Why it happens.** The server is down or unreachable, it dropped the session, or a local server exited.

**What to do.** Check the server (its log here, or its status page). A local server that exited starts again when Tenant restarts.

### mcp 3101

`{server} needs re-authorization: its token could not be refreshed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `url`, `err`, `fix` (sensitive, masked: `url`)
- **Find it:** `provider:mcp id:3101`

**What it means.** A remote connector's sign-in died: its token expired and the server refused the refresh (invalid_grant, invalid_client, or another 4xx answer), so every call to its tools fails until it is reconnected. Written once, when it happens; the status pages, tenant doctor, the daily brief and a DM to the operator show it too.

**Why it happens.** The server revoked the refresh token, it expired unused, or a rotated one was lost.

**What to do.** Run the command in fix (`tenant mcp connect <url> --config <config dir>`) at the host, or use the dashboard's Remote services page.

### mcp 3102

`The refreshed token for {server} was not saved: {err}`

- **Level:** error · **Channel:** operational · **Task:** Sign-in · **Log:** mcp
- **Fields:** `server`, `err`
- **Find it:** `provider:mcp id:3102`

**What it means.** A connector's token was refreshed, but the new one was not written. The server may have retired the old refresh token, so after a restart the connector can need a new sign-in.

**Why it happens.** The config directory's mcp folder can't be written: permissions, a full disk, or the secret store is locked.

**What to do.** Fix what the error names; the next refresh saves again. If the connector needs re-authorization after a restart, sign in again.

### mcp 5001

`Connector {server} added: {url}`

- **Level:** info · **Channel:** operational · **Task:** Connector · **Log:** mcp
- **Fields:** `server`, `url`, `tools`, `trust`
- **Keywords:** `config`
- **Find it:** `provider:mcp id:5001`

**What it means.** A remote connector was added and saved, so it reconnects after a restart.

**Why it happens.** /mcp add, the dashboard's Remote services page, or the agent's mcp_add, which the operator approved.

**What to do.** None.

### mcp 5002

`Connector {server} removed`

- **Level:** info · **Channel:** operational · **Task:** Connector · **Log:** mcp
- **Fields:** `server`, `url`
- **Keywords:** `config`
- **Find it:** `provider:mcp id:5002`

**What it means.** A remote connector was removed: its tools are gone and it no longer reconnects.

**Why it happens.** /mcp remove, the dashboard, or the agent's mcp_remove, which the operator approved.

**What to do.** None.

### mcp 5003

`Connector {server} trust set to {trust}`

- **Level:** info · **Channel:** operational · **Task:** Connector · **Log:** mcp
- **Fields:** `server`, `url`, `trust`
- **Keywords:** `config`
- **Find it:** `provider:mcp id:5003`

**What it means.** A connector's trust changed, live: ask prompts for each gated call, deny refuses its calls and hides its tools.

**Why it happens.** /mcp trust, the dashboard, or the agent's mcp_trust, which the operator approved.

**What to do.** None.

### mcp 5004

`Connector {server} trusted: its tools run without per-call approval`

- **Level:** warning · **Channel:** operational · **Task:** Connector · **Log:** mcp
- **Fields:** `server`, `url`
- **Keywords:** `config`
- **Find it:** `provider:mcp id:5004`

**What it means.** A connector's trust was set to allow: from now on its tools run without asking anyone.

**Why it happens.** /mcp trust <label> allow, the dashboard, or the agent's mcp_add or mcp_trust, which the operator approved.

**What to do.** Make sure the server deserves it; /mcp trust <label> ask takes it back.

## mcpserver

Writes the `mcp` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [2001](#mcpserver-2001) | warning | Memory search | `Query embedding failed; memory_search matches keywords only: {err}` |

### mcpserver 2001

`Query embedding failed; memory_search matches keywords only: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory search · **Log:** mcp
- **Fields:** `err`
- **Find it:** `provider:mcpserver id:2001`

**What it means.** A memory_search call from an MCP client could not embed its query, so it matched facts and episodes by keyword alone.

**Why it happens.** The embedder role's model (often Ollama) is down, unreachable or not loaded.

**What to do.** Check the embedder's backend (tenant doctor, the model log). Searches work again, in full, once it answers.

## memory

Writes the `memory` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#memory-1001) | info | Fact | `Fact {fact_id} added by {job}` |
| [1002](#memory-1002) | info | Fact | `Fact {fact_id} superseded by fact {by}` |
| [1003](#memory-1003) | info | Fact | `Fact {fact_id} removed` |
| [1004](#memory-1004) | info | Fact | `Fact {fact_id} restored` |
| [1101](#memory-1101) | info | Compaction | `Compacted a conversation from {before} messages to {after}` |
| [2001](#memory-2001) | warning | Distillation | `Distillation skipped {episodes} episodes from #{first_episode} at {step}: {err}` |
| [2002](#memory-2002) | warning | Distillation | `Distillation: {step} failed for fact {fact_id}: {err}` |
| [2003](#memory-2003) | warning | Distillation | `Could not tell whether a new fact repeats fact {fact_id}; added it anyway: {err}` |
| [9001](#memory-9001) | info | Retrieval | `Retrieved {facts} facts and {episodes} episodes for the turn` |
| [9002](#memory-9002) | info | Retrieval | `memory_recall found {facts} facts, {episodes} episodes and {archived} archive events` |

### memory 1001

`Fact {fact_id} added by {job}`

- **Level:** info · **Channel:** operational · **Task:** Fact · **Log:** memory
- **Fields:** `fact_id`, `job`, `agent`, `source_runs`, `fact` (sensitive, masked: `fact`)
- **Find it:** `provider:memory id:1001`

**What it means.** A fact was written to long-term memory (facts.db). source_runs are the turns it was learned from.

**Why it happens.** Distillation or consolidation learned it, the agent or the operator saved it, an import brought it, or an edit or restore made a new version.

**What to do.** None. To see where it came from, open `/memory/facts/<fact_id>` in the dashboard.

### memory 1002

`Fact {fact_id} superseded by fact {by}`

- **Level:** info · **Channel:** operational · **Task:** Fact · **Log:** memory
- **Fields:** `fact_id`, `by`
- **Find it:** `provider:memory id:1002`

**What it means.** A fact was replaced by a newer one. It stays in facts.db for its history, but recall no longer uses it.

**Why it happens.** Distillation learned something that contradicts it, consolidation merged it, or it was edited or resolved as a duplicate.

**What to do.** None. Its versions are on `/memory/facts/<fact_id>` in the dashboard, where an earlier one can be restored.

### memory 1003

`Fact {fact_id} removed`

- **Level:** info · **Channel:** operational · **Task:** Fact · **Log:** memory
- **Fields:** `fact_id`
- **Find it:** `provider:memory id:1003`

**What it means.** A fact was removed from memory: recall no longer uses it, but it can still be restored.

**Why it happens.** The operator or the agent forgot it.

**What to do.** None. To undo it, restore it from the dashboard's removed-facts page.

### memory 1004

`Fact {fact_id} restored`

- **Level:** info · **Channel:** operational · **Task:** Fact · **Log:** memory
- **Fields:** `fact_id`
- **Find it:** `provider:memory id:1004`

**What it means.** A removed fact was brought back, and recall uses it again.

**Why it happens.** The operator restored it.

**What to do.** None.

### memory 1101

`Compacted a conversation from {before} messages to {after}`

- **Level:** info · **Channel:** operational · **Task:** Compaction · **Log:** memory
- **Fields:** `session`, `before`, `after`, `origin`, `source_messages`
- **Find it:** `provider:memory id:1101`

**What it means.** The oldest turns of a conversation were summarized into one message, so it fits the model's context again. origin says whether the summary was made from the archive's raw events or from the working set.

**Why it happens.** The conversation filled most of its share of the context window, or the operator ran /compress.

**What to do.** None. If answers lose the thread after this, lower the model's context use or raise its context length.

### memory 2001

`Distillation skipped {episodes} episodes from #{first_episode} at {step}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Distillation · **Log:** memory
- **Fields:** `step`, `first_episode`, `episodes`, `agent`, `err`
- **Find it:** `provider:memory id:2001`

**What it means.** Distillation could not learn facts from a batch of turns. It moved past them, so their facts are not extracted.

**Why it happens.** The summarizer model failed or answered with something that is not the expected JSON (extract), or embedding or writing the facts failed (persist).

**What to do.** Check the summarizer model (tenant doctor). If it keeps happening, the batch size may be too large for the model.

### memory 2002

`Distillation: {step} failed for fact {fact_id}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Distillation · **Log:** memory
- **Fields:** `step`, `fact_id`, `by`, `err`
- **Find it:** `provider:memory id:2002`

**What it means.** A best-effort write after distilling a fact failed; the fact itself was kept.

**Why it happens.** facts.db refused the write: it is busy, full or damaged.

**What to do.** If it repeats, check facts.db with tenant doctor.

### memory 2003

`Could not tell whether a new fact repeats fact {fact_id}; added it anyway: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Distillation · **Log:** memory
- **Fields:** `fact_id`, `err`
- **Find it:** `provider:memory id:2003`

**What it means.** Distillation added a fact that may repeat or contradict an existing one, because the model could not judge them.

**Why it happens.** The summarizer model failed or gave an answer that could not be read.

**What to do.** None usually: consolidation merges duplicates later. If it repeats, check the summarizer model.

### memory 9001

`Retrieved {facts} facts and {episodes} episodes for the turn`

- **Level:** info · **Channel:** diagnostic · **Task:** Retrieval · **Log:** memory
- **Fields:** `facts`, `episodes`, `fact_ids`, `episode_ids`, `truncations`
- **Find it:** `provider:memory id:9001`

**What it means.** What long-term memory put into a turn's context, after its budget cut: the facts and past turns by id.

**Why it happens.** Every turn retrieves memory.

**What to do.** None. When an answer ignores something memory holds, check whether its fact was retrieved here.

### memory 9002

`memory_recall found {facts} facts, {episodes} episodes and {archived} archive events`

- **Level:** info · **Channel:** diagnostic · **Task:** Retrieval · **Log:** memory
- **Fields:** `query`, `scope`, `facts`, `episodes`, `archived`, `err` (sensitive, masked: `query`)
- **Find it:** `provider:memory id:9002`

**What it means.** The agent searched its memory with memory_recall. err holds a store's search error, which the agent never sees.

**Why it happens.** The agent decided it needed something from earlier conversations.

**What to do.** None; on an err, check the memory databases with tenant doctor.

## model

Writes the `model` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#model-1001) | info | Vision | `Model {model} at {endpoint} can see images: {answer}` |
| [2001](#model-2001) | warning | Failover | `Model fallback: {from} {reason}, using {to}` |
| [2002](#model-2002) | warning | Health | `{profile} is slow ({average} average); skipped for {cooldown}` |
| [2003](#model-2003) | warning | Fallback chain | `Fallback {profile} skipped for role {role}: {err}` |
| [2004](#model-2004) | warning | Fallback chain | `Fallback provider {provider} skipped: {err}` |
| [2005](#model-2005) | warning | Configuration | `health_gating is set but no fallbacks are configured; it has nothing to move to` |
| [2006](#model-2006) | warning | Reasoning effort | `Reasoning effort {effort} unavailable for {profile}; using its default: {err}` |
| [2007](#model-2007) | warning | Swap | `Switched to {provider}, but it is not ready: {problem}` |
| [2008](#model-2008) | warning | Budget | `Ignoring {env}={value}: not a positive token count` |
| [2009](#model-2009) | warning | Budget | `The claudecode spend ledger was not saved: {err}` |
| [2010](#model-2010) | warning | Server | `A model server at {endpoint} was not added: {problem}` |
| [2011](#model-2011) | warning | Server | `{provider}'s tool calls weren't confirmed ({tools}): {detail}` |
| [2012](#model-2012) | warning | Vision | `Couldn't tell whether {model} at {endpoint} can see images: {err}` |
| [2013](#model-2013) | warning | Usage | `{model} at {endpoint} refused stream_options; its streamed calls are recorded without token counts` |
| [2014](#model-2014) | warning | Call | `A claudecode call's folder was not removed: {err}` |
| [2015](#model-2015) | warning | Structured output | `{model} at {endpoint} refused response_format; JSON replies are asked for in the prompt alone` |
| [3001](#model-3001) | error | Call | `Model {profile} unavailable ({reason}): {err}` |
| [3002](#model-3002) | error | Usage | `Token usage for {model} was not recorded: {err}` |
| [5001](#model-5001) | info | Swap | `Primary model switched to {provider} ({model})` |
| [5002](#model-5002) | info | Server | `Added {provider}: {kind} server at {endpoint} with {model}` |
| [9001](#model-9001) | info | Call | `Model call to {profile}` |
| [9002](#model-9002) | info | Call | `{profile} used {prompt_tokens} prompt and {completion_tokens} completion tokens` |

### model 1001

`Model {model} at {endpoint} can see images: {answer}`

- **Level:** info · **Channel:** operational · **Task:** Vision · **Log:** model
- **Fields:** `model`, `endpoint`, `answer`
- **Find it:** `provider:model id:1001`

**What it means.** Tenant asked a model whether it can see images, with a two-colour test picture, and recorded the answer (TEN-493).

**Why it happens.** Launch, a model switch, or the first image sent to a model whose answer wasn't known yet.

**What to do.** None. A model that can't see gets a note with the image's saved path instead. To override the answer, use /model vision on|off.

### model 2001

`Model fallback: {from} {reason}, using {to}`

- **Level:** warning · **Channel:** operational · **Task:** Failover · **Log:** model
- **Fields:** `from`, `to`, `reason`, `err`
- **Find it:** `provider:model id:2001`

**What it means.** A model call failed on one link of its fallback chain and moved to the next.

**Why it happens.** The provider was rate limited, out of credits, unreachable or returned a server error.

**What to do.** None while the fallback serves. Out of credits: recharge the provider. Otherwise check the provider's status; it is retried after a short cooldown.

### model 2002

`{profile} is slow ({average} average); skipped for {cooldown}`

- **Level:** warning · **Channel:** operational · **Task:** Health · **Log:** model
- **Fields:** `profile`, `average`, `cooldown`
- **Find it:** `provider:model id:2002`

**What it means.** Health gating moved calls off a profile that answers, but too slowly.

**Why it happens.** Its average call time passed health_gating's threshold: an overloaded server, a cold model or a slow network.

**What to do.** None; it is tried again after the cooldown. If it recurs, check the server's load, or raise the threshold in config.json health_gating.

### model 2003

`Fallback {profile} skipped for role {role}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Fallback chain · **Log:** model
- **Fields:** `profile`, `role`, `err`
- **Find it:** `provider:model id:2003`

**What it means.** A fallback profile could not be added to a role's chain, so that role has one fallback fewer.

**Why it happens.** The profile is not registered, or its backend could not be built: a missing key or an unknown backend.

**What to do.** Check the provider with /model; fix its key or endpoint, then /model fallback to reinstall the chain.

### model 2004

`Fallback provider {provider} skipped: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Fallback chain · **Log:** model
- **Fields:** `provider`, `err`
- **Find it:** `provider:model id:2004`

**What it means.** A provider listed in config.json fallbacks was left out of the fallback chain.

**Why it happens.** It is not a configured provider, or its profiles could not be built or registered.

**What to do.** Check the name against /model, or remove it with /model fallback.

### model 2005

`health_gating is set but no fallbacks are configured; it has nothing to move to`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** model
- **Find it:** `provider:model id:2005`

**What it means.** Latency health gating is on, but there is no fallback to prefer over a slow model.

**Why it happens.** config.json sets health_gating without fallbacks.

**What to do.** Add a fallback with /model fallback, or remove health_gating.

### model 2006

`Reasoning effort {effort} unavailable for {profile}; using its default: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Reasoning effort · **Log:** model
- **Fields:** `profile`, `effort`, `err`
- **Find it:** `provider:model id:2006`

**What it means.** A reasoning effort was not used. Either a turn asked for a different effort and that variant of the model could not be built, or config.json holds a reasoning value that a vLLM server does not take; profile then names the provider.

**Why it happens.** The backend refused the profile with the new effort, or the value in config.json is not one of vLLM's levels.

**What to do.** None; the model runs at its own effort. Set the provider's reasoning with /reasoning, or correct it in config.json.

### model 2007

`Switched to {provider}, but it is not ready: {problem}`

- **Level:** warning · **Channel:** operational · **Task:** Swap · **Log:** model
- **Fields:** `provider`, `model`, `endpoint`, `problem`
- **Find it:** `provider:model id:2007`

**What it means.** The primary model was switched, but the check right after found it unreachable or not serving the model.

**Why it happens.** The server is down or still loading, or it serves a different model name.

**What to do.** Start the server, or fix the model name with /model; the next message retries.

### model 2008

`Ignoring {env}={value}: not a positive token count`

- **Level:** warning · **Channel:** operational · **Task:** Budget · **Log:** model
- **Fields:** `env`, `value`
- **Find it:** `provider:model id:2008`

**What it means.** The claudecode backend's weekly token budget is set but unreadable, so no budget is enforced.

**Why it happens.** The environment variable holds something other than a positive whole number.

**What to do.** Set it to a token count, or unset it.

### model 2009

`The claudecode spend ledger was not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Budget · **Log:** model
- **Fields:** `path`, `err`
- **Find it:** `provider:model id:2009`

**What it means.** A claudecode call's tokens were not added to the weekly spend ledger, so the budget undercounts.

**Why it happens.** The ledger file in the config folder could not be written: permissions or a full disk.

**What to do.** Check that the file named by path is writable.

### model 2010

`A model server at {endpoint} was not added: {problem}`

- **Level:** warning · **Channel:** operational · **Task:** Server · **Log:** model
- **Fields:** `endpoint`, `problem`, `err`
- **Find it:** `provider:model id:2010`

**What it means.** The dashboard's Model page checked a server on the network before adding it as a model, and the check stopped it. The page showed problem; err is the technical reason.

**Why it happens.** The address is wrong or unreachable from the computer running Tenant, the server wants an API key or refused it, it isn't OpenAI-compatible, it offers several models and none was named, or it refused a test message that offered a tool.

**What to do.** Fix what problem names (an address, a key, the model's name, or the server's tool-calling setting), then add it again.

### model 2011

`{provider}'s tool calls weren't confirmed ({tools}): {detail}`

- **Level:** warning · **Channel:** operational · **Task:** Server · **Log:** model
- **Fields:** `provider`, `model`, `tools`, `format`, `detail`
- **Find it:** `provider:model id:2011`

**What it means.** A model server was added, but its test message didn't show a tool call Tenant can read: the model answered without using the tool it was offered (tools none), or the test didn't finish in time (tools unchecked). Tool calls are read in format.

**Why it happens.** The server's tool calling is off (vLLM without --enable-auto-tool-choice and a --tool-call-parser, llama.cpp without --jinja), the model doesn't do tool calls, or it was still loading.

**What to do.** Turn tool calling on in the server and add the model again, or run tenant doctor --deep with it as the main model to repeat the check.

### model 2012

`Couldn't tell whether {model} at {endpoint} can see images: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Vision · **Log:** model
- **Fields:** `model`, `endpoint`, `err`
- **Find it:** `provider:model id:2012`

**What it means.** The vision probe got no clear answer, so images to this model go as notes for now; it tries again in five minutes (TEN-493).

**Why it happens.** The server was unreachable, refused the key, rate-limited the request, failed, or the reply named no colours (a thinking model cut off).

**What to do.** None if it settles. To decide it yourself, use /model vision on or off.

### model 2013

`{model} at {endpoint} refused stream_options; its streamed calls are recorded without token counts`

- **Level:** warning · **Channel:** operational · **Task:** Usage · **Log:** model
- **Fields:** `profile`, `model`, `endpoint`, `err`
- **Find it:** `provider:model id:2013`

**What it means.** A model server refused a streamed request that asked for the reply's token counts, and answered the same request without that field. Tenant stopped sending the field to it; err is the refusal.

**Why it happens.** The server takes OpenAI's stream_options for an unknown field. Without it a streamed reply carries no usage.

**What to do.** None for the turns: they are answered. Their tokens read zero in the run records and in the usage ledger. A newer version of the server may take the field; Tenant asks again after a restart or a model switch.

### model 2014

`A claudecode call's folder was not removed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Call · **Log:** model
- **Fields:** `path`, `err`
- **Find it:** `provider:model id:2014`

**What it means.** The folder one claudecode call ran in, under claude/ in the data folder, is still on disk. It holds that call's system prompt, readable by this account only (TEN-692).

**Why it happens.** The folder could not be deleted: a file in it was still open, or its permissions changed.

**What to do.** Delete the folder named by path. Tenant also clears one that is older than a week.

### model 2015

`{model} at {endpoint} refused response_format; JSON replies are asked for in the prompt alone`

- **Level:** warning · **Channel:** operational · **Task:** Structured output · **Log:** model
- **Fields:** `profile`, `model`, `endpoint`, `err`
- **Find it:** `provider:model id:2015`

**What it means.** A model server refused a request that asked for a reply in a JSON shape (response_format with a JSON schema), and answered the same request without that field. Tenant stopped sending the field to it; err is the refusal.

**Why it happens.** The server, or this model on it, does not take OpenAI's response_format of type json_schema.

**What to do.** None for the jobs: distillation, consolidation, reflection and the soul nudge ask for JSON in their prompts and read it out of the reply. A reply that is not JSON fails that one step (improve/2001 or the job's failure). A newer version of the server may take the field; Tenant asks again after a restart or a model switch.

### model 3001

`Model {profile} unavailable ({reason}): {err}`

- **Level:** error · **Channel:** operational · **Task:** Call · **Log:** model
- **Fields:** `profile`, `backend`, `model`, `reason`, `err`
- **Find it:** `provider:model id:3001`

**What it means.** A model call failed because its provider could not serve it.

**Why it happens.** The server is down or unreachable, rate limited, out of credits, or returned a server error.

**What to do.** Check the provider (/model, doctor). With fallbacks configured the call moved on; otherwise the turn failed.

### model 3002

`Token usage for {model} was not recorded: {err}`

- **Level:** error · **Channel:** operational · **Task:** Usage · **Log:** model
- **Fields:** `model`, `err`
- **Find it:** `provider:model id:3002`

**What it means.** One model call's tokens are missing from the usage ledger (usage.db).

**Why it happens.** The ledger could not be written: a locked or damaged database, or a full disk.

**What to do.** Check usage.db in the data folder; the per-call tokens are also in model's diagnostic events (9002).

### model 5001

`Primary model switched to {provider} ({model})`

- **Level:** info · **Channel:** operational · **Task:** Swap · **Log:** model
- **Fields:** `provider`, `model`, `backend`, `endpoint`
- **Keywords:** `config`
- **Find it:** `provider:model id:5001`

**What it means.** The operator switched the primary model live; every agent and job uses it from the next call.

**Why it happens.** /model use, or a key reload that re-applies the active provider.

**What to do.** None.

### model 5002

`Added {provider}: {kind} server at {endpoint} with {model}`

- **Level:** info · **Channel:** operational · **Task:** Server · **Log:** model
- **Fields:** `provider`, `kind`, `endpoint`, `model`, `auto`, `tools`, `format`
- **Keywords:** `config`
- **Find it:** `provider:model id:5002`

**What it means.** A model server on the network was checked and added as a model from the dashboard's Model page. kind is how Tenant talks to it; auto means its model is found at each start; tools and format say how the test message's tool call came back and how Tenant reads tool calls.

**Why it happens.** The operator added a server on the Model page.

**What to do.** None. It answers once the operator chooses Use this model, or gives it to a helper.

### model 9001

`Model call to {profile}`

- **Level:** info · **Channel:** diagnostic · **Task:** Call · **Log:** model
- **Fields:** `profile`, `backend`, `model`
- **Find it:** `provider:model id:9001`

**What it means.** One call to a model, as an activity under its turn: start, then stop with its duration, or fail with the error.

**Why it happens.** The agent, a sub-agent or a job asked the model for a completion.

**What to do.** None. For slow or failing calls, compare durations across backend and profile.

### model 9002

`{profile} used {prompt_tokens} prompt and {completion_tokens} completion tokens`

- **Level:** info · **Channel:** diagnostic · **Task:** Call · **Log:** model
- **Fields:** `profile`, `backend`, `model`, `prompt_tokens`, `completion_tokens`
- **Find it:** `provider:model id:9002`

**What it means.** The tokens one model call used, as its backend reported them.

**Why it happens.** A call finished and its backend reported usage.

**What to do.** None. Sum them by model or trace to see what a turn or a job cost.

## peering

Writes the `peering` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#peering-1) | info | Listener | `Peer listener on {addr}` |
| [1101](#peering-1101) | info | Pairing | `Paired with {name} at {remote}, filed as {peer}` |
| [1102](#peering-1102) | info | Pairing | `Pairing request from {name} at {remote} was denied` |
| [1103](#peering-1103) | info | Pairing | `Pairing request to {url}` |
| [1201](#peering-1201) | info | Heartbeat | `Peer {peer} is reachable ({latency})` |
| [1301](#peering-1301) | verbose | Connection | `Session from peer {peer}` |
| [1302](#peering-1302) | verbose | RPC | `Peer {peer} called {tool}` |
| [2001](#peering-2001) | warning | Authentication | `A request from {remote} was refused: its token matches no paired peer` |
| [2002](#peering-2002) | warning | Authentication | `peers.json could not be reloaded; peers are checked against the copy in memory: {err}` |
| [2003](#peering-2003) | warning | Authentication | `Peer {peer} authenticated, but peers.json was not updated ({change}): {err}` |
| [2101](#peering-2101) | warning | Pairing | `Pairing request from {remote} refused: too many are pending` |
| [2201](#peering-2201) | warning | Heartbeat | `Peer {peer} is unreachable: {err}` |
| [2202](#peering-2202) | warning | Heartbeat | `Heartbeats stopped: peers.json can't be read: {err}` |
| [2301](#peering-2301) | warning | RPC | `Peer {peer}'s {tool} could not search {store}: {err}` |
| [3001](#peering-3001) | error | Listener | `Peer listener on {addr} did not start: {err}` |
| [3101](#peering-3101) | error | Pairing | `Pairing with {name} failed after approval: {err}` |

### peering 1

`Peer listener on {addr}`

- **Level:** info · **Channel:** operational · **Task:** Listener · **Log:** peering
- **Fields:** `addr`, `tls`
- **Find it:** `provider:peering id:1`

**What it means.** The federation listener that paired peers dial: start, then stop with its uptime, or fail with the error that stopped it.

**Why it happens.** peer.listen is set, or /peer serve started it; it stops at shutdown or when /peer serve moves it.

**What to do.** On a failure, read the error: usually the address was taken or the network went away. /peer serve restarts it.

### peering 1101

`Paired with {name} at {remote}, filed as {peer}`

- **Level:** info · **Channel:** operational · **Task:** Pairing · **Log:** peering
- **Fields:** `name`, `instance`, `remote`, `peer`
- **Find it:** `provider:peering id:1101`

**What it means.** The operator approved a pairing request, and the inviter is now a peer that may dial this instance (sharing nothing yet).

**Why it happens.** Another instance ran tenant peer invite --to (or /peer invite) at this one.

**What to do.** Choose what it may read: /configure peer, or tenant peer share.

### peering 1102

`Pairing request from {name} at {remote} was denied`

- **Level:** info · **Channel:** operational · **Task:** Pairing · **Log:** peering
- **Fields:** `name`, `instance`, `remote`
- **Find it:** `provider:peering id:1102`

**What it means.** A pairing request was refused, so nothing was stored.

**Why it happens.** The operator denied it, or nobody answered within 90 seconds.

**What to do.** None when intended. If it was expected, ask the inviter to try again and approve it when the PINs match.

### peering 1103

`Pairing request to {url}`

- **Level:** info · **Channel:** operational · **Task:** Pairing · **Log:** peering
- **Fields:** `url`
- **Find it:** `provider:peering id:1103`

**What it means.** This instance asked a peer to pair: start, then stop when the peer approved, or fail with why not.

**Why it happens.** The operator ran tenant peer invite --to or /peer invite.

**What to do.** On a failure, read the error: the peer was unreachable, its operator denied it, or its certificate did not match.

### peering 1201

`Peer {peer} is reachable ({latency})`

- **Level:** info · **Channel:** operational · **Task:** Heartbeat · **Log:** peering
- **Fields:** `peer`, `url`, `latency`
- **Find it:** `provider:peering id:1201`

**What it means.** A peer this instance dials answered its heartbeat, for the first time or after being unreachable.

**Why it happens.** The peer started, or its network came back.

**What to do.** None.

### peering 1301

`Session from peer {peer}`

- **Level:** verbose · **Channel:** operational · **Task:** Connection · **Log:** peering
- **Fields:** `peer`
- **Find it:** `provider:peering id:1301`

**What it means.** A paired peer opened a session with the listener: start, then stop when it closes.

**Why it happens.** The peer's heartbeat, a federated search or tenant peer query.

**What to do.** None.

### peering 1302

`Peer {peer} called {tool}`

- **Level:** verbose · **Channel:** operational · **Task:** RPC · **Log:** peering
- **Fields:** `peer`, `tool`
- **Find it:** `provider:peering id:1302`

**What it means.** A paired peer called a tool on this instance: start, then stop with its duration, or fail with its error.

**Why it happens.** The peer's heartbeat (peer_hello), or its agent searching this instance's shared wiki or memory.

**What to do.** On a denial, the peer asked for something this instance doesn't share: share it (/configure peer) or ask its operator. Otherwise, read the error.

### peering 2001

`A request from {remote} was refused: its token matches no paired peer`

- **Level:** warning · **Channel:** operational · **Task:** Authentication · **Log:** peering
- **Fields:** `remote`
- **Find it:** `provider:peering id:2001`

**What it means.** A request reached the listener with a bearer token that is not a current peer's.

**Why it happens.** A removed or revoked peer is still dialing, a peer kept its old token after a rotation, or someone is probing the port.

**What to do.** If the address is a peer you trust, re-pair it or hand it its new token; otherwise block the address.

### peering 2002

`peers.json could not be reloaded; peers are checked against the copy in memory: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Authentication · **Log:** peering
- **Fields:** `err`
- **Find it:** `provider:peering id:2002`

**What it means.** The listener could not re-read peers.json, so a revoke, rotation or new pairing made elsewhere hasn't landed.

**Why it happens.** The file is unreadable or malformed, or the disk failed.

**What to do.** Check peers.json in the config directory. Requests authenticate against the last good copy until it reads again.

### peering 2003

`Peer {peer} authenticated, but peers.json was not updated ({change}): {err}`

- **Level:** warning · **Channel:** operational · **Task:** Authentication · **Log:** peering
- **Fields:** `peer`, `change`, `err`
- **Find it:** `provider:peering id:2003`

**What it means.** A peer's first use of its invite, or of its rotated token, could not be saved.

**Why it happens.** peers.json could not be written.

**What to do.** None at once: the request still authenticates, and the next one retries. If it repeats, check the config directory's permissions.

### peering 2101

`Pairing request from {remote} refused: too many are pending`

- **Level:** warning · **Channel:** operational · **Task:** Pairing · **Log:** peering
- **Fields:** `remote`
- **Find it:** `provider:peering id:2101`

**What it means.** A pairing request was turned away before reaching the operator: each host may have one pending request, and three may be pending in all.

**Why it happens.** The same host asked again before its first request was answered, or many hosts are asking at once.

**What to do.** Answer the pending request. If the requests are unexpected, block the host: the pairing endpoint is open to anyone who can reach the listener.

### peering 2201

`Peer {peer} is unreachable: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Heartbeat · **Log:** peering
- **Fields:** `peer`, `url`, `err`
- **Find it:** `provider:peering id:2201`

**What it means.** A peer this instance dials failed its heartbeat, so its shared knowledge is out of reach.

**Why it happens.** The peer is off or asleep, its network or address changed, or it revoked this instance's token.

**What to do.** Check the peer is running and reachable at its URL. It is reported again when it answers.

### peering 2202

`Heartbeats stopped: peers.json can't be read: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Heartbeat · **Log:** peering
- **Fields:** `err`
- **Find it:** `provider:peering id:2202`

**What it means.** The heartbeat could not read the paired peers, so no peer's liveness is checked.

**Why it happens.** peers.json is unreadable or malformed.

**What to do.** Check peers.json in the config directory; heartbeats resume on the next round after it reads.

### peering 2301

`Peer {peer}'s {tool} could not search {store}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** RPC · **Log:** peering
- **Fields:** `peer`, `tool`, `store`, `err`
- **Find it:** `provider:peering id:2301`

**What it means.** A peer's search of this instance's shared knowledge failed here, so it got partial results or none.

**Why it happens.** The wiki index or a memory store failed: a locked or damaged database, or a disk error.

**What to do.** Check the memory log around this time. The peer's next search tries again.

### peering 3001

`Peer listener on {addr} did not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Listener · **Log:** peering
- **Fields:** `addr`, `err`
- **Find it:** `provider:peering id:3001`

**What it means.** The federation listener could not start, so no peer can reach this instance.

**Why it happens.** The address is in use, a non-loopback address has neither TLS nor peer.transport: overlay, or the peer cert or peers.json could not be read.

**What to do.** Fix the cause the error names, then /peer serve <addr> or restart.

### peering 3101

`Pairing with {name} failed after approval: {err}`

- **Level:** error · **Channel:** operational · **Task:** Pairing · **Log:** peering
- **Fields:** `name`, `remote`, `err`
- **Find it:** `provider:peering id:3101`

**What it means.** The operator approved a pairing, but it could not be completed.

**Why it happens.** A token could not be minted, or peers.json could not be written.

**What to do.** Check the config directory's disk space and permissions, then ask the inviter to try again.

## plugin.atlassian

Writes the `plugin.atlassian` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginatlassian-1) | info | Lifecycle | `Jira started` |
| [2](#pluginatlassian-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginatlassian-3) | info | Lifecycle | `{target} disabled` |
| [1101](#pluginatlassian-1101) | info | Auth | `Jira OAuth token refreshed` |
| [2001](#pluginatlassian-2001) | warning | API | `Jira rate limit reached on {op}: HTTP {status}` |
| [2101](#pluginatlassian-2101) | warning | Auth | `Jira's rotated refresh token not saved: {err}` |
| [2102](#pluginatlassian-2102) | warning | Auth | `Open the sign-in URL to authorize Tenant's Jira access` |
| [3001](#pluginatlassian-3001) | error | Lifecycle | `Jira could not start: {err}` |
| [3002](#pluginatlassian-3002) | error | API | `Jira refused the credentials on {op}: HTTP {status}` |
| [3003](#pluginatlassian-3003) | error | API | `Jira API call {op} failed: {err}` |
| [3101](#pluginatlassian-3101) | error | Auth | `Jira OAuth token refresh failed: {err}` |

### plugin.atlassian 1

`Jira started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.atlassian
- **Find it:** `provider:plugin.atlassian id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.atlassian 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.atlassian
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.atlassian id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.atlassian 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.atlassian
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.atlassian id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.atlassian 1101

`Jira OAuth token refreshed`

- **Level:** info · **Channel:** operational · **Task:** Auth · **Log:** plugin.atlassian
- **Find it:** `provider:plugin.atlassian id:1101`

**What it means.** The OAuth access token expired and was renewed; the rotated refresh token was saved.

**Why it happens.** Atlassian access tokens last an hour.

**What to do.** None.

### plugin.atlassian 2001

`Jira rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.atlassian
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.atlassian id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.atlassian 2101

`Jira's rotated refresh token not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Auth · **Log:** plugin.atlassian
- **Fields:** `err`
- **Find it:** `provider:plugin.atlassian id:2101`

**What it means.** Atlassian rotated the refresh token, and the new one could not be written, so the call that refreshed it failed and the saved token may no longer work.

**Why it happens.** The token cache or its directory can't be written: permissions or a full disk.

**What to do.** Fix what the error names. If Jira calls then fail to refresh, sign in again with `tenant atlassian login`.

### plugin.atlassian 2102

`Open the sign-in URL to authorize Tenant's Jira access`

- **Level:** warning · **Channel:** operational · **Task:** Auth · **Log:** plugin.atlassian
- **Fields:** `url`
- **Find it:** `provider:plugin.atlassian id:2102`

**What it means.** Signing in to Jira needs the operator's browser, and it could not be opened for them.

**Why it happens.** No browser opener in this process (a service, a remote shell), or opening it failed.

**What to do.** Open the logged url in a browser on this machine and approve access; the sign-in completes by itself.

### plugin.atlassian 3001

`Jira could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.atlassian
- **Fields:** `err`
- **Find it:** `provider:plugin.atlassian id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.atlassian 3002

`Jira refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.atlassian
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.atlassian id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.atlassian 3003

`Jira API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.atlassian
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.atlassian id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

### plugin.atlassian 3101

`Jira OAuth token refresh failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Auth · **Log:** plugin.atlassian
- **Fields:** `err`
- **Find it:** `provider:plugin.atlassian id:3101`

**What it means.** The access token could not be renewed, so Jira calls fail.

**Why it happens.** The refresh token was revoked, expired after 90 days unused, or the OAuth app's secret changed.

**What to do.** Sign in again with `tenant atlassian login`, then /enable atlassian.

## plugin.crm

Writes the `plugin.crm` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#plugincrm-1) | info (retired) | Lifecycle | `CRM started` |
| [2](#plugincrm-2) | info (retired) | Lifecycle | `{target} enabled` |
| [3](#plugincrm-3) | info (retired) | Lifecycle | `{target} disabled` |
| [3001](#plugincrm-3001) | error (retired) | Lifecycle | `CRM could not start: {err}` |
| [3101](#plugincrm-3101) | error (retired) | Tool | `crm-tool {subcommand} could not run: {err}` |

### plugin.crm 1

`CRM started`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.crm
- **Find it:** `provider:plugin.crm id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.crm 2

`{target} enabled`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.crm
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.crm id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.crm 3

`{target} disabled`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.crm
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.crm id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.crm 3001

`CRM could not start: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.crm
- **Fields:** `err`
- **Find it:** `provider:plugin.crm id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.crm 3101

`crm-tool {subcommand} could not run: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** error · **Channel:** operational · **Task:** Tool · **Log:** plugin.crm
- **Fields:** `subcommand`, `err`
- **Find it:** `provider:plugin.crm id:3101`

**What it means.** The external crm-tool did not run to completion, so the CRM tool failed. A run that exits with an error is the tool's answer, and is not logged.

**Why it happens.** The binary is missing or not executable, or it ran past its timeout.

**What to do.** Check --crm-tool-path (or $CRM_TOOL_PATH), and run the tool by hand to see where it hangs.

## plugin.desktop

Writes the `plugin.desktop` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#plugindesktop-1) | info | Lifecycle | `Screen started` |
| [2](#plugindesktop-2) | info | Lifecycle | `{target} enabled` |
| [3](#plugindesktop-3) | info | Lifecycle | `{target} disabled` |
| [1101](#plugindesktop-1101) | info | Look | `picture {picture} of the screen taken: {width} by {height}` |
| [1102](#plugindesktop-1102) | info | Act | `{tool} sent: {what}` |
| [1103](#plugindesktop-1103) | info | Switch | `computer use switched {state} on this machine, {by}` |
| [1104](#plugindesktop-1104) | info | Access | `macOS was asked to show its request for {what}, by {by}` |
| [1105](#plugindesktop-1105) | info | Access | `macOS now lets Tenant see the screen: {screen}; click and type: {input}` |
| [2101](#plugindesktop-2101) | warning | Refusal | `{tool} refused: the request did not come from the terminal app, a signed-in dashboard or a scheduled job that may use the computer` |
| [2102](#plugindesktop-2102) | warning | Refusal | `{tool} refused: {reason}` |
| [2103](#plugindesktop-2103) | warning | Refusal | `the key combination {keys} was refused: Tenant never sends it` |
| [2104](#plugindesktop-2104) | warning | Refusal | `{tool} was approved and not sent: another request was waiting for an answer` |
| [2105](#plugindesktop-2105) | warning | Refusal | `{tool} refused: computer use is switched off on this machine` |
| [2106](#plugindesktop-2106) | warning | Access | `macOS's permissions for Tenant could not be read or asked for: {why}` |
| [3001](#plugindesktop-3001) | error | Lifecycle | `Screen could not start: {err}` |
| [3101](#plugindesktop-3101) | error | Access | `{tool} could not run: {err}` |
| [3102](#plugindesktop-3102) | error | Driver | `{tool} failed: {err}` |

### plugin.desktop 1

`Screen started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.desktop
- **Find it:** `provider:plugin.desktop id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.desktop 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.desktop
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.desktop id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.desktop 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.desktop
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.desktop id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.desktop 1101

`picture {picture} of the screen taken: {width} by {height}`

- **Level:** info · **Channel:** operational · **Task:** Look · **Log:** plugin.desktop
- **Fields:** `picture`, `width`, `height`, `display`, `tool`
- **Find it:** `provider:plugin.desktop id:1101`

**What it means.** The agent took a picture of the screen, or of part of it, and the model was given it.

**Why it happens.** The model called desktop_look or desktop_zoom and the operator approved it, or allowed it beforehand (the computer permission, or one scheduled job's Use the computer).

**What to do.** Nothing to do; this is the record of what the model was shown and when. The picture is saved with the conversation's other images.

### plugin.desktop 1102

`{tool} sent: {what}`

- **Level:** info · **Channel:** operational · **Task:** Act · **Log:** plugin.desktop
- **Fields:** `tool`, `what`
- **Find it:** `provider:plugin.desktop id:1102`

**What it means.** The agent clicked, dragged, scrolled, typed or pressed a key on this computer.

**Why it happens.** The model called the tool and the operator approved that one action, or allowed it beforehand (the computer permission, or one scheduled job's Use the computer).

**What to do.** Nothing to do. Typed text is recorded as a count of characters, never as the text.

### plugin.desktop 1103

`computer use switched {state} on this machine, {by}`

- **Level:** info · **Channel:** operational · **Task:** Switch · **Log:** plugin.desktop
- **Fields:** `state`, `by`
- **Find it:** `provider:plugin.desktop id:1103`

**What it means.** The machine's switch for computer use was turned on or off. With it on, the agent may be shown the screen and may click and type, after approval or as the computer permission allows; with it off the screen tools do not run at all.

**Why it happens.** The operator used /computer or the dashboard's switch on a master, or `tenant child desktop` on a fleet machine.

**What to do.** Nothing to do if that was you. If it was not, switch it off and find out who has the terminal, the dashboard or the machine.

### plugin.desktop 1104

`macOS was asked to show its request for {what}, by {by}`

- **Level:** info · **Channel:** operational · **Task:** Access · **Log:** plugin.desktop
- **Fields:** `what`, `by`
- **Find it:** `provider:plugin.desktop id:1104`

**What it means.** Tenant had macOS put its own request on this Mac's screen, for Screen & System Audio Recording (screen) or for Accessibility (input), and opened System Settings at that list.

**Why it happens.** The operator ran `tenant child install`, `tenant child desktop enable` or `tenant child desktop access` on this Mac, or, on its master, switched computer use on or pressed Ask on its screen on the machine's page of the dashboard.

**What to do.** Switch Tenant on in the list System Settings shows. If Tenant is not in it, add it with +. Nothing is allowed until a person at the Mac does so.

### plugin.desktop 1105

`macOS now lets Tenant see the screen: {screen}; click and type: {input}`

- **Level:** info · **Channel:** operational · **Task:** Access · **Log:** plugin.desktop
- **Fields:** `screen`, `input`
- **Find it:** `provider:plugin.desktop id:1105`

**What it means.** What macOS allows Tenant on this Mac changed since Tenant last looked: seeing the screen, and clicking and typing, each on or off.

**Why it happens.** A person at the Mac switched Tenant on or off in System Settings, a management profile did, or an update replaced the binary: macOS ties both permissions to the exact binary until Tenant is signed with a Developer ID.

**What to do.** Nothing to do if that was meant. If it went off after an update, take Tenant out of both lists and ask again: `tenant child desktop access` on the Mac, or Ask on its screen on the master.

### plugin.desktop 2101

`{tool} refused: the request did not come from the terminal app, a signed-in dashboard or a scheduled job that may use the computer`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** plugin.desktop
- **Fields:** `tool`
- **Find it:** `provider:plugin.desktop id:2101`

**What it means.** A screen tool was refused before anyone was asked, because the turn came from a chat relay, a scheduled job that was not given Use the computer, a script with the API key, or a program that starts turns of its own.

**Why it happens.** A message over Discord or iMessage, a scheduled job without Use the computer among its own settings, a request made with the dashboard's API key, or a turn neither the terminal app nor a signed-in dashboard started (an eval, an MCP client driving Tenant) led the model to call a screen tool. Nobody is behind those to answer for what a click would do.

**What to do.** Nothing to do if that was not meant. To work the screen, ask from the terminal app, or from the dashboard in a signed-in browser. To let one scheduled job work it, set Use the computer to Allow for that job on the Scheduled jobs page.

### plugin.desktop 2102

`{tool} refused: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** plugin.desktop
- **Fields:** `tool`, `reason`
- **Find it:** `provider:plugin.desktop id:2102`

**What it means.** A screen action was refused, before anyone was asked, because of the program it was aimed at: a terminal, a script editor, a code editor or another place on the list that runs what is typed, such as the Run dialog and Task Scheduler on Windows (keys, text and anything that could paste), or Tenant's own dashboard (everything).

**Why it happens.** What is typed into a terminal runs as a command, past the rules os_exec answers to; and the dashboard's buttons answer Tenant's own requests and change its permissions.

**What to do.** Nothing to do. To run a command, the agent uses os_exec. If the dashboard was in the way, keep it in a window of its own.

### plugin.desktop 2103

`the key combination {keys} was refused: Tenant never sends it`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** plugin.desktop
- **Fields:** `keys`
- **Find it:** `provider:plugin.desktop id:2103`

**What it means.** The model asked for a key combination Tenant never sends: one that locks the screen, logs out, force quits or switches console, or on Windows opens the Run dialog.

**Why it happens.** The model chose it, by mistake or because something on the screen told it to.

**What to do.** Nothing to do. If it follows text the agent read on the screen, treat that page or document as hostile.

### plugin.desktop 2104

`{tool} was approved and not sent: another request was waiting for an answer`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** plugin.desktop
- **Fields:** `tool`
- **Find it:** `provider:plugin.desktop id:2104`

**What it means.** The operator approved a screen action while another request for approval was still open, and the action was not sent.

**Why it happens.** The model asked for two things at once. The other request's Approve button may be on the screen, and a click could have pressed it.

**What to do.** Nothing to do: the model is told to ask for one screen action at a time. Answer the other request; the agent asks again.

### plugin.desktop 2105

`{tool} refused: computer use is switched off on this machine`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** plugin.desktop
- **Fields:** `tool`
- **Find it:** `provider:plugin.desktop id:2105`

**What it means.** A screen tool was called while the machine's switch for computer use was off. Nothing ran and nobody was asked.

**Why it happens.** The tools were enabled some other way (the Tools page, a fleet call) or the model called one from memory.

**What to do.** Nothing to do. To let the agent work the screen, switch computer use on: /computer enable, the dashboard, or `tenant child desktop enable` on a fleet machine.

### plugin.desktop 2106

`macOS's permissions for Tenant could not be read or asked for: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** plugin.desktop
- **Fields:** `why`
- **Find it:** `provider:plugin.desktop id:2106`

**What it means.** Tenant could not read what macOS allows it on this Mac, or a request to have macOS show its permission request did not go through or went only part of the way.

**Why it happens.** Nobody is logged in at the Mac's screen, the helper script failed or ran out of time, System Settings did not open, or the child's audit log could not take the record of the request.

**What to do.** Read why. Log in at the Mac and ask again. If System Settings did not open, open Privacy & Security there by hand.

### plugin.desktop 3001

`Screen could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.desktop
- **Fields:** `err`
- **Find it:** `provider:plugin.desktop id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.desktop 3101

`{tool} could not run: {err}`

- **Level:** error · **Channel:** operational · **Task:** Access · **Log:** plugin.desktop
- **Fields:** `tool`, `err`
- **Find it:** `provider:plugin.desktop id:3101`

**What it means.** A screen tool failed because the operating system has not allowed Tenant to read the screen or to send clicks and keys.

**Why it happens.** On macOS the program Tenant was started from (the terminal app, or Tenant itself as a service) is not switched on under Screen & System Audio Recording or under Accessibility. On Windows Tenant runs as a service in session 0, which has no screen; the screen is locked or showing a sign-in or administrator prompt; or the program aimed at runs as administrator and Tenant does not.

**What to do.** On macOS switch it on in System Settings, Privacy & Security, then quit that program and start it again; `tenant doctor` shows which of the two is missing. On a fleet Mac the child is the program: `tenant child desktop access` there, or Ask on its screen on the master, has macOS ask. On Windows run Tenant in the signed-in person's session (the terminal app, or `tenant service install` without --system), unlock the screen or answer the prompt, or leave that program to the operator.

### plugin.desktop 3102

`{tool} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Driver · **Log:** plugin.desktop
- **Fields:** `tool`, `err`
- **Find it:** `provider:plugin.desktop id:3102`

**What it means.** A screen tool failed in the operating system's own screenshot or event programs.

**Why it happens.** The display went away, the session is locked, the screenshot is too large to hand to a model, or the operating system changed something Tenant relies on.

**What to do.** Read the error. Unlock the session and try again; if it persists on an unlocked desktop, report it with the error text.

## plugin.github

Writes the `plugin.github` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#plugingithub-1) | info | Lifecycle | `GitHub started` |
| [2](#plugingithub-2) | info | Lifecycle | `{target} enabled` |
| [3](#plugingithub-3) | info | Lifecycle | `{target} disabled` |
| [1101](#plugingithub-1101) | info | Merge | `Merged {repo} #{number} at {sha}` |
| [2001](#plugingithub-2001) | warning | API | `GitHub rate limit reached on {op}: HTTP {status}` |
| [2101](#plugingithub-2101) | warning | Merge | `Refused to merge {repo} #{number}: {rule}` |
| [3001](#plugingithub-3001) | error | Lifecycle | `GitHub could not start: {err}` |
| [3002](#plugingithub-3002) | error | API | `GitHub refused the credentials on {op}: HTTP {status}` |
| [3003](#plugingithub-3003) | error | API | `GitHub API call {op} failed: {err}` |

### plugin.github 1

`GitHub started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.github
- **Find it:** `provider:plugin.github id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.github 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.github
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.github id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.github 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.github
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.github id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.github 1101

`Merged {repo} #{number} at {sha}`

- **Level:** info · **Channel:** operational · **Task:** Merge · **Log:** plugin.github
- **Fields:** `repo`, `number`, `sha`, `method`
- **Find it:** `provider:plugin.github id:1101`

**What it means.** The agent merged a pull request after every merge rule passed and the merge was approved.

**Why it happens.** The agent called github_merge on a PR that was ready, and a person or an explicit github_merge tool rule approved it.

**What to do.** None. The approval that let it run is on this record.

### plugin.github 2001

`GitHub rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.github
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.github id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.github 2101

`Refused to merge {repo} #{number}: {rule}`

- **Level:** warning · **Channel:** operational · **Task:** Merge · **Log:** plugin.github
- **Fields:** `repo`, `number`, `sha`, `rule`, `reason`
- **Find it:** `provider:plugin.github id:2101`

**What it means.** The agent asked to merge a pull request and the merge gate refused it.

**Why it happens.** A merge rule failed (config, ready, ci, security_review, docs), the PR changed while approval was pending, or the merge wasn't approved.

**What to do.** Read reason. The agent was told the same thing and the fix; a person can merge the PR by hand.

### plugin.github 3001

`GitHub could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.github
- **Fields:** `err`
- **Find it:** `provider:plugin.github id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.github 3002

`GitHub refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.github
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.github id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.github 3003

`GitHub API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.github
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.github id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

## plugin.gsuite

Writes the `plugin.gsuite` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#plugingsuite-1) | info | Lifecycle | `Google Workspace started` |
| [2](#plugingsuite-2) | info | Lifecycle | `{target} enabled` |
| [3](#plugingsuite-3) | info | Lifecycle | `{target} disabled` |
| [1101](#plugingsuite-1101) | info | Auth | `Google access token refreshed; valid until {expires}` |
| [2001](#plugingsuite-2001) | warning | API | `Google Workspace rate limit reached on {op}: HTTP {status}` |
| [2101](#plugingsuite-2101) | warning | Auth | `Rotated Google OAuth token not saved; a restart may need a new sign-in: {err}` |
| [2102](#plugingsuite-2102) | warning | Auth | `Could not open a browser; open the sign-in URL to authorize Google: {err}` |
| [3001](#plugingsuite-3001) | error | Lifecycle | `Google Workspace could not start: {err}` |
| [3002](#plugingsuite-3002) | error | API | `Google Workspace refused the credentials on {op}: HTTP {status}` |
| [3003](#plugingsuite-3003) | error | API | `Google Workspace API call {op} failed: {err}` |
| [3101](#plugingsuite-3101) | error | Auth | `Google access token refresh failed: {err}` |

### plugin.gsuite 1

`Google Workspace started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.gsuite
- **Find it:** `provider:plugin.gsuite id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.gsuite 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.gsuite
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.gsuite id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.gsuite 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.gsuite
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.gsuite id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.gsuite 1101

`Google access token refreshed; valid until {expires}`

- **Level:** info · **Channel:** operational · **Task:** Auth · **Log:** plugin.gsuite
- **Fields:** `expires`
- **Find it:** `provider:plugin.gsuite id:1101`

**What it means.** A new access token was minted for the Gmail, Calendar and Drive calls.

**Why it happens.** The previous one was about to expire, or this is the first call since the plugin started.

**What to do.** None.

### plugin.gsuite 2001

`Google Workspace rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.gsuite
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.gsuite id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.gsuite 2101

`Rotated Google OAuth token not saved; a restart may need a new sign-in: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Auth · **Log:** plugin.gsuite
- **Fields:** `err`
- **Find it:** `provider:plugin.gsuite id:2101`

**What it means.** Google rotated the refresh token, and the new one could not be written to the credentials. The plugin keeps working until Tenant restarts.

**Why it happens.** The credentials file or its directory can't be written: permissions, a full disk, or a lock another process holds.

**What to do.** Fix what the error names; the save is retried on the next refresh. After a restart that finds the old token refused, run /configure gsuite again.

### plugin.gsuite 2102

`Could not open a browser; open the sign-in URL to authorize Google: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Auth · **Log:** plugin.gsuite
- **Fields:** `url`, `err`
- **Find it:** `provider:plugin.gsuite id:2102`

**What it means.** Signing in to Google needs the operator's browser, and it could not be opened for them.

**Why it happens.** No browser opener in this process (a service, a remote shell), or opening it failed.

**What to do.** Open the logged url in a browser on this machine and approve access; the sign-in completes by itself.

### plugin.gsuite 3001

`Google Workspace could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.gsuite
- **Fields:** `err`
- **Find it:** `provider:plugin.gsuite id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.gsuite 3002

`Google Workspace refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.gsuite
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.gsuite id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.gsuite 3003

`Google Workspace API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.gsuite
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.gsuite id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

### plugin.gsuite 3101

`Google access token refresh failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Auth · **Log:** plugin.gsuite
- **Fields:** `err`
- **Find it:** `provider:plugin.gsuite id:3101`

**What it means.** No access token could be minted, so every Gmail, Calendar and Drive call fails.

**Why it happens.** The OAuth refresh token was revoked or expired, the service account's key or delegation changed, or gcloud is signed out.

**What to do.** Sign in again with /configure gsuite (for gcloud mode, `gcloud auth login`); `tenant doctor` checks the setup.

## plugin.onepassword

Writes the `plugin.onepassword` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginonepassword-1) | info | Lifecycle | `1Password started` |
| [2](#pluginonepassword-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginonepassword-3) | info | Lifecycle | `{target} disabled` |
| [1101](#pluginonepassword-1101) | info | Secrets | `a secret was read: {reference}` |
| [1102](#pluginonepassword-1102) | info | Items | `item created: {title} in {vault}` |
| [1103](#pluginonepassword-1103) | info | Items | `item edited: {item}` |
| [1104](#pluginonepassword-1104) | info | Items | `item archived: {item}` |
| [2101](#pluginonepassword-2101) | warning | API | `1Password rate limit reached on {op}` |
| [2102](#pluginonepassword-2102) | warning | Auth | `a 1Password request was not approved in the app: {op}` |
| [3001](#pluginonepassword-3001) | error | Lifecycle | `1Password could not start: {err}` |
| [3101](#pluginonepassword-3101) | error | CLI | `the 1Password CLI was not found: {err}` |
| [3102](#pluginonepassword-3102) | error | Auth | `1Password refused the sign-in: {err}` |
| [3103](#pluginonepassword-3103) | error | Auth | `the 1Password app did not answer the CLI: {err}` |
| [3104](#pluginonepassword-3104) | error | API | `the 1Password Connect server did not answer: {err}` |

### plugin.onepassword 1

`1Password started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.onepassword
- **Find it:** `provider:plugin.onepassword id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.onepassword 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.onepassword
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.onepassword id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.onepassword 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.onepassword
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.onepassword id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.onepassword 1101

`a secret was read: {reference}`

- **Level:** info · **Channel:** operational · **Task:** Secrets · **Log:** plugin.onepassword
- **Fields:** `reference`
- **Find it:** `provider:plugin.onepassword id:1101`

**What it means.** The agent resolved one op:// reference with op_read and received the value.

**Why it happens.** The model asked for it and the egress gate allowed it.

**What to do.** Nothing to do; this is the audit trail. Review it if a secret was read that the task did not need.

### plugin.onepassword 1102

`item created: {title} in {vault}`

- **Level:** info · **Channel:** operational · **Task:** Items · **Log:** plugin.onepassword
- **Fields:** `title`, `vault`
- **Find it:** `provider:plugin.onepassword id:1102`

**What it means.** The agent stored a new item in a vault.

**Why it happens.** op_create was called and the write gate allowed it.

**What to do.** Nothing to do.

### plugin.onepassword 1103

`item edited: {item}`

- **Level:** info · **Channel:** operational · **Task:** Items · **Log:** plugin.onepassword
- **Fields:** `item`
- **Find it:** `provider:plugin.onepassword id:1103`

**What it means.** The agent changed fields on an item.

**Why it happens.** op_edit was called and the write gate allowed it.

**What to do.** Nothing to do.

### plugin.onepassword 1104

`item archived: {item}`

- **Level:** info · **Channel:** operational · **Task:** Items · **Log:** plugin.onepassword
- **Fields:** `item`
- **Find it:** `provider:plugin.onepassword id:1104`

**What it means.** The agent moved an item to the vault's Archive.

**Why it happens.** op_delete was called and the destructive gate confirmed it.

**What to do.** Restore it from the Archive in 1Password if it was a mistake.

### plugin.onepassword 2101

`1Password rate limit reached on {op}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.onepassword
- **Fields:** `op`
- **Find it:** `provider:plugin.onepassword id:2101`

**What it means.** A call was refused because the service account's hourly or daily request limit is used up.

**Why it happens.** The agent made more calls than the plan allows (individual, Families and Teams: 1,000 reads and 100 writes an hour per token, and 1,000 requests a day, 5,000 on Teams; Business: 10,000, 1,000 and 50,000).

**What to do.** Wait for the window to reset; cut the calls per turn; move to a plan with a higher limit; or use a Connect server, which has no such limit.

### plugin.onepassword 2102

`a 1Password request was not approved in the app: {op}`

- **Level:** warning · **Channel:** operational · **Task:** Auth · **Log:** plugin.onepassword
- **Fields:** `op`
- **Find it:** `provider:plugin.onepassword id:2102`

**What it means.** The 1Password app asked the person at the machine to approve the agent's call, and the prompt was dismissed or timed out.

**Why it happens.** Nobody answered within two minutes, or the person chose not to approve.

**What to do.** Nothing to do if that was the intent. Otherwise ask the agent again and approve the prompt; one approval lasts until ten idle minutes pass or the app locks.

### plugin.onepassword 3001

`1Password could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.onepassword
- **Fields:** `err`
- **Find it:** `provider:plugin.onepassword id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.onepassword 3101

`the 1Password CLI was not found: {err}`

- **Level:** error · **Channel:** operational · **Task:** CLI · **Log:** plugin.onepassword
- **Fields:** `err`
- **Find it:** `provider:plugin.onepassword id:3101`

**What it means.** The plugin could not start the op command-line tool, so no 1Password tool works.

**Why it happens.** op is not installed, not on the PATH of the account Tenant runs as, or the op_path setting points at the wrong file.

**What to do.** Install the 1Password CLI, or set op_path in `/configure onepassword` to the full path of op.

### plugin.onepassword 3102

`1Password refused the sign-in: {err}`

- **Level:** error · **Channel:** operational · **Task:** Auth · **Log:** plugin.onepassword
- **Fields:** `err`
- **Find it:** `provider:plugin.onepassword id:3102`

**What it means.** Every call failed because 1Password did not accept the plugin's sign-in.

**Why it happens.** The service account or Connect token was revoked, expired, mistyped, or belongs to another account; or, with desktop sign-in, the account is not signed in to the 1Password app.

**What to do.** Store a current token with `/configure onepassword`, or sign in to the account in the 1Password app.

### plugin.onepassword 3103

`the 1Password app did not answer the CLI: {err}`

- **Level:** error · **Channel:** operational · **Task:** Auth · **Log:** plugin.onepassword
- **Fields:** `err`
- **Find it:** `provider:plugin.onepassword id:3103`

**What it means.** The plugin signs in through the 1Password desktop app, and op could not reach it, so no 1Password tool works.

**Why it happens.** The app is closed or locked out of reach, its `Integrate with 1Password CLI` setting is off, or Tenant runs in a session the app is not in (a service, a scheduled task, an SSH login).

**What to do.** Open 1Password on this machine and turn on Settings, Developer, `Integrate with 1Password CLI`; run Tenant in the same desktop session; or switch the plugin to a service account or a Connect server.

### plugin.onepassword 3104

`the 1Password Connect server did not answer: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.onepassword
- **Fields:** `err`
- **Find it:** `provider:plugin.onepassword id:3104`

**What it means.** The plugin reaches 1Password through a Connect server, and a call to it got no answer, so no 1Password tool works.

**Why it happens.** The Connect containers are stopped, the address in the settings is wrong, or the network or a firewall is in the way.

**What to do.** Start the Connect server (its API and sync containers), check `connect_host` in `/configure onepassword`, and run `tenant doctor`.

## plugin.os

Writes the `plugin.os` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginos-1) | info | Lifecycle | `OS started` |
| [2](#pluginos-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginos-3) | info | Lifecycle | `{target} disabled` |
| [3001](#pluginos-3001) | error | Lifecycle | `OS could not start: {err}` |

### plugin.os 1

`OS started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.os
- **Find it:** `provider:plugin.os id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.os 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.os
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.os id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.os 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.os
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.os id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.os 3001

`OS could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.os
- **Fields:** `err`
- **Find it:** `provider:plugin.os id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

## plugin.simplefin

Writes the `plugin.simplefin` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginsimplefin-1) | info | Lifecycle | `SimpleFIN started` |
| [2](#pluginsimplefin-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginsimplefin-3) | info | Lifecycle | `{target} disabled` |
| [2001](#pluginsimplefin-2001) | warning | API | `SimpleFIN rate limit reached on {op}: HTTP {status}` |
| [3001](#pluginsimplefin-3001) | error | Lifecycle | `SimpleFIN could not start: {err}` |
| [3002](#pluginsimplefin-3002) | error | API | `SimpleFIN refused the credentials on {op}: HTTP {status}` |
| [3003](#pluginsimplefin-3003) | error | API | `SimpleFIN API call {op} failed: {err}` |

### plugin.simplefin 1

`SimpleFIN started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.simplefin
- **Find it:** `provider:plugin.simplefin id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.simplefin 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.simplefin
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.simplefin id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.simplefin 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.simplefin
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.simplefin id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.simplefin 2001

`SimpleFIN rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.simplefin
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.simplefin id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.simplefin 3001

`SimpleFIN could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.simplefin
- **Fields:** `err`
- **Find it:** `provider:plugin.simplefin id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.simplefin 3002

`SimpleFIN refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.simplefin
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.simplefin id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.simplefin 3003

`SimpleFIN API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.simplefin
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.simplefin id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

## plugin.sql

Writes the `plugin.sql` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginsql-1) | info | Lifecycle | `SQL started` |
| [2](#pluginsql-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginsql-3) | info | Lifecycle | `{target} disabled` |
| [3001](#pluginsql-3001) | error | Lifecycle | `SQL could not start: {err}` |
| [3101](#pluginsql-3101) | error | Database | `SQL database schema unreadable: {err}` |

### plugin.sql 1

`SQL started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.sql
- **Find it:** `provider:plugin.sql id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.sql 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.sql
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.sql id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.sql 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.sql
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.sql id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.sql 3001

`SQL could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.sql
- **Fields:** `err`
- **Find it:** `provider:plugin.sql id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.sql 3101

`SQL database schema unreadable: {err}`

- **Level:** error · **Channel:** operational · **Task:** Database · **Log:** plugin.sql
- **Fields:** `err`
- **Find it:** `provider:plugin.sql id:3101`

**What it means.** The database's schema could not be read, so the agent can't see its tables.

**Why it happens.** The file was moved, deleted, locked by another program, or is corrupt.

**What to do.** Check the database file named by --sql-db or /configure sql; `sqlite3 <file> 'PRAGMA integrity_check'` tests it.

## plugin.web

Writes the `plugin.web` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginweb-1) | info | Lifecycle | `Web started` |
| [2](#pluginweb-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginweb-3) | info | Lifecycle | `{target} disabled` |
| [2001](#pluginweb-2001) | warning | API | `Web rate limit reached on {op}: HTTP {status}` |
| [3001](#pluginweb-3001) | error | Lifecycle | `Web could not start: {err}` |
| [3002](#pluginweb-3002) | error | API | `Web refused the credentials on {op}: HTTP {status}` |
| [3003](#pluginweb-3003) | error | API | `Web API call {op} failed: {err}` |

### plugin.web 1

`Web started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.web
- **Find it:** `provider:plugin.web id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.web 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.web
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.web id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.web 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.web
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.web id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.web 2001

`Web rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.web
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.web id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.web 3001

`Web could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.web
- **Fields:** `err`
- **Find it:** `provider:plugin.web id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.web 3002

`Web refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.web
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.web id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.web 3003

`Web API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.web
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.web id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

## plugin.wiki

Writes the `plugin.wiki` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginwiki-1) | info | Lifecycle | `Wiki started` |
| [2](#pluginwiki-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginwiki-3) | info | Lifecycle | `{target} disabled` |
| [2101](#pluginwiki-2101) | warning | Index | `Wiki embedder unreachable at start; using the declared dimension {declared_dim}: {err}` |
| [2102](#pluginwiki-2102) | warning | Index | `Wiki initial reindex failed; it reindexes on the first search: {err}` |
| [3001](#pluginwiki-3001) | error | Lifecycle | `Wiki could not start: {err}` |

### plugin.wiki 1

`Wiki started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.wiki
- **Find it:** `provider:plugin.wiki id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.wiki 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.wiki
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.wiki id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.wiki 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.wiki
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.wiki id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.wiki 2101

`Wiki embedder unreachable at start; using the declared dimension {declared_dim}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Index · **Log:** plugin.wiki
- **Fields:** `declared_dim`, `err`
- **Find it:** `provider:plugin.wiki id:2101`

**What it means.** The embedding model did not answer when the wiki started, so the index uses the dimension its profile declares and reindexes on the first search.

**Why it happens.** The embedder's server is down, still loading, or unreachable.

**What to do.** Check the embedder role's backend (`tenant doctor`). The wiki heals on its own once it answers.

### plugin.wiki 2102

`Wiki initial reindex failed; it reindexes on the first search: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Index · **Log:** plugin.wiki
- **Fields:** `err`
- **Find it:** `provider:plugin.wiki id:2102`

**What it means.** The notes changed since the index was saved, and they could not be embedded at start, so searches may miss them until the first search reindexes.

**Why it happens.** The embedder is down, or a note could not be read.

**What to do.** Check the embedder role's backend; or run `tenant wiki reindex` once it answers.

### plugin.wiki 3001

`Wiki could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.wiki
- **Fields:** `err`
- **Find it:** `provider:plugin.wiki id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

## plugin.x

Writes the `plugin.x` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#pluginx-1) | info | Lifecycle | `X started` |
| [2](#pluginx-2) | info | Lifecycle | `{target} enabled` |
| [3](#pluginx-3) | info | Lifecycle | `{target} disabled` |
| [1101](#pluginx-1101) | info | Auth | `X user token refreshed` |
| [2001](#pluginx-2001) | warning | API | `X rate limit reached on {op}: HTTP {status}` |
| [3001](#pluginx-3001) | error | Lifecycle | `X could not start: {err}` |
| [3002](#pluginx-3002) | error | API | `X refused the credentials on {op}: HTTP {status}` |
| [3003](#pluginx-3003) | error | API | `X API call {op} failed: {err}` |
| [3101](#pluginx-3101) | error | Auth | `X user token refresh failed: {err}` |

### plugin.x 1

`X started`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.x
- **Find it:** `provider:plugin.x id:1`

**What it means.** The plugin was built and its tools can run.

**Why it happens.** Tenant started with the plugin configured, or the operator enabled it for the first time since.

**What to do.** None.

### plugin.x 2

`{target} enabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.x
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.x id:2`

**What it means.** The operator turned the plugin, or one of its tools, on.

**Why it happens.** An /enable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.x 3

`{target} disabled`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.x
- **Fields:** `target`, `tools`
- **Find it:** `provider:plugin.x id:3`

**What it means.** The operator turned the plugin, or one of its tools, off. The agent can't call it until it is enabled again.

**Why it happens.** A /disable in the terminal, or the Tools page of the dashboard.

**What to do.** None.

### plugin.x 1101

`X user token refreshed`

- **Level:** info · **Channel:** operational · **Task:** Auth · **Log:** plugin.x
- **Find it:** `provider:plugin.x id:1101`

**What it means.** The user-context access token expired and was renewed with the refresh token, which X rotates; both were saved.

**Why it happens.** X access tokens last about two hours.

**What to do.** None.

### plugin.x 2001

`X rate limit reached on {op}: HTTP {status}`

- **Level:** warning · **Channel:** operational · **Task:** API · **Log:** plugin.x
- **Fields:** `op`, `status`, `retry`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.x id:2001`

**What it means.** The service refused a call because the account used up its request quota.

**Why it happens.** The agent made many calls in a short time, or something else shares the account's quota.

**What to do.** Wait until the quota resets (retry holds the service's Retry-After, when it sent one). If it keeps happening, use the tool less or raise the account's quota.

### plugin.x 3001

`X could not start: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** plugin.x
- **Fields:** `err`
- **Find it:** `provider:plugin.x id:3001`

**What it means.** The plugin could not be built. At launch, Tenant stops with this error; on an /enable, the plugin stays off.

**Why it happens.** Its credentials are missing, expired or revoked, its service or program can't be reached, or a setting is wrong.

**What to do.** Read the error. Run `tenant doctor`, fix the setting or sign in again with /configure, then /enable the plugin.

### plugin.x 3002

`X refused the credentials on {op}: HTTP {status}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.x
- **Fields:** `op`, `status`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.x id:3002`

**What it means.** The service refused a call as unauthorized, so the tool failed.

**Why it happens.** The token or key expired or was revoked, or it lacks the scope or access this call needs.

**What to do.** Check the plugin's credentials: /configure it again, or paste a new key on the dashboard's Keys page.

### plugin.x 3003

`X API call {op} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** API · **Log:** plugin.x
- **Fields:** `op`, `status`, `err`, `path` (sensitive, masked: `path`)
- **Find it:** `provider:plugin.x id:3003`

**What it means.** A call to the service failed on its side or on the way, so the tool failed. status is 0 when no answer came.

**Why it happens.** The service had an outage or an error, or the network, DNS or a proxy failed.

**What to do.** Retry later. If it persists, check the service's status page and this machine's connection.

### plugin.x 3101

`X user token refresh failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Auth · **Log:** plugin.x
- **Fields:** `err`
- **Find it:** `provider:plugin.x id:3101`

**What it means.** The user-context token could not be renewed or saved, so posting and user reads fail.

**Why it happens.** The refresh token was revoked or already used, the app's client id changed, X is unreachable, or the token file can't be written.

**What to do.** Sign in again with `tenant x --login`.

## privacy

Writes the `privacy` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#privacy-1001) | info | Retention | `Retention sweep` |
| [1002](#privacy-1002) | info | Deletion | `Privacy deletion ({reason})` |
| [1003](#privacy-1003) | info | Deletion | `{action} {count} {data}` |
| [2001](#privacy-2001) | warning | Deletion | `A privacy deletion did not fully finish: {warning}` |

### privacy 1001

`Retention sweep`

- **Level:** info · **Channel:** operational · **Task:** Retention · **Log:** privacy
- **Fields:** `classes`
- **Find it:** `provider:privacy id:1001`

**What it means.** The daily retention sweep of a running Tenant: its start, then its stop with the duration, or its failure with the error. classes counts the data classes that have a retention period; a sweep with none removes nothing.

**Why it happens.** Serve and the TUI sweep a few minutes after they start, then daily.

**What to do.** None when it stops. On a failure, read the error: usually config.json could not be read, and nothing was removed.

### privacy 1002

`Privacy deletion ({reason})`

- **Level:** info · **Channel:** operational · **Task:** Deletion · **Log:** privacy
- **Fields:** `reason`
- **Find it:** `provider:privacy id:1002`

**What it means.** Data was deleted for good: its start, the counts removed, then its stop with the duration, or its failure with the error. reason is forget (the operator asked) or retention (a class aged out).

**Why it happens.** tenant privacy forget or prune, or the retention sweep.

**What to do.** None when it stops. After a failure, the stores done before it stay deleted and the rest are unchanged; run the command again.

### privacy 1003

`{action} {count} {data}`

- **Level:** info · **Channel:** operational · **Task:** Deletion · **Log:** privacy
- **Fields:** `data`, `action`, `count`, `reason`
- **Find it:** `provider:privacy id:1003`

**What it means.** One kind of data a deletion changed: rows or files deleted, archive files rewritten, or records unlinked from what was removed.

**Why it happens.** A privacy deletion ran.

**What to do.** None.

### privacy 2001

`A privacy deletion did not fully finish: {warning}`

- **Level:** warning · **Channel:** operational · **Task:** Deletion · **Log:** privacy
- **Fields:** `warning`, `reason`
- **Find it:** `provider:privacy id:2001`

**What it means.** The data was deleted, but a clean-up step after it did not finish, or files the deletion does not change may still hold it. warning says which.

**Why it happens.** A running Tenant was reading the store, so its WAL still holds old pages, or its search index could not be compacted. Or the logs folder holds set-aside log books (logbook.db.corrupt-<time>), which a deletion does not change.

**What to do.** When warning names set-aside log book files, delete them: they never go away by themselves and may hold everything that was deleted. Otherwise none usually: the store's next checkpoint clears its WAL, and a deletion run while Tenant is stopped leaves nothing in it.

## research

Writes the `research` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#research-1) | info | Research run | `Research run {run}` |
| [2001](#research-2001) | warning | Record | `Research record not saved: could not {op}: {err}` |
| [2002](#research-2002) | warning | Wiki | `Research report not saved to the wiki: could not {op}: {err}` |

### research 1

`Research run {run}`

- **Level:** info · **Channel:** operational · **Task:** Research run · **Log:** research
- **Fields:** `run`, `question` (sensitive, masked: `question`)
- **Find it:** `provider:research id:1`

**What it means.** A research pass started, or ended: a stop or a fail, with its duration. Its sub-agents' activities name it as related.

**Why it happens.** The operator ran /research or tenant research, or replayed a run. It fails when the planner can't be reached or no sub-agent found anything usable.

**What to do.** None when it stops. When it fails, read the error; tenant research show <run> has each sub-agent's findings.

### research 2001

`Research record not saved: could not {op}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Record · **Log:** research
- **Fields:** `run`, `op`, `err`
- **Find it:** `provider:research id:2001`

**What it means.** The research ran, but its record in the research store is missing or incomplete, so tenant research list/show and replay won't have all of it.

**Why it happens.** The research directory under the data directory could not be written: the disk is full, or its permissions are wrong.

**What to do.** Check free space and the data directory's permissions.

### research 2002

`Research report not saved to the wiki: could not {op}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Wiki · **Log:** research
- **Fields:** `op`, `err`
- **Find it:** `provider:research id:2002`

**What it means.** The report was written, but not deposited in the wiki, or not indexed there, so wiki_search won't find it yet.

**Why it happens.** The wiki directory could not be written, or its index could not be rebuilt.

**What to do.** Check the wiki directory (--wiki or the wiki plugin's configuration); an unindexed report is picked up at the next wiki search.

## route

Writes the `route` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#route-1001) | info | Decision | `Route decision {decision_id}: {summary}` |
| [2001](#route-2001) | warning | Decision | `Route decision {decision_id} fell back to the planner: {err}` |
| [2002](#route-2002) | warning | Classifier | `The route classifier failed repeatedly; classification is skipped until it recovers` |
| [2003](#route-2003) | warning | Classifier | `Route classifier warm-up failed at {endpoint}: {err}` |
| [2004](#route-2004) | warning | Rules | `Route rule {rule} for role {role}: {problem}` |
| [2005](#route-2005) | warning | Decision | `Routed role {role} unavailable; using {fallback}: {err}` |
| [2006](#route-2006) | warning | Decision log | `Route decision log prune failed: {err}` |
| [2007](#route-2007) | warning | Configuration | `Planner-big provider {provider} unavailable while routing is off: {err}` |
| [3001](#route-3001) | error | Decision log | `Route decision {decision_id} was not saved: {err}` |
| [3002](#route-3002) | error | Decision log | `The operator's confirmation of route decision {decision_id} was not saved: {err}` |
| [3003](#route-3003) | error | Guard | `Route {stage} panicked: {panic}` |
| [4001](#route-4001) | warning | Privacy override | `Route forced to profile {profile}; never_cloud is pierced` |
| [4002](#route-4002) | warning | Privacy override | `Route decision {decision_id} used forced profile {profile}, piercing never_cloud` |

### route 1001

`Route decision {decision_id}: {summary}`

- **Level:** info · **Channel:** operational · **Task:** Decision · **Log:** route
- **Fields:** `decision_id`, `summary`, `mode`, `status`, `tier`, `role`, `profile`, `reason`, `agent`, `session`, `endpoint`, `model`, `latency_ms`
- **Find it:** `provider:route id:1001`

**What it means.** The router classified a prompt and chose where it runs (or, in shadow mode, where it would have). When it asked the classifier, endpoint, model and latency_ms say which one and how long it took.

**Why it happens.** A turn started with routing on.

**What to do.** None. /route why shows the latest decisions in full; route-decisions.jsonl has every one by decision_id.

### route 2001

`Route decision {decision_id} fell back to the planner: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Decision · **Log:** route
- **Fields:** `decision_id`, `summary`, `mode`, `agent`, `session`, `err`, `endpoint`, `model`, `latency_ms`
- **Find it:** `provider:route id:2001`

**What it means.** The router could not classify a prompt or apply its policy, so the turn ran on the planner. When it asked the classifier, endpoint, model and latency_ms say which one and how long it took.

**Why it happens.** The classifier is down, slow or returned something unreadable, or a bound profile changed mid-decision.

**What to do.** Check /route status. /route why shows the decision and the classifier's raw output.

### route 2002

`The route classifier failed repeatedly; classification is skipped until it recovers`

- **Level:** warning · **Channel:** operational · **Task:** Classifier · **Log:** route
- **Fields:** `decision_id`
- **Find it:** `provider:route id:2002`

**What it means.** The router's circuit breaker opened: turns skip the classifier and run on the planner for a while.

**Why it happens.** Several classifier calls in a row failed or timed out.

**What to do.** Check the classifier's server (/route status). The breaker retries by itself.

### route 2003

`Route classifier warm-up failed at {endpoint}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Classifier · **Log:** route
- **Fields:** `endpoint`, `model`, `err`
- **Find it:** `provider:route id:2003`

**What it means.** The classifier model could not be pre-loaded, so the first decisions may time out.

**Why it happens.** Its server is down or unreachable, or does not serve the configured model.

**What to do.** Start the classifier's server, or fix route.endpoint and route.model in config.json.

### route 2004

`Route rule {rule} for role {role}: {problem}`

- **Level:** warning · **Channel:** operational · **Task:** Rules · **Log:** route
- **Fields:** `rule`, `role`, `profile`, `problem`
- **Find it:** `provider:route id:2004`

**What it means.** A routing rule points at a role that can't serve it well, or at no model at all.

**Why it happens.** The rule's role has no bound profile, or its profile is tagged low quality for the rule's kind of prompt.

**What to do.** Bind the role to a suitable provider, or change the rule in config.json route.rules.

### route 2005

`Routed role {role} unavailable; using {fallback}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Decision · **Log:** route
- **Fields:** `decision_id`, `role`, `fallback`, `err`
- **Find it:** `provider:route id:2005`

**What it means.** The router chose a role, but it could not be used for this turn, so the turn ran elsewhere.

**Why it happens.** The role's binding changed after the decision, or never_cloud ruled out its profile.

**What to do.** Check the role's binding with /route status and /model.

### route 2006

`Route decision log prune failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Decision log · **Log:** route
- **Fields:** `err`
- **Find it:** `provider:route id:2006`

**What it means.** Old decisions were not removed from route-decisions.jsonl, so it keeps growing.

**Why it happens.** The file or its lock could not be read or rewritten: permissions, a full disk, or another process holding it.

**What to do.** Check the file in the data folder; the next daily prune retries.

### route 2007

`Planner-big provider {provider} unavailable while routing is off: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** route
- **Fields:** `provider`, `err`
- **Find it:** `provider:route id:2007`

**What it means.** route.big_role names a provider that can't be built. Routing is off, so nothing uses it yet.

**Why it happens.** The provider was removed or renamed, or its key is missing.

**What to do.** Fix or clear route.big_role before turning routing on.

### route 3001

`Route decision {decision_id} was not saved: {err}`

- **Level:** error · **Channel:** operational · **Task:** Decision log · **Log:** route
- **Fields:** `decision_id`, `err`
- **Find it:** `provider:route id:3001`

**What it means.** A decision was not written to route-decisions.jsonl; /route why still shows it until restart.

**Why it happens.** The data folder or the file's lock could not be written: permissions or a full disk.

**What to do.** Check that route-decisions.jsonl in the data folder is writable.

### route 3002

`The operator's confirmation of route decision {decision_id} was not saved: {err}`

- **Level:** error · **Channel:** operational · **Task:** Decision log · **Log:** route
- **Fields:** `decision_id`, `err`
- **Find it:** `provider:route id:3002`

**What it means.** Accepting an assisted suggestion with !big was not recorded as a gold label.

**Why it happens.** route-decisions.jsonl could not be rewritten: permissions, a full disk, or its lock.

**What to do.** Check the file in the data folder; the turn itself ran as asked.

### route 3003

`Route {stage} panicked: {panic}`

- **Level:** error · **Channel:** operational · **Task:** Guard · **Log:** route
- **Fields:** `stage`, `panic`, `stack`
- **Find it:** `provider:route id:3003`

**What it means.** A bug in the router was caught; the turn ran on the planner, or without the decision's annotation.

**Why it happens.** A programming error in the classifier, the policy input or a decision annotator.

**What to do.** Report it with the stack; routing keeps working for other turns.

### route 4001

`Route forced to profile {profile}; never_cloud is pierced`

- **Level:** warning · **Channel:** operational · **Task:** Privacy override · **Log:** route
- **Fields:** `profile`, `binding`
- **Keywords:** `audit`
- **Find it:** `provider:route id:4001`

**What it means.** The operator forced routing to one profile, overriding never_cloud.

**Why it happens.** /route force, or route.force_profile in config.json at start.

**What to do.** None when intended. Any other /route mode (on, shadow, off, …) clears it and restores never_cloud.

### route 4002

`Route decision {decision_id} used forced profile {profile}, piercing never_cloud`

- **Level:** warning · **Channel:** operational · **Task:** Privacy override · **Log:** route
- **Fields:** `decision_id`, `agent`, `profile`, `role`
- **Keywords:** `audit`
- **Find it:** `provider:route id:4002`

**What it means.** A turn ran on the forced profile although never_cloud would have kept it local.

**Why it happens.** A privacy override (4001) is armed.

**What to do.** None when intended; otherwise switch /route to another mode, which clears the force.

## sandbox

Writes the `sandbox` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#sandbox-1) | info | Run | `Command on {backend} for {surface}` |
| [1001](#sandbox-1001) | info | Run | `Command exited: {status}` |
| [2001](#sandbox-2001) | warning | Refusal | `The sandbox refused a command: {violations}` |
| [2002](#sandbox-2002) | warning | Refusal | `Dry run: the sandbox would have refused a command, which ran outside it: {violations}` |
| [2003](#sandbox-2003) | warning | Refusal | `A command the sandbox refused was approved to run outside it: {violations}` |
| [2004](#sandbox-2004) | warning | Exception | `Sandbox exception saved: {surface} commands may write under {path}` |
| [2005](#sandbox-2005) | warning | Backend | `The {surface} exec profile's backend {backend} is unavailable; it is in dry run, so the command ran on the host: {err}` |
| [2006](#sandbox-2006) | warning | Exception | `Sandbox exception {path} for {surface} is not used: {why}` |
| [3001](#sandbox-3001) | error | Backend | `The {surface} exec profile's backend {backend} is unavailable, so nothing ran: {err}` |

### sandbox 1

`Command on {backend} for {surface}`

- **Level:** info · **Channel:** operational · **Task:** Run · **Log:** sandbox
- **Fields:** `surface`, `backend`, `command`, `limits`
- **Find it:** `provider:sandbox id:1`

**What it means.** A command ran through the sandbox: start, then stop with its duration; fail when the backend could not start it. Its exit is sandbox 1001, and anything the boundary refused is a 2000s event in between. command is scrubbed and cut at 300 characters.

**Why it happens.** The agent called os_exec, or a cron shell job came due.

**What to do.** On a fail, read the error: the backend's launcher (sandbox-exec on macOS) is missing or broken. `tenant sandbox probe` checks it.

### sandbox 1001

`Command exited: {status}`

- **Level:** info · **Channel:** operational · **Task:** Run · **Log:** sandbox
- **Fields:** `surface`, `backend`, `pid`, `exit`, `status`, `timed_out`, `violations`, `tail`
- **Find it:** `provider:sandbox id:1001`

**What it means.** A command run through the sandbox exited. tail is the last 512 bytes of its output (stdout and stderr together, as the model got it), scrubbed; violations lists what the boundary refused or cut short. For an escalated or dry-run command it describes the host re-run.

**Why it happens.** The command finished, failed, or hit its wall-clock limit (timed_out).

**What to do.** None. A non-zero exit is the command's own result, which the model sees.

### sandbox 2001

`The sandbox refused a command: {violations}`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** sandbox
- **Fields:** `surface`, `backend`, `command`, `exit`, `violations`
- **Find it:** `provider:sandbox id:2001`

**What it means.** The boundary refused a file or network access, or the sandbox could not start, and the command was not run outside it: the failure went back to the model or the cron job.

**Why it happens.** The command reached outside the profile's roots or network, or started a Windows program, or the macOS sandbox failed its check (violations says why). Enforce is on, and the escalation was denied or nobody could be asked (an unattended surface such as cron).

**What to do.** None if the refusal was right. If the sandbox could not start, repair what violations names: Tenant tries again at the next command. If the command needs that access, widen the surface's exec_profiles entry (read_roots, write_roots, network), or approve the escalation next time.

### sandbox 2002

`Dry run: the sandbox would have refused a command, which ran outside it: {violations}`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** sandbox
- **Fields:** `surface`, `backend`, `command`, `exit`, `violations`
- **Find it:** `provider:sandbox id:2002`

**What it means.** The profile is in dry run ("enforce": false): the boundary refused an access, and the command ran again outside the sandbox, unconfined, on the host, so the refusal is only reported.

**Why it happens.** The command reached outside the profile's roots or network while the surface's exec_profiles entry has enforce off.

**What to do.** Widen the profile for the accesses that are legitimate, then turn enforce on. Until then the sandbox confines nothing on this surface.

### sandbox 2003

`A command the sandbox refused was approved to run outside it: {violations}`

- **Level:** warning · **Channel:** operational · **Task:** Refusal · **Log:** sandbox
- **Fields:** `surface`, `backend`, `command`, `exit`, `violations`
- **Find it:** `provider:sandbox id:2003`

**What it means.** The boundary refused an access, or the sandbox could not start; os_exec_unsandboxed was approved, by a person or by the setting that lets one scheduled job leave the sandbox, and the command ran outside the sandbox, unconfined, on the host. The approval itself is in the Security log.

**Why it happens.** The command needed an access outside the profile, and the operator allowed it once, or allowed Leave the sandbox for the scheduled job the command belongs to.

**What to do.** If the same escalation keeps being approved, approve it "always": that saves the refused folder as an exception for the surface (exec_exceptions), so the access stays confined to what it needs.

### sandbox 2004

`Sandbox exception saved: {surface} commands may write under {path}`

- **Level:** warning · **Channel:** operational · **Task:** Exception · **Log:** sandbox
- **Fields:** `surface`, `path`
- **Find it:** `provider:sandbox id:2004`

**What it means.** The operator approved a sandbox escalation "always", and the folder the sandbox refused was saved in exec_exceptions in the agent's settings file: the surface's sandboxed commands may write there from now on, without asking. The approval itself is in the Security log.

**Why it happens.** Always, on an os_exec_unsandboxed prompt whose refusal named a folder outside Tenant's own dirs, the credential stores, the system folders and roots, and the home folder itself.

**What to do.** None if it was meant. To take it back, delete the path from exec_exceptions in settings.<agent>.json; `tenant permissions effective` lists them.

### sandbox 2005

`The {surface} exec profile's backend {backend} is unavailable; it is in dry run, so the command ran on the host: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Backend · **Log:** sandbox
- **Fields:** `surface`, `backend`, `err`
- **Find it:** `provider:sandbox id:2005`

**What it means.** A dry-run profile ("enforce": false) names a sandbox backend that does not work here. A dry run never blocks a command, so it ran on the host, unconfined, and nothing about it was observed.

**Why it happens.** The profile names a backend this OS or build lacks (restricted anywhere but macOS), or its launcher is missing.

**What to do.** Install what the error names (`tenant sandbox probe` says what is unavailable), or set another backend for the surface in exec_profiles. With enforce on, the same profile runs nothing.

### sandbox 2006

`Sandbox exception {path} for {surface} is not used: {why}`

- **Level:** warning · **Channel:** operational · **Task:** Exception · **Log:** sandbox
- **Fields:** `surface`, `path`, `why`
- **Find it:** `provider:sandbox id:2006`

**What it means.** An exec_exceptions folder is not what it was saved as, so it is not made writable: it is gone, is no longer a folder, or now resolves somewhere else (a symlink swapped in, perhaps to the home folder). Said once per process for each such entry.

**Why it happens.** The folder was deleted or replaced after it was saved, or the entry names a path through a symlink (write its real path).

**What to do.** If the folder moved on purpose, save its real path in exec_exceptions; otherwise delete the entry, and look at what replaced the folder.

### sandbox 3001

`The {surface} exec profile's backend {backend} is unavailable, so nothing ran: {err}`

- **Level:** error · **Channel:** operational · **Task:** Backend · **Log:** sandbox
- **Fields:** `surface`, `backend`, `err`
- **Find it:** `provider:sandbox id:3001`

**What it means.** A command was not run because the sandbox backend its profile names does not work here. An enforcing profile fails closed: it never falls back to the host.

**Why it happens.** The profile names a backend this OS or build lacks (jobobject off Windows, restricted anywhere but macOS), or its launcher is missing.

**What to do.** Install what the error names (`tenant sandbox probe` says what is unavailable), or set another backend for the surface in exec_profiles.

## security

Writes the `security` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [4101](#security-4101) | info | Approval | `Approval requested: {action} ({category})` |
| [4102](#security-4102) | info | Approval | `Approval granted {grant}: {action} ({category})` |
| [4103](#security-4103) | warning | Approval | `Approval denied: {action} ({category})` |
| [4104](#security-4104) | warning | Approval | `Approval denied at shutdown: {action} ({category})` |
| [4105](#security-4105) | warning | Approval | `Approval expired unanswered: {action} ({category})` |
| [4106](#security-4106) | info | Approval | `{broker} approvals for {category} set to {mode}` |
| [4201](#security-4201) | info | Execution | `Command ran on {backend}: exit {exit}` |
| [4202](#security-4202) | warning | Execution | `The sandbox refused a command on {backend}: {violations}` |
| [4203](#security-4203) | warning | Execution | `A command the sandbox refused was re-run {where} ({why}): {violations}` |
| [4204](#security-4204) | info | Execution | `The Discord relay's exec mode turned {mode}` |
| [4205](#security-4205) | info | Execution | `The Telegram relay's exec mode turned {mode}` |
| [4301](#security-4301) | info | Access | `Dashboard sign-in from {remote}` |
| [4302](#security-4302) | info | Access | `Dashboard sign-out from {remote}` |
| [4303](#security-4303) | warning | Access | `Request from {remote} refused: {reason}` |
| [4304](#security-4304) | info | Access | `The dashboard's LAN listener turned {state}` |
| [4311](#security-4311) | info | Peering | `Paired with peer {peer}` |
| [4312](#security-4312) | info | Peering | `Unpaired peer {peer} ({how})` |
| [4321](#security-4321) | warning | Fleet | `Fleet enrollment from {remote} refused: {reason}` |
| [4322](#security-4322) | error | Fleet | `A spent fleet enrollment code for {name} was presented again from {remote}` |
| [4323](#security-4323) | info | Fleet | `Fleet machine {name}: {change}` |
| [4324](#security-4324) | warning | Fleet | `Fleet machine {name} was not confirmed: {reason}` |
| [4325](#security-4325) | info | Fleet | `Fleet {what}: {change}` |
| [4326](#security-4326) | info | Fleet | `Fleet machine {name}: a call was approved that can change a privacy or browser security setting ({setting})` |
| [4401](#security-4401) | warning | File protection | `{tool} was refused a file on the secret list ({entry}), attempt {attempt}` |
| [4501](#security-4501) | info | Configuration | `{file} changed: {changes} settings` |
| [4511](#security-4511) | info | Configuration | `Tenant is being updated from {from} to {to}` |
| [4601](#security-4601) | info | Secret | `Secret {secret} stored from {surface}` |
| [4602](#security-4602) | info | Secret | `Secret {secret} changed from {surface}` |
| [4603](#security-4603) | info | Secret | `Secret {secret} deleted from {surface}` |
| [4701](#security-4701) | info | Scheduled job | `Scheduled job {job} added by the {actor} from {surface}` |
| [4702](#security-4702) | info | Scheduled job | `Scheduled job {job} {state} by the {actor} from {surface}` |
| [4703](#security-4703) | info | Scheduled job | `Scheduled job {id} removed by the {actor} from {surface}` |
| [4704](#security-4704) | info | Scheduled job | `cron-exec turned {state} from {surface}` |
| [4705](#security-4705) | info | Scheduled job | `Scheduled job {job} queued by a webhook from {remote}` |
| [4706](#security-4706) | info | Scheduled job | `Scheduled job default {setting} set to {value} from {surface}` |
| [4801](#security-4801) | info | Data lifecycle | `Privacy deletion ({reason}) by the {actor}: {removed}` |
| [4802](#security-4802) | info | Data lifecycle | `Personal data exported to {dir}: {files} files` |
| [4803](#security-4803) | info | Data lifecycle | `Backup written to {path}` |
| [4804](#security-4804) | info | Data lifecycle | `Backup {path} restored over this install` |
| [4901](#security-4901) | info | Log book | `Log {log} cleared: {details}` |
| [4902](#security-4902) | info | Log book | `Log {log} reconfigured: {details}` |
| [4903](#security-4903) | info | Log book | `Log {log} exported: {details}` |
| [4904](#security-4904) | info | Log book | `Sensitive field revealed in {log}: {details}` |
| [4905](#security-4905) | info | Log book | `Log {log} verified: {details}` |
| [4906](#security-4906) | error | Log book | `Log {log} failed verification: {details}` |
| [4907](#security-4907) | info | Log book | `Log book search index repair: {details}` |

### security 4101

`Approval requested: {action} ({category})`

- **Level:** info · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `category`, `action`, `detail`, `note`, `origin`, `host`, `host_name`, `caller`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4101`

**What it means.** A gated action is waiting for the operator's decision.

**Why it happens.** The agent, a job or a peer asked for an action whose category needs approval. For an action on a fleet machine, host and host_name say which machine, and detail starts with them. caller is script when a tool_script script made the call (TEN-716); detail is then the plain call, as rules match it. note is the line shown beside detail, which no rule matches on: the folder a command runs in, the size of a write, how much is typed into a process and which one (the typed text itself is on the card and is not recorded, which [more was shown] marks); for a fleet machine it is that machine's own word.

**What to do.** Approve or deny it where it was asked; it expires when nobody answers.

### security 4102

`Approval granted {grant}: {action} ({category})`

- **Level:** info · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `category`, `action`, `detail`, `note`, `origin`, `grant`, `via`, `nonce`, `host`, `host_name`, `caller`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4102`

**What it means.** A gated action was allowed, so it went ahead: once, for the session, or always (which sets its category, or its tool rule, to allow).

**Why it happens.** The operator approved it (via operator; on a Discord card, nonce is the card's), or a standing setting allowed it without asking: the category's mode, a session grant, a tool rule, the cron-exec approver, or, for a change the agent makes to the schedule, the scheduled-job permissions (via cron_preset; detail starts with the setting that allowed it).

**What to do.** None when intended. To be asked again, set the category back to ask (/permissions).

### security 4103

`Approval denied: {action} ({category})`

- **Level:** warning · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `category`, `action`, `detail`, `note`, `origin`, `via`, `nonce`, `host`, `host_name`, `caller`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4103`

**What it means.** A gated action was denied, so it did not run.

**Why it happens.** The operator denied it (via operator), a standing setting did (the category's mode, a tool rule, the surface's lock: the Discord relay's exec mode, or the cron-exec approver, or the scheduled-job permissions for a change the agent makes to the schedule (via cron_preset; detail starts with the setting that refused it)), or no operator could be reached (no_surface). For an action on a fleet machine (host): the origin's own rules refused it (origin), the origin may not reach that machine or the request was not fit to show (fleet), or the machine asked too often (rate_limit).

**What to do.** None when intended; otherwise check the category's approval mode.

### security 4104

`Approval denied at shutdown: {action} ({category})`

- **Level:** warning · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `category`, `action`, `detail`, `note`, `origin`, `host`, `host_name`, `caller`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4104`

**What it means.** A gated action still waiting for its decision was denied because Tenant was stopping.

**Why it happens.** Tenant stopped while the prompt was open.

**What to do.** None. The agent can ask again after the restart.

### security 4105

`Approval expired unanswered: {action} ({category})`

- **Level:** warning · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `category`, `action`, `detail`, `note`, `origin`, `nonce`, `host`, `host_name`, `caller`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4105`

**What it means.** Nobody answered a gated action's prompt in time, so it did not run.

**Why it happens.** The prompt timed out (relay.approval_timeout on Discord and iMessage), or the turn that asked ended first.

**What to do.** None when intended. Otherwise answer sooner, or raise the timeout.

### security 4106

`{broker} approvals for {category} set to {mode}`

- **Level:** info · **Channel:** operational · **Task:** Approval · **Log:** security
- **Fields:** `broker`, `category`, `mode`, `was`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4106`

**What it means.** The operator changed how one category of gated actions is approved on one surface (broker: local, discord or imessage) or for one fleet machine (broker: fleet: followed by the machine's id): ask, allow or deny.

**Why it happens.** /permissions, /relay permissions or /imessage permissions in the terminal, tenant fleet permissions, or the dashboard's Access page or, for a fleet machine, its Fleet page. An Always grant sets allow too; its record is the grant (4102).

**What to do.** None when intended.

### security 4201

`Command ran on {backend}: exit {exit}`

- **Level:** info · **Channel:** operational · **Task:** Execution · **Log:** security
- **Fields:** `command`, `backend`, `exit`, `timed_out`, `err`, `image`, `image_id`, `user`, `host_user`, `mounts`, `network`, `limits`, `env`, `output_bytes`, `output_capped`, `elapsed_ms`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4201`

**What it means.** A shell command ran: the agent's os_exec, or a scheduled shell job. command is scrubbed of known secrets. On the container backend the record also holds the boundary the run had: the image and the id its tag resolved to, the user id and group id the command ran as inside the container (user: the image's own, 65532:65532, or on an engine where that user cannot write the folders of the person running Tenant, that person's own; on a rootless Docker it is 0:0, and host_user is then the account on this machine that uid 0 is in there, which is never root), every mount with its mode, the network, the caps, the names (never the values) of the host's environment variables passed in, how many bytes the command wrote and whether that hit the output cap, and how long it took.

**Why it happens.** The agent called os_exec (approved, or allowed by --allow-exec or its category's mode), or a cron shell job ran.

**What to do.** None when expected. An unexpected command: read the turn (trace) and its approval, and tighten os_exec's approval mode or exec profile.

### security 4202

`The sandbox refused a command on {backend}: {violations}`

- **Level:** warning · **Channel:** operational · **Task:** Execution · **Log:** security
- **Fields:** `command`, `backend`, `violations`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4202`

**What it means.** A confining exec backend refused what a command tried to reach, and the command was not re-run outside it. Or a task whose commands run in a sandbox named a background process that another conversation started outside it (command is then the os_process action and the process's id, or os_read_file and the path of its log; the text to type is not recorded).

**Why it happens.** The command read or wrote outside its profile's roots, or used the network where the profile forbids it; or the task tried to read, write to, stop or wait on such a process.

**What to do.** None when the refusal is right. For a process, use it from the conversation that started it. Otherwise widen the surface's exec profile (exec_profiles in settings), or approve the escalation when asked.

### security 4203

`A command the sandbox refused was re-run {where} ({why}): {violations}`

- **Level:** warning · **Channel:** operational · **Task:** Execution · **Log:** security
- **Fields:** `command`, `backend`, `violations`, `why`, `where`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4203`

**What it means.** A command the sandbox refused was re-run: approved by the operator (why approved; the approval is the event's), or in a dry-run profile (why dry_run), which only reports. where says where it re-ran: on the host, outside the sandbox, or, on the container backend, in a fresh container with one more grant (the refused folder, or the network for that command). The record of that re-run is the 4201 beside it.

**Why it happens.** The operator approved os_exec_unsandboxed, or the surface's exec profile has enforce off.

**What to do.** None when intended. In a dry run, remove "enforce": false to make refusals final.

### security 4204

`The Discord relay's exec mode turned {mode}`

- **Level:** info · **Channel:** operational · **Task:** Execution · **Log:** security
- **Fields:** `mode`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4204`

**What it means.** The operator turned the Discord relay's exec mode on or off. Off refuses exec, write, destructive, sandbox and send actions offsite whatever the relay's category modes say. cron-exec's switch is security/4704.

**Why it happens.** /relay exec in the terminal, or the dashboard's Access page.

**What to do.** None when intended.

### security 4205

`The Telegram relay's exec mode turned {mode}`

- **Level:** info · **Channel:** operational · **Task:** Execution · **Log:** security
- **Fields:** `mode`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4205`

**What it means.** The operator turned the Telegram relay's exec mode on or off. Off refuses exec, write, destructive, sandbox and send actions from Telegram whatever the relay's category modes say.

**Why it happens.** /telegram exec in the terminal, or the dashboard's Access page.

**What to do.** None when intended.

### security 4301

`Dashboard sign-in from {remote}`

- **Level:** info · **Channel:** operational · **Task:** Access · **Log:** security
- **Fields:** `remote`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4301`

**What it means.** Someone signed in to the dashboard with its token.

**Why it happens.** The sign-in form at /settings was sent the right token.

**What to do.** None when it was you. An address you don't know means the token has leaked: rotate it.

### security 4302

`Dashboard sign-out from {remote}`

- **Level:** info · **Channel:** operational · **Task:** Access · **Log:** security
- **Fields:** `remote`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4302`

**What it means.** A browser signed out of the dashboard: its sign-in cookie was cleared.

**Why it happens.** The sign-out link.

**What to do.** None.

### security 4303

`Request from {remote} refused: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Access · **Log:** security
- **Fields:** `reason`, `remote`, `method`, `route`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4303`

**What it means.** A request was refused before it reached anything (reason: token, a wrong dashboard or peer token; sign_in, a wrong token on the sign-in form; csrf; host; origin; source, an address outside the local network on the dashboard's LAN listener). A request with no token at all is not recorded here: the dashboard log has it.

**Why it happens.** A token that changed, a script with an old one, a page on another site, a name the dashboard doesn't answer to, or someone probing.

**What to do.** Many from an address you don't know mean someone is guessing: keep the dashboard and the peer listener off public networks. See the dashboard or peering log's event for the same request.

### security 4304

`The dashboard's LAN listener turned {state}`

- **Level:** info · **Channel:** operational · **Task:** Access · **Log:** security
- **Fields:** `state`, `address`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4304`

**What it means.** The operator turned serving the dashboard to the local network on or off. On, other computers on the network can reach the sign-in form over HTTPS at address; nothing but loopback and the tailnet can when it is off.

**Why it happens.** /dashboard serve lan or /dashboard serve off in the terminal, the --dashboard-lan flag, or dashboard.lan in config.json: at launch, or when it changes under a running Tenant (surface config-file), which is how tenant dashboard serve lan, tenant dashboard serve off and tenant setup reach one.

**What to do.** None when intended. Otherwise /dashboard serve off, and check who can edit config.json.

### security 4311

`Paired with peer {peer}`

- **Level:** info · **Channel:** operational · **Task:** Peering · **Log:** security
- **Fields:** `peer`, `instance`, `direction`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4311`

**What it means.** A peer record now holds a live token: a pairing approved here (direction inbound), this instance pairing with another (outbound), or an invite code minted for one (inbound, until it expires unused).

**Why it happens.** tenant peer invite, /peer invite, or another instance pairing with this one.

**What to do.** None when intended. Otherwise tenant peer remove the peer.

### security 4312

`Unpaired peer {peer} ({how})`

- **Level:** info · **Channel:** operational · **Task:** Peering · **Log:** security
- **Fields:** `peer`, `how`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4312`

**What it means.** A peer can no longer authenticate: its record was removed (how remove) or its tokens revoked (how revoke).

**Why it happens.** tenant peer remove or revoke, or /peer remove.

**What to do.** None when intended. Pair again to restore it.

### security 4321

`Fleet enrollment from {remote} refused: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `reason`, `remote`, `name`, `machine`, `certificate`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4321`

**What it means.** The fleet's enroll endpoint turned an attempt away. reason says why: rate_limited, bad_method, no_certificate, enrollment_off, store_unreadable, body_too_large, bad_request, unknown_code, bad_proof, expired_code, conflict (the name or the certificate is in use). name is the machine name on the code, when the code was recognised; certificate is the fingerprint the attempt presented.

**Why it happens.** A code that was mistyped or has expired, a machine enrolled twice, or something on the network probing the fleet port.

**What to do.** For a machine of yours, make a new code with tenant fleet enroll. Many from an address you don't know mean someone is guessing: keep the fleet port off public networks.

### security 4322

`A spent fleet enrollment code for {name} was presented again from {remote}`

- **Level:** error · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `name`, `machine`, `remote`, `certificate`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4322`

**What it means.** An enrollment code that had already enrolled a machine was presented a second time, and refused. Someone other than the machine it enrolled holds the code, or held it first. machine is the id of the machine the code enrolled.

**Why it happens.** The install was run twice on one machine, or the code leaked and one of the two (the machine that is pending, or this attempt) is not yours.

**What to do.** Check the pending machine before you confirm it: compare the six digits on its own screen. If in doubt, tenant fleet revoke it and enroll it again with a new code.

### security 4323

`Fleet machine {name}: {change}`

- **Level:** info · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `name`, `machine`, `change`, `detail`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4323`

**What it means.** The operator changed the fleet: change is initialised (this Tenant became a master), code issued, confirmed, renamed, revoked, removed (revoked, and its record and approval scheme deleted), scheme changed (the machine's approval scheme was replaced by a fresh copy of the master's, or the fleet's rules and its groups' rules were laid over it again; detail says which and names the groups) or rule changed (one of its own rules set or removed). A change made to several machines at once has one record per machine. Where laying rules replaced rules of the machine's own, detail names them with the mode each had. For a confirmed machine, detail is what the machine reported about itself (its own words), the categories the operator loosened, and the fleet's defaults (fleet_defaults) and the groups (groups_laid) laid over its copy. surface is where the operator was: cli, tui, dashboard, or dashboard-remote for a machine confirmed from a signed-in browser that is not on the computer running Tenant (detail then names the session and its address in asked_by). change is also remote confirmation turned on or off: whether such a browser may confirm a machine at all.

**Why it happens.** tenant fleet init, enroll, confirm, rename, revoke or permissions --from; /fleet confirm or revoke in the terminal; or the dashboard's Fleet page.

**What to do.** None when intended. Otherwise tenant fleet revoke the machine.

### security 4324

`Fleet machine {name} was not confirmed: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `name`, `machine`, `reason`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4324`

**What it means.** A confirmation of a pending fleet machine was refused, and the machine stays pending. On the dashboard the actor is the operator when a browser signed in on the computer running Tenant asked, and otherwise the address the request came from. With remote confirmation turned on, a refusal of a signed-in browser elsewhere has the surface dashboard-remote and names its session and address.

**Why it happens.** The six digits typed are not the ones that machine shows (a typo, or the pending machine is not the one in front of you), or the machine is not waiting for confirmation. On the dashboard also: the request did not come from a browser signed in on the computer running Tenant (it came with the API key, by a tailnet or proxy name, through a proxy or from another address) while remote confirmation is off; or too many attempts for that machine failed and the next ones have to wait. With remote confirmation on: the sign-in key given again was wrong, was sent in the address, or too many wrong keys came from that address.

**What to do.** Read the six digits from the machine's own screen and try again. If they never match, the pending machine is not yours: tenant fleet revoke it. A machine is confirmed in the terminal, or in a browser on the computer running Tenant at the dashboard's 127.0.0.1 address, or, after tenant fleet remote-confirm on, in a signed-in browser elsewhere with the sign-in key again; a refusal from an address you don't know means someone who can reach the dashboard tried. Wrong keys from a signed-in session mean someone has a session and not the key: sign out everywhere by restarting Tenant, and turn remote confirmation off (tenant fleet remote-confirm off).

### security 4325

`Fleet {what}: {change}`

- **Level:** info · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `what`, `change`, `detail`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4325`

**What it means.** The operator changed what the fleet lays over its machines' schemes on purpose: what is a group (group <name>) or the defaults for new machines. change is created, deleted, machines added, machines removed, rule set, rule removed, default set or default unset; detail says which. No machine's scheme moves with it: a machine changes when it is confirmed, copied again or applied, and each of those has its own record (security/4323). surface is where the operator was: cli, tui or dashboard.

**Why it happens.** tenant fleet group, tenant fleet permissions --defaults set|unset|add|rm, /fleet group and /permissions fleet --defaults in the terminal, or the dashboard's Fleet page.

**What to do.** None when intended. A loosened default or an allow rule in a group reaches a machine only when it is applied: check the group's rules before tenant fleet group apply.

### security 4326

`Fleet machine {name}: a call was approved that can change a privacy or browser security setting ({setting})`

- **Level:** info · **Channel:** operational · **Task:** Fleet · **Log:** security
- **Fields:** `name`, `machine`, `setting`, `tool`, `what`, `origin`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4326`

**What it means.** The operator approved a call on a fleet machine that can change one of that machine's privacy or browser security settings, and the call went ahead. setting says which kind: the macOS privacy database (TCC), tccutil, a browser's settings through defaults, a browser's developer or automation switch, or text too long to check. tool is the machine's tool that was called, what is the command, the path or the process it acts on, cut to 300 bytes (text typed into a process is never recorded), and origin is where the turn came from. The request and its answer are the approval records beside this one (security/4101 and 4102), which hold the whole command. Whether the setting did change is not known here: the fleet log says how the call ended (fleet/1201).

**Why it happens.** The agent ran a command on a fleet machine, typed into a command running there, or wrote a file there, and the text names one of these settings. Such a call asks every time, whatever the machine's scheme allows; an always or session answer covers that one request and saves nothing.

**What to do.** None when you meant it. Otherwise put the setting back on the machine, and read the turn that asked (its trace). A request you deny leaves no record of this kind: it is security/4103, with the same reason in its detail.

### security 4401

`{tool} was refused a file on the secret list ({entry}), attempt {attempt}`

- **Level:** warning · **Channel:** operational · **Task:** File protection · **Log:** security
- **Fields:** `tool`, `path`, `entry`, `attempt`, `asked`, `agent`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4401`

**What it means.** A tool call of the agent's was refused because it named a file the file tools refuse as secret: Tenant's own secrets and databases, a credential store, or a file a plugin setting points at. tool is the tool: a file tool that was given the path, or os_exec, os_python or os_process (a line typed into a background command) whose text named it. path is the file the name leads to, entry the line of the list that covers it, asked what the tool was given (the path, or the start of the command or code, scrubbed of known secrets; never a typed line), agent the agent that called. attempt counts the refusals under this entry in one conversation of one agent since Tenant started: a new conversation (/clear, /new) starts the count over, and a reopened one keeps its own (a helper's tries are counted apart from the agent that started it); from the second the built-in alert rule secret-file-retry fires. The check of a command reads its text only: SECURITY.md lists what it cannot see.

**Why it happens.** The agent asked for a secret file: by mistake, because a task or a page it read told it to, or by another way after a first refusal.

**What to do.** Read the turn (trace). One refusal needs nothing. A second means the agent kept going after it was told to stop: read what it was working from, and if its commands run on the host, give the surface an enforcing sandbox profile (exec_profiles), which is what keeps a command from these files.

### security 4501

`{file} changed: {changes} settings`

- **Level:** info · **Channel:** operational · **Task:** Configuration · **Log:** security
- **Fields:** `file`, `changes`, `diff`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4501`

**What it means.** A configuration file was saved with changes. diff lists each setting that changed, old → new, with every secret value replaced by its name.

**Why it happens.** The operator changed a setting (the TUI, the dashboard, a tenant command), the agent changed one through a tool, or Tenant saved one it manages.

**What to do.** None when expected. Otherwise read diff, and the process that wrote it, to see what changed and who ran it.

### security 4511

`Tenant is being updated from {from} to {to}`

- **Level:** info · **Channel:** operational · **Task:** Configuration · **Log:** security
- **Fields:** `from`, `to`, `verified`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4511`

**What it means.** The operator started an update of this computer's own Tenant: the binary that runs is about to be replaced. verified says how the release was checked. How it went is in the system log (system/1503 or 3501).

**Why it happens.** tenant update at a terminal, or Update on the dashboard's Update page (surface says which).

**What to do.** None when expected. An update nobody asked for: check who can reach the dashboard and this computer.

### security 4601

`Secret {secret} stored from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Secret · **Log:** security
- **Fields:** `secret`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4601`

**What it means.** A secret (an API key, a token, a password) was stored under an ID that had none. The record names the ID, never the value.

**Why it happens.** The operator entered a key: the dashboard's Keys page, /configure, /model add-cloud, a skill's configure, or tenant setup.

**What to do.** None when expected. Otherwise rotate the secret at its service and remove it (the Keys page, or /skill clear).

### security 4602

`Secret {secret} changed from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Secret · **Log:** security
- **Fields:** `secret`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4602`

**What it means.** A stored secret was replaced with a new value. The record names the ID, never the value.

**Why it happens.** The operator re-entered a key, or a skill's configure or probe stored a fresh token.

**What to do.** None when expected. Otherwise rotate the secret at its service.

### security 4603

`Secret {secret} deleted from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Secret · **Log:** security
- **Fields:** `secret`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4603`

**What it means.** A stored secret was removed. The record names the ID, never the value.

**Why it happens.** The operator removed a key or a model, cleared a skill field, or forgot a connected service (tenant privacy forget --connector).

**What to do.** None when expected. The integration that used it stops working until a new one is stored.

### security 4701

`Scheduled job {job} added by the {actor} from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `job`, `id`, `spec`, `kind`, `exec`, `fleet`, `machine`, `owner`, `permissions`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4701`

**What it means.** A cron job was created. A job runs unattended: a prompt job as a turn of the agent, a shell job as a command. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes. fleet lists the ids of the fleet machines it may reach, when it has any. permissions lists the job's own allow or deny for each kind of action (destructive=allow), when it has any; the other kinds follow the defaults. A job with a machine runs its command on that fleet machine, as the account in owner, by that machine's clock.

**Why it happens.** The operator added it (/cron add, the dashboard), or the agent did with cron_add: the scheduled-job permissions allowed it unasked (the approval it names has via cron_preset), or the operator approved it. The record names that approval.

**What to do.** None when expected. Otherwise remove it (/cron remove, the dashboard), and read the turn that added it (its trace).

### security 4702

`Scheduled job {job} {state} by the {actor} from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `job`, `id`, `state`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4702`

**What it means.** A cron job was enabled or disabled, edited, or one of its own settings changed: execute, the fleet machines it may reach, allow or deny for one kind of action, whether it starts inside or outside the sandbox, or all of them back to the defaults.

**Why it happens.** The operator changed it (/cron, /cron job, the dashboard), or the agent did with cron_set_enabled or cron_edit.

**What to do.** None when expected.

### security 4703

`Scheduled job {id} removed by the {actor} from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `id`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4703`

**What it means.** A cron job was deleted. The cron log's job events name it.

**Why it happens.** The operator removed it (/cron remove, the dashboard), or the agent did with cron_remove; or Tenant did, because the fleet machine the job ran on left the fleet (actor tenant, surface fleet).

**What to do.** None when expected.

### security 4704

`cron-exec turned {state} from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `state`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4704`

**What it means.** The global cron-exec switch changed. While it is on, shell jobs and exec prompt jobs run commands unattended.

**Why it happens.** The operator flipped it: /cron exec, or the dashboard.

**What to do.** None when expected. Turn it off if nobody meant to.

### security 4705

`Scheduled job {job} queued by a webhook from {remote}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `job`, `id`, `bytes`, `remote`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4705`

**What it means.** A webhook queued a run of a scheduled job: POST /api/cron/{id}/run with the dashboard's key (TEN-593). bytes is the size of the payload it sent with the run, 0 for none; the payload goes to that run as data, never to a job that runs commands, and the run keeps nothing for later.

**Why it happens.** A program holding the dashboard's key called the job's webhook.

**What to do.** None when expected. If nothing should be calling it, the dashboard's key is known outside: replace it (dashboard-auth-token in the config folder, or dashboard.auth in config.json).

### security 4706

`Scheduled job default {setting} set to {value} from {surface}`

- **Level:** info · **Channel:** operational · **Task:** Scheduled job · **Log:** security
- **Fields:** `setting`, `value`, `was`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4706`

**What it means.** A default that scheduled jobs follow changed: execute, the fleet machines and groups a job may reach, allow or deny for one kind of action, or what the agent may schedule (agent.host, agent.host_exec, agent.fleet, agent.fleet_exec). Every job with no value of its own for that setting follows the new one from its next run; was is the value before.

**Why it happens.** The operator changed it: /cron defaults, or the dashboard's Scheduled jobs page.

**What to do.** None when expected. Otherwise set it back (/cron defaults) and check who can reach the terminal app and the dashboard.

### security 4801

`Privacy deletion ({reason}) by the {actor}: {removed}`

- **Level:** info · **Channel:** operational · **Task:** Data lifecycle · **Log:** security
- **Fields:** `reason`, `removed`, `actor`, `surface`, `err`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4801`

**What it means.** Personal data was deleted for good. removed counts what went, kind by kind; err is set when the deletion stopped part way, after what removed lists.

**Why it happens.** The operator ran tenant privacy forget or prune, or the daily retention sweep aged a class out (actor tenant).

**What to do.** None when expected. Deleted data can only come back from a backup made before it.

### security 4802

`Personal data exported to {dir}: {files} files`

- **Level:** info · **Channel:** operational · **Task:** Data lifecycle · **Log:** security
- **Fields:** `dir`, `files`, `bytes`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4802`

**What it means.** Everything Tenant remembers was written out, in plaintext, to a directory.

**Why it happens.** The operator ran tenant privacy export.

**What to do.** None when expected. The export is plaintext: keep it private, and delete it when done.

### security 4803

`Backup written to {path}`

- **Level:** info · **Channel:** operational · **Task:** Data lifecycle · **Log:** security
- **Fields:** `path`, `bytes`, `encrypted`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4803`

**What it means.** A backup of the configuration and data directories was written. An unencrypted one leaves the credentials out.

**Why it happens.** The operator ran tenant backup create.

**What to do.** None when expected. Keep the file private: it holds everything Tenant remembers.

### security 4804

`Backup {path} restored over this install`

- **Level:** info · **Channel:** operational · **Task:** Data lifecycle · **Log:** security
- **Fields:** `path`, `created`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4804`

**What it means.** The configuration and data directories were replaced by a backup's. The previous ones are kept beside them.

**Why it happens.** The operator ran tenant backup restore.

**What to do.** None when expected. The Security log's re-anchor record, next to this one, says which head the restore replaced.

### security 4901

`Log {log} cleared: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4901`

**What it means.** Every event of a log was deleted.

**Why it happens.** The operator cleared it: tenant logs clear, or the Logs page.

**What to do.** None when expected. The events can only come back from a backup.

### security 4902

`Log {log} reconfigured: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.success`, `config`
- **Find it:** `provider:security id:4902`

**What it means.** A log's retention, size limit, level or debug switch changed.

**Why it happens.** The operator changed it: tenant logs config, or the log's Properties.

**What to do.** None when expected.

### security 4903

`Log {log} exported: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4903`

**What it means.** Events were exported from the log book.

**Why it happens.** The operator exported them: tenant logs export, or the Logs page.

**What to do.** None when expected. An export holds whatever the events held: keep it private.

### security 4904

`Sensitive field revealed in {log}: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4904`

**What it means.** A viewer showed the value of a field the log book masks as sensitive.

**Why it happens.** The operator chose to reveal it on the Logs page.

**What to do.** None when expected.

### security 4905

`Log {log} verified: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.success`
- **Find it:** `provider:security id:4905`

**What it means.** An integrity check of the log passed.

**Why it happens.** The operator ran tenant logs verify, or the log book checked itself.

**What to do.** None.

### security 4906

`Log {log} failed verification: {details}`

- **Level:** error · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Keywords:** `audit.failure`
- **Find it:** `provider:security id:4906`

**What it means.** An integrity check of the log failed: a record was changed, removed or forged, or the log was cut short.

**Why it happens.** Something edited logbook.db or its archives, or restored an older copy outside tenant backup restore; or the disk corrupted it.

**What to do.** Keep the database and its archives as they are, and read details: it names the first bad record.

### security 4907

`Log book search index repair: {details}`

- **Level:** info · **Channel:** operational · **Task:** Log book · **Log:** security
- **Fields:** `log`, `details`, `actor`, `surface`
- **Find it:** `provider:security id:4907`

**What it means.** The log book's search index was emptied and filled again from the events, after a copy of logbook.db was set aside. No event was changed. When details says the rebuild stopped, the index is not whole yet.

**Why it happens.** The operator ran tenant doctor --fix on a log book whose integrity check named only the search index.

**What to do.** When details says the rebuild stopped, run tenant doctor --fix again. Otherwise none when expected. The copy (logbook.db.corrupt-<time>-index in the logs folder) holds every event the log book held, the Security log included: delete it once it is no longer needed.

## skills

Writes the `skills` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#skills-1001) | info | Skill | `Skill {skill} saved ({source})` |
| [1002](#skills-1002) | info | Skill | `Skill {skill} is now {trust} (was {prior})` |
| [1003](#skills-1003) | info | Skill | `Skill {skill} accepted` |
| [1004](#skills-1004) | info | Skill | `Skill {skill} {state}` |
| [1005](#skills-1005) | info | Skill | `Skill {skill} removed` |
| [1006](#skills-1006) | info | Package | `Skill {skill} imported from {from}` |
| [1007](#skills-1007) | info | Package | `Skill {skill} exported to {dir}` |

### skills 1001

`Skill {skill} saved ({source})`

- **Level:** info · **Channel:** operational · **Task:** Skill · **Log:** skills
- **Fields:** `skill`, `skill_id`, `source`, `status`, `trust`, `source_runs`
- **Find it:** `provider:skills id:1001`

**What it means.** A skill was added or changed. source says how: operator, induction, auto-accept, import, seed or revert. Its earlier version is in its history (/skills history).

**Why it happens.** The operator or the agent saved it, the skill-induction job proposed it, a package was imported, or a version was restored.

**What to do.** None. /skills show names what it does; /skills diff compares it with its earlier version.

### skills 1002

`Skill {skill} is now {trust} (was {prior})`

- **Level:** info · **Channel:** operational · **Task:** Skill · **Log:** skills
- **Fields:** `skill`, `skill_id`, `trust`, `prior`, `source`
- **Find it:** `provider:skills id:1002`

**What it means.** A skill's trust changed. An untrusted skill is not offered to the agent.

**Why it happens.** The operator trusted or distrusted it, or a change widened the tools it expects to use, which makes it untrusted until reviewed.

**What to do.** If it became untrusted by a change, review it (/skills show) and trust it again if it is fine.

### skills 1003

`Skill {skill} accepted`

- **Level:** info · **Channel:** operational · **Task:** Skill · **Log:** skills
- **Fields:** `skill`, `skill_id`
- **Find it:** `provider:skills id:1003`

**What it means.** A proposed skill went live: it is enabled and offered to the agent.

**Why it happens.** The operator accepted a skill the skill-induction job proposed.

**What to do.** None.

### skills 1004

`Skill {skill} {state}`

- **Level:** info · **Channel:** operational · **Task:** Skill · **Log:** skills
- **Fields:** `skill`, `skill_id`, `state`
- **Find it:** `provider:skills id:1004`

**What it means.** A skill was enabled or disabled. A disabled skill is not offered to the agent.

**Why it happens.** The operator switched it on or off.

**What to do.** None.

### skills 1005

`Skill {skill} removed`

- **Level:** info · **Channel:** operational · **Task:** Skill · **Log:** skills
- **Fields:** `skill`, `skill_id`
- **Find it:** `provider:skills id:1005`

**What it means.** A skill was forgotten: it is disabled and hidden, and its row and history stay until a privacy forget deletes them.

**Why it happens.** The operator or the agent forgot it.

**What to do.** None. Saving a skill of the same name brings it back.

### skills 1006

`Skill {skill} imported from {from}`

- **Level:** info · **Channel:** operational · **Task:** Package · **Log:** skills
- **Fields:** `skill`, `from`, `digest`, `trusted`, `unchanged`
- **Find it:** `provider:skills id:1006`

**What it means.** An Agent Skills package (SKILL.md) was imported as a skill. It is untrusted unless the import said otherwise.

**Why it happens.** The operator ran tenant skills import or /skills import.

**What to do.** Review it (/skills show) and trust it (/skills trust) before the agent may use it.

### skills 1007

`Skill {skill} exported to {dir}`

- **Level:** info · **Channel:** operational · **Task:** Package · **Log:** skills
- **Fields:** `skill`, `dir`
- **Find it:** `provider:skills id:1007`

**What it means.** A skill was written out as an Agent Skills package (SKILL.md).

**Why it happens.** The operator ran tenant skills export or /skills export.

**What to do.** None.

## subagents

Writes the `subagents` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#subagents-1) | info | Sub-agent | `Sub-agent {agent} ({role})` |
| [1101](#subagents-1101) | info | Team budget | `team budget` |
| [1201](#subagents-1201) | info | Bus | `bus message` |
| [2001](#subagents-2001) | warning | Spawn | `No router for agent profile {profile}; the sub-agent uses the shared router: {err}` |
| [2002](#subagents-2002) | warning | Spawn | `Spawn rule role {role} is not bound on the spawn router; using the planner` |
| [2003](#subagents-2003) | warning | Spawn | `Sub-agent {role} not spawned: {err}` |
| [2101](#subagents-2101) | warning | Team budget | `team run terminated: {reason}` |
| [3001](#subagents-3001) | error | Spawn | `Spawn classifier panicked; using the planner role: {panic}` |

### subagents 1

`Sub-agent {agent} ({role})`

- **Level:** info · **Channel:** operational · **Task:** Sub-agent · **Log:** subagents
- **Fields:** `agent`, `role`, `run`, `prompt` (sensitive, masked: `prompt`)
- **Find it:** `provider:subagents id:1`

**What it means.** A sub-agent started work on its task (prompt), or finished: a stop or a fail, with its duration. Its run field is the trace of its own turn.

**Why it happens.** The orchestrator spawned it (the spawn_agent tool), or /research did. It fails when its turn fails, or the team run's budget stops it.

**What to do.** None when it stops. When it fails, read the error, then its turn (filter trace:<run>).

### subagents 1101

`team budget`

- **Level:** info · **Channel:** operational · **Task:** Team budget · **Log:** subagents
- **Fields:** `agent`, `text`, `team_budget`
- **Find it:** `provider:subagents id:1101`

**What it means.** The team run's usage against its budget (text; team_budget holds it as JSON): sub-agents, tool calls, tokens, cost, browsers and wall time.

**Why it happens.** Written when the number of sub-agents or browsers changes, and every 10 seconds while a team run is active.

**What to do.** None. The limits are set in config.json (budgets).

### subagents 1201

`bus message`

- **Level:** info · **Channel:** operational · **Task:** Bus · **Log:** subagents
- **Fields:** `agent`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:subagents id:1201`

**What it means.** A message between agents on the orchestra bus: agent is the sender; text is the recipient and the message.

**Why it happens.** A sub-agent or the orchestrator used a team tool (team_send, team_broadcast), or a sub-agent reported that it was done.

**What to do.** None.

### subagents 2001

`No router for agent profile {profile}; the sub-agent uses the shared router: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Spawn · **Log:** subagents
- **Fields:** `profile`, `err`
- **Find it:** `provider:subagents id:2001`

**What it means.** A sub-agent's profile pins a model, but its router could not be built, so the sub-agent runs on the orchestrator's model instead.

**Why it happens.** The profile names a provider or model that isn't configured, its key is missing, or config.json could not be read.

**What to do.** Check the profile (/agents) and its provider's configuration.

### subagents 2002

`Spawn rule role {role} is not bound on the spawn router; using the planner`

- **Level:** warning · **Channel:** operational · **Task:** Spawn · **Log:** subagents
- **Fields:** `agent`, `role`
- **Find it:** `provider:subagents id:2002`

**What it means.** A spawn routing rule picked a role for a sub-agent that its router has no model for, so it runs on the planner role.

**Why it happens.** The routing rule names a role that no configured model is bound to.

**What to do.** Bind a model to the role, or change the rule (route in config.json).

### subagents 2003

`Sub-agent {role} not spawned: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Spawn · **Log:** subagents
- **Fields:** `role`, `err`
- **Find it:** `provider:subagents id:2003`

**What it means.** The orchestrator asked for a sub-agent, and the team runtime refused. The orchestrator is told why.

**Why it happens.** Too many sub-agents are running at once, the team run's budget (agents, tokens, cost or wall time) is spent, or the task names tools a sub-agent does not have.

**What to do.** None when the orchestrator waits for the running ones, or does that part itself. Raise the limits in config.json (budgets) if they are too tight.

### subagents 2101

`team run terminated: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Team budget · **Log:** subagents
- **Fields:** `agent`, `reason`, `text`, `team_budget`
- **Find it:** `provider:subagents id:2101`

**What it means.** The team run hit a budget limit and was stopped: its running sub-agents were cancelled.

**Why it happens.** The run used up its tool calls, tokens, cost or wall time (reason).

**What to do.** Raise the limit in config.json (budgets) if the task needs it, or split the task.

### subagents 3001

`Spawn classifier panicked; using the planner role: {panic}`

- **Level:** error · **Channel:** operational · **Task:** Spawn · **Log:** subagents
- **Fields:** `panic`, `stack`
- **Find it:** `provider:subagents id:3001`

**What it means.** The spawn routing classifier's code panicked; the sub-agent was spawned on the planner role.

**Why it happens.** A bug in the spawn classifier or its rules.

**What to do.** Report it with the stack.

## system

Writes the `system` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#system-1) | info | Lifecycle | `Tenant {version} started as {role}` |
| [2](#system-2) | info | Lifecycle | `Tenant stopped cleanly after {uptime}` |
| [3](#system-3) | critical | Lifecycle | `The previous run ended unexpectedly; its last event was at {last}` |
| [4](#system-4) | critical | Lifecycle | `The previous run crashed: {panic}` |
| [10](#system-10) | info | Lifecycle | `Start-up of {role}` |
| [20](#system-20) | info | Shutdown | `Shutdown of {steps} steps` |
| [21](#system-21) | info | Shutdown | `Shutdown stage {stage}: {steps} steps` |
| [101](#system-101) | info | Component | `{component} is starting` |
| [102](#system-102) | info | Component | `{component} is running` |
| [103](#system-103) | info | Component | `{component} stopped` |
| [1110](#system-1110) | info | Component | `The embedder {embedder} answers again after {after}` |
| [1301](#system-1301) | info | Tailscale | `Publish the dashboard to the tailnet` |
| [1302](#system-1302) | info | Tailscale | `Withdraw the dashboard from the tailnet` |
| [1401](#system-1401) | info | Component | `Removed {n} leftover browser profile folder(s)` |
| [1501](#system-1501) | info | Update | `A newer release is available: {latest} (running {current})` |
| [1502](#system-1502) | info | Update | `Update from {from} to {to} started` |
| [1503](#system-1503) | info | Update | `Updated from {from} to {to}` |
| [2001](#system-2001) | warning | Clock | `The wall clock moved {delta} against the monotonic clock` |
| [2020](#system-2020) | warning | Shutdown | `Shutdown step {stage}/{step} failed: {err}` |
| [2021](#system-2021) | warning | Shutdown | `Shutdown step {stage}/{step} did not finish within the stop budget; abandoned after {after}` |
| [2022](#system-2022) | warning | Shutdown | `Shutdown step {stage}/{step} skipped: the stop budget ran out` |
| [2030](#system-2030) | warning | Lifecycle | `Running without a process protection ({command}): {name} ({control}) could not be applied: {reason}` |
| [2101](#system-2101) | warning | Component | `{component} is degraded: {err}` |
| [2102](#system-2102) | warning | Component | `Child process {component} failed: {err}` |
| [2110](#system-2110) | warning | Component | `{component} unavailable ({effect}): {err}` |
| [2201](#system-2201) | warning | Storage | `{what} was not saved: {err}` |
| [2501](#system-2501) | warning | Update | `The update from {from} to {to} was interrupted at {step}; running {running}` |
| [3010](#system-3010) | error | Lifecycle | `{role} stopped with an error: {err}` |
| [3011](#system-3011) | error | Lifecycle | `{role} did not start: {why}` |
| [3020](#system-3020) | error | Shutdown | `Shutdown step {stage}/{step} panicked: {panic}` |
| [3030](#system-3030) | error | Lifecycle | `{role} did not start: {why}` |
| [3101](#system-3101) | error | Component | `{component} failed: {err}` |
| [3110](#system-3110) | error | Component | `The embedder {embedder} has not answered for {for}: {err}` |
| [3501](#system-3501) | error | Update | `The update from {from} to {to} did not go through at {step}: {err}` |
| [4001](#system-4001) | critical | Audit | `A Security record was not written: {err}` |
| [4002](#system-4002) | info | Audit | `Security records are written again, after {failed} were not` |
| [5001](#system-5001) | info | Configuration | `{path} was edited; applied {changed}` |
| [5002](#system-5002) | warning | Configuration | `{path} did not load, so {fallback}: {err}` |
| [5003](#system-5003) | info | Configuration | `credentials.json changed; the active model provider's key was reloaded` |
| [5004](#system-5004) | warning | Configuration | `A changed key did not reload into the live model provider: {err}` |
| [5010](#system-5010) | warning | Agent profile | `Agent profile {profile}: model {configured} is served as {served}; using that` |
| [5011](#system-5011) | warning | Agent profile | `Agent profile {profile}: the endpoint does not serve model {configured}; its calls may fail` |
| [5020](#system-5020) | warning | Configuration | `A secret is in an environment variable ({names}), which macOS shows to your other programs` |

### system 1

`Tenant {version} started as {role}`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `version`, `role`
- **Find it:** `provider:system id:1`

**What it means.** Tenant started.

**Why it happens.** The operator or a service manager started serve or the TUI.

**What to do.** None.

### system 2

`Tenant stopped cleanly after {uptime}`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `uptime`
- **Find it:** `provider:system id:2`

**What it means.** Tenant finished its shutdown.

**Why it happens.** It was asked to stop: Ctrl-C, the service manager, or an update.

**What to do.** None.

### system 3

`The previous run ended unexpectedly; its last event was at {last}`

- **Level:** critical · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `last`, `boot`
- **Find it:** `provider:system id:3`

**What it means.** The previous run of Tenant never stopped cleanly.

**Why it happens.** It crashed or was killed, or the machine lost power or restarted.

**What to do.** Read the events before its last one, and any crash file filed at this start.

### system 4

`The previous run crashed: {panic}`

- **Level:** critical · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `panic`, `last`, `boot`, `pid`, `role`, `file`, `stack`
- **Find it:** `provider:system id:4`

**What it means.** The previous run of Tenant crashed, and the runtime's dump of every goroutine was read in.

**Why it happens.** An unrecovered panic or a fatal runtime error.

**What to do.** Read stack, or the whole dump in the file field; report it with the version.

### system 10

`Start-up of {role}`

- **Level:** info · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `role`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:10`

**What it means.** serve or the TUI starting up: its start, then its stop with the duration once it is ready, or its failure with the error.

**Why it happens.** The operator or a service manager started Tenant.

**What to do.** None when it stops. On a failure Tenant did not start: read the error, fix its cause and start it again.

### system 20

`Shutdown of {steps} steps`

- **Level:** info · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `steps`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:20`

**What it means.** Tenant shutting down, stage by stage: its start, then its stop with the duration, or its failure naming every step that failed.

**Why it happens.** serve or the TUI was asked to stop (Ctrl-C, the service manager, an update), or it is leaving after an error.

**What to do.** None when it stops. On a failure, read the steps' events under it; the shutdown still ran every other step.

### system 21

`Shutdown stage {stage}: {steps} steps`

- **Level:** info · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `stage`, `steps`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:21`

**What it means.** One stage of the shutdown: unblock (deny pending approvals), intake (stop taking new work), drain (let running work finish), release (close stores) or record (write the tool statistics, the boot record and the log book). Its start, then its stop with the duration, or its failure.

**Why it happens.** The shutdown reached the stage.

**What to do.** None when it stops. A slow drain is a job or turn still running; a failure names the steps that failed.

### system 101

`{component} is starting`

- **Level:** info · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `kind`, `log`
- **Find it:** `provider:system id:101`

**What it means.** A component began to start.

**Why it happens.** Tenant started it, or the operator turned it on.

**What to do.** None; a running or failed event follows.

### system 102

`{component} is running`

- **Level:** info · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `kind`, `log`
- **Find it:** `provider:system id:102`

**What it means.** A component is running, or has recovered from a degraded state.

**Why it happens.** It started, or what it depends on works again.

**What to do.** None.

### system 103

`{component} stopped`

- **Level:** info · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `kind`, `log`, `uptime`
- **Find it:** `provider:system id:103`

**What it means.** A component stopped in order.

**Why it happens.** Tenant is shutting down, the operator turned it off, or a child process finished.

**What to do.** None.

### system 1110

`The embedder {embedder} answers again after {after}`

- **Level:** info · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `embedder`, `after`
- **Find it:** `provider:system id:1110`

**What it means.** The embedder that system 3110 reported answered a question again. Memory recall and wiki search work again.

**Why it happens.** The embedding server was restarted, or it finished what held it.

**What to do.** None.

### system 1301

`Publish the dashboard to the tailnet`

- **Level:** info · **Channel:** operational · **Task:** Tailscale · **Log:** system
- **Find it:** `provider:system id:1301`

**What it means.** tailscale serve publishing the loopback dashboard to the operator's tailnet: its start, then its stop with the duration, or its failure with the error.

**Why it happens.** The operator ran /tailscale serve, or Tenant re-applied that choice at start.

**What to do.** None when it stops. On a failure, install Tailscale or run tailscale up, then try again.

### system 1302

`Withdraw the dashboard from the tailnet`

- **Level:** info · **Channel:** operational · **Task:** Tailscale · **Log:** system
- **Find it:** `provider:system id:1302`

**What it means.** tailscale serve reset withdrawing the dashboard from the tailnet: its start, then its stop with the duration, or its failure with the error.

**Why it happens.** The operator ran /tailscale unserve.

**What to do.** None when it stops. On a failure, check tailscale serve status and reset it by hand.

### system 1401

`Removed {n} leftover browser profile folder(s)`

- **Level:** info · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `n`, `dir`
- **Find it:** `provider:system id:1401`

**What it means.** Tenant removed web-bridge Chrome profile folders that a previous run left behind when it was killed before it could close its browser.

**Why it happens.** An earlier Tenant ended without a clean shutdown (a service stop, Task Manager, taskkill /F).

**What to do.** None. A folder a running Chrome still holds is left alone.

### system 1501

`A newer release is available: {latest} (running {current})`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** system
- **Fields:** `latest`, `current`
- **Find it:** `provider:system id:1501`

**What it means.** A release newer than the running one exists. Nothing was changed.

**Why it happens.** serve's daily check asked the release source for the newest release: the latest one, or on a prerelease the newest version that is at least as finished.

**What to do.** Run tenant update when convenient; "update_check": false in config.json turns the daily check off.

### system 1502

`Update from {from} to {to} started`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** system
- **Fields:** `from`, `to`, `verified`
- **Find it:** `provider:system id:1502`

**What it means.** tenant update fetched and checked a release, and is about to back up the data and swap the binary. verified says how the download was checked. The audit record is security/4511.

**Why it happens.** tenant update at a terminal, or Update on the dashboard's Update page.

**What to do.** None. Updated (system/1503) or a failure (system/3501) follows.

### system 1503

`Updated from {from} to {to}`

- **Level:** info · **Channel:** operational · **Task:** Update · **Log:** system
- **Fields:** `from`, `to`, `restart`
- **Find it:** `provider:system id:1503`

**What it means.** The new binary is in place. restart says what started it: the service manager, serve by itself, or nothing, in which case the old version runs until Tenant is restarted.

**Why it happens.** The update that system/1502 started went through.

**What to do.** None, unless restart says nothing was restarted: then restart Tenant.

### system 2001

`The wall clock moved {delta} against the monotonic clock`

- **Level:** warning · **Channel:** operational · **Task:** Clock · **Log:** system
- **Fields:** `delta`
- **Find it:** `provider:system id:2001`

**What it means.** The system time changed by more than 2 seconds relative to elapsed time. Events keep their order (by seq), but their times jump.

**Why it happens.** The clock was set or synced, or the machine slept.

**What to do.** None, unless it recurs without a sleep: then check time sync.

### system 2020

`Shutdown step {stage}/{step} failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `stage`, `step`, `err`, `took`
- **Find it:** `provider:system id:2020`

**What it means.** A component did not stop cleanly. The shutdown went on with the other steps.

**Why it happens.** Closing it returned an error: a store that could not flush, a listener already gone, a timeout.

**What to do.** Read the error. A store that failed to close may have lost its last writes; tenant doctor checks the databases.

### system 2021

`Shutdown step {stage}/{step} did not finish within the stop budget; abandoned after {after}`

- **Level:** warning · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `stage`, `step`, `after`
- **Find it:** `provider:system id:2021`

**What it means.** A component's stop was still running when the stop budget ran out, so the shutdown went on without it and the process ends with the component unreleased (TEN-499). The last fifth of the budget, at most a second, is kept for the record stage.

**Why it happens.** The component hung or was slow: a turn or job still draining, a store waiting on a lock, a connection that would not close.

**What to do.** The data on disk is safe (every durable write is crash-safe). The next start does not report this stop as an unexpected end unless record/boot record is itself among the steps cut short. If it repeats, give the service a longer stop budget (--stop-budget in the unit) or read the component's log for what hung.

### system 2022

`Shutdown step {stage}/{step} skipped: the stop budget ran out`

- **Level:** warning · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `stage`, `step`
- **Find it:** `provider:system id:2022`

**What it means.** A component's stop never ran because the stops before it used up the stop budget (TEN-499).

**Why it happens.** An earlier stop timed out; the event before this one names it.

**What to do.** As for the timed-out stop: the data on disk is safe.

### system 2030

`Running without a process protection ({command}): {name} ({control}) could not be applied: {reason}`

- **Level:** warning · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `control`, `name`, `reason`, `leaves`, `acknowledged`, `version`, `command`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:2030`

**What it means.** A Tenant command started although the operating system could not apply one of its process protections. It is written once at every such start, by every command that opens Tenant's data (serve and the TUI, which first ask at a terminal and go ahead only on an acknowledgement, and every other command, which is not asked: chat, os, the plugin commands, eval and the rest); help, version, completion and a plain doctor or security audit open nothing and write nothing, and neither do eval's smoke and ui subsets and eval --list, which load no key and run no model. When the log book cannot take it (the log folder is unwritable, logbook.db does not open or a write fails), the command says so on stderr, terminal or not, and the line goes to the system's own log instead: the Application event log on Windows, syslog or the journal elsewhere. command is the command; leaves says what the missing control leaves open; acknowledged is when the operator said yes for this control, reason and version, empty when nobody did.

**Why it happens.** The system refuses the control for the reason given. For serve and the TUI a person answered yes to "Continue without it?"; another command runs without asking.

**What to do.** None if that is accepted. Removing the cause named in reason restores the protection at the next start; tenant doctor shows every control.

### system 2101

`{component} is degraded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `kind`, `log`, `err`
- **Find it:** `provider:system id:2101`

**What it means.** A component still runs, but not as it should.

**Why it happens.** Something it depends on failed: a file it reads, a connection, a poll.

**What to do.** Open the component's log for the cause; a running event follows when it recovers.

### system 2102

`Child process {component} failed: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `kind`, `log`, `err`, `uptime`
- **Find it:** `provider:system id:2102`

**What it means.** A child process exited with an error, or did not start.

**Why it happens.** Its command failed, it crashed, or it could not be run. A command's non-zero exit is often its answer, not a fault.

**What to do.** Its exit line in its own log has the code and the last lines it wrote.

### system 2110

`{component} unavailable ({effect}): {err}`

- **Level:** warning · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `effect`, `err`
- **Find it:** `provider:system id:2110`

**What it means.** A part of Tenant did not come up, or could not be refreshed, so Tenant runs without it. effect says what is missing.

**Why it happens.** Its store or file could not be opened (permissions, a full disk, a database another process holds), or what it depends on failed.

**What to do.** Read the error and fix its cause, then restart Tenant, or for the embedder switch the model again.

### system 2201

`{what} was not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Storage · **Log:** system
- **Fields:** `what`, `path`, `err`
- **Find it:** `provider:system id:2201`

**What it means.** A change applies in the running process but was not written to disk, so a restart will undo it.

**Why it happens.** The file could not be written: permissions, a full disk, or a read-only config or data directory.

**What to do.** Fix the path's permissions or free space, then make the change again so it is saved.

### system 2501

`The update from {from} to {to} was interrupted at {step}; running {running}`

- **Level:** warning · **Channel:** operational · **Task:** Update · **Log:** system
- **Fields:** `from`, `to`, `step`, `running`
- **Find it:** `provider:system id:2501`

**What it means.** tenant update swapped the binary but never confirmed the new version running: its marker is still there.

**Why it happens.** An OS stop or a kill landed during the update.

**What to do.** Run tenant update: it clears the marker when the new version is what runs, and offers --rollback otherwise.

### system 3010

`{role} stopped with an error: {err}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `role`, `err`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:3010`

**What it means.** Tenant ran, then stopped because of an error rather than being asked to. Its shutdown still ran.

**Why it happens.** The terminal UI failed: the terminal went away or could not be driven.

**What to do.** Read the error, then start Tenant again. If it repeats, run it in another terminal.

### system 3011

`{role} did not start: {why}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `role`, `why`, `version`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:3011`

**What it means.** Tenant was started with nobody at a terminal (a service, a scheduled start, serve --hidden, or output that is not a terminal) and stopped before it had opened its log book. why is the error a terminal would have shown. The same line is in the system's own log.

**Why it happens.** Most often the embedding server did not answer, which serve refuses to start without: at boot it may simply not be up yet. Also a config.json that does not load, or a folder that cannot be made.

**What to do.** Read why and fix its cause. A Linux unit and a Windows --system service are started again by their service manager, so one that waited for the embedding server comes up by itself; a macOS LaunchAgent and a Windows logon task are not: tenant service start. tenant service status shows whether it runs, and the last reason while it does not. To see the error at a terminal, run tenant serve there.

### system 3020

`Shutdown step {stage}/{step} panicked: {panic}`

- **Level:** error · **Channel:** operational · **Task:** Shutdown · **Log:** system
- **Fields:** `stage`, `step`, `panic`, `stack`, `took`
- **Find it:** `provider:system id:3020`

**What it means.** A component's stop crashed. The panic was contained and the shutdown went on with the other steps.

**Why it happens.** A bug in that component's stop.

**What to do.** Report it with the stack. The component may not have released what it held; check its store with tenant doctor.

### system 3030

`{role} did not start: {why}`

- **Level:** error · **Channel:** operational · **Task:** Lifecycle · **Log:** system
- **Fields:** `role`, `why`, `version`
- **Keywords:** `lifecycle`
- **Find it:** `provider:system id:3030`

**What it means.** Tenant refused to start. The operating system could not apply one of its process protections, there was no terminal to ask at, and nobody had acknowledged that control failing for that reason in this version. why names the control, the system's reason and what its absence leaves open. The same line is in the system's own log: the Application event log on Windows, syslog or the journal elsewhere.

**Why it happens.** A service or a scheduled start met a control the system refuses, on a system where that was never acknowledged, or after an update: a new version asks again.

**What to do.** Run tenant service start (or tenant serve) at a terminal, read what is missing and answer the question. tenant doctor shows every control and why it is off.

### system 3101

`{component} failed: {err}`

- **Level:** error · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `component`, `err`, `kind`, `log`, `uptime`
- **Find it:** `provider:system id:3101`

**What it means.** A subsystem stopped with an error.

**Why it happens.** Something it depends on failed: a connection, a file or its configuration.

**What to do.** Open the component's log; the event before this one usually names the cause.

### system 3110

`The embedder {embedder} has not answered for {for}: {err}`

- **Level:** error · **Channel:** operational · **Task:** Component · **Log:** system
- **Fields:** `embedder`, `for`, `err`
- **Find it:** `provider:system id:3110`

**What it means.** Tenant asks its embedder for one small embedding every five minutes, and for this long none came back. Memory recall and wiki search wait for an embedding, so they fail or time out meanwhile. Written again every 30 minutes while it lasts; the built-in alert rule embedder-silent fires on it.

**Why it happens.** The embedding server is stopped, or it takes connections and does not answer: a model runner stuck at full processor looks like that, and its model list still loads.

**What to do.** Restart the embedding server (for Ollama: restart it, then check `ollama ps`). Tenant goes on by itself once it answers, and system 1110 says so.

### system 3501

`The update from {from} to {to} did not go through at {step}: {err}`

- **Level:** error · **Channel:** operational · **Task:** Update · **Log:** system
- **Fields:** `from`, `to`, `step`, `err`
- **Find it:** `provider:system id:3501`

**What it means.** An update that had started stopped. step is backup, swap, restart or confirm. Up to the swap nothing of the install changed; after it err says whether the old binary was put back.

**Why it happens.** The backup could not be written, the binary could not be replaced, Tenant could not be restarted, or the new version did not come up and the old one was put back.

**What to do.** Read err. tenant update tries again; tenant update --rollback puts the previous binary back when the new one is in place and does not start.

### system 4001

`A Security record was not written: {err}`

- **Level:** critical · **Channel:** operational · **Task:** Audit · **Log:** system
- **Fields:** `event`, `policy`, `err`
- **Find it:** `provider:system id:4001`

**What it means.** An audit record (a security event) could not be committed to logbook.db, so the Security log is missing it. The text mirror still has its line. policy is logs.security.on_failure: with continue the action went ahead; with deny, gated actions are refused until records are written again.

**Why it happens.** The store is failing (a full disk, a locked or corrupt database), or it has no Security log key.

**What to do.** Read the error and the logbook log; fix the disk or the key, then check that later records land (a system/4002 follows). tenant logs verify security checks the chain.

### system 4002

`Security records are written again, after {failed} were not`

- **Level:** info · **Channel:** operational · **Task:** Audit · **Log:** system
- **Fields:** `failed`
- **Find it:** `provider:system id:4002`

**What it means.** An audit record committed after one or more failed, so the Security log is being written again.

**Why it happens.** Whatever stopped the store's commits was fixed or went away.

**What to do.** None. The records that failed (system/4001) are only in the text mirror.

### system 5001

`{path} was edited; applied {changed}`

- **Level:** info · **Channel:** operational · **Task:** Configuration · **Log:** system
- **Fields:** `path`, `changed`
- **Keywords:** `config`
- **Find it:** `provider:system id:5001`

**What it means.** The settings file changed on disk, and the running Tenant applied what differs, with no restart: tool rules, category approval modes or exec profiles.

**Why it happens.** Someone edited the file by hand or from another window, or a script pushed it.

**What to do.** None. Check that changed lists what you meant to change.

### system 5002

`{path} did not load, so {fallback}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** system
- **Fields:** `path`, `fallback`, `err`
- **Keywords:** `config`
- **Find it:** `provider:system id:5002`

**What it means.** A configuration file could not be read or parsed, so Tenant goes on without it; fallback says what it uses instead.

**Why it happens.** The file has a JSON error, or it cannot be read.

**What to do.** Fix the file (tenant doctor points at a JSON error); an edit is picked up without a restart.

### system 5003

`credentials.json changed; the active model provider's key was reloaded`

- **Level:** info · **Channel:** operational · **Task:** Configuration · **Log:** system
- **Keywords:** `config`
- **Find it:** `provider:system id:5003`

**What it means.** A key was rotated outside the settings page, and the running Tenant now uses it, with no restart. The model log records the swap.

**Why it happens.** A secrets manager or a hand edit changed credentials.json.

**What to do.** None.

### system 5004

`A changed key did not reload into the live model provider: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** system
- **Fields:** `provider`, `source`, `err`
- **Keywords:** `config`
- **Find it:** `provider:system id:5004`

**What it means.** A model provider's key changed, but the running Tenant still uses the old one. source says where the change came from.

**Why it happens.** The provider's configuration could not be read, or the provider could not be rebuilt with the new key.

**What to do.** Read the error, then switch to the provider again with /model use or the dashboard's model page.

### system 5010

`Agent profile {profile}: model {configured} is served as {served}; using that`

- **Level:** warning · **Channel:** operational · **Task:** Agent profile · **Log:** system
- **Fields:** `profile`, `configured`, `served`
- **Keywords:** `config`
- **Find it:** `provider:system id:5010`

**What it means.** An agent profile names its model in a different letter case than the endpoint serves it, so Tenant uses the served name.

**Why it happens.** A typo in the profile's model name. The endpoint's model lookup is case-sensitive.

**What to do.** Correct the model name in the agent profile.

### system 5011

`Agent profile {profile}: the endpoint does not serve model {configured}; its calls may fail`

- **Level:** warning · **Channel:** operational · **Task:** Agent profile · **Log:** system
- **Fields:** `profile`, `configured`, `served`
- **Keywords:** `config`
- **Find it:** `provider:system id:5011`

**What it means.** An agent profile names a model its endpoint does not list, so the sub-agents that use it may fail every call.

**Why it happens.** The model name is wrong, or the server loaded another model.

**What to do.** Set the profile's model to one of served, or load the model on the server.

### system 5020

`A secret is in an environment variable ({names}), which macOS shows to your other programs`

- **Level:** warning · **Channel:** operational · **Task:** Configuration · **Log:** system
- **Fields:** `names`
- **Keywords:** `config`
- **Find it:** `provider:system id:5020`

**What it means.** Tenant started on macOS with a variable it reads as a secret set. macOS lets a user's programs read each other's starting environment, and process protection does not change that. names lists the variables, never their values.

**Why it happens.** A key was exported in the shell, or set in the service's unit, instead of being saved in the credentials store.

**What to do.** Save the key with /configure <plugin> or the dashboard's keys page, remove the variable, and start Tenant again.

## telegram

Writes the `telegram` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#telegram-1) | info | Connection | `Telegram long-poll connection` |
| [1001](#telegram-1001) | info | Message | `Message {message} from {author} in chat {channel}` |
| [1002](#telegram-1002) | info | Relay turn | `Relay turn in chat {channel} (approvals: {approvals})` |
| [1003](#telegram-1003) | info | Delivery | `Message to chat {channel}` |
| [1004](#telegram-1004) | info | Message | `Ignored a message from {author}, who is not the operator` |
| [1201](#telegram-1201) | info | Approval card | `Approval card {message} posted in chat {channel} ({layout})` |
| [2001](#telegram-2001) | warning | Connection | `Polling Telegram failed; retrying: {err}` |
| [2002](#telegram-2002) | warning | Connection | `Another client is polling this bot token; the relay stopped` |
| [2101](#telegram-2101) | warning | Message | `Messages from {author} are coming too fast; told them to slow down` |
| [2102](#telegram-2102) | warning | Delivery | `Telegram rate-limited {method}; retry after {retry_after}` |
| [2103](#telegram-2103) | warning | Message | `An attachment could not be downloaded: {err}` |
| [2201](#telegram-2201) | warning | Approval card | `Approval card fell back to {fallback} in chat {channel}: {err}` |
| [2202](#telegram-2202) | warning | Approval card | `Approval for {action} denied: no operator chat to post the card in` |
| [2203](#telegram-2203) | warning | Approval card | `Approval card {message} could not be updated to {verdict}: {err}` |
| [2204](#telegram-2204) | warning | Approval card | `A button click ({click}) could not be acknowledged: {err}` |

### telegram 1

`Telegram long-poll connection`

- **Level:** info · **Channel:** operational · **Task:** Connection · **Log:** telegram
- **Find it:** `provider:telegram id:1`

**What it means.** The relay's long poll of the Telegram Bot API (getUpdates), from the relay starting to it stopping. Failed polls in between are retried inside it; it fails only when Telegram refuses the bot token for good.

**Why it happens.** Start: the relay was turned on. Stop: it was turned off, its token was swapped, or Tenant stopped. Fail: Telegram answered 401, the bot token is wrong or was revoked.

**What to do.** On a fail, get the token from @BotFather (/token, or /revoke for a new one), configure it again, then turn the relay on again (/telegram on).

### telegram 1001

`Message {message} from {author} in chat {channel}`

- **Level:** info · **Channel:** operational · **Task:** Message · **Log:** telegram
- **Fields:** `message`, `channel`, `guild`, `author`, `bytes`, `attachments`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:telegram id:1001`

**What it means.** The relay accepted a message from the operator in a private chat with the bot. Guild is always empty on Telegram.

**Why it happens.** The operator wrote to the bot.

**What to do.** None. Messages from anyone else are ignored (see the stranger event).

### telegram 1002

`Relay turn in chat {channel} (approvals: {approvals})`

- **Level:** info · **Channel:** operational · **Task:** Relay turn · **Log:** telegram
- **Fields:** `channel`, `approvals`
- **Find it:** `provider:telegram id:1002`

**What it means.** A turn of the Telegram agent, from the message that started it until its answer is ready. Approvals says where its gated actions ask: the broker (relay.permissions), the approver (buttons) or none.

**Why it happens.** The operator asked the bot something. A fail is a turn that ended with an error, which the relay also replies in Telegram; a stopped turn is not a fail.

**What to do.** On a fail, read the error and the turns log for the same trace.

### telegram 1003

`Message to chat {channel}`

- **Level:** info · **Channel:** operational · **Task:** Delivery · **Log:** telegram
- **Fields:** `channel`, `bytes`
- **Find it:** `provider:telegram id:1003`

**What it means.** The bot sending one message to a chat: a relay answer, a notice or an approval card.

**Why it happens.** A fail is a message Telegram did not accept: the operator blocked the bot or never started a chat with it (403), the message is empty or too long, Telegram rate-limited it, or the network failed.

**What to do.** On a fail, check the error: open the chat with the bot and press Start, or check the host's network. The message was not sent and is not retried.

### telegram 1004

`Ignored a message from {author}, who is not the operator`

- **Level:** info · **Channel:** operational · **Task:** Message · **Log:** telegram
- **Fields:** `author`
- **Find it:** `provider:telegram id:1004`

**What it means.** Someone other than the operator wrote to the bot, and the relay ignored it. It is logged once per sender per hour.

**Why it happens.** The bot's username is public: anyone can find it and write to it.

**What to do.** None, unless it is you writing from another account: set telegram.operator_id to that account's numeric id.

### telegram 1201

`Approval card {message} posted in chat {channel} ({layout})`

- **Level:** info · **Channel:** operational · **Task:** Approval card · **Log:** telegram
- **Fields:** `message`, `channel`, `layout`, `action`
- **Find it:** `provider:telegram id:1201`

**What it means.** An approval card for a gated action reached Telegram, with Approve and Deny buttons.

**Why it happens.** A Telegram-driven turn reached an action whose category asks for approval.

**What to do.** Approve or deny it on the card.

### telegram 2001

`Polling Telegram failed; retrying: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** telegram
- **Fields:** `err`
- **Find it:** `provider:telegram id:2001`

**What it means.** One getUpdates long poll failed, and the relay polls again with backoff. Messages wait at Telegram meanwhile and are not lost.

**Why it happens.** The host is offline, DNS or a proxy fails, Telegram is down, or it rate-limited the poll.

**What to do.** None when it is rare. If it repeats, check the host's network and that api.telegram.org is reachable from it.

### telegram 2002

`Another client is polling this bot token; the relay stopped`

- **Level:** warning · **Channel:** operational · **Task:** Connection · **Log:** telegram
- **Fields:** `err`
- **Find it:** `provider:telegram id:2002`

**What it means.** Telegram answered 409 Conflict: the bot token is in use elsewhere, so the relay stopped polling rather than fight for the updates.

**Why it happens.** A second Tenant, a development checkout or another program polls the same bot token, or a webhook is set for the bot (getUpdates and a webhook exclude each other).

**What to do.** Stop the other program, or give it a bot of its own. If a webhook is set, remove it (the Bot API's deleteWebhook). Then turn the relay on again (/telegram on).

### telegram 2101

`Messages from {author} are coming too fast; told them to slow down`

- **Level:** warning · **Channel:** operational · **Task:** Message · **Log:** telegram
- **Fields:** `author`, `channel`
- **Find it:** `provider:telegram id:2101`

**What it means.** The relay dropped a message because its sender is over the relay's rate limit (about 6 messages in 30 seconds).

**Why it happens.** The operator is sending messages faster than the limit: a burst, or a paste Telegram split into many messages.

**What to do.** Wait and send again.

### telegram 2102

`Telegram rate-limited {method}; retry after {retry_after}`

- **Level:** warning · **Channel:** operational · **Task:** Delivery · **Log:** telegram
- **Fields:** `method`, `retry_after`
- **Find it:** `provider:telegram id:2102`

**What it means.** Telegram refused a request with 429 Too Many Requests. A wait of 30 seconds or less is waited out and the request sent once more; a longer one fails the request.

**Why it happens.** The bot sent too many requests in a short time: a long answer in many chunks, a burst of approval cards, or another program using the same bot token.

**What to do.** None when it is rare. If it repeats, make sure no other program uses this bot's token.

### telegram 2103

`An attachment could not be downloaded: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Message · **Log:** telegram
- **Fields:** `file`, `err` (sensitive, masked: `file`)
- **Find it:** `provider:telegram id:2103`

**What it means.** A file the operator sent could not be saved to the relay inbox; the turn goes ahead without it and the operator is told.

**Why it happens.** Telegram's getFile or the download failed, the file is over the Bot API's 20 MB download limit, or the inbox folder could not be written.

**What to do.** Send the file again, smaller than 20 MB. If it repeats, check free disk space and the permissions of <data>/relay-inbox.

### telegram 2201

`Approval card fell back to {fallback} in chat {channel}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** telegram
- **Fields:** `fallback`, `channel`, `err`
- **Find it:** `provider:telegram id:2201`

**What it means.** Telegram rejected an approval card, so the relay posted it in a simpler form: a text prompt the operator answers with APPROVE-<nonce> or deny.

**Why it happens.** Telegram did not accept the card's buttons, or could not be reached.

**What to do.** None when it is rare; the prompt still reached the operator. If the text prompt fails too, the action is denied when the card times out.

### telegram 2202

`Approval for {action} denied: no operator chat to post the card in`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** telegram
- **Fields:** `action`
- **Find it:** `provider:telegram id:2202`

**What it means.** A gated action was denied without asking, because the relay had no chat to ask the operator in.

**Why it happens.** The action came from a Telegram-driven turn after the relay stopped, or the relay is not fully configured.

**What to do.** Turn the relay on (/telegram on) with telegram.operator_id set, and ask again from Telegram.

### telegram 2203

`Approval card {message} could not be updated to {verdict}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** telegram
- **Fields:** `message`, `verdict`, `err`
- **Find it:** `provider:telegram id:2203`

**What it means.** An approval card was resolved, but its message in Telegram still shows live buttons. The verdict applies anyway; a later click only gets a generic reply.

**Why it happens.** Telegram refused the edit: the message was deleted, is older than 48 hours, or the network failed.

**What to do.** None: the decision stands. Delete the stale card if it confuses.

### telegram 2204

`A button click ({click}) could not be acknowledged: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Approval card · **Log:** telegram
- **Fields:** `click`, `err`
- **Find it:** `provider:telegram id:2204`

**What it means.** Telegram was not told that a button click was handled, so the button keeps its loading spinner for a while. For a verdict click, the verdict still applies.

**Why it happens.** answerCallbackQuery failed: the click was older than Telegram allows, the host is busy or the network failed.

**What to do.** None when it is rare. Check the card or the relay's reply to see what was decided.

## toolmux

Writes the `toolmux` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1001](#toolmux-1001) | info (retired) | Connectors | `MCP connector {server} re-authorized` |
| [2001](#toolmux-2001) | warning (retired) | Connectors | `Local MCP server {connector} did not start: {err}` |
| [2002](#toolmux-2002) | warning (retired) | Connectors | `Remote MCP connector {server} did not reconnect: {err}` |
| [2003](#toolmux-2003) | warning (retired) | Connectors | `MCP connector {server} needs re-authorization: {err}` |
| [2004](#toolmux-2004) | warning | Peers | `peers.json unreadable; no peer is reconnected: {err}` |
| [2005](#toolmux-2005) | warning | Peers | `Peer {peer} did not reconnect: {err}` |
| [2006](#toolmux-2006) | warning | Stats | `Tool stats not saved to {path}; retrying every flush: {err}` |

### toolmux 1001

`MCP connector {server} re-authorized`

**Retired:** no longer written. The ID stays reserved.

- **Level:** info · **Channel:** operational · **Task:** Connectors · **Log:** toolmux
- **Fields:** `server`
- **Find it:** `provider:toolmux id:1001`

**What it means.** A connector that had lost its sign-in has a working one again, and its tools run.

**Why it happens.** The operator reconnected it, or its token refreshed after all.

**What to do.** None.

### toolmux 2001

`Local MCP server {connector} did not start: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** warning · **Channel:** operational · **Task:** Connectors · **Log:** toolmux
- **Fields:** `connector`, `err`
- **Find it:** `provider:toolmux id:2001`

**What it means.** A local MCP server registered for this machine failed to start at launch, so its tools stay a stub.

**Why it happens.** Its command is missing or fails, or the sandbox refused its profile.

**What to do.** Fix what the error names, then /enable the connector to start it again.

### toolmux 2002

`Remote MCP connector {server} did not reconnect: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** warning · **Channel:** operational · **Task:** Connectors · **Log:** toolmux
- **Fields:** `server`, `err`
- **Find it:** `provider:toolmux id:2002`

**What it means.** A remote connector could not come back at launch from its cached sign-in, so its tools stay a stub.

**Why it happens.** The server is down or unreachable, or refused the cached token.

**What to do.** /enable the connector to sign in again, or check the server's status.

### toolmux 2003

`MCP connector {server} needs re-authorization: {err}`

**Retired:** no longer written. The ID stays reserved.

- **Level:** warning · **Channel:** operational · **Task:** Connectors · **Log:** toolmux
- **Fields:** `server`, `url`, `err`, `fix`
- **Find it:** `provider:toolmux id:2003`

**What it means.** A connector's sign-in expired and could not be refreshed, so its tools fail until it is reconnected.

**Why it happens.** The server revoked the refresh token, or it expired unused.

**What to do.** Run the command in fix (`tenant mcp connect <url>`) at the host, or use the dashboard's Remote services page.

### toolmux 2004

`peers.json unreadable; no peer is reconnected: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Peers · **Log:** toolmux
- **Fields:** `err`
- **Find it:** `provider:toolmux id:2004`

**What it means.** The paired peers could not be read at launch, so federated search runs on this machine alone.

**Why it happens.** peers.json is corrupt, or can't be read.

**What to do.** Fix or restore peers.json in the config directory (`tenant peer list` reads it), then restart.

### toolmux 2005

`Peer {peer} did not reconnect: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Peers · **Log:** toolmux
- **Fields:** `peer`, `err`
- **Find it:** `provider:toolmux id:2005`

**What it means.** A paired peer could not be reached at launch, so searches leave it out.

**Why it happens.** The peer is offline, its address changed, or it revoked this machine's token.

**What to do.** Check the peer is up (`tenant peer show <name>`); pair again if its token was revoked.

### toolmux 2006

`Tool stats not saved to {path}; retrying every flush: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Stats · **Log:** toolmux
- **Fields:** `path`, `err`
- **Find it:** `provider:toolmux id:2006`

**What it means.** The per-tool usage counts could not be written. They are kept in memory and retried, and logged again only after a success.

**Why it happens.** The data directory can't be written: permissions or a full disk.

**What to do.** Fix what the error names; nothing else is affected.

## turns

Writes the `turns` log.

| ID | Level | Task | Message |
|---|---|---|---|
| [1](#turns-1) | info | Turn | `Turn` |
| [1001](#turns-1001) | info | Routing | `route observation` |
| [1002](#turns-1002) | info | Skills | `skills retrieved` |
| [1003](#turns-1003) | info | Tools | `tool surface ranked` |
| [1004](#turns-1004) | info | Turn | `operator interjected` |
| [1005](#turns-1005) | info | Turn | `final response` |
| [1006](#turns-1006) | info | Judge | `judge checked an answer` |
| [1007](#turns-1007) | info | Prompt cache | `Step {iter}: {cached_tokens} of {prompt_tokens} prompt tokens came from the model server's cache` |
| [1101](#turns-1101) | info | Tool call | `Tool {tool} finished in {duration}` |
| [1201](#turns-1201) | info | Compaction | `working set compacted` |
| [1302](#turns-1302) | info | Session | `Session {session} reopened with {messages} messages` |
| [2001](#turns-2001) | warning | Validation | `tool call rejected {tool}` |
| [2002](#turns-2002) | warning | Retry | `tool retry {tool}` |
| [2003](#turns-2003) | warning | Turn | `loop ceiling hit — forced synthesis` |
| [2004](#turns-2004) | warning | Turn | `stuck repeating the same tool calls — forced synthesis` |
| [2005](#turns-2005) | warning | Judge | `judge could not confirm an answer` |
| [2101](#turns-2101) | warning | Run record | `Could not {op} the run record of turn {trace_id}: {err}` |
| [2102](#turns-2102) | warning | Retrieval | `Query embedding failed; the turn goes on without retrieval: {err}` |
| [2103](#turns-2103) | warning | Routing | `Routed role {role} unavailable; using the planner: {err}` |
| [2104](#turns-2104) | warning | Turn | `The model gave an empty answer after {tools_called} tool calls; forcing a synthesis` |
| [2105](#turns-2105) | warning | Turn | `The same tool calls repeated {identical_runs} times; forcing a synthesis` |
| [2106](#turns-2106) | warning | Compaction | `Working-set compaction failed at {stage}: {err}` |
| [2107](#turns-2107) | warning | Tools | `Tool {tool} hidden: the active profile has no capability entry for gate {gate}` |
| [2108](#turns-2108) | warning | Retry | `Planner stream dropped; retrying on a fresh connection (attempt {attempt}): {err}` |
| [2109](#turns-2109) | warning | Memory | `The turn's {record} was not saved: {err}` |
| [2110](#turns-2110) | warning | Images | `An image from {tool} was not attached: {err}` |
| [2111](#turns-2111) | warning | Judge | `judge unavailable; answers go out unchecked` |
| [2112](#turns-2112) | warning | Tool call | `One reply asked for {calls} tool calls; {repeats} repeats and {over} past the ceiling of {limit} were answered without running` |
| [2113](#turns-2113) | warning | Tool call | `A tool_script runner stopped on its {reason} after {duration}` |
| [2114](#turns-2114) | warning | Turn | `The final-answer request gave no answer; asking once more without the tool list: {err}` |
| [2201](#turns-2201) | warning | Turn gate | `Turn from {source} refused: {err}` |
| [2302](#turns-2302) | warning | Session | `Session {session} could not be reopened: {err}` |
| [3001](#turns-3001) | error | Turn | `turn error` |
| [3101](#turns-3101) | error | Tool call | `Tool {tool} failed after {duration}` |
| [3102](#turns-3102) | error | Routing | `Route {hook} panicked; {fallback}` |
| [3103](#turns-3103) | critical | Tool call | `Tool {tool} panicked: {panic}` |
| [9001](#turns-9001) | info | Tool call | `tool call {tool}` |
| [9002](#turns-9002) | info | Tool call | `tool result {tool}` |
| [9003](#turns-9003) | error | Tool call | `tool result {tool} failed` |

### turns 1

`Turn`

- **Level:** info · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `text`, `duration`, `think`, `tools`, `error` (sensitive, masked: `text`)
- **Find it:** `provider:turns id:1`

**What it means.** A turn started (text is the message), or ended: a stop or a fail, with its duration and how much of it went to model calls (think) and tool calls (tools). A sub-agent's turn names the turn that spawned it as related.

**Why it happens.** A message reached the agent: typed in the TUI or the dashboard, relayed from a channel, or sent by a job or a peer. A turn fails when its model can't be reached, its context can't be assembled, or its tool calls keep failing validation.

**What to do.** None when it stops. When it fails, read its error, then the turn's other events (filter trace:<id>).

### turns 1001

`route observation`

- **Level:** info · **Channel:** operational · **Task:** Routing · **Log:** turns
- **Fields:** `text`
- **Find it:** `provider:turns id:1001`

**What it means.** The route classifier's view of the turn's message: the role it would pick, and whether it applied.

**Why it happens.** Routing is configured (route in config.json); every turn is observed, in shadow or active mode.

**What to do.** None. The route log has the decision's detail.

### turns 1002

`skills retrieved`

- **Level:** info · **Channel:** operational · **Task:** Skills · **Log:** turns
- **Fields:** `text`
- **Find it:** `provider:turns id:1002`

**What it means.** Saved skills matched the message and were added to the turn's prompt (text names them).

**Why it happens.** The skill library holds recipes close to what was asked.

**What to do.** None. A skill that keeps matching the wrong requests can be edited or deleted with /skills.

### turns 1003

`tool surface ranked`

- **Level:** info · **Channel:** operational · **Task:** Tools · **Log:** turns
- **Fields:** `text`
- **Find it:** `provider:turns id:1003`

**What it means.** Which tools the turn offers the model: all of them, or the top ranked by the message, or a tool hidden by its capability gate.

**Why it happens.** The tool catalog is large enough for ranking, or a profile gate dropped a tool.

**What to do.** None. If a tool the task needs is missing, check /tools and the profile's capabilities.

### turns 1004

`operator interjected`

- **Level:** info · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `iter`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:turns id:1004`

**What it means.** The operator sent a message while the turn was running; the agent folded it in.

**Why it happens.** A message typed mid-turn in the TUI or the dashboard.

**What to do.** None.

### turns 1005

`final response`

- **Level:** info · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `iter`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:turns id:1005`

**What it means.** The turn's answer is ready.

**Why it happens.** The model answered without calling another tool.

**What to do.** None.

### turns 1006

`judge checked an answer`

- **Level:** info · **Channel:** operational · **Task:** Judge · **Log:** turns
- **Fields:** `agent`, `iter`, `text`
- **Find it:** `provider:turns id:1006`

**What it means.** The judge in the loop checked a task's answer (TEN-510): done, or sent back to the planner with a nudge (text: the verdict and the failing checks' scores).

**Why it happens.** The judge loop is on and triage called the prompt a task.

**What to do.** None. A turn sent back repeatedly for the same check suggests the planner can't do that part; read the turn's tool events.

### turns 1007

`Step {iter}: {cached_tokens} of {prompt_tokens} prompt tokens came from the model server's cache`

- **Level:** info · **Channel:** operational · **Task:** Prompt cache · **Log:** turns
- **Fields:** `agent`, `iter`, `prompt_tokens`, `cached_tokens`
- **Find it:** `provider:turns id:1007`

**What it means.** One model call of a turn: how much of its prompt the model server took from its cache instead of reading again (TEN-731). The first step of a turn usually reuses the least. Each later step should reuse nearly the whole prompt of the step before it; one that reuses far less lost the cache, and the server read the prompt again. The claudecode backend is different: each step is a new run of the claude CLI, which is sent the whole conversation again, and the figures can add up several model calls of that run. A low number there is not by itself a sign of a lost cache.

**Why it happens.** The model's backend reported cached tokens for the call: a vLLM server started with --enable-prompt-tokens-details, another server or provider that sends usage.prompt_tokens_details.cached_tokens, or the claudecode backend. A server that has never reported a count writes no such line. Once a server has reported a count, a reply without one is shown as 0.

**What to do.** None while later steps reuse most of the prompt. When one does not, text near the start of the prompt changed during the turn, or the server dropped its cache: a compaction, the oldest messages leaving the context budget, an old image replaced by a note, another client of the same server, or a server restart.

### turns 1101

`Tool {tool} finished in {duration}`

- **Level:** info · **Channel:** operational · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `duration`, `host`, `via`
- **Find it:** `provider:turns id:1101`

**What it means.** A tool call returned. Its arguments and result are in the diagnostic channel (turns 9001 and 9002). host names the fleet machine a fleet_* call worked on; via is script for a call a tool_script script made (TEN-689, TEN-715).

**Why it happens.** The model called a tool, or a tool_script script did.

**What to do.** None. A tool that is often slow shows here first.

### turns 1201

`working set compacted`

- **Level:** info · **Channel:** operational · **Task:** Compaction · **Log:** turns
- **Fields:** `text`
- **Find it:** `provider:turns id:1201`

**What it means.** The conversation's working set was shortened (text: messages before and after): old tool results elided and older turns summarized.

**Why it happens.** The working set passed its budget's high-water mark, the context overflowed mid-turn, or the operator ran /compress.

**What to do.** None. Compaction that repeats every turn means the context budget is small for the conversation.

### turns 1302

`Session {session} reopened with {messages} messages`

- **Level:** info · **Channel:** operational · **Task:** Session · **Log:** turns
- **Fields:** `agent`, `session`, `was`, `messages`, `tokens`, `skipped`, `repaired`, `dropped`, `clipped`, `compacted`
- **Find it:** `provider:turns id:1302`

**What it means.** A past session was read back from the archive into the agent, and the next message continues it. was is the session the agent left. tokens is a rough size (4 bytes per token). skipped counts archive lines that could not be read, repaired counts tool calls that had no result and were given an interrupted one, dropped counts tool results whose call was missing, clipped counts the oldest messages left out by the size cap, and compacted says the session was summarized as it opened.

**Why it happens.** The operator reopened the session in the dashboard's Chat.

**What to do.** None. Approvals given for the rest of a session were dropped, so those actions ask again.

### turns 2001

`tool call rejected {tool}`

- **Level:** warning · **Channel:** operational · **Task:** Validation · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `text`
- **Find it:** `provider:turns id:2001`

**What it means.** A tool call failed validation before it ran: an unknown tool, arguments that aren't JSON, or a missing or mistyped argument (text). The model gets the error and may retry.

**Why it happens.** The model called the tool wrongly: common with small local models, or after a tool's schema changed.

**What to do.** None when it recovers. If the turn stops with too many validation failures, try a stronger model for the planner role.

### turns 2002

`tool retry {tool}`

- **Level:** warning · **Channel:** operational · **Task:** Retry · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `text`
- **Find it:** `provider:turns id:2002`

**What it means.** A tool call failed with a transient error and was retried (text: the attempt and the error).

**Why it happens.** The tool's service was briefly unreachable, timed out, or rate-limited the request.

**What to do.** None when a retry succeeds. Frequent retries point at the tool's service or the network.

### turns 2003

`loop ceiling hit — forced synthesis`

- **Level:** warning · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:turns id:2003`

**What it means.** The turn used all its planner iterations, so the agent wrote an answer from what it had gathered (text).

**Why it happens.** The task needed more steps than plan_loop_ceiling allows.

**What to do.** Raise the ceiling with /ceiling <n> (saved to plan_loop_ceiling in config.json) for long tasks, or use /goal.

### turns 2004

`stuck repeating the same tool calls — forced synthesis`

- **Level:** warning · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `text` (sensitive, masked: `text`)
- **Find it:** `provider:turns id:2004`

**What it means.** The model kept making the same tool calls and getting the same results back, so the agent stopped looping and wrote an answer from what it had gathered (text). This is the repeat guard, not the loop ceiling.

**Why it happens.** The model was stuck on one call, or it polled something whose output did not change for repeat_guard rounds in a row.

**What to do.** Raising plan_loop_ceiling does not help here. For deliberate wait loops raise the guard with /ceiling repeat <n> (saved to repeat_guard in config.json), or turn it off with /ceiling repeat off.

### turns 2005

`judge could not confirm an answer`

- **Level:** warning · **Channel:** operational · **Task:** Judge · **Log:** turns
- **Fields:** `agent`, `iter`, `text`
- **Find it:** `provider:turns id:2005`

**What it means.** The answer went out with a 'judge: not confirmed' note (TEN-510); text says why: the rounds were used up, an action was blocked (so it wasn't sent back to ask again), or the loop forced the answer.

**Why it happens.** The planner couldn't finish part of the ask, the operator or a safety setting refused an action, or the judge misread a finished answer.

**What to do.** Read the answer and its tool events. If the judge is wrong for a kind of prompt, say so in the prompt, or turn the loop off with /judge off.

### turns 2101

`Could not {op} the run record of turn {trace_id}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Run record · **Log:** turns
- **Fields:** `op`, `trace_id`, `err`
- **Find it:** `provider:turns id:2101`

**What it means.** The turn ran, but its record in runs.db was not written, so /runs and the dashboard won't show it (or show it unfinished).

**Why it happens.** runs.db could not be written: the disk is full, the file is locked or damaged.

**What to do.** Check free space and the data directory's permissions; tenant doctor checks runs.db.

### turns 2102

`Query embedding failed; the turn goes on without retrieval: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Retrieval · **Log:** turns
- **Fields:** `agent`, `err`
- **Find it:** `provider:turns id:2102`

**What it means.** The message could not be embedded, so the turn runs without recalled memories, episodes or skills.

**Why it happens.** The embedder role's model (often Ollama) is down, unreachable or not loaded.

**What to do.** Check the embedder's backend (tenant doctor, the model log).

### turns 2103

`Routed role {role} unavailable; using the planner: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Routing · **Log:** turns
- **Fields:** `agent`, `role`, `err`
- **Find it:** `provider:turns id:2103`

**What it means.** Active routing picked a role for the turn, but that role's model could not be resolved in time, so the turn runs on the planner.

**Why it happens.** The role's backend is down or slow, or the route timeout (route.timeout_ms) is shorter than its warm-up.

**What to do.** Check the role's backend in the model log, or raise route.timeout_ms.

### turns 2104

`The model gave an empty answer after {tools_called} tool calls; forcing a synthesis`

- **Level:** warning · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `iter`, `tools_called`
- **Find it:** `provider:turns id:2104`

**What it means.** The model stopped calling tools but wrote nothing, so the agent asked it again, with tools off, to answer from what it gathered.

**Why it happens.** A thinking model's whole reply was a reasoning block, or the model gave up.

**What to do.** None when the synthesis answers. If it happens often, try another planner model.

### turns 2105

`The same tool calls repeated {identical_runs} times; forcing a synthesis`

- **Level:** warning · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `iter`, `identical_runs`
- **Find it:** `provider:turns id:2105`

**What it means.** The model kept making the same tool calls, so the turn stopped looping and answered from what it had.

**Why it happens.** A model locked onto one call that keeps returning the same result. A call whose result (or error text) changes each time counts as progress and runs to plan_loop_ceiling instead.

**What to do.** Look at the repeated call's result in the turn's tool events. For a deliberate wait loop raise /ceiling repeat <n>; otherwise a stronger planner usually avoids it.

### turns 2106

`Working-set compaction failed at {stage}: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Compaction · **Log:** turns
- **Fields:** `agent`, `stage`, `err`
- **Find it:** `provider:turns id:2106`

**What it means.** The working set could not be compacted, so the conversation stays long and the next turns may overflow the context.

**Why it happens.** The compressor's model failed or timed out (stage summary), or eliding old tool results failed (stage microcompaction).

**What to do.** Check the compressor's backend in the model log; /clear starts a fresh working set.

### turns 2107

`Tool {tool} hidden: the active profile has no capability entry for gate {gate}`

- **Level:** warning · **Channel:** operational · **Task:** Tools · **Log:** turns
- **Fields:** `tool`, `gate`, `profile`
- **Find it:** `provider:turns id:2107`

**What it means.** A tool was not offered to the model because its capability gate is unknown to the active profile. Written once per gate.

**Why it happens.** The profile has no capabilities entry for the gate, and no built-in rule covers it.

**What to do.** Add the gate to the profile's capabilities (allow or deny) so the choice is deliberate.

### turns 2108

`Planner stream dropped; retrying on a fresh connection (attempt {attempt}): {err}`

- **Level:** warning · **Channel:** operational · **Task:** Retry · **Log:** turns
- **Fields:** `agent`, `iter`, `attempt`, `err`
- **Find it:** `provider:turns id:2108`

**What it means.** The planner's streamed reply broke off mid-way, so the call was sent again on a new connection.

**Why it happens.** The backend recycled the connection (a GOAWAY or a reset), restarted, or the network dropped.

**What to do.** None when the retry succeeds. Repeated drops point at the backend or a proxy in front of it.

### turns 2109

`The turn's {record} was not saved: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Memory · **Log:** turns
- **Fields:** `agent`, `record`, `episode`, `err`
- **Find it:** `provider:turns id:2109`

**What it means.** Part of the turn's memory was not written: an archive event (the transcript), its episode, or the episode's route tags.

**Why it happens.** The memory store's database could not be written: the disk is full, or the file is locked or damaged.

**What to do.** Check free space and the data directory; tenant doctor checks the stores.

### turns 2110

`An image from {tool} was not attached: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Images · **Log:** turns
- **Fields:** `agent`, `tool`, `err`
- **Find it:** `provider:turns id:2110`

**What it means.** A tool handed the model an image, but it couldn't be saved, so the model got the tool's text result without it (TEN-493).

**Why it happens.** The image was too large, not a supported format (HEIC off macOS), or the data directory couldn't be written.

**What to do.** None for a one-off. If it repeats, check free space and permissions on the data directory's attachments folder.

### turns 2111

`judge unavailable; answers go out unchecked`

- **Level:** warning · **Channel:** operational · **Task:** Judge · **Log:** turns
- **Fields:** `agent`, `text`
- **Find it:** `provider:turns id:2111`

**What it means.** A judge call failed, so the turn's answer went out without a check (TEN-510); judging pauses for a minute. Logged once per outage, not every turn.

**Why it happens.** The judge server is down, unreachable, erroring, or answered in a shape it shouldn't.

**What to do.** Check the judge server (/judge shows it). Answers keep flowing unchecked until it is back.

### turns 2112

`One reply asked for {calls} tool calls; {repeats} repeats and {over} past the ceiling of {limit} were answered without running`

- **Level:** warning · **Channel:** operational · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `calls`, `repeats`, `over`, `limit`
- **Find it:** `provider:turns id:2112`

**What it means.** A single model reply held calls identical to an earlier one in that reply (same tool, same arguments), or more calls than the ceiling (32, or max_parallel_tools if higher). Each repeat ran once; every call not run got a one-line note as its result (TEN-695).

**Why it happens.** The model looped inside one reply, emitting the same call over and over, or fanned out far wider than a task needs.

**What to do.** None when the turn goes on. If it repeats, look at the reply in the turn's tool events; a stronger planner usually avoids it.

### turns 2113

`A tool_script runner stopped on its {reason} after {duration}`

- **Level:** warning · **Channel:** operational · **Task:** Tool call · **Log:** turns
- **Fields:** `reason`, `duration`, `error`
- **Find it:** `provider:turns id:2113`

**What it means.** The child process that runs one tool_script script ended before the script finished (TEN-715): reason is the time limit (2 minutes of the script's own running time, not counting approvals or tool calls), the memory limit (1 GB allocated in total; the runner frees nothing while a script runs, so a script that builds many large values reaches it even if it keeps little), the step limit (500 million Starlark steps, as in a loop that never ends), an oversized line (a line over 4 MiB from the runner) or a crash; error holds what the runner wrote to its error stream. The model got an error as the tool's result.

**Why it happens.** The script ran a loop that never ends (the step limit, usually within seconds), did slow work or waited on a slow tool past the time limit, allocated more than 1 GB in total (one large value, or many in a loop), or the runner crashed (a recursion too deep for its stack, or a bug).

**What to do.** None when it is rare: the model sees the error and can try a smaller script. A crash that repeats is a bug; the error field says where.

### turns 2114

`The final-answer request gave no answer; asking once more without the tool list: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `err`
- **Find it:** `provider:turns id:2114`

**What it means.** A turn was made to answer from what it had, with its tool list kept and tool choice none so the server's prompt cache still applies. The server refused that request, or its reply made a tool call (alone or after a sentence) or was empty, so it was sent once more without the tools (TEN-710). A server that is down, rate limited or out of balance is not asked again.

**Why it happens.** The server refuses or ignores tool choice none, or the prompt was too long.

**What to do.** None when the turn answers. If every forced answer does this, the server does not take tool choice none, and each one costs one more request.

### turns 2201

`Turn from {source} refused: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Turn gate · **Log:** turns
- **Fields:** `source`, `err`
- **Find it:** `provider:turns id:2201`

**What it means.** A message was not run because the shared agent's turn queue had no room for it.

**Why it happens.** The queue is full, or this surface has used its share of it: turns are arriving faster than the agent finishes them.

**What to do.** Wait for the running turns to finish. A queue that stays full means a stuck turn (see the dashboard's status) or too many jobs at once.

### turns 2302

`Session {session} could not be reopened: {err}`

- **Level:** warning · **Channel:** operational · **Task:** Session · **Log:** turns
- **Fields:** `agent`, `session`, `err`
- **Find it:** `provider:turns id:2302`

**What it means.** A past session could not be read back from the archive. The agent kept the conversation it had.

**Why it happens.** The session's archive file could not be read, or it holds a line longer than 4 MiB.

**What to do.** Check the file under archive/<month>/ in the data directory and the directory's permissions.

### turns 3001

`turn error`

- **Level:** error · **Channel:** operational · **Task:** Turn · **Log:** turns
- **Fields:** `agent`, `iter`, `text`
- **Find it:** `provider:turns id:3001`

**What it means.** The turn hit an error (text): a planner call failed, the context overflowed, or its forced synthesis failed. Some are recovered from: an overflow is compacted and retried.

**Why it happens.** The model's backend failed or refused the request, or the conversation outgrew the model's context.

**What to do.** Read the error; the model log usually has the backend's side. A turn that ends on it also has a turn fail (turns 1).

### turns 3101

`Tool {tool} failed after {duration}`

- **Level:** error · **Channel:** operational · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `duration`, `error`, `host`, `via`
- **Find it:** `provider:turns id:3101`

**What it means.** A tool call returned an error, or was stopped before it ran (the data-flow check blocked it, for example), and then its duration is 0. The model gets the error and usually tries something else; the result is in the diagnostic channel (turns 9003), and error holds a failure outside the tool itself. host names the fleet machine a fleet_* call worked on; via is script for a call a tool_script script made (TEN-689, TEN-715).

**Why it happens.** The tool refused its arguments, its service failed, or the tool is broken.

**What to do.** None when the turn recovers. A tool that fails every time needs its configuration or its service checked.

### turns 3102

`Route {hook} panicked; {fallback}`

- **Level:** error · **Channel:** operational · **Task:** Routing · **Log:** turns
- **Fields:** `agent`, `hook`, `fallback`, `panic`, `stack`
- **Find it:** `provider:turns id:3102`

**What it means.** The route classifier's code panicked. The turn went on without it.

**Why it happens.** A bug in the route classifier or its policy.

**What to do.** Report it with the stack; turn routing off (route in config.json) until it is fixed.

### turns 3103

`Tool {tool} panicked: {panic}`

- **Level:** critical · **Channel:** operational · **Task:** Tool call · **Log:** turns
- **Fields:** `tool`, `panic`, `stack`
- **Find it:** `provider:turns id:3103`

**What it means.** A tool's code panicked. Only that call failed: the model got an error result and the turn went on.

**Why it happens.** A bug in the tool or its plugin.

**What to do.** Report it with the stack, and disable the tool (/disable) if it keeps happening.

### turns 9001

`tool call {tool}`

- **Level:** info · **Channel:** diagnostic · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `args` (sensitive, masked: `args`)
- **Find it:** `provider:turns id:9001`

**What it means.** A tool call about to run, with its arguments.

**Why it happens.** The model called a tool.

**What to do.** None.

### turns 9002

`tool result {tool}`

- **Level:** info · **Channel:** diagnostic · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `duration`, `result` (sensitive, masked: `result`)
- **Find it:** `provider:turns id:9002`

**What it means.** A tool call's result, as the model got it (before the result cap).

**Why it happens.** A tool call returned.

**What to do.** None.

### turns 9003

`tool result {tool} failed`

- **Level:** error · **Channel:** diagnostic · **Task:** Tool call · **Log:** turns
- **Fields:** `agent`, `iter`, `tool`, `duration`, `result` (sensitive, masked: `result`)
- **Find it:** `provider:turns id:9003`

**What it means.** A failed tool call's result: the error the model got.

**Why it happens.** A tool call returned an error.

**What to do.** See turns 3101.
