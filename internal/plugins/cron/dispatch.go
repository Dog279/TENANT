package cron

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"tenant/internal/logs/event"
	"tenant/internal/model"
)

type Machine struct{ ID, Name string }

type JobView struct {
	ID         string
	Name       string
	Spec       string
	Prompt     string
	Enabled    bool
	Kind       string
	Exec       bool
	TZ         string
	Fleet      []Machine
	Machine    Machine
	State      string
	Note       string
	NextRun    string
	LastRun    string
	LastStatus string
	Also       string
	Held       string
}

func (j JobView) OnFleet() bool { return j.Machine.ID != "" || len(j.Fleet) > 0 }

type AddSpec struct {
	Name    string
	Spec    string
	Prompt  string
	Enabled bool
	Kind    string
	Exec    bool
	TZ      string
	Fleet   []Machine
	Machine Machine
}

type Edit struct {
	Name, Spec, Prompt, TZ *string
	Exec                   *bool
	Fleet                  *[]Machine
}

type Manager interface {
	ListJobs() []JobView
	Machines(refs []string) ([]Machine, error)
	AddJob(ctx context.Context, s AddSpec) (JobView, error)
	CheckWhen(spec, tz string) error
	EditJob(ctx context.Context, seen JobView, e Edit) (JobView, error)
	RemoveJob(ctx context.Context, id string) (removed bool, err error)
	SetJobEnabled(ctx context.Context, seen JobView, on bool) (view JobView, changed bool, err error)
	RunJobNow(ctx context.Context, seen JobView) (summary string, err error)
}

type Change struct {
	Action  string
	Detail  string
	Job     JobView
	Lessens bool
}

type Gate func(ctx context.Context, c Change) (ok bool, refusal string)

type Dispatcher struct {
	mgr  Manager
	gate Gate
}

func NewDispatcher(mgr Manager, gate Gate) *Dispatcher {
	if gate == nil {
		gate = Legacy(nil)
	}
	return &Dispatcher{mgr: mgr, gate: gate}
}

const NotFromHere = "refused: from a chat relay, a scheduled job or a script with the API key, the agent schedules, turns on or runs only a job that runs no commands, and names no fleet machine for one. " +
	"A job that runs commands (a shell job, or a prompt job with exec) or works on a fleet machine is set up by the operator: with /cron, on the dashboard's Scheduled jobs page, " +
	"or by asking in the terminal app or the signed-in dashboard chat. Do not set it up another way."

func CommandJob(kind string, exec bool) bool {
	return exec || (kind != "" && kind != "prompt")
}

func Legacy(confirm func(ctx context.Context, action, detail string) bool) Gate {
	return func(ctx context.Context, c Change) (bool, string) {
		switch {
		case c.Action == "cron_edit", c.Action == "cron_add" && c.Job.OnFleet(), !c.Lessens && CommandJob(c.Job.Kind, c.Job.Exec):
			return false, NotFromHere
		}
		return confirm != nil && confirm(ctx, c.Action, c.Detail), ""
	}
}

func (d *Dispatcher) permit(ctx context.Context, c Change) string {
	ok, refusal := d.gate(ctx, c)
	switch {
	case ok:
		return ""
	case refusal != "":
		return refusal
	}
	return notApproved
}

func (d *Dispatcher) job(id string) (JobView, bool) {
	for _, j := range d.mgr.ListJobs() {
		if j.ID == id {
			return j, true
		}
	}
	return JobView{}, false
}

func facts(j JobView) string {
	what, execute := "prompt", "off"
	if j.Kind == "shell" {
		what = "runs a command"
	}
	if CommandJob(j.Kind, j.Exec) {
		execute = "on"
	}
	held := ""
	if j.Held != "" {
		held = ", with " + j.Held
	}
	return fmt.Sprintf("schedule %q%s, %s %q, execute %s, machines %s, runs on %s%s",
		j.Spec, tzNote(j.TZ), what, j.Prompt, execute, names(j.Fleet), cmp.Or(j.Machine.Name, "this computer"), held)
}

func describe(j JobView) string {
	return fmt.Sprintf("%s, job %s (%s)", facts(j), j.ID, capName(j.Name))
}

func names(ms []Machine) string {
	if len(ms) == 0 {
		return "none"
	}
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name
	}
	return strings.Join(out, ", ")
}

func capName(name string) string {
	if r := []rune(name); len(r) > 60 {
		name = string(r[:59]) + "…"
	}
	return fmt.Sprintf("%q", cmp.Or(name, "no name"))
}

