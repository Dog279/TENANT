package main

import (
	"os/user"
	"slices"
	"strings"

	"tenant/internal/dashboard"
)

func newSafetyFacts() func() dashboard.SafetyFacts {
	return func() dashboard.SafetyFacts {
		boxed := execSandboxed()
		return dashboard.SafetyFacts{Account: runAs(), System: runsAsSystem(), Sandboxed: boxed, Unconfined: unconfinedSurfaces(),
			SandboxDown: boxed && sandboxDown("restricted") != nil}
	}
}

func execSandboxed() bool {
	p := resolveExecProfile(surfaceLocal, "", "", "")
	return p.Backend == "restricted" && p.Policy.Enforce
}

func unconfinedSurfaces() []string {
	var out []string
	for _, s := range execSurfaces {
		p := resolveExecProfile(s, "", "", "")
		if s == surfaceLocal || (p.Backend != "host" && p.Policy.Enforce) {
			continue
		}
		name := surfaceLabel(s)
		if s == surfaceCronExec || s == surfaceCronShell {
			name = "scheduled jobs"
		}
		out = append(out, name)
	}
	return slices.Compact(out)
}

func runsAsSystem() bool {
	u, err := user.Current()
	return err == nil && (u.Uid == "S-1-5-18" || strings.EqualFold(u.Username, `NT AUTHORITY\SYSTEM`))
}
