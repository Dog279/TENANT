package cron

import (
	"errors"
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

	PermSandbox  = "sandbox"
	PermComputer = "computer"
	StartOutside = "outside"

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

func (d JobDef) With(def Defaults) JobDef {
	d, _ = d.resolved(def)
	return d
}

func (d JobDef) PersonOnly() bool {
	return d.KindOf() == KindPrompt && (d.Exec || len(d.Held()) > 0)
}

func (d JobDef) ImproveMode() string {
	switch {
	case !d.Improves():
		return ImproveOff
	case d.PersonOnly():
		return ImproveAsk
	}
	return d.Improve
}

func (d JobDef) Internal() bool { return d.Data != DataExternal }

var (
	errSandboxOnMachine  = errors.New("this job runs on a fleet machine, so leaving this computer's sandbox is not a setting for it")
	errOutsideOnMachine  = errors.New("this job runs on a fleet machine, so where it starts on this computer is not a setting for it")
	errComputerOnMachine = errors.New("this job runs on a fleet machine, so using this computer's screen is not a setting for it")
	errComputerForShell  = errors.New("a job that runs a command never uses the screen: only a job for your agent can use the computer")
)

func JobOnly(kind string) bool { return kind == PermSandbox || kind == PermComputer }

func (d JobDef) Refuses(kind string) error {
	switch {
	case kind == PermSandbox && d.Machine != "":
		return errSandboxOnMachine
	case kind == StartOutside && d.Machine != "":
		return errOutsideOnMachine
	case kind == PermComputer && d.Machine != "":
		return errComputerOnMachine
	case kind == PermComputer && d.KindOf() == KindShell:
		return errComputerForShell
	}
	return nil
}

func (d JobDef) given() []string {
	var given []string
	for _, kind := range []string{PermSandbox, PermComputer} {
		if d.Permissions[kind] == ModeAllow {
			given = append(given, kind)
		}
	}
	if d.Outside {
		given = append(given, StartOutside)
	}
	return given
}

func (d JobDef) Held() []string {
	return slices.DeleteFunc(d.given(), func(power string) bool { return d.Refuses(power) != nil })
}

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
		if JobOnly(kind) {
			continue
		}
		if own, ok := d.Permissions[kind]; ok {
			mode = own
		}
		if mode != ModeAllow {
			mode = ModeDeny
		}
		modes[kind] = mode
	}
	for _, power := range d.Held() {
		if len(def.Modes) > 0 && JobOnly(power) {
			modes[power] = ModeAllow
		}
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
	for _, power := range d.given() {
		if err := d.Refuses(power); err != nil {
			return err
		}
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
