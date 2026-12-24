package main

import (
	"context"
	"strings"

	"tenant/internal/approval"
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
