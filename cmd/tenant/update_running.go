package main

import (
	"fmt"
	"strings"
)

var runningTenant = processesOf

var startersOf = tasksOf

func restartNotice(old, new string, running, tasks []string) string {
	var b strings.Builder
	if len(running) == 0 {
		fmt.Fprintf(&b, "updated %s -> %s; no process this account can see runs %s, so the new version is what starts next\n", old, new, old)
	} else {
		fmt.Fprintf(&b, "updated %s -> %s; restart Tenant to finish the update. Still running %s:\n", old, new, old)
		for _, p := range running {
			b.WriteString("  " + p + "\n")
		}
	}
	if len(tasks) > 0 {
		b.WriteString("Scheduled tasks that start this binary (`tenant service` installed none of them, so it restarts none):\n")
		for _, t := range tasks {
			b.WriteString("  " + t + "\n")
		}
		b.WriteString("Restart each one: schtasks /End /TN \"<task>\", then schtasks /Run /TN \"<task>\"\n")
	}
	return b.String()
}
