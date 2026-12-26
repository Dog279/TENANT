package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"tenant/internal/approval"
	croneng "tenant/internal/cron"
)

const (
	cronEditUsage = "usage: /cron job <id> prompt <text or command> | schedule <sched> | tz <zone>|default | name <text>|none"

	cronPermsUsage = "usage: /cron defaults [execute on|off | fleet <machine|group>...|none | set <category> allow|deny | agent <host|host-exec|fleet|fleet-exec> allow|ask|deny]" +
		"   |   /cron job <id> [prompt <text> | schedule <sched> | tz <zone>|default | name <text>|none | execute on|off|default | fleet <machine|group>...|none|default | set <category> allow|deny|default | starts inside|outside | improve off|ask|allow | data internal|external | reset]"

	maxCronPermWords = 70
	maxCronPermLabel = 80
	maxCronPermText  = 200
)

type cronPermWords struct {
	id, setting string
	values      []string
	reset       bool
}

func (a tuiCron) CronPerms(args []string) (string, error) {
	if len(args) > maxCronPermWords {
		return "", fmt.Errorf("at most %d words", maxCronPermWords)
	}
	if slices.ContainsFunc(args, func(w string) bool { return len(w) > maxCronPermValue }) {
		return "", errors.New("that value is too long")
	}
	w, ok := parseCronPermWords(args)
	switch {
	case !ok:
		return "", errors.New(cronPermsUsage)
	case w.reset:
		if err := a.m.resetPerms(w.id, surfaceTUI); err != nil {
			return "", err
		}
		return "cron: " + w.id + " is back on the defaults", nil
	case w.setting != "":
		if err := a.m.setPerm(w.id, w.setting, w.values, surfaceTUI); err != nil {
			return "", err
		}
	}
	v, err := a.m.perms(w.id)
	switch {
	case err != nil:
		return "", err
	case w.setting != "":
		return a.m.cronPermSaid(v, w.setting) + a.m.cronGotIt(v, w.setting), nil
	case w.id == "":
		return renderCronDefaults(v, a.m.ExecEnabled()), nil
	}
	return renderCronJob(v), nil
}

func parseCronPermWords(args []string) (cronPermWords, bool) {
	var w cronPermWords
	if len(args) == 0 {
		return w, false
	}
	rest := args[1:]
	forJob := strings.EqualFold(args[0], "job")
	switch {
	case forJob && len(rest) > 0:
		w.id, rest = rest[0], rest[1:]
	case forJob || !strings.EqualFold(args[0], "defaults"):
		return w, false
	}
	if len(rest) == 0 {
		return w, true
	}
	sub, values := strings.ToLower(rest[0]), rest[1:]
	switch {
	case sub == "reset" && forJob && len(values) == 0:
		w.reset = true
	case sub == cronPermExecute && len(values) == 1, (sub == cronPermImprove || sub == cronPermData) && forJob && len(values) == 1, sub == cronPermFleet && len(values) > 0:
		w.setting, w.values = sub, values
	case sub == cronPermStarts && forJob && len(values) == 1:
		w.setting, w.values = sub, values
	case sub == "set" && len(values) == 2:
		w.setting, w.values = cronPermCategory+strings.ToLower(values[0]), values[1:]
	case sub == "agent" && !forJob && len(values) == 2:
		w.setting, w.values = cronPermMay+strings.ReplaceAll(strings.ToLower(values[0]), "-", "_"), values[1:]
	default:
		return w, false
	}
	return w, true
}

func (v cronPermsView) row(setting string) (cronPermRow, bool) {
	rows := slices.Concat(v.Rows, v.May)
	i := slices.IndexFunc(rows, func(r cronPermRow) bool { return r.Setting == setting })
	if i < 0 {
		return cronPermRow{}, false
	}
	return rows[i], true
}

