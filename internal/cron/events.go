package cron

import "tenant/internal/logs/event"

var Cron = event.NewProvider("cron", "cron")

var SchedulerStarted = Cron.Event(1, event.Info, "Scheduler", "Scheduler started with {jobs} jobs, {enabled} enabled", "jobs", "enabled", "tz", "catchup").
	Doc("The cron scheduler loaded its jobs and started checking for due runs.",
		"Serve or the TUI started with cron available.",
		"None. A job that can't be scheduled is reported on its own (cron/2001).")

var JobRun = Cron.Event(1001, event.Info, "Job run", "Run of job {job}", "job", "id", "kind", "exec", "starts").
	Doc("A scheduled job ran: start, then stop with its duration, or fail with its error. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes. starts is there for such a job: inside when its commands start in the sandbox, outside when they start on the host, because the job is set to or because this computer or its exec_profiles has no sandbox for it.",
		"Its schedule came due, catch-up fired it, or someone ran it now (cron_run, /cron run, the dashboard).",
		"On a failure, read the error; for a prompt job, open its turn (the trace) to see what it did.")

var JobCatchup = Cron.Event(1002, event.Info, "Schedule", "Job {job} missed its run at {due}; it runs once now", "job", "id", "due").
	Doc("A job's run came due while Tenant was down or the job was disabled, and catch-up runs it once.",
		"cron.catchup is on, and the job is a prompt job without exec.",
		"None. Turn cron.catchup off to skip missed runs instead.")

var MachineRun = Cron.Event(1003, event.Info, "Job run", "Job {job} ran on {name} in {took}",
	"job", "id", "name", "machine", "started", "took", "exit", "run", "manual", "output").
	Sensitive("output").
	Doc("A job that lives on a fleet machine ran there and its command ended with exit code 0. The machine ran it by its own clock, with or without a link, and this Tenant recorded it when the machine next reported: started is the machine's time, and the event's own time is when the report arrived. output is the end of what the command printed, at most 2,000 bytes: that machine's words, untrusted.",
		"The job's schedule came due on the machine, or someone ran it now (manual is true).",
		"None.")

var JobOutput = Cron.Event(9001, event.Verbose, "Job run", "Job {job} printed {bytes} bytes", "job", "bytes", "output").
	Sensitive("output").Diagnostic().
	Doc("The output of a shell job's command.",
		"A shell job ran.",
		"None. The output is masked in viewers; it can hold anything the command printed.")

var JobUnschedulable = Cron.Event(2001, event.Warning, "Schedule", "Job {job} can't be scheduled and stays disabled: {err}", "job", "id", "err").
	Doc("A saved job has a schedule or timezone that no longer parses, so it is kept but never runs.",
		"config.json was edited by hand, or the timezone database changed.",
		"Fix the job's spec or tz (/cron, the dashboard), or remove it.")

var JobMissed = Cron.Event(2002, event.Warning, "Schedule", "Job {job} missed its run at {due}: {reason}", "job", "id", "due", "reason").
	Doc("A job's run came due while Tenant was down or the job was disabled, and it was skipped.",
		"Catch-up is off (it is held off while the model is degraded at start-up), or the job is a shell or exec job, which never catch up so a destructive job can't fire unexpectedly.",
		"Run it now if the missed run matters (/cron run). Turn cron.catchup on to catch up prompt jobs.")

var HistoryNotSaved = Cron.Event(2003, event.Warning, "Run history", "The run of job {job} was not saved to the run history: {err}", "job", "id", "err").
	Doc("A job ran, but its record did not reach cron-history.json.",
		"The data directory is full, unwritable or locked.",
		"Check the data directory's disk space and permissions. The run's events in this log still hold its outcome. A result from a fleet machine is not lost: the machine keeps it and is asked for it again, so this repeats until it is saved.")

var HistoryNotLoaded = Cron.Event(2004, event.Warning, "Run history", "The run history could not be read, so missed runs aren't caught up: {err}", "err").
	Doc("cron-history.json could not be read at start-up, so no job knows when it last ran.",
		"The file is unreadable or locked by another process.",
		"Check the file's permissions in the data directory; the next run writes a new record.")

