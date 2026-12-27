package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/logs/catalog"
)

type cronPermChange struct {
	name    string
	value   string
	entries []string
}

var (
	errCronPermSame     = errors.New("nothing changes")
	errCronNoAsk        = errors.New("a scheduled job runs with nobody to ask, so ask would mean deny: choose allow or deny")
	errCronShellJob     = errors.New("a shell job runs one command, so it has no execute or fleet setting: deny exec for it, or turn it off")
	errCronImproveShell = errors.New("a shell job runs no model, so it has no improve and no data setting")
	errCronImproveAsks  = errors.New("a change to this job waits for you, because it makes changes or has a power only you give: choose off or ask")
	errCronImproveOff   = errors.New("improvement is switched off for this Tenant")
	errCronJobsOff      = errors.New("suggestions for scheduled jobs are switched off (improve.jobs_every)")
)

func (m *cronManager) setPerm(id, setting string, values []string, surface string, checks ...func(croneng.Job) error) error {
	if len(values) > maxCronPermValues {
		return fmt.Errorf("at most %d machines and groups", maxCronPermValues)
	}
	if slices.ContainsFunc(values, func(v string) bool { return len(v) > maxCronPermValue }) {
		return errors.New("that value is too long")
	}
	if id == "" {
		c, err := parseCronPerm(setting, values, false, false)
		if err != nil {
			return err
		}
		return m.setDefault(c, surface)
	}
	j, err := m.job(id)
	if err != nil {
		return err
	}
	c, err := parseCronPerm(setting, values, true, j.KindOf() == croneng.KindShell)
	if err != nil {
		return err
	}
	if (c.name == cronPermImprove || c.name == cronPermData) && switchedOff(m.setups.cfgDir, improveConfig.ImprovementOn) {
		return errCronImproveOff
	}
	if c.name == cronPermImprove && switchedOff(m.setups.cfgDir, jobsPassOn) {
		return errCronJobsOff
	}
	if c.name == cronPermImprove && c.value == croneng.ImproveAllow && j.PersonOnly() {
		return errCronImproveAsks
	}
	return m.editJob(id, c.state(), surface, c.onJob, checks...)
}

func (m *cronManager) resetPerms(id, surface string, checks ...func(croneng.Job) error) error {
	return m.editJob(id, "back on the defaults", surface, func(d *croneng.JobDef) {
		d.Exec, d.Outside, d.Fleet, d.UseDefault, d.Permissions = false, false, nil, nil, nil
		if d.KindOf() != croneng.KindShell {
			d.UseDefault = []string{croneng.SettingExec, croneng.SettingFleet}
		}
	}, checks...)
}

func (m *cronManager) editJob(id, state, surface string, edit func(*croneng.JobDef), checks ...func(croneng.Job) error) error {
	if _, err := m.job(id); err != nil {
		return err
	}
	j, err := m.engine.Update(id, func(d *croneng.JobDef) error {
		was := *d
		was.UseDefault, was.Permissions = slices.Clone(d.UseDefault), maps.Clone(d.Permissions)
		edit(d)
		if d.Exec == was.Exec && d.Outside == was.Outside && d.Improve == was.Improve && d.Data == was.Data && slices.Equal(d.Fleet, was.Fleet) && slices.Equal(d.UseDefault, was.UseDefault) && maps.Equal(d.Permissions, was.Permissions) {
			return errCronPermSame
		}
		return nil
	}, checks...)
	if errors.Is(err, errCronPermSame) {
		return nil
	}
	if err != nil {
		return err
	}
	_ = catalog.ScheduledJobChanged.Audit(context.Background(), "job", j.Label(), "id", j.ID, "state", state,
		"actor", actorOperator, "surface", surface)
	m.jobs.kick()
	return m.thaw()
}

