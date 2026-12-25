package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	croneng "tenant/internal/cron"
	"tenant/internal/logs/catalog"
	cronp "tenant/internal/plugins/cron"
)

func cronTextFits(tooLong string) error {
	if tooLong == "" {
		return nil
	}
	return jobPlaceError("the job's " + tooLong)
}

func (m *cronManager) changeJob(ctx context.Context, id string, e cronp.Edit, surface string, checks ...func(croneng.Job) error) (j croneng.Job, what []string, err error) {
	e.Exec, e.Fleet = nil, nil
	was, err := m.job(id)
	if err != nil {
		return croneng.Job{}, nil, err
	}
	if was.Machine != "" && e.Prompt != nil {
		others := slices.DeleteFunc(m.engine.List(), func(have croneng.Job) bool { return have.ID == id })
		if _, err := machineForJob(&croneng.AddSpec{Machine: was.Machine, Kind: was.KindOf(), Prompt: *e.Prompt}, others); err != nil {
			return croneng.Job{}, nil, err
		}
	}
	if err := cronTextFits(e.TooLong()); err != nil {
		return croneng.Job{}, nil, err
	}
	j, err = m.engine.Update(id, func(d *croneng.JobDef) error {
		if what = cronApplyEdit(d, e); len(what) == 0 {
			return errCronPermSame
		}
		return nil
	}, checks...)
	if errors.Is(err, errCronPermSame) {
		return was, nil, nil
	}
	if err != nil {
		return croneng.Job{}, nil, err
	}
	_ = catalog.ScheduledJobChanged.Audit(ctx, "job", j.Label(), "id", j.ID, "state", "edited ("+strings.Join(what, ", ")+")",
		"actor", actorOperator, "surface", surface)
	m.jobs.kick()
	return j, what, nil
}

func (a tuiCron) CronEdit(id, field, text string) (string, error) {
	text = strings.TrimSpace(text)
	if id == "" || text == "" {
		return "", errors.New(cronEditUsage)
	}
	var e cronp.Edit
	switch field {
	case "prompt":
		e.Prompt = &text
	case "schedule":
		e.Spec = &text
	case "tz":
		if strings.EqualFold(text, cronPermDefault) {
			text = ""
		}
		e.TZ = &text
	case "name":
		if strings.EqualFold(text, cronPermNone) {
			text = ""
		}
		e.Name = &text
	default:
		return "", errors.New(cronEditUsage)
	}
	j, what, err := a.m.changeJob(context.Background(), id, e, surfaceTUI)
	switch {
	case err != nil:
		return "", err
	case len(what) == 0:
		return "cron: " + id + " already has that, nothing changed", nil
	}
	return fmt.Sprintf("cron: %s %s changed — next run %s", id, strings.Join(what, ", "), cmp.Or(tuiChangedView(j).NextRun, "-")), nil
}
