package main

import (
	croneng "tenant/internal/cron"
)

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
