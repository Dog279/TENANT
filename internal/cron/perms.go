package cron

import (
	"fmt"
	"maps"
	"slices"
)

const (
	SettingExec  = "exec"
	SettingFleet = "fleet"
	ModeAllow    = "allow"
	ModeDeny     = "deny"
	ImproveOff   = "off"
	ImproveAsk   = "ask"
	ImproveAllow = "allow"
	DataInternal = "internal"
	DataExternal = "external"

	maxJobFleet   = 64
	maxFleetEntry = 80
	maxJobPerms   = 16
	maxPermKey    = 32
)

type Defaults struct {
	Exec  bool
	Fleet []string
	Modes map[string]string
}

func (d Defaults) clone() Defaults {
	return Defaults{Exec: d.Exec, Fleet: slices.Clone(d.Fleet), Modes: maps.Clone(d.Modes)}
}

func FleetEntries(entries []string) ([]string, error) {
	out := slices.Compact(slices.Sorted(slices.Values(entries)))
	bad := func(entry string) bool { return entry == "" || len(entry) > maxFleetEntry }
	if len(out) > maxJobFleet || slices.ContainsFunc(out, bad) {
		return nil, fmt.Errorf("cron: a job reaches at most %d fleet machines, each named by its id", maxJobFleet)
	}
	return out, nil
}

func (d JobDef) UsesDefault(setting string) bool { return slices.Contains(d.UseDefault, setting) }

func (d JobDef) improves() bool { return d.Improve == ImproveAsk || d.Improve == ImproveAllow }

func (d JobDef) Frozen() bool { return d.KindOf() == KindPrompt && !d.improves() }

func (d JobDef) Improves() bool { return d.KindOf() == KindPrompt && d.improves() }

func (d JobDef) Internal() bool { return d.Data != DataExternal }

func (d JobDef) execWith(def Defaults) bool {
	if d.UsesDefault(SettingExec) {
		return def.Exec
	}
	return d.Exec
}

func (d JobDef) resolved(def Defaults) (JobDef, map[string]string) {
	d.Exec = d.execWith(def)
	if d.UsesDefault(SettingFleet) {
		d.Fleet = slices.Clone(def.Fleet)
	}
	modes := make(map[string]string, len(def.Modes))
	for kind, mode := range def.Modes {
		if own, ok := d.Permissions[kind]; ok {
			mode = own
		}
		if mode != ModeAllow {
			mode = ModeDeny
		}
		modes[kind] = mode
	}
	return d, modes
}

func normalize(d *JobDef) error {
	use := slices.Compact(slices.Sorted(slices.Values(d.UseDefault)))
	for _, setting := range use {
		if setting != SettingExec && setting != SettingFleet {
			return fmt.Errorf("cron: %q is not a setting a job takes from the defaults (exec or fleet)", setting)
		}
	}
	if len(use) > 0 && d.KindOf() == KindShell {
		return fmt.Errorf("cron: a shell job takes no exec or fleet setting from the defaults")
	}
	if err := normalizeImprove(d); err != nil {
		return err
	}
	fleet, err := FleetEntries(d.Fleet)
	if err != nil {
		return err
	}
	perms, err := ownPermissions(d.Permissions)
	if err != nil {
		return err
	}
	d.UseDefault, d.Fleet, d.Permissions = use, fleet, perms
	if d.UsesDefault(SettingExec) {
		d.Exec = false
	}
	if d.UsesDefault(SettingFleet) {
		d.Fleet = nil
	}
	return nil
}

func normalizeImprove(d *JobDef) error {
	if d.Improve == ImproveOff {
		d.Improve = ""
	}
	if d.Data == DataInternal {
		d.Data = ""
	}
	switch {
	case d.Improve != "" && !d.improves():
		return fmt.Errorf("cron: improve is %q, not ask or allow", d.Improve)
	case d.Data != "" && d.Internal():
		return fmt.Errorf("cron: data is %q, not internal or external", d.Data)
	case d.Improve != "" && d.KindOf() == KindShell:
		return fmt.Errorf("cron: a shell job has no improve setting")
	case d.Data != "" && d.KindOf() == KindShell:
		return fmt.Errorf("cron: a shell job has no data setting")
	}
	return nil
}

func ownPermissions(perms map[string]string) (map[string]string, error) {
	if len(perms) == 0 {
		return nil, nil
	}
	if len(perms) > maxJobPerms {
		return nil, fmt.Errorf("cron: a job has at most %d settings of its own for kinds of action", maxJobPerms)
	}
	for _, kind := range slices.Sorted(maps.Keys(perms)) {
		if kind == "" || len(kind) > maxPermKey {
			return nil, fmt.Errorf("cron: a kind of action is named in 1 to %d bytes", maxPermKey)
		}
		if mode := perms[kind]; mode != ModeAllow && mode != ModeDeny {
			return nil, fmt.Errorf("cron: %s is %q, not allow or deny", kind, mode)
		}
	}
	return maps.Clone(perms), nil
}

func (e *Engine) SetDefaults(d Defaults) {
	d = d.clone()
	e.mu.Lock()
	e.defaults = d
	e.mu.Unlock()
}

func (e *Engine) Defaults() Defaults {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.defaults.clone()
}

func (e *Engine) viewLocked(j *Job) Job {
	out := *j
	out.JobDef, out.Modes = j.resolved(e.defaults)
	return out
}

func (e *Engine) view(j Job) Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.viewLocked(&j)
}
