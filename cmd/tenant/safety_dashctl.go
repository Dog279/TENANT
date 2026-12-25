package main

import (
	"os/user"
	"strings"

	"tenant/internal/dashboard"
)

func newSafetyFacts() func() dashboard.SafetyFacts {
	return func() dashboard.SafetyFacts {
		boxed := execSandboxed()
		return dashboard.SafetyFacts{Account: runAs(), System: runsAsSystem(), Sandboxed: boxed,
			SandboxDown: boxed && sandboxDown("restricted") != nil}
	}
}

func execSandboxed() bool {
	p := resolveExecProfile(surfaceLocal, "", "", "")
	return p.Backend == "restricted" && p.Policy.Enforce
}

func runsAsSystem() bool {
	u, err := user.Current()
	return err == nil && (u.Uid == "S-1-5-18" || strings.EqualFold(u.Username, `NT AUTHORITY\SYSTEM`))
}
