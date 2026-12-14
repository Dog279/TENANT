// Package cron is the LLM-facing tool surface for managing recurring jobs
// (cron_list / cron_add / cron_remove / cron_set_enabled / cron_run_now). It is
// deliberately decoupled from the scheduler engine (internal/cron) and the CLI:
// it talks to a small Manager interface that cmd/tenant satisfies, so there is
// no import cycle and the plugin can be unit-tested with a fake.
//
// The mutating tools are Gated (write/blast-radius: scheduling autonomous future
// work): each change asks the operator through the turn's approver, and with
// no approver it is refused. A job that runs commands (a shell job, or a prompt
// job with exec) is the operator's alone: the agent's tools never make, turn on
// or run one, from any surface. The cron runner itself never sees these tools
// (they are cut from its surface), so a scheduled job cannot schedule more.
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

// JobView is the plugin's flat, render-ready view of one job.
type JobView struct {
	ID         string
	Name       string
	Spec       string
	Prompt     string
	Enabled    bool
	Kind       string // "prompt" | "shell"
	Exec       bool   // prompt jobs: runs with the exec (dangerous) tool surface
	TZ         string // "" = engine default
	NextRun    string // human-readable, "" when not scheduled
	LastRun    string
	LastStatus string
}

// AddSpec is the input to AddJob (a struct so new fields don't churn callers).
type AddSpec struct {
	Name    string
	Spec    string
	Prompt  string
	Enabled bool
	Kind    string // "" / "prompt" | "shell"
	Exec    bool
	TZ      string
}

// Manager is the slice of the cron engine the tools drive. cmd/tenant's
// cronManager implements it over *cron.Engine. ctx is the agent's turn, which
// the Security record of each change names.
type Manager interface {
	ListJobs() []JobView
	AddJob(ctx context.Context, s AddSpec) (JobView, error)
	RemoveJob(ctx context.Context, id string) (removed bool, err error)
	SetJobEnabled(ctx context.Context, id string, on bool) (view JobView, changed bool, err error)
	RunJobNow(ctx context.Context, id string) (summary string, err error)
}

// Dispatcher implements agent.ToolDispatcher for cron management.
type Dispatcher struct {
	mgr     Manager
	confirm func(ctx context.Context, action, detail string) bool // the turn's approver; nil refuses every change
}

// NewDispatcher wires a dispatcher over a Manager, asking confirm before each
// change.
func NewDispatcher(mgr Manager, confirm func(ctx context.Context, action, detail string) bool) *Dispatcher {
	return &Dispatcher{mgr: mgr, confirm: confirm}
}

// errCommandJob is the agent's answer for a job that runs commands.
const errCommandJob = "refused: only the operator schedules, turns on or runs a job that runs commands (a shell job, or a prompt job with exec). " +
	"Ask them to do it with /cron in the terminal app or on the dashboard's Scheduled jobs page"

// commandJob reports a job that runs commands: any kind but a prompt job, or a
// prompt job with exec.
func commandJob(kind string, exec bool) bool {
	return exec || (kind != "" && kind != "prompt")
}

// asked is the operator's answer about a change; with no approver it is no.
// From Discord or iMessage it also follows the relay's exec mode: with that
// off, a change is refused there without a card.
func (d *Dispatcher) asked(ctx context.Context, action, detail string) bool {
	return d.confirm != nil && d.confirm(ctx, action, detail)
}

// job is the job with id, as the manager lists it.
func (d *Dispatcher) job(id string) (JobView, bool) {
	for _, j := range d.mgr.ListJobs() {
		if j.ID == id {
			return j, true
		}
	}
	return JobView{}, false
}

// describe is a job as an approval card names it: what it does first, then
// its id and name. A relay's card is cut short (300 characters), so the
// schedule and the prompt come before anything the model could pad, and the
// name is capped.
func describe(j JobView) string {
	return fmt.Sprintf("schedule %q, prompt %q, job %s (%s)", j.Spec, j.Prompt, j.ID, capName(j.Name))
}

// capName is a job's name as a card shows it: quoted, at most 60 characters.
func capName(name string) string {
	if r := []rune(name); len(r) > 60 {
		name = string(r[:59]) + "…"
	}
	return fmt.Sprintf("%q", cmp.Or(name, "no name"))
}

// tzNote is a job's timezone as a card names it.
func tzNote(tz string) string {
	if tz == "" {
		return ""
	}
	return " (" + tz + ")"
}

// notApproved is the answer when the operator said no, or nobody could be asked.
const notApproved = "not done: the operator did not approve it (denied, timed out, or nobody could be asked here)"

const specHelp = "Schedule: standard 5-field crontab (\"m h dom mon dow\", e.g. \"0 9 * * 1-5\" = 9am Mon-Fri), " +
	"or @every <dur> (e.g. \"@every 30m\", minimum 1m), or a macro (@hourly/@daily/@weekly/@monthly)."

