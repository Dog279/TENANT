package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"tenant/internal/approval"
	croneng "tenant/internal/cron"
	cronp "tenant/internal/plugins/cron"
	"tenant/internal/plugins/osys"
	"tenant/internal/runtrace"
)

type cronAgentPreset struct {
	Host, HostExec, Fleet, FleetExec permMode
	Exec                             bool
	RunCommands                      bool
	Reaches                          func(entry string) bool
	Named                            func(command string) error
}

func (m *cronManager) agentPreset() cronAgentPreset {
	d := m.engine.Defaults()
	ids, _ := cronReach(d.Fleet)
	return cronAgentPreset{
		Host: m.AgentMay(false, false), HostExec: m.AgentMay(false, true),
		Fleet: m.AgentMay(true, false), FleetExec: m.AgentMay(true, true),
		Exec: d.Exec, RunCommands: d.Modes[catExec] == croneng.ModeAllow,
		Reaches: func(entry string) bool { return slices.Contains(d.Fleet, entry) || slices.Contains(ids, entry) },
		Named:   m.named,
	}
}

func cronSecretNames(c *commonFlags, pf *pluginFlags) func(command string) error {
	_, secret := fileToolGuards(c.cfgDir, c.dataDir, c.logsRoot(), pf, c.lc)
	return func(command string) error {
		dir, _ := cronJobDir(context.Background(), resolveExecProfile(surfaceCronShell, c.cfgDir, c.dataDir, ""), c.dataDir)
		return osys.Roots{Secret: secret}.Named(command, resolvedPath(dir), "this command names it")
	}
}

func (p cronAgentPreset) cell(fleet, exec bool) (mode permMode, name, what string) {
	switch {
	case fleet && exec:
		return p.FleetExec, "fleet-exec", "a job that runs on or reaches a fleet machine, execute on"
	case fleet:
		return p.Fleet, "fleet", "a job that runs on or reaches a fleet machine, execute off"
	case exec:
		return p.HostExec, "host-exec", "a job on this computer only, execute on"
	}
	return p.Host, "host", "a job on this computer only, execute off"
}

const (
	cronPresetVia = "cron_preset"

	cronLoopNote = "[asked because a goal loop is running, and it starts its own tasks] "

	cronTellThem     = " Tell them which setting refused it, and do not set the job up another way."
	cronOnlyOperator = ", or on the dashboard's Scheduled jobs page." + cronTellThem

	cronRefusedCell     = "refused: the scheduled-job permissions block this. What the agent may schedule, %s (%s), is set to deny. Only the operator changes it: /cron defaults agent %s ask|allow in the terminal app" + cronOnlyOperator
	cronRefusedSwitch   = "refused: the job would run commands, and the switch for that is off, so no scheduled job executes. Only the operator turns it on: /cron exec on in the terminal app" + cronOnlyOperator
	cronRefusedExec     = "refused: the job asks for execute, and the default \"execute\" for scheduled jobs is off. A job the agent makes gets no more than the defaults. Only the operator changes it: /cron defaults execute on in the terminal app" + cronOnlyOperator
	cronRefusedCommands = "refused: a shell job runs a command, and for scheduled jobs the default for the kind of action \"exec\" (run commands) is deny. Only the operator changes it: /cron defaults set exec allow in the terminal app" + cronOnlyOperator
	cronRefusedMachine  = "refused: %s is not among the fleet machines scheduled jobs may reach by default (the default \"fleet\"). A job the agent makes gets no more than the defaults. Only the operator changes it: /cron defaults fleet <every machine they may reach>... in the terminal app (it replaces the whole list)" + cronOnlyOperator
	cronRefusedOwn      = "refused: %s's own permissions block this command there: for that machine \"Run commands\" is Block, or one of its rules denies the command. " +
		"Only the operator changes a machine's permissions: /permissions fleet %s in the terminal app, or the dashboard's Fleet page." + cronTellThem
	cronRefusedDangerous = "refused: the command looks destructive (%s). A scheduled job never runs such a command unattended."
	cronRefusedAround    = "refused: the command opens %s, and a scheduled job never reaches a fleet machine that way: it goes around the machine's own permissions and audit log. " +
		"Use runs_on to run the command on the machine, or machines for a prompt job. Do not look for another way onto it."
	cronRefusedRule     = "refused: a permission rule denies %s (/permissions). Only the operator changes it."
	cronRefusedHeld     = "refused: the operator gave this job a power only they give (%s), so the agent does not change it or turn it on, and runs it only when the operator asks for that here and approves it. Only the operator changes it, on the dashboard's Scheduled jobs page. Do not set the job up another way."
	cronHeldBy          = "what only the operator gives a job"
	cronHeldNote        = "[asked because this job has what only you give a job: %s] "
	cronRefusedCategory = "refused: %q is set to Block on the Permissions page, and this change needs it. Only the operator changes it."
)

