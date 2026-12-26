package catalog

import (
	"context"

	"tenant/internal/logs/event"
)

var ConfigChanged = Security.Event(4501, event.Info, "Configuration", "{file} changed: {changes} settings", "file", "changes", "diff").
	Keywords("audit.success", "config").
	Doc("A configuration file was saved with changes. diff lists each setting that changed, old → new, with every secret value replaced by its name.",
		"The operator changed a setting (the TUI, the dashboard, a tenant command), the agent changed one through a tool, or Tenant saved one it manages.",
		"None when expected. Otherwise read diff, and the process that wrote it, to see what changed and who ran it.")

var SecretStored = Security.Event(4601, event.Info, "Secret", "Secret {secret} stored from {surface}", "secret", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A secret (an API key, a token, a password) was stored under an ID that had none. The record names the ID, never the value.",
		"The operator entered a key: the dashboard's Keys page, /configure, /model add-cloud, a skill's configure, or tenant setup.",
		"None when expected. Otherwise rotate the secret at its service and remove it (the Keys page, or /skill clear).")

var SecretChanged = Security.Event(4602, event.Info, "Secret", "Secret {secret} changed from {surface}", "secret", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A stored secret was replaced with a new value. The record names the ID, never the value.",
		"The operator re-entered a key, or a skill's configure or probe stored a fresh token.",
		"None when expected. Otherwise rotate the secret at its service.")

var SecretDeleted = Security.Event(4603, event.Info, "Secret", "Secret {secret} deleted from {surface}", "secret", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A stored secret was removed. The record names the ID, never the value.",
		"The operator removed a key or a model, cleared a skill field, or forgot a connected service (tenant privacy forget --connector).",
		"None when expected. The integration that used it stops working until a new one is stored.")

var ScheduledJobAdded = Security.Event(4701, event.Info, "Scheduled job", "Scheduled job {job} added by the {actor} from {surface}", "job", "id", "spec", "kind", "exec", "fleet", "machine", "owner", "permissions", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A cron job was created. A job runs unattended: a prompt job as a turn of the agent, a shell job as a command. exec is true for a job that runs a command (kind shell, always) and for a prompt job that may make changes. fleet lists the ids of the fleet machines it may reach, when it has any. permissions lists the job's own allow or deny for each kind of action (destructive=allow), when it has any; the other kinds follow the defaults. A job with a machine runs its command on that fleet machine, as the account in owner, by that machine's clock.",
		"The operator added it (/cron add, the dashboard), or the agent did with cron_add: the scheduled-job permissions allowed it unasked (the approval it names has via cron_preset), or the operator approved it. The record names that approval.",
		"None when expected. Otherwise remove it (/cron remove, the dashboard), and read the turn that added it (its trace).")

var ScheduledJobChanged = Security.Event(4702, event.Info, "Scheduled job", "Scheduled job {job} {state} by the {actor} from {surface}", "job", "id", "state", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A cron job was enabled or disabled, edited, or one of its own settings changed: execute, the fleet machines it may reach, allow or deny for one kind of action, whether it starts inside or outside the sandbox, or all of them back to the defaults.",
		"The operator changed it (/cron, /cron job, the dashboard), or the agent did with cron_set_enabled or cron_edit.",
		"None when expected.")

var ScheduledJobRemoved = Security.Event(4703, event.Info, "Scheduled job", "Scheduled job {id} removed by the {actor} from {surface}", "id", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A cron job was deleted. The cron log's job events name it.",
		"The operator removed it (/cron remove, the dashboard), or the agent did with cron_remove; or Tenant did, because the fleet machine the job ran on left the fleet (actor tenant, surface fleet).",
		"None when expected.")