func (m *cronManager) setDefault(c cronPermChange, surface string) error {
	m.permsMu.Lock()
	defer m.permsMu.Unlock()
	next := m.cronConfig()
	was := cronDefaultValue(next, c.name)
	c.onDefaults(&next)
	value := cronDefaultValue(next, c.name)
	if value == was {
		return nil
	}
	if err := m.savePerms(c.onDefaults); err != nil {
		return err
	}
	m.defaults, m.agentMay = next.Defaults, next.AgentMay
	m.engine.SetDefaults(cronEngineDefaults(m.defaults))
	_ = catalog.ScheduledJobDefaultChanged.Audit(context.Background(), "setting", c.name, "value", value, "was", was,
		"actor", actorOperator, "surface", surface)
	m.jobs.kick()
	return m.thaw()
}

func cronDefaultValue(c config.Cron, name string) string {
	switch cell, isCell := strings.CutPrefix(name, cronPermMay); {
	case isCell:
		return cmp.Or(c.AgentMay[cell], cronFirstMay[cell])
	case name == cronPermExecute:
		return onOff(c.Defaults.Exec)
	case name == cronPermFleet:
		return cmp.Or(strings.Join(c.Defaults.Fleet, ", "), cronPermNone)
	}
	return cmp.Or(c.Defaults.Permissions[name], cronFirstModes[name])
}

func (c cronPermChange) onDefaults(to *config.Cron) {
	switch cell, isCell := strings.CutPrefix(c.name, cronPermMay); {
	case isCell:
		to.AgentMay = cronOverlay(to.AgentMay, cell, c.value, cronFirstMay[cell])
	case c.name == cronPermExecute:
		to.Defaults.Exec = c.value == "on"
	case c.name == cronPermFleet:
		to.Defaults.Fleet = slices.Clone(c.entries)
	default:
		to.Defaults.Permissions = cronOverlay(to.Defaults.Permissions, c.name, c.value, cronFirstModes[c.name])
	}
}

func cronOverlay(saved map[string]string, key, value, first string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, saved)
	out[key] = value
	if value == first {
		delete(out, key)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c cronPermChange) onJob(d *croneng.JobDef) {
	follow := c.value == cronPermDefault
	switch c.name {
	case cronPermExecute:
		cronFollow(d, croneng.SettingExec, follow)
		if !follow {
			d.Exec = c.value == "on"
		}
	case cronPermImprove:
		d.Improve = strings.TrimSuffix(c.value, croneng.ImproveOff)
	case cronPermData:
		d.Data = strings.TrimSuffix(c.value, croneng.DataInternal)
	case cronPermStarts:
		d.Outside = c.value == cronOutside
	case cronPermFleet:
		cronFollow(d, croneng.SettingFleet, follow)
		if !follow {
			d.Fleet = c.entries
		}
	default:
		if follow || croneng.JobOnly(c.name) && c.value != croneng.ModeAllow {
			delete(d.Permissions, c.name)
			return
		}
		if d.Permissions == nil {
			d.Permissions = map[string]string{}
		}
		d.Permissions[c.name] = c.value
	}
}

func cronFollow(d *croneng.JobDef, setting string, follow bool) {
	if d.UsesDefault(setting) == follow {
		return
	}
	if follow {
		d.UseDefault = append(d.UseDefault, setting)
		return
	}
	d.UseDefault = slices.DeleteFunc(d.UseDefault, func(s string) bool { return s == setting })
}

func (c cronPermChange) state() string {
	switch {
	case c.name == cronPermFleet && c.value == cronPermDefault:
		return "fleet machines follow the default"
	case c.name == cronPermFleet:
		return "fleet machines: " + strings.Join(c.entries, ", ")
	case c.value == cronPermDefault:
		return c.name + " follows the default"
	}
	return c.name + " " + c.value
}