var cronOwnTools = []string{"cron_list", "cron_add", "cron_edit", "cron_set_enabled", "cron_remove", "load_tool", "tool_search"}

func turnReadOutside(ctx context.Context) (tool string, read bool) {
	span := runtrace.SpanFromContext(ctx)
	if span == nil {
		return "", true
	}
	var run runtrace.Run
	span.Apply(&run)
	for _, c := range run.ToolCalls {
		if !slices.Contains(cronOwnTools, c.Name) {
			return c.Name, true
		}
	}
	return "", false
}

func outsideNote(tool string) string {
	if tool == "" {
		return "[asked because what this task has read is not known] "
	}
	return "[asked because this task has read outside content (" + tool + ")] "
}

func fleetMachineSays(m cronp.Machine, command string) permMode {
	d := fleetDeps
	if d == nil || d.schemes == nil {
		return modeDeny
	}
	s, err := d.schemes.Scheme(m.ID)
	if err != nil {
		return modeDeny
	}
	return schemeSays(s, command)
}

func schemeSays(s approval.Scheme, command string) permMode {
	rules := approval.NewRules()
	_, _ = rules.Load(s.ToolRules)
	if rules.Denies("os_exec", command) {
		return modeDeny
	}
	if mode, _, ok := rules.LookupCommand(command); ok {
		return modeOrDeny(mode)
	}
	if mode, _, ok := rules.Lookup("os_exec"); ok {
		return modeOrDeny(mode)
	}
	return modeOrDeny(s.Permissions[catExec])
}

func modeOrDeny(word string) permMode {
	m, ok := approval.ParseMode(word)
	if !ok {
		return modeDeny
	}
	return m
}

type cronGate struct {
	host    *approvalBroker
	legacy  cronp.Gate
	confirm func(ctx context.Context, action, detail string) bool
	preset  func() cronAgentPreset
	execOn  func() bool
	says    func(m cronp.Machine, command string) permMode
	looping func() bool
}

func newCronGate(host *approvalBroker, confirm func(context.Context, string, string) bool, m *cronManager) cronp.Gate {
	g := &cronGate{host: host, legacy: cronp.Legacy(confirm), confirm: confirm, preset: m.agentPreset, execOn: m.ExecEnabled,
		says: fleetMachineSays, looping: m.looping}
	return g.decide
}

func cronHeldError(j cronp.JobView) error { return fmt.Errorf(cronRefusedHeld, j.Held) }

func (g *cronGate) decide(ctx context.Context, c cronp.Change) (bool, string) {
	cat, exec := categorize(c.Action), cronp.CommandJob(c.Job.Kind, c.Job.Exec)
	operator, held := operatorTurn(ctx), c.Job.Held != "" && !c.Lessens
	if held && (!operator || c.Action != "cron_run_now") {
		approval.Verdict(ctx, cat, c.Action, "[refused by "+cronHeldBy+"] "+c.Detail, execSurfaceFrom(ctx), cronPresetVia, false)
		return false, cronHeldError(c.Job).Error()
	}
	if !operator {
		return g.legacy(ctx, c)
	}
	mode, setting, refusal := g.rule(ctx, c)
	why := ""
	if refusal == "" {
		if mode, why, refusal = g.machine(c, mode); refusal != "" {
			setting = c.Job.Machine.Name + "'s own permissions"
		}
	}
	if refusal != "" {
		approval.Verdict(ctx, cat, c.Action, "[refused by "+setting+"] "+c.Detail, surfaceLocal, cronPresetVia, false)
		return false, refusal
	}
	if held {
		mode, why = modeAsk, fmt.Sprintf(cronHeldNote, c.Job.Held)+why
	}
	if mode == modeAllow && exec {
		if tool, read := turnReadOutside(ctx); read {
			mode, why = modeAsk, outsideNote(tool)
		} else if g.looping() {
			mode, why = modeAsk, cronLoopNote
		}
	}
	person := mode == modeAsk && !c.Lessens && (exec || held || c.Job.OnFleet())
	if mode == modeAllow || person {
		if via, by, refusal := g.guards(c); refusal != "" {
			approval.Verdict(ctx, cat, c.Action, "[refused by "+by+"] "+c.Detail, surfaceLocal, via, false)
			return false, refusal
		}
	}
	switch {
	case mode == modeAllow:
		return approval.Verdict(ctx, cat, c.Action, "[allowed by "+setting+"] "+c.Detail, surfaceLocal, cronPresetVia, true), ""
	case person:
		return g.host.Ask(ctx, cat, c.Action, why+c.Detail), ""
	}
	return g.confirm != nil && g.confirm(ctx, c.Action, why+c.Detail), ""
}

