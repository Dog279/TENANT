package main

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"tenant/internal/approval"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/fleet"
	cronp "tenant/internal/plugins/cron"
)

func (a dashCron) Permissions() dashboard.CronPermsView {
	perms, err := a.m.perms("")
	if err != nil {
		return dashboard.CronPermsView{Err: err}
	}
	choices, err := dashCronChoices()
	v := dashboard.CronPermsView{Agent: make(map[string]string, len(perms.May)), Choices: choices, FleetErr: err}
	settings, reach := dashCronSettings(perms.Rows, false)
	v.Settings = settings
	if reach != nil {
		v.Fleet = *reach
	}
	for _, r := range perms.May {
		v.Agent[r.Setting] = r.Value
	}
	return v
}

func dashCronSettings(rows []cronPermRow, forJob bool) (settings []dashboard.CronSetting, reach *dashboard.CronFleetView) {
	for _, r := range rows {
		if r.Setting == cronPermFleet {
			reach = &dashboard.CronFleetView{Own: r.Own}
			for _, t := range r.Targets {
				reach.Targets = append(reach.Targets, dashboard.CronTarget{ID: t.Entry, Name: t.Name, Group: t.Group, Gone: t.Gone})
			}
			continue
		}
		st := dashboard.CronSetting{Key: r.Setting, Mode: croneng.ModeDeny, Fixed: r.Fixed}
		if r.Setting == cronPermStarts {
			st.Title = "Starts"
		}
		if r.Value == croneng.ModeAllow || r.Value == cronOutside || r.Setting == cronPermExecute && r.Value == "on" {
			st.Mode = croneng.ModeAllow
		}
		if cat, ok := strings.CutPrefix(r.Setting, cronPermCategory); ok {
			st.Title, st.Can = approval.CategoryPlain[cat].Title, approval.CategoryPlain[cat].Can
		}
		if r.Own {
			st.Own = st.Mode
		}
		st.JobOnly = forJob && (r.Setting == cronPermStarts || croneng.JobOnly(strings.TrimPrefix(r.Setting, cronPermCategory)))
		settings = append(settings, st)
	}
	return settings, reach
}

func dashCronChoices() ([]dashboard.CronTarget, error) {
	machines, _, err := fleetChildren()
	if err != nil {
		return nil, err
	}
	groups, err := defaultFleet.Groups()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(machines, func(a, b fleet.MachineStatus) int { return cmp.Compare(a.Name, b.Name) })
	out := make([]dashboard.CronTarget, 0, len(machines)+len(groups))
	for _, m := range machines {
		out = append(out, dashboard.CronTarget{ID: m.ID, Name: fleetName(m.Name)})
	}
	for _, g := range groups {
		out = append(out, dashboard.CronTarget{ID: cronGroupRef + g.Name, Name: g.Name, Group: true})
	}
	return out, nil
}

func (a dashCron) Edit(id string, e dashboard.CronJobEdit) error {
	_, _, err := a.m.changeJob(context.Background(), id, cronp.Edit{Name: e.Name, Spec: e.Spec, Prompt: e.Prompt, TZ: e.TZ}, surfaceDashboard)
	return dashPlaceError(err)
}

func (a dashCron) SetPermission(job, key, mode string) error {
	if key == dashboard.CronKeyChanges {
		switch mode {
		case croneng.ModeAllow:
			mode = "on"
		case croneng.ModeDeny:
			mode = "off"
		}
	}
	if key == dashboard.CronKeyStarts {
		switch mode {
		case croneng.ModeAllow:
			mode = cronOutside
		case croneng.ModeDeny:
			mode = cronInside
		}
	}
	return a.m.setPerm(job, key, []string{mode}, surfaceDashboard)
}

func (a dashCron) UseDefault(job, key string) error {
	if key == "" {
		return a.m.resetPerms(job, surfaceDashboard)
	}
	return a.m.setPerm(job, key, []string{cronPermDefault}, surfaceDashboard)
}

func (a dashCron) SetFleet(job string, targets []string) error {
	if len(targets) == 0 {
		targets = []string{cronPermNone}
	}
	return a.m.setPerm(job, cronPermFleet, targets, surfaceDashboard)
}

func (a dashCron) SetAgentRule(key, mode string) error {
	return a.m.setPerm("", key, []string{mode}, surfaceDashboard)
}

func dashCronSpec(s dashboard.CronAddSpec) (croneng.AddSpec, error) {
	spec := croneng.AddSpec{Name: s.Name, Spec: s.Spec, Prompt: s.Prompt, Enabled: true, Kind: s.Kind, TZ: s.TZ, Machine: s.Machine, Permissions: map[string]string{}}
	if s.Kind == croneng.KindShell || s.Kind == "" && s.Machine != "" {
		if mode, ok := s.Set[dashboard.CronKeyRun]; ok {
			spec.Permissions[catExec] = mode
		}
		return spec, nil
	}
	for key, mode := range s.Set {
		if cat, ok := strings.CutPrefix(key, cronPermCategory); ok {
			spec.Permissions[cat] = mode
		}
	}
	if mode, own := s.Set[dashboard.CronKeyChanges]; own {
		spec.Exec = mode == croneng.ModeAllow
	} else {
		spec.UseDefault = append(spec.UseDefault, croneng.SettingExec)
	}
	if !s.OwnFleet {
		spec.UseDefault = append(spec.UseDefault, croneng.SettingFleet)
		return spec, nil
	}
	entries, err := cronFleetEntries(s.Fleet)
	spec.Fleet = entries
	return spec, err
}
