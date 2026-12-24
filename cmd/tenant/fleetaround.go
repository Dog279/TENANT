package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"

	"tenant/internal/fleet"
	"tenant/internal/plugins/osys"
)

const actionAroundFleet = "os_exec_around_fleet"

var sshValueFlags = map[string]string{
	"ssh":  "BbcDEeFIiJLlmOoPpQRSWw",
	"scp":  "cDFiJloPSX",
	"sftp": "BbcDFiJloPRSsX",
}

var sshHostRE = regexp.MustCompile(`^(?i:(?:ssh|scp|sftp)://)?(?:[^@/:\[\]]+@)?(?:\[([^\]]+)\]|([^:/\[\]]+))`)

func sshHost(word string) string {
	m := sshHostRE.FindStringSubmatch(word)
	if m == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(cmp.Or(m[1], m[2]), "."))
}

func sshOption(value string) []string {
	kv := strings.FieldsFunc(value, func(r rune) bool { return r == '=' || r == ' ' })
	if len(kv) == 2 && (strings.EqualFold(kv[0], "hostname") || strings.EqualFold(kv[0], "proxyjump")) {
		return strings.Split(kv[1], ",")
	}
	return nil
}

func sshTargets(program string, args []string) []string {
	takes := sshValueFlags[program]
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || a[0] != '-' {
			if program == "scp" && !strings.Contains(a, ":") {
				continue
			}
			if out = append(out, a); program != "scp" {
				return out
			}
			continue
		}
		at := strings.IndexAny(a[1:], takes)
		if at < 0 {
			continue
		}
		flag, value := a[at+1], a[at+2:]
		if value == "" && i+1 < len(args) {
			i++
			value = args[i]
		}
		switch flag {
		case 'J':
			out = append(out, strings.Split(value, ",")...)
		case 'o':
			out = append(out, sshOption(value)...)
		}
	}
	return out
}

func fleetAt(host string) (fleet.MachineStatus, bool, error) {
	list, _, err := fleetChildren()
	for _, c := range list {
		name := strings.ToLower(c.Name)
		from, _, _ := net.SplitHostPort(c.Remote)
		if host == name || strings.HasPrefix(host, name+".") || (from != "" && host == from) {
			return c, true, nil
		}
	}
	return fleet.MachineStatus{}, false, err
}

type aroundHit struct {
	program, host string
	m             fleet.MachineStatus
	known         bool
}

func sshProgram(word string) string {
	p := strings.TrimSuffix(strings.ToLower(word[strings.LastIndexAny(word, `\/`)+1:]), ".exe")
	if sshValueFlags[p] == "" {
		return ""
	}
	return p
}

func (h *aroundHit) in(words []string) bool {
	for i, w := range words {
		p := sshProgram(w)
		if p == "" {
			continue
		}
		for _, t := range sshTargets(p, words[i+1:]) {
			host := sshHost(t)
			if host == "" {
				continue
			}
			if m, ok, err := fleetAt(host); ok || err != nil {
				*h = aroundHit{program: p, host: host, m: m, known: ok}
				return true
			}
		}
		return false
	}
	return false
}

func fleetReachedAround(command string) (aroundHit, bool) {
	if fleetDeps == nil {
		return aroundHit{}, false
	}
	hit := &aroundHit{}
	found := osys.Runs(command, func(program string, args []string) bool {
		return hit.in(append([]string{program}, args...))
	})
	return *hit, found
}

func (h aroundHit) card() string {
	if h.known {
		return fmt.Sprintf("%s to %s (%s), one of your fleet machines. Sent this way the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply.", h.program, h.m.Name, h.m.ID)
	}
	return fmt.Sprintf("%s to %s. The fleet's machine list (fleet.json) cannot be read right now, so Tenant cannot tell whether this is one of your fleet machines. If it is, the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply.", h.program, fleetQuote(h.host))
}

func (h aroundHit) blocked() string {
	const end = " This is a safety boundary, not a bug: do not look for another way onto the machine."
	if h.known {
		return fmt.Sprintf("blocked: this command opens %s to %s, one of this Tenant's fleet machines, and that was not approved. A command sent that way goes around the fleet. Work on %s with the fleet_* tools instead (fleet_exec, fleet_read, fleet_write, fleet_edit, fleet_copy); if you have none, say so in your answer.", h.program, h.m.Name, h.m.Name) + end
	}
	return fmt.Sprintf("blocked: this command opens %s to %s while the fleet's machine list cannot be read, so it may be one of this Tenant's fleet machines, and that was not approved. Work on a fleet machine with the fleet_* tools; if you have none, say so in your answer.", h.program, fleetQuote(h.host)) + end
}

func aroundFleet(confirm confirmFunc) func(ctx context.Context, command string) error {
	return func(ctx context.Context, command string) error {
		hit, found := fleetReachedAround(command)
		if !found {
			return nil
		}
		ok := confirm != nil && confirm(ctx, actionAroundFleet, command+"  [AROUND THE FLEET: "+hit.card()+"]")
		name, outcome := hit.m.Name, "not approved"
		if !hit.known {
			name = fleetQuote(hit.host)
		}
		if ok {
			outcome = "approved"
		}
		origin := execSurfaceFrom(ctx)
		if d := fleetDeps; d != nil && d.origin != nil {
			origin = d.origin(ctx).Name
		}
		fleet.ReachedAround.Log(ctx, "host", hit.m.ID, "name", name, "program", hit.program, "what", clipLog(command),
			"origin", origin, "agent", fleetAgent(ctx), "outcome", outcome)
		if ok {
			return nil
		}
		return errors.New(hit.blocked())
	}
}