func tzNote(tz string) string {
	if tz == "" {
		return ""
	}
	return fmt.Sprintf(" (%q)", tz)
}

const notApproved = "not done: the operator did not approve it (denied, timed out, or nobody could be asked here)"

const specHelp = "Schedule: standard 5-field crontab (\"m h dom mon dow\", e.g. \"0 9 * * 1-5\" = 9am Mon-Fri), " +
	"or @every <dur> (e.g. \"@every 30m\", minimum 1m), or a macro (@hourly/@daily/@weekly/@monthly)."

const decided = " The operator's scheduled-job permissions decide: it is done unasked, asked about first, or refused with the setting named."

const (
	maxPrompt   = 8 << 10
	maxName     = 200
	maxSpec     = 200
	maxTZ       = 64
	maxMachines = 64
	maxRef      = 64
)

const (
	errMachinesPrompt = "machines is for a prompt job, which works on them with the fleet tools; a shell job runs its command where it runs (runs_on, or this computer)"
	errRunsOnShell    = "a job that runs on a fleet machine is a shell job: set kind to \"shell\" and put the command line in prompt. To have this computer's agent work on a machine on a schedule, leave runs_on out and name the machine in machines."
	errRunsOnAlone    = "a job that runs on a fleet machine reaches only that machine: leave machines out"
	errMachineJobEdit = "a job that runs on a fleet machine is not edited: remove it (cron_remove) and add it again (cron_add)"
	fleetStillChecked = " Each call it makes on a machine is still checked by that machine's own permissions; with nobody there, ask means no."
)

func (d *Dispatcher) Tools() []model.ToolSpec {
	obj := func(props string, req ...string) json.RawMessage {
		r := ""
		for i, x := range req {
			if i > 0 {
				r += ","
			}
			r += `"` + x + `"`
		}
		return json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + r + `]}`)
	}
	const more = `"exec":{"type":"boolean","description":"a prompt job that may run commands and make changes (default false)"},` +
		`"machines":{"type":"array","items":{"type":"string"},"description":"the fleet machines a prompt job may work on with the fleet tools, by name (default none)"}`
	return []model.ToolSpec{
		{Name: "cron_list",
			Description: "List the scheduled recurring jobs (id, name, schedule, what it may do and where, next run, last status). Read-only.",
			Parameters:  obj(``)},
		{Name: "cron_add",
			Description: "Schedule a new recurring job that runs UNATTENDED. With spec and prompt alone it is an agent prompt run on this computer, read/comms-safe (it cannot exec, write, send, or schedule more jobs). " +
				"exec lets a prompt job run commands and make changes; kind \"shell\" makes prompt a command line, run as it is; machines names the fleet machines a prompt job may work on; runs_on places a shell job on one fleet machine. " +
				"Ask for no more than the task needs. Use this, never a crontab, launchd, timer or Task Scheduler entry made with a command." + decided + " " + specHelp,
			Parameters: obj(`"spec":{"type":"string","description":"the schedule, e.g. \"0 9 * * 1-5\" or \"@every 30m\""},`+
				`"prompt":{"type":"string","description":"the instruction to run each time; for kind shell, the command line"},`+
				`"name":{"type":"string","description":"optional short label"},`+
				`"enabled":{"type":"boolean","description":"start enabled (default true)"},`+
				`"tz":{"type":"string","description":"optional IANA timezone, e.g. America/New_York (default: the configured time zone, else the clock of the computer the job runs on)"},`+
				`"kind":{"type":"string","enum":["prompt","shell"],"description":"default prompt"},`+more+
				`,"runs_on":{"type":"string","description":"the fleet machine a shell job runs on, by name, only when the operator names it or the command has to run there; leave out to run on this computer"}`, "spec", "prompt"),
			Gated: true},
		{Name: "cron_edit",
			Description: "Change a scheduled job that runs on this computer, by id: any of its schedule, prompt, name, timezone, exec or machines; what is left out stays as it is." + decided,
			Parameters: obj(`"id":{"type":"string","description":"the job id from cron_list"},`+
				`"spec":{"type":"string"},"prompt":{"type":"string"},"name":{"type":"string"},"tz":{"type":"string"},`+more, "id"),
			Gated: true},
		{Name: "cron_remove",
			Description: "Delete a scheduled job by id." + decided,
			Parameters:  obj(`"id":{"type":"string","description":"the job id from cron_list"}`, "id"), Gated: true},
		{Name: "cron_set_enabled",
			Description: "Enable or disable a scheduled job by id." + decided,
			Parameters: obj(`"id":{"type":"string","description":"the job id"},`+
				`"enabled":{"type":"boolean","description":"true to enable, false to disable"}`, "id", "enabled"),
			Gated: true},
		{Name: "cron_run_now",
			Description: "Run a scheduled job once right now (does not change its schedule). Returns the run summary." + decided,
			Parameters:  obj(`"id":{"type":"string","description":"the job id"}`, "id"), Gated: true},
	}
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if d.mgr == nil {
		return "cron management is not available in this session", true, nil
	}
	if call.Name != "cron_list" {
		ctx = event.WithApproval(ctx, "")
	}
	switch call.Name {
	case "cron_list":
		return d.list()
	case "cron_add":
		return d.add(ctx, call.Arguments)
	case "cron_edit":
		return d.edit(ctx, call.Arguments)
	case "cron_remove":
		return d.remove(ctx, call.Arguments)
	case "cron_set_enabled":
		return d.setEnabled(ctx, call.Arguments)
	case "cron_run_now":
		return d.runNow(ctx, call.Arguments)
	default:
		return "unknown cron tool: " + call.Name, true, nil
	}
}