var CronExecSwitched = Security.Event(4704, event.Info, "Scheduled job", "cron-exec turned {state} from {surface}", "state", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("The global cron-exec switch changed. While it is on, shell jobs and exec prompt jobs run commands unattended.",
		"The operator flipped it: /cron exec, or the dashboard.",
		"None when expected. Turn it off if nobody meant to.")

var ScheduledJobTriggered = Security.Event(4705, event.Info, "Scheduled job", "Scheduled job {job} queued by a webhook from {remote}", "job", "id", "bytes", "remote").
	Keywords("audit.success").
	Doc("A webhook queued a run of a scheduled job: POST /api/cron/{id}/run with the dashboard's key (TEN-593). bytes is the size of the payload it sent with the run, 0 for none; the payload goes to that run as data, never to a job that runs commands, and the run keeps nothing for later.",
		"A program holding the dashboard's key called the job's webhook.",
		"None when expected. If nothing should be calling it, the dashboard's key is known outside: replace it (dashboard-auth-token in the config folder, or dashboard.auth in config.json).")

var ScheduledJobDefaultChanged = Security.Event(4706, event.Info, "Scheduled job", "Scheduled job default {setting} set to {value} from {surface}", "setting", "value", "was", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A default that scheduled jobs follow changed: execute, the fleet machines and groups a job may reach, allow or deny for one kind of action, or what the agent may schedule (agent.host, agent.host_exec, agent.fleet, agent.fleet_exec). Every job with no value of its own for that setting follows the new one from its next run; was is the value before.",
		"The operator changed it: /cron defaults, or the dashboard's Scheduled jobs page.",
		"None when expected. Otherwise set it back (/cron defaults) and check who can reach the terminal app and the dashboard.")

var DataDeleted = Security.Event(4801, event.Info, "Data lifecycle", "Privacy deletion ({reason}) by the {actor}: {removed}", "reason", "removed", "actor", "surface", "err").
	Keywords("audit.success").
	Doc("Personal data was deleted for good. removed counts what went, kind by kind; err is set when the deletion stopped part way, after what removed lists.",
		"The operator ran tenant privacy forget or prune, or the daily retention sweep aged a class out (actor tenant).",
		"None when expected. Deleted data can only come back from a backup made before it.")

var DataExported = Security.Event(4802, event.Info, "Data lifecycle", "Personal data exported to {dir}: {files} files", "dir", "files", "bytes", "actor", "surface").
	Keywords("audit.success").
	Doc("Everything Tenant remembers was written out, in plaintext, to a directory.",
		"The operator ran tenant privacy export.",
		"None when expected. The export is plaintext: keep it private, and delete it when done.")

var BackupWritten = Security.Event(4803, event.Info, "Data lifecycle", "Backup written to {path}", "path", "bytes", "encrypted", "actor", "surface").
	Keywords("audit.success").
	Doc("A backup of the configuration and data directories was written. An unencrypted one leaves the credentials out.",
		"The operator ran tenant backup create.",
		"None when expected. Keep the file private: it holds everything Tenant remembers.")

var SoftwareUpdated = Security.Event(4511, event.Info, "Configuration", "Tenant is being updated from {from} to {to}", "from", "to", "verified", "actor", "surface").
	Keywords("audit.success").
	Doc("The operator started an update of this computer's own Tenant: the binary that runs is about to be replaced. verified says how the release was checked. How it went is in the system log (system/1503 or 3501).",
		"tenant update at a terminal, or Update on the dashboard's Update page (surface says which).",
		"None when expected. An update nobody asked for: check who can reach the dashboard and this computer.")

var BackupRestored = Security.Event(4804, event.Info, "Data lifecycle", "Backup {path} restored over this install", "path", "created", "actor", "surface").
	Keywords("audit.success").
	Doc("The configuration and data directories were replaced by a backup's. The previous ones are kept beside them.",
		"The operator ran tenant backup restore.",
		"None when expected. The Security log's re-anchor record, next to this one, says which head the restore replaced.")

var LogCleared = Security.Event(4901, event.Info, "Log book", "Log {log} cleared: {details}", "log", "details", "actor", "surface").
	Keywords("audit.success").
	Doc("Every event of a log was deleted.",
		"The operator cleared it: tenant logs clear, or the Logs page.",
		"None when expected. The events can only come back from a backup.")

var LogReconfigured = Security.Event(4902, event.Info, "Log book", "Log {log} reconfigured: {details}", "log", "details", "actor", "surface").
	Keywords("audit.success", "config").
	Doc("A log's retention, size limit, level or debug switch changed.",
		"The operator changed it: tenant logs config, or the log's Properties.",
		"None when expected.")

var LogExported = Security.Event(4903, event.Info, "Log book", "Log {log} exported: {details}", "log", "details", "actor", "surface").
	Keywords("audit.success").
	Doc("Events were exported from the log book.",
		"The operator exported them: tenant logs export, or the Logs page.",
		"None when expected. An export holds whatever the events held: keep it private.")

var FieldRevealed = Security.Event(4904, event.Info, "Log book", "Sensitive field revealed in {log}: {details}", "log", "details", "actor", "surface").
	Keywords("audit.success").
	Doc("A viewer showed the value of a field the log book masks as sensitive.",
		"The operator chose to reveal it on the Logs page.",
		"None when expected.")

var LogVerified = Security.Event(4905, event.Info, "Log book", "Log {log} verified: {details}", "log", "details", "actor", "surface").
	Keywords("audit.success").
	Doc("An integrity check of the log passed.",
		"The operator ran tenant logs verify, or the log book checked itself.",
		"None.")

var LogVerifyFailed = Security.Event(4906, event.Error, "Log book", "Log {log} failed verification: {details}", "log", "details", "actor", "surface").
	Keywords("audit.failure").
	Doc("An integrity check of the log failed: a record was changed, removed or forged, or the log was cut short.",
		"Something edited logbook.db or its archives, or restored an older copy outside tenant backup restore; or the disk corrupted it.",
		"Keep the database and its archives as they are, and read details: it names the first bad record.")

var LogReindexed = Security.Event(4907, event.Info, "Log book", "Log book search index repair: {details}", "log", "details", "actor", "surface").
	Doc("The log book's search index was emptied and filled again from the events, after a copy of logbook.db was set aside. No event was changed. When details says the rebuild stopped, the index is not whole yet.",
		"The operator ran tenant doctor --fix on a log book whose integrity check named only the search index.",
		"When details says the rebuild stopped, run tenant doctor --fix again. Otherwise none when expected. The copy (logbook.db.corrupt-<time>-index in the logs folder) holds every event the log book held, the Security log included: delete it once it is no longer needed.")

func AuditLogAdmin(ctx context.Context, d *event.Def, log, details, actor, surface string) error {
	return d.Audit(ctx, "log", log, "details", details, "actor", actor, "surface", surface)
}
