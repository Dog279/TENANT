package dashboard

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

type CronPermControl interface {
	Permissions() CronPermsView
	SetPermission(job, key, mode string) error
	UseDefault(job, key string) error
	SetFleet(job string, targets []string) error
	SetAgentRule(key, mode string) error
}

const (
	CronKeyChanges = "execute"
	CronKeyRun     = "category.exec"
	CronKeyFleet   = "fleet"
	CronKeyAll     = "all"

	cronPermsBroken  = "The settings for scheduled jobs can't be read right now. The Logs page has the reason."
	cronOffSaid      = "fails while changes are off"
	cronDeniedSaid   = "fails while Run commands is Deny"
	cronHere         = "the computer running Tenant"
	cronNoMachine    = "no fleet machine"
	cronChangesTitle = "Make changes"
)

type CronSetting struct {
	Key, Title, Can string
	Own, Mode       string
	Fixed           bool
}

type CronTarget struct {
	ID, Name    string
	Group, Gone bool
}

type CronFleetView struct {
	Own     bool
	Targets []CronTarget
}

type CronPermsView struct {
	Settings []CronSetting
	Fleet    CronFleetView
	Agent    map[string]string
	Choices  []CronTarget
	Err      error
}

type cronAgentRule struct{ Key, Title, What string }

var cronAgentRules = []cronAgentRule{
	{"agent.host", "A job on the computer running Tenant that makes no changes", "a job on the computer running Tenant that makes no changes"},
	{"agent.host_exec", "A job on the computer running Tenant that makes changes", "a job on the computer running Tenant that makes changes"},
	{"agent.fleet", "A job that uses a fleet machine and makes no changes", "a job that uses a fleet machine and makes no changes"},
	{"agent.fleet_exec", "A job that uses a fleet machine and makes changes", "a job that uses a fleet machine and makes changes"},
}

func cronTitle(st CronSetting) string {
	if st.Key == CronKeyChanges {
		return cronChangesTitle
	}
	return cmp.Or(st.Title, st.Key)
}

func cronNames(ts []CronTarget) string {
	if len(ts) == 0 {
		return cronNoMachine
	}
	names := make([]string, 0, 3)
	for _, t := range ts[:min(len(ts), 3)] {
		names = append(names, visibleText(cmp.Or(t.Name, t.ID)))
	}
	out := strings.Join(names, ", ")
	if more := len(ts) - len(names); more > 0 {
		out += " and " + strconv.Itoa(more) + " more"
	}
	return out
}

func (j CronJobView) Label() string { return visibleText(cmp.Or(j.Name, j.ID)) }

func (j CronJobView) MakesChanges() bool {
	if i := slices.IndexFunc(j.Settings, func(st CronSetting) bool { return st.Key == CronKeyChanges }); i >= 0 {
		return j.Settings[i].Mode == "allow"
	}
	return j.Exec
}

func (j CronJobView) NeedsSwitch() bool { return j.Kind == "shell" || j.MakesChanges() }

func (d cronPageData) Stopped(j CronJobView) string {
	switch {
	case j.Machine != "":
		return ""
	case !d.ExecOn && j.NeedsSwitch():
		return cronOffSaid
	case j.Kind == "shell" && slices.ContainsFunc(j.Settings, func(st CronSetting) bool { return st.Key == CronKeyRun && st.Mode == "deny" }):
		return cronDeniedSaid
	}
	return ""
}

func (j CronJobView) Editable() bool { return len(j.Settings) > 0 || j.Fleet != nil }

func (j CronJobView) HasOwn() bool {
	if j.Fleet != nil && j.Fleet.Own {
		return true
	}
	return slices.ContainsFunc(j.Settings, func(st CronSetting) bool { return st.Own != "" })
}

func (j CronJobView) Where() string { return cmp.Or(visibleText(j.Machine), cronHere) }

func (j CronJobView) Reach() string {
	if j.Fleet == nil {
		return cronNoMachine
	}
	return cronNames(j.Fleet.Targets)
}

func (d cronPageData) ChangesMode() string { return d.defaultMode(CronKeyChanges) }

func (d cronPageData) defaultMode(key string) string {
	if d.Perms == nil {
		return ""
	}
	for _, st := range d.Perms.Settings {
		if st.Key == key {
			return st.Mode
		}
	}
	return ""
}

func (d cronPageData) titles(mode string) string {
	var out []string
	for _, st := range d.Perms.Settings {
		if st.Key != CronKeyChanges && st.Mode == mode {
			out = append(out, cronTitle(st))
		}
	}
	return cmp.Or(strings.Join(out, ", "), "nothing")
}

func (d cronPageData) Allowed() string { return d.titles("allow") }

func (d cronPageData) Denied() string { return d.titles("deny") }

func (d cronPageData) DefaultReach() string { return cronNames(d.Perms.Fleet.Targets) }

type cronAgentRow struct{ Title, Mode string }

func (d cronPageData) AgentRows() []cronAgentRow {
	var out []cronAgentRow
	for _, rule := range cronAgentRules {
		if mode, ok := d.Perms.Agent[rule.Key]; ok {
			out = append(out, cronAgentRow{rule.Title, mode})
		}
	}
	return out
}
