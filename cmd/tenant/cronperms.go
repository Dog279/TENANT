package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
)

var cronFirstModes = map[string]string{
	catExec: croneng.ModeAllow, catWrite: croneng.ModeAllow, catDestructive: croneng.ModeDeny,
	catWeb: croneng.ModeAllow, catSend: croneng.ModeAllow, catEgress: croneng.ModeAllow,
}

func cronApprover(allows func(action, detail string) bool) offsiteConfirm {
	return func(ctx context.Context, action, detail string) bool {
		return approval.Verdict(ctx, categorize(action), action, detail, "cron", "cron", allows(action, detail))
	}
}

func cronAllows(cfgDir, dataDir string, writeRoots func() []string, modes map[string]string) func(action, detail string) bool {
	return func(action, detail string) bool {
		if defaultToolRules.Denies(action, detail) || strings.HasPrefix(action, "cron_") {
			return false
		}
		cat := categorize(action)
		if _, settable := cronFirstModes[cat]; !settable {
			return false
		}
		if modes[cat] != croneng.ModeAllow {
			return cat == catDestructive && cronExecDestructiveOverride(action)
		}
		switch cat {
		case catDestructive:
			return cronExecDestructiveOverride(action) ||
				(!approval.IsExplicit(action) && cronWriteAllowed(action, detail, cfgDir, dataDir, writeRoots))
		case catWrite:
			return cronWriteAllowed(action, detail, cfgDir, dataDir, writeRoots)
		case catEgress:
			return unattendedEgress(detail)
		}
		return true
	}
}

func cronWriteAllowed(action, detail, cfgDir, dataDir string, writeRoots func() []string) bool {
	if mentionsDir(detail, cfgDir) || mentionsDir(detail, dataDir) || touchesProtected(detail, cfgDir, dataDir) {
		return false
	}
	if action == "wiki_save" {
		return true
	}
	if writeRoots != nil && insideRoots(detail, writeRoots()) {
		return true
	}
	return !touchesProtected(detail, exeDir())
}

type cronModesKey struct{}

func withCronExec(ctx context.Context, cfgDir, dataDir string, writeRoots func() []string, modes map[string]string) context.Context {
	ctx = withOffsiteConfirm(ctx, cronApprover(cronAllows(cfgDir, dataDir, writeRoots, modes)))
	return withCronModes(ctx, modes)
}

func withCronModes(ctx context.Context, modes map[string]string) context.Context {
	return context.WithValue(ctx, cronModesKey{}, modes)
}

func cronModesFrom(ctx context.Context) map[string]string {
	modes, _ := ctx.Value(cronModesKey{}).(map[string]string)
	return modes
}

func cronModesNote(job croneng.Job) string {
	if !job.Exec {
		return ""
	}
	var allowed, blocked []string
	differs := false
	for _, cat := range approval.Categories {
		first, settable := cronFirstModes[cat]
		if !settable {
			continue
		}
		title := strings.ToLower(approval.CategoryPlain[cat].Title)
		allow := job.Modes[cat] == croneng.ModeAllow
		if allow {
			allowed = append(allowed, title)
		} else {
			blocked = append(blocked, title)
		}
		differs = differs || allow != (first == croneng.ModeAllow)
	}
	if !differs {
		return ""
	}
	return "\n\nThis job's own limits, set by the operator, replace the general ones above. Allowed: " + listOrNothing(allowed) +
		". Blocked: " + listOrNothing(blocked) +
		". A blocked action is refused: say so in your summary instead of trying another way."
}

func listOrNothing(items []string) string {
	if len(items) == 0 {
		return "nothing"
	}
	return strings.Join(items, ", ")
}

var cronMayCells = []string{"host", "host_exec", "fleet", "fleet_exec"}

func cronCleanDefaults(d config.CronDefaults) config.CronDefaults {
	out := config.CronDefaults{Exec: d.Exec}
	if entries, err := croneng.FleetEntries(d.Fleet); err == nil {
		out.Fleet = entries
	}
	for cat := range cronFirstModes {
		saved, ok := d.Permissions[cat]
		if !ok {
			continue
		}
		mode := croneng.ModeDeny
		if m, known := approval.ParseMode(saved); known && m == approval.ModeAllow {
			mode = croneng.ModeAllow
		}
		if out.Permissions == nil {
			out.Permissions = map[string]string{}
		}
		out.Permissions[cat] = mode
	}
	return out
}