func parseCronPerm(setting string, values []string, forJob, shell bool) (cronPermChange, error) {
	setting = strings.ToLower(strings.TrimSpace(setting))
	word := ""
	if len(values) == 1 {
		word = strings.ToLower(strings.TrimSpace(values[0]))
	}
	c := cronPermChange{name: setting, value: word}
	follow := forJob && word == cronPermDefault
	cat, isCategory := strings.CutPrefix(setting, cronPermCategory)
	cell, isCell := strings.CutPrefix(setting, cronPermMay)
	switch {
	case isCategory:
		c.name = cat
		mode, err := parseCronMode(cat, word, forJob, shell)
		c.value = mode
		return c, err
	case isCell:
		return parseCronMay(cell, word, forJob)
	case setting == cronPermImprove:
		return c, checkCronWord(setting, word, forJob, shell, croneng.ImproveOff, croneng.ImproveAsk, croneng.ImproveAllow)
	case setting == cronPermData:
		return c, checkCronWord(setting, word, forJob, shell, croneng.DataInternal, croneng.DataExternal)
	case setting == cronPermStarts && forJob:
		return parseCronStarts(word)
	case setting != cronPermExecute && setting != cronPermFleet:
		return c, fmt.Errorf("unknown setting %s", fleetQuote(setting))
	case shell:
		return c, errCronShellJob
	case follow:
		return c, nil
	case setting == cronPermFleet:
		entries, err := cronFleetEntries(values)
		c.value, c.entries = "", entries
		return c, err
	case word == "on" || word == "off":
		return c, nil
	case forJob:
		return c, errors.New("execute is on, off or default")
	}
	return c, errors.New("execute is on or off")
}

func checkCronWord(setting, word string, forJob, shell bool, words ...string) error {
	switch {
	case !forJob:
		return fmt.Errorf("%s is set for one job: /cron job <id> %s %s", setting, setting, strings.Join(words, "|"))
	case shell:
		return errCronImproveShell
	case !slices.Contains(words, word):
		last := len(words) - 1
		return fmt.Errorf("%s is %s or %s", setting, strings.Join(words[:last], ", "), words[last])
	}
	return nil
}

func parseCronStarts(word string) (cronPermChange, error) {
	switch word {
	case cronPermDefault:
		word = cronInside
	case cronInside, cronOutside:
	default:
		return cronPermChange{}, errors.New("a job starts inside or outside the sandbox")
	}
	return cronPermChange{name: cronPermStarts, value: word}, nil
}

func parseCronJobOnly(cat, word string, forJob bool) (string, error) {
	mode, ok := approval.ParseMode(word)
	switch {
	case !forJob:
		return "", fmt.Errorf("%[1]s stays blocked by default and is allowed for one job at a time: /cron job <id> set %[1]s allow", cat)
	case word == cronPermDefault || ok && mode == approval.ModeDeny:
		return croneng.ModeDeny, nil
	case ok && mode == approval.ModeAllow:
		return croneng.ModeAllow, nil
	case ok:
		return "", errCronNoAsk
	}
	return "", fmt.Errorf("%s is allow or deny", cat)
}

func parseCronMode(cat, word string, forJob, shell bool) (string, error) {
	if croneng.JobOnly(cat) {
		return parseCronJobOnly(cat, word, forJob)
	}
	if _, settable := cronFirstModes[cat]; !settable {
		if slices.Contains(approval.Categories, cat) {
			return "", fmt.Errorf("%s stays blocked for every scheduled job and cannot be allowed here", cat)
		}
		return "", fmt.Errorf("no kind of action %s (one of exec, write, destructive, web, send, egress)", fleetQuote(cat))
	}
	if shell && cat != catExec {
		return "", errCronShellJob
	}
	if forJob && word == cronPermDefault {
		return word, nil
	}
	mode, ok := approval.ParseMode(word)
	switch {
	case ok && mode == approval.ModeAsk:
		return "", errCronNoAsk
	case ok:
		return mode.String(), nil
	case forJob:
		return "", fmt.Errorf("%s is allow, deny or default", cat)
	}
	return "", fmt.Errorf("%s is allow or deny", cat)
}

func parseCronMay(cell, word string, forJob bool) (cronPermChange, error) {
	if forJob {
		return cronPermChange{}, errors.New("what your agent may schedule is one setting for every job: /cron defaults agent")
	}
	cell = strings.ReplaceAll(cell, "-", "_")
	if _, known := cronFirstMay[cell]; !known {
		return cronPermChange{}, errors.New("what your agent may schedule is set for host, host-exec, fleet or fleet-exec")
	}
	mode, ok := approval.ParseMode(word)
	if !ok {
		return cronPermChange{}, fmt.Errorf("%s is allow, ask or deny", strings.ReplaceAll(cell, "_", "-"))
	}
	return cronPermChange{name: cronPermMay + cell, value: mode.String()}, nil
}