var ToolsNotOffered = Cron.Event(2005, event.Warning, "Job run", "Job {job} names tools it is not offered: {tools}", "job", "id", "tools").
	Doc("A prompt job's prompt names tools that exist but that this job is not offered, so its run cannot use them. The run goes on, and the same line opens its summary in the run history.",
		"A job without exec is offered only tools that need no approval: an MCP tool needs approval unless its server marks it read-only and Tenant trusts that server's marks (--mcp-trust-annotations, or trust_annotations on a local server in mcp_servers). A held tool, cron and connector tools are never offered to a job.",
		"Give the job exec if it must use them, or trust the server's read-only marks if the tools are marked read-only (mcp/1001 says how many of a server's tools need approval). A held tool waits for the owner to confirm it.")

var FleetGroupGone = Cron.Event(2006, event.Warning, "Job run", "Job {job} may reach fleet group {groups}, which is not there", "job", "id", "groups").
	Doc("A job's fleet list, or the default it follows, names a fleet group that no longer exists, or the fleet's groups cannot be read, so this run reaches none of that group's machines.",
		"The group was deleted or renamed after the job or the default was set.",
		"Give the job or the default machines or a group that exists: /cron job <id> fleet, /cron defaults fleet, or the Scheduled jobs page.")

var MachineRunFailed = Cron.Event(2011, event.Warning, "Job run", "Job {job} failed on {name}: {err}",
	"job", "id", "name", "machine", "started", "took", "exit", "err", "run", "manual", "output").
	Sensitive("output").
	Doc("A job that lives on a fleet machine did not end well there: its command exited with another code than 0, ran past the job's time limit and was ended, was cut short when the machine's Tenant stopped or was paused, could not be started, or was refused by the machine itself (its ceiling, its tool list, its audit log or its sandbox). err says which. output is the end of what the command printed, or the machine's reason for refusing: that machine's words, untrusted.",
		"The command failed, or the machine's own limits do not let its master run it.",
		"Read err and output. A refusal is decided by the machine's own settings: tenant child status on the machine shows its ceiling. Run the job now (/cron run, the Scheduled jobs page) to try again.")

var MachineRunMissed = Cron.Event(2012, event.Warning, "Schedule", "Job {job} missed {count} run(s) on {name}, due from {first}: {reason}",
	"job", "id", "name", "machine", "count", "first", "last", "reason", "run").
	Doc("Runs of a job that lives on a fleet machine came due there and did not happen. The machine counted them and reported them when it next could. first and last are when the first and the last of them were due, by the machine's clock.",
		"The machine's Tenant was not running or the machine was asleep; the machine was paused, on itself or by its master; or the job's last run was still going. A run found due more than five minutes late is not started.",
		"Run the job now if the missed run matters (/cron run, the Scheduled jobs page). The built-in alert rule fleet-job-missed fires on this event.")

var JobAdded = Cron.Event(5001, event.Info, "Job", "Job {job} added: {spec}", "job", "id", "spec", "kind", "exec", "tz", "enabled", "machine").
	Doc("A cron job was created. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes.",
		"The agent (cron_add), /cron add or the dashboard added it, or with a machine: on that fleet machine.",
		"None.")

var JobSwitched = Cron.Event(5002, event.Info, "Job", "Job {job} {state}", "job", "id", "state").
	Doc("A cron job was enabled or disabled.",
		"The agent, /cron or the dashboard changed it.",
		"None.")

var JobRemoved = Cron.Event(5003, event.Info, "Job", "Job {job} removed", "job", "id").
	Doc("A cron job was deleted.",
		"The agent, /cron remove or the dashboard removed it.",
		"None.")

var ExecSwitched = Cron.Event(5004, event.Info, "Job", "cron-exec turned {state}", "state").
	Doc("The global cron-exec switch changed: while off, shell jobs and exec prompt jobs fail instead of running.",
		"/cron exec or the dashboard flipped it.",
		"None when intended.")

var MachineJobGone = Cron.Event(5011, event.Info, "Job", "Job {job} removed with its machine {name}",
	"job", "id", "name", "machine").
	Doc("A job that lived on a fleet machine was deleted because the machine left the fleet.",
		"The machine was removed (tenant fleet remove, /fleet remove, Remove and wipe), or its record was deleted (revoke with delete).",
		"None when intended. Add the job again for another machine if it is still needed.")