// Tools returns the cron management tool specs. cron_list is read-only; the
// mutating tools are Gated (each requires operator approval in an interactive
// session, and is cut entirely from an unattended cron run).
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
	return []model.ToolSpec{
		{Name: "cron_list",
			Description: "List the scheduled recurring jobs (id, name, schedule, next run, last status). Read-only.",
			Parameters:  obj(``)},
		{Name: "cron_add",
			Description: "Schedule a new recurring job: an agent prompt that runs UNATTENDED and read/comms-safe (it cannot exec, write, send, or schedule more jobs). The operator is asked first. " +
				"A job that runs commands (a shell job, or a prompt job with exec) only the operator can schedule, with /cron or the dashboard. " + specHelp,
			Parameters: obj(`"spec":{"type":"string","description":"the schedule, e.g. \"0 9 * * 1-5\" or \"@every 30m\""},`+
				`"prompt":{"type":"string","description":"the instruction to run each time"},`+
				`"name":{"type":"string","description":"optional short label"},`+
				`"enabled":{"type":"boolean","description":"start enabled (default true)"},`+
				`"tz":{"type":"string","description":"optional IANA timezone, e.g. America/New_York (default: server timezone)"}`, "spec", "prompt"),
			Gated: true},
		{Name: "cron_remove",
			Description: "Delete a scheduled job by id. The operator is asked first.",
			Parameters:  obj(`"id":{"type":"string","description":"the job id from cron_list"}`, "id"), Gated: true},
		{Name: "cron_set_enabled",
			Description: "Enable or disable a scheduled job by id. The operator is asked first; a job that runs commands only the operator turns on.",
			Parameters: obj(`"id":{"type":"string","description":"the job id"},`+
				`"enabled":{"type":"boolean","description":"true to enable, false to disable"}`, "id", "enabled"),
			Gated: true},
		{Name: "cron_run_now",
			Description: "Run a scheduled job once right now (does not change its schedule). Returns the run summary. The operator is asked first; a job that runs commands only the operator runs.",
			Parameters:  obj(`"id":{"type":"string","description":"the job id"}`, "id"), Gated: true},
	}
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if d.mgr == nil {
		return "cron management is not available in this session", true, nil
	}
	if call.Name != "cron_list" {
		// The approval a change gets fills this slot, so the change's
		// Security record names it (TEN-670).
		ctx = event.WithApproval(ctx, "")
	}
	switch call.Name {
	case "cron_list":
		return d.list()
	case "cron_add":
		return d.add(ctx, call.Arguments)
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
		name := j.Name
		if name == "" {
			name = "(unnamed)"
		}
		mode := j.Kind
		if mode == "" {
			mode = "prompt"
		}
		if j.Exec {
			mode += "+exec"
		}
		if j.TZ != "" {
			mode += " " + j.TZ
		}
		fmt.Fprintf(&b, "%s  %s  [%s %s]  spec=%q  next=%s", j.ID, name, state, mode, j.Spec, orDash(j.NextRun))
		if j.LastStatus != "" {
			fmt.Fprintf(&b, "  last=%s@%s", j.LastStatus, orDash(j.LastRun))
		}
		fmt.Fprintf(&b, "\n  prompt: %s\n", j.Prompt)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func (d *Dispatcher) add(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Spec    string `json:"spec"`
		Prompt  string `json:"prompt"`
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		TZ      string `json:"tz"`
		Enabled *bool  `json:"enabled"`
		Exec    *bool  `json:"exec"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Spec) == "" {
		return "spec is required (" + specHelp + ")", true, nil
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return "prompt is required", true, nil
	}
	enabled := true
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	exec := a.Exec != nil && *a.Exec
	if commandJob(a.Kind, exec) {
		return errCommandJob, true, nil
	}
	detail := fmt.Sprintf("schedule a job: schedule %q%s, prompt %q, enabled %t, name %s", a.Spec, tzNote(a.TZ), a.Prompt, enabled, capName(a.Name))
	if !d.asked(ctx, "cron_add", detail) {
		return notApproved, true, nil
	}
	j, err := d.mgr.AddJob(ctx, AddSpec{
		Name: a.Name, Spec: a.Spec, Prompt: a.Prompt, Kind: a.Kind, TZ: a.TZ, Enabled: enabled, Exec: exec,
	})
	if err != nil {
		return "could not add job: " + err.Error(), true, nil
	}
	mode := j.Kind
	if j.Exec {
		mode += " +exec"
	}
	return fmt.Sprintf("scheduled %s job %s (next run: %s)", mode, j.ID, orDash(j.NextRun)), false, nil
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
	if !d.asked(ctx, "cron_remove", "delete the job "+describe(j)) {
		return notApproved, true, nil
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
	if *a.Enabled && commandJob(cur.Kind, cur.Exec) {
		return errCommandJob, true, nil
	}
	verb := "turn off"
	if *a.Enabled {
		verb = "turn on"
	}
	if !d.asked(ctx, "cron_set_enabled", verb+" the job "+describe(cur)) {
		return notApproved, true, nil
	}
	j, changed, err := d.mgr.SetJobEnabled(ctx, a.ID, *a.Enabled)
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
	if commandJob(j.Kind, j.Exec) {
		return errCommandJob, true, nil
	}
	if !d.asked(ctx, "cron_run_now", "run now the job "+describe(j)) {
		return notApproved, true, nil
	}
	summary, err := d.mgr.RunJobNow(ctx, a.ID)
	if err != nil {
		return "run failed: " + err.Error(), true, nil
	}
	if summary == "" {
		summary = "(no output)"
	}
	return "ran job " + a.ID + ": " + summary, false, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