func (g *cronGate) machine(c cronp.Change, mode permMode) (permMode, string, string) {
	m := c.Job.Machine
	if c.Lessens || m.ID == "" {
		return mode, "", ""
	}
	why := ""
	if what := osys.SettingsChange(c.Job.Prompt); what != "" && mode == modeAllow {
		mode, why = modeAsk, "[asked because "+fleetSettingWhy+what+"] "
	}
	switch says := g.says(m, c.Job.Prompt); {
	case says == modeDeny:
		return mode, "", fmt.Sprintf(cronRefusedOwn, m.Name, m.Name)
	case says == modeAsk && mode == modeAllow:
		return modeAsk, "[asked because " + m.Name + "'s own permissions ask before a command runs there] ", ""
	}
	return mode, why, ""
}

func (g *cronGate) rule(ctx context.Context, c cronp.Change) (mode permMode, setting, refusal string) {
	p, j := g.preset(), c.Job
	exec := cronp.CommandJob(j.Kind, j.Exec)
	mode, cell, what := p.cell(j.OnFleet(), exec)
	setting = "agent." + strings.ReplaceAll(cell, "-", "_")
	switch {
	case c.Lessens && mode == modeDeny:
		return modeAsk, setting, ""
	case c.Lessens:
		return mode, setting, ""
	case mode == modeDeny:
		return mode, setting, fmt.Sprintf(cronRefusedCell, cell, what, cell)
	case exec && !g.execOn():
		return mode, "cron.allow_exec", cronRefusedSwitch
	case j.Kind == "shell" && j.Machine.ID == "" && defaultToolRules.Denies("os_exec", j.Prompt):
		return mode, "a tool rule", fmt.Sprintf(cronRefusedRule, "this command")
	case j.Kind == "shell" && j.Machine.ID == "" && g.host.SurfaceMode("os_exec") == modeDeny:
		title := approval.CategoryPlain[catExec].Title
		return mode, title, fmt.Sprintf(cronRefusedCategory, title)
	}
	if j.Kind == "shell" && j.Machine.ID == "" {
		if hits := fleetReachedAround(ctx, j.Prompt); len(hits) > 0 {
			return mode, "the check for a way around the fleet", fmt.Sprintf(cronRefusedAround, hits.places(false)+hits.unsure())
		}
	}
	if c.Action == "cron_add" || c.Action == "cron_edit" {
		if by, refusal := p.ceiling(j); refusal != "" {
			return mode, by, refusal
		}
	}
	return mode, setting, ""
}

func (p cronAgentPreset) ceiling(j cronp.JobView) (by, refusal string) {
	switch {
	case j.Kind != "shell" && j.Exec && !p.Exec:
		return "execute", cronRefusedExec
	case j.Kind == "shell" && !p.RunCommands:
		return "category.exec", cronRefusedCommands
	}
	for _, m := range append(slices.Clone(j.Fleet), j.Machine) {
		if m.ID != "" && (p.Reaches == nil || !p.Reaches(m.ID)) {
			return "fleet", fmt.Sprintf(cronRefusedMachine, m.Name)
		}
	}
	if j.Kind == "shell" && j.Machine.ID == "" && p.Named != nil {
		if err := p.Named(j.Prompt); err != nil {
			return "the secret-file check", err.Error()
		}
	}
	if j.Kind == "shell" {
		if dangerous, reason := osys.Classify(j.Prompt); dangerous {
			return "the destructive-command check", fmt.Sprintf(cronRefusedDangerous, reason)
		}
	}
	return "", ""
}

func (g *cronGate) guards(c cronp.Change) (via, by, refusal string) {
	switch {
	case defaultToolRules.Denies(c.Action, c.Detail):
		return "rule", "a tool rule", fmt.Sprintf(cronRefusedRule, c.Action)
	case g.host.SurfaceMode(c.Action) == modeDeny:
		title := approval.CategoryPlain[categorize(c.Action)].Title
		return "mode", title, fmt.Sprintf(cronRefusedCategory, title)
	}
	return "", "", ""
}