func cronCleanMay(saved map[string]string) map[string]string {
	var out map[string]string
	for _, cell := range cronMayCells {
		v, ok := saved[cell]
		if !ok {
			continue
		}
		m, known := approval.ParseMode(v)
		if !known {
			m = approval.ModeDeny
		}
		if out == nil {
			out = map[string]string{}
		}
		out[cell] = m.String()
	}
	return out
}

func cronEngineDefaults(d config.CronDefaults) croneng.Defaults {
	modes := maps.Clone(cronFirstModes)
	maps.Copy(modes, d.Permissions)
	return croneng.Defaults{Exec: d.Exec, Fleet: d.Fleet, Modes: modes}
}

func cronDefaultsFrom(lc *launchConfig) croneng.Defaults {
	if lc == nil {
		return cronEngineDefaults(config.CronDefaults{})
	}
	return cronEngineDefaults(cronCleanDefaults(lc.Cron.Defaults))
}

func (m *cronManager) usePerms(cfgDir string, lc *launchConfig) {
	m.permsMu.Lock()
	defer m.permsMu.Unlock()
	if lc == nil {
		m.defaults, m.agentMay = config.CronDefaults{}, nil
		m.savePerms = func(func(*config.Cron)) error { return nil }
		return
	}
	m.defaults, m.agentMay = cronCleanDefaults(lc.Cron.Defaults), cronCleanMay(lc.Cron.AgentMay)
	m.savePerms = func(edit func(*config.Cron)) error {
		return persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) { edit(&lc.Cron) })
	}
}

func cronJobDefs(lc *launchConfig) []croneng.JobDef {
	if lc == nil {
		return nil
	}
	defs := make([]croneng.JobDef, len(lc.Cron.Jobs))
	for i, j := range lc.Cron.Jobs {
		defs[i] = croneng.JobDef(j)
	}
	return defs
}

func cronSaveJobs(cfgDir string, lc *launchConfig) func([]croneng.JobDef) error {
	return func(defs []croneng.JobDef) error {
		if lc == nil {
			return nil
		}
		jobs := make([]cronJobConfig, len(defs))
		for i, d := range defs {
			jobs[i] = cronJobConfig(d)
		}
		return persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) { lc.Cron.Jobs = jobs })
	}
}

const cronGroupRef = "group:"

func cronReach(entries []string) (ids, gone []string) {
	for _, entry := range entries {
		name, isGroup := strings.CutPrefix(entry, cronGroupRef)
		if !isGroup {
			ids = append(ids, entry)
			continue
		}
		g, err := defaultFleet.Group(name)
		if err != nil {
			gone = append(gone, name)
			continue
		}
		ids = append(ids, g.Machines...)
	}
	slices.Sort(ids)
	slices.Sort(gone)
	return slices.Compact(ids), slices.Compact(gone)
}

func cronMachines(ctx context.Context, job croneng.Job, warn string) ([]string, string) {
	ids, gone := cronReach(job.Fleet)
	if len(gone) == 0 {
		return ids, warn
	}
	groups := strings.Join(gone, ", ")
	croneng.FleetGroupGone.Log(ctx, "job", job.Label(), "id", job.ID, "groups", groups)
	return ids, fmt.Sprintf("⚠️ Job %s may reach fleet group %s, which is not there\n\n", job.Label(), groups) + warn
}

func cronFleetNames(entries []string) []string {
	out := fleetNames(entries)
	for i, entry := range entries {
		name, isGroup := strings.CutPrefix(entry, cronGroupRef)
		if !isGroup {
			continue
		}
		if g, err := defaultFleet.Group(name); err == nil {
			out[i] = "group " + g.Name
		} else {
			out[i] = "group " + name + " (gone)"
		}
	}
	return out
}