func (m *cronManager) cronPermSaid(v cronPermsView, setting string) string {
	switch setting {
	case cronPermImprove:
		return "cron: " + v.ID + " improve " + v.Improve
	case cronPermData:
		return "cron: " + v.ID + " data " + v.Data
	}
	r, _ := v.row(setting)
	name := strings.TrimPrefix(setting, cronPermCategory)
	if cell, isCell := strings.CutPrefix(setting, cronPermMay); isCell {
		return "cron defaults: your agent may schedule " + strings.ReplaceAll(cell, "_", "-") + ": " + r.Value
	}
	if v.ID == "" {
		return fmt.Sprintf("cron defaults: %s %s — %d job(s) follow it", name, r.Value, m.cronFollowers(setting))
	}
	switch {
	case setting == cronPermStarts:
		return fmt.Sprintf("cron: %s starts %s the sandbox", v.ID, r.Value)
	case !r.Own:
		return fmt.Sprintf("cron: %s %s follows the default (now %s)", v.ID, name, r.Value)
	case setting != cronPermFleet:
		return fmt.Sprintf("cron: %s %s %s (its own)", v.ID, name, r.Value)
	case len(r.Targets) == 0:
		return "cron: " + v.ID + " reaches no fleet machine"
	}
	return "cron: " + v.ID + " may reach " + r.Value + " and no other fleet machine; each call is still checked by that machine's scheme, and unattended, ask means no"
}

func (m *cronManager) cronGotIt(v cronPermsView, setting string) string {
	r, _ := v.row(setting)
	if v.ID == "" || !r.Own || r.Value != croneng.ModeAllow && r.Value != "on" && r.Value != cronOutside {
		return ""
	}
	j, err := m.job(v.ID)
	if err != nil {
		return ""
	}
	return "\n  the job: " + clipLine(j.Prompt, maxCronPermText)
}

func (m *cronManager) cronFollowers(setting string) int {
	n := 0
	for _, j := range m.engine.List() {
		if r, has := cronJobPerms(j).row(setting); has && !r.Own {
			n++
		}
	}
	return n
}

func cronPermLine(name, value, note string) string {
	return strings.TrimRight(fmt.Sprintf("  %-12s %-5s   %s", name, value, note), " ") + "\n"
}

func renderCronDefaults(v cronPermsView, execOn bool) string {
	var b strings.Builder
	b.WriteString("Scheduled job defaults: a job follows each one unless it has its own value\n")
	for _, r := range v.Rows {
		cat, isCategory := strings.CutPrefix(r.Setting, cronPermCategory)
		note := ""
		if isCategory {
			note = strings.ToLower(approval.CategoryPlain[cat].Title)
		}
		if r.Fixed {
			note += " (fixed)"
		}
		b.WriteString(cronPermLine(cat, r.Value, note))
	}
	b.WriteString("What your agent may schedule\n")
	notes := map[string]string{
		"host":       "a job on this computer only, execute off",
		"host_exec":  "a job on this computer only, execute on",
		"fleet":      "a job that runs on or reaches a fleet machine, execute off",
		"fleet_exec": "a job that runs on or reaches a fleet machine, execute on",
	}
	for _, r := range v.May {
		cell := strings.TrimPrefix(r.Setting, cronPermMay)
		b.WriteString(cronPermLine(strings.ReplaceAll(cell, "_", "-"), r.Value, notes[cell]))
	}
	if execOn {
		b.WriteString("cron exec is ON.\n")
	} else {
		b.WriteString("cron exec is OFF: no job executes, whatever these say (/cron exec on).\n")
	}
	b.WriteString("/cron defaults execute on|off · fleet <machine|group>...|none · set <category> allow|deny · agent <host|host-exec|fleet|fleet-exec> allow|ask|deny")
	return b.String()
}

func renderCronJob(v cronPermsView) string {
	var b strings.Builder
	kind, change := "a prompt job", "prompt <text> · schedule <sched> · tz <zone>|default · name <text>|none · execute on|off|default · fleet <machine|group>...|none|default · set <category> allow|deny|default · starts inside|outside · improve off|ask|allow · data internal|external · reset"
	if v.Shell {
		kind, change = "a shell job: it runs one command and has no execute or fleet setting", "prompt <command> · schedule <sched> · tz <zone>|default · name <text>|none · set exec allow|deny|default · set sandbox allow|deny · starts inside|outside · reset"
	}
	fmt.Fprintf(&b, "Job %s (id %s), %s\n", clipLine(v.Label, maxCronPermLabel), v.ID, kind)
	for _, r := range v.Rows {
		note := cronPermDefault
		switch {
		case r.Fixed:
			note = "fixed"
		case r.Own:
			note = "its own"
		}
		b.WriteString(cronPermLine(strings.TrimPrefix(r.Setting, cronPermCategory), r.Value, note))
	}
	if !v.Shell {
		b.WriteString(cronPermLine(cronPermImprove, v.Improve, v.Note))
		b.WriteString(cronPermLine(cronPermData, v.Data, ""))
	}
	b.WriteString("/cron job " + v.ID + " " + change)
	return b.String()
}