func mode(j JobView) string {
	m := cmp.Or(j.Kind, "prompt")
	if j.Exec {
		m += "+exec"
	}
	if j.TZ != "" {
		m += " " + j.TZ
	}
	if len(j.Fleet) > 0 {
		m += " fleet:" + strings.ReplaceAll(names(j.Fleet), ", ", ",")
	}
	if j.Machine.ID != "" {
		m += " on:" + j.Machine.Name
	}
	return m
}

func (d *Dispatcher) list() (string, bool, error) {
	jobs := d.mgr.ListJobs()
	if len(jobs) == 0 {
		return "(no scheduled jobs)", false, nil
	}
	var b strings.Builder
	for _, j := range jobs {
		state := "enabled"
		if !j.Enabled {
			state = "disabled"
		}
		fmt.Fprintf(&b, "%s  %s  [%s %s]  spec=%q  next=%s", j.ID, cmp.Or(j.Name, "(unnamed)"), state, mode(j), j.Spec, orDash(j.NextRun))
		if j.LastStatus != "" {
			fmt.Fprintf(&b, "  last=%s@%s", j.LastStatus, orDash(j.LastRun))
		}
		if j.Held != "" {
			fmt.Fprintf(&b, "  with=%q (only the operator changes this job)", j.Held)
		}
		if j.State != "" {
			fmt.Fprintf(&b, "  state=%s", j.State)
			if j.Note != "" {
				fmt.Fprintf(&b, " (%s)", j.Note)
			}
		}
		fmt.Fprintf(&b, "\n  prompt: %s\n", j.Prompt)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

type sized struct {
	name, val string
	max       int
}

func tooLong(fields ...sized) string {
	for _, f := range fields {
		if len(f.val) > f.max {
			return fmt.Sprintf("%s is %d bytes; at most %d", f.name, len(f.val), f.max)
		}
	}
	return ""
}

func (d *Dispatcher) machines(refs []string) ([]Machine, string) {
	if len(refs) == 0 {
		return nil, ""
	}
	if len(refs) > maxMachines {
		return nil, fmt.Sprintf("machines lists %d names; at most %d", len(refs), maxMachines)
	}
	trimmed := make([]string, len(refs))
	for i, r := range refs {
		if trimmed[i] = strings.TrimSpace(r); trimmed[i] == "" || len(trimmed[i]) > maxRef {
			return nil, fmt.Sprintf("a machine name is empty or over %d bytes", maxRef)
		}
	}
	ms, err := d.mgr.Machines(trimmed)
	if err != nil {
		return nil, "machines: " + err.Error()
	}
	return ms, ""
}

type addArgs struct {
	Spec     string   `json:"spec"`
	Prompt   string   `json:"prompt"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	TZ       string   `json:"tz"`
	Enabled  *bool    `json:"enabled"`
	Exec     *bool    `json:"exec"`
	Machines []string `json:"machines"`
	RunsOn   string   `json:"runs_on"`
}

func (d *Dispatcher) planAdd(a addArgs) (JobView, string) {
	kind, runsOn := strings.ToLower(strings.TrimSpace(a.Kind)), strings.TrimSpace(a.RunsOn)
	switch {
	case strings.TrimSpace(a.Spec) == "":
		return JobView{}, "spec is required (" + specHelp + ")"
	case strings.TrimSpace(a.Prompt) == "":
		return JobView{}, "prompt is required"
	case kind != "" && kind != "prompt" && kind != "shell":
		return JobView{}, `kind must be "prompt" or "shell"`
	case runsOn != "" && kind != "shell":
		return JobView{}, errRunsOnShell
	case runsOn != "" && len(a.Machines) > 0:
		return JobView{}, errRunsOnAlone
	case kind == "shell" && len(a.Machines) > 0:
		return JobView{}, errMachinesPrompt
	}
	if msg := tooLong(sized{"prompt", a.Prompt, maxPrompt}, sized{"name", a.Name, maxName}, sized{"spec", a.Spec, maxSpec}, sized{"tz", a.TZ, maxTZ}); msg != "" {
		return JobView{}, msg
	}
	if err := d.mgr.CheckWhen(a.Spec, a.TZ); err != nil {
		return JobView{}, "could not add job: " + err.Error()
	}
	j := JobView{Name: a.Name, Spec: a.Spec, Prompt: a.Prompt, Kind: cmp.Or(kind, "prompt"), TZ: a.TZ,
		Enabled: a.Enabled == nil || *a.Enabled, Exec: kind != "shell" && a.Exec != nil && *a.Exec}
	var msg string
	if j.Fleet, msg = d.machines(a.Machines); msg != "" {
		return JobView{}, msg
	}
	if runsOn != "" {
		on, msg := d.machines([]string{runsOn})
		if msg != "" {
			return JobView{}, msg
		}
		j.Machine = on[0]
	}
	return j, ""
}

func (d *Dispatcher) add(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a addArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	want, msg := d.planAdd(a)
	if msg != "" {
		return msg, true, nil
	}
	detail := fmt.Sprintf("schedule a job: %s, enabled %t, name %s", facts(want), want.Enabled, capName(want.Name))
	if refusal := d.permit(ctx, Change{Action: "cron_add", Detail: detail, Job: want}); refusal != "" {
		return refusal, true, nil
	}
	j, err := d.mgr.AddJob(ctx, AddSpec{
		Name: want.Name, Spec: want.Spec, Prompt: want.Prompt, Kind: want.Kind, TZ: want.TZ, Enabled: want.Enabled, Exec: want.Exec,
		Fleet: want.Fleet, Machine: want.Machine,
	})
	if err != nil {
		return "could not add job: " + err.Error(), true, nil
	}
	if j.Machine.ID != "" {
		return placed(j), false, nil
	}
	kind := j.Kind
	if j.Exec {
		kind += " +exec"
	}
	out := fmt.Sprintf("scheduled %s job %s (next run: %s)", kind, j.ID, orDash(j.NextRun))
	if len(j.Fleet) > 0 {
		out += "; it may reach " + names(j.Fleet) + "." + fleetStillChecked
	}
	return out, false, nil
}

func placed(j JobView) string {
	out := fmt.Sprintf("scheduled a command on %s as job %s: ", j.Machine.Name, j.ID)
	if j.Enabled {
		out += "the machine runs it by its own clock and reports each run here"
	} else {
		out += "it is off, and runs there once it is turned on"
	}
	if j.State == "" || j.State == "waiting" {
		return out
	}
	out += ". The machine has not confirmed it yet: " + j.State
	if j.Note != "" {
		out += " (" + j.Note + ")"
	}
	return out
}

type editArgs struct {
	ID       string    `json:"id"`
	Spec     *string   `json:"spec"`
	Prompt   *string   `json:"prompt"`
	Name     *string   `json:"name"`
	TZ       *string   `json:"tz"`
	Exec     *bool     `json:"exec"`
	Machines *[]string `json:"machines"`
}

func set(dst *string, v *string) {
	if v != nil {
		*dst = *v
	}
}

func given(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (d *Dispatcher) planEdit(cur JobView, a editArgs) (JobView, Edit, string) {
	if cur.Kind == "shell" {
		a.Exec = nil
	}
	next, e := cur, Edit{Name: a.Name, Spec: a.Spec, Prompt: a.Prompt, TZ: a.TZ, Exec: a.Exec}
	set(&next.Spec, a.Spec)
	set(&next.Prompt, a.Prompt)
	set(&next.Name, a.Name)
	set(&next.TZ, a.TZ)
	if a.Exec != nil {
		next.Exec = *a.Exec
	}
	switch {
	case cur.Machine.ID != "":
		return next, e, errMachineJobEdit
	case a.Spec == nil && a.Prompt == nil && a.Name == nil && a.TZ == nil && a.Exec == nil && a.Machines == nil:
		return next, e, "nothing to change: give spec, prompt, name, tz, exec or machines"
	case strings.TrimSpace(next.Spec) == "" || strings.TrimSpace(next.Prompt) == "":
		return next, e, "a job needs a schedule and a prompt"
	case a.Machines != nil && len(*a.Machines) > 0 && cur.Kind == "shell":
		return next, e, errMachinesPrompt
	}
	if msg := tooLong(sized{"prompt", given(a.Prompt), maxPrompt}, sized{"name", given(a.Name), maxName}, sized{"spec", given(a.Spec), maxSpec}, sized{"tz", given(a.TZ), maxTZ}); msg != "" {
		return next, e, msg
	}
	if err := d.mgr.CheckWhen(next.Spec, next.TZ); err != nil {
		return next, e, "could not change job: " + err.Error()
	}
	if a.Machines != nil {
		fleet, msg := d.machines(*a.Machines)
		if msg != "" {
			return next, e, msg
		}
		next.Fleet, e.Fleet = fleet, &fleet
	}
	return next, e, ""
}

func (d *Dispatcher) edit(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a editArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.ID) == "" {
		return "id is required", true, nil
	}
	cur, ok := d.job(a.ID)
	if !ok {
		return "no job with id " + a.ID, true, nil
	}
	next, e, msg := d.planEdit(cur, a)
	if msg != "" {
		return msg, true, nil
	}
	detail := fmt.Sprintf("edit the job: after the change %s; before it %s", describe(next), facts(cur))
	if refusal := d.permit(ctx, Change{Action: "cron_edit", Detail: detail, Job: next}); refusal != "" {
		return refusal, true, nil
	}
	j, err := d.mgr.EditJob(ctx, cur, e)
	if err != nil {
		return "could not change job: " + err.Error(), true, nil
	}
	return fmt.Sprintf("changed job %s (next run: %s)%s", j.ID, orDash(j.NextRun), j.Also), false, nil
}

func (d *Dispatcher) remove(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.ID) == "" {
		return "id is required", true, nil
	}
	j, ok := d.job(a.ID)
	if !ok {
		return "no job with id " + a.ID, false, nil
	}
	if refusal := d.permit(ctx, Change{Action: "cron_remove", Detail: "delete the job " + describe(j), Job: j, Lessens: true}); refusal != "" {
		return refusal, true, nil
	}
	removed, err := d.mgr.RemoveJob(ctx, a.ID)
	if err != nil {
		return "could not remove job: " + err.Error(), true, nil
	}
	if !removed {
		return "no job with id " + a.ID, false, nil
	}
	return "removed job " + a.ID, false, nil
}

func (d *Dispatcher) setEnabled(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		ID      string `json:"id"`
		Enabled *bool  `json:"enabled"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.ID) == "" {
		return "id is required", true, nil
	}
	if a.Enabled == nil {
		return "enabled is required (true or false)", true, nil
	}
	cur, ok := d.job(a.ID)
	if !ok {
		return "no change (job not found)", false, nil
	}
	verb := "turn off"
	if *a.Enabled {
		verb = "turn on"
	}
	if refusal := d.permit(ctx, Change{Action: "cron_set_enabled", Detail: verb + " the job " + describe(cur), Job: cur, Lessens: !*a.Enabled}); refusal != "" {
		return refusal, true, nil
	}
	j, changed, err := d.mgr.SetJobEnabled(ctx, cur, *a.Enabled)
	if err != nil {
		return "could not update job: " + err.Error(), true, nil
	}
	if !changed {
		return "no change (job not found or already in that state)", false, nil
	}
	state := "enabled"
	if !j.Enabled {
		state = "disabled"
	}
	return fmt.Sprintf("job %s %s (next run: %s)", j.ID, state, orDash(j.NextRun)), false, nil
}

func (d *Dispatcher) runNow(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.ID) == "" {
		return "id is required", true, nil
	}
	j, ok := d.job(a.ID)
	if !ok {
		return "no job with id " + a.ID, true, nil
	}
	if refusal := d.permit(ctx, Change{Action: "cron_run_now", Detail: "run now the job " + describe(j), Job: j}); refusal != "" {
		return refusal, true, nil
	}
	summary, err := d.mgr.RunJobNow(ctx, j)
	if err != nil {
		return "run failed: " + err.Error(), true, nil
	}
	if summary == "" {
		summary = "(no output)"
	}
	if j.Machine.ID != "" {
		return "job " + a.ID + ": " + summary, false, nil
	}
	return "ran job " + a.ID + ": " + summary, false, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
