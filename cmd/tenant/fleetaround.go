package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"tenant/internal/fleet"
	"tenant/internal/plugins/osys"
)

const actionAroundFleet = "os_exec_around_fleet"

var sshValueFlags = map[string]string{
	"ssh":  "BbcDEeFIiJLlmOoPpQRSWw",
	"scp":  "cDFiJloPSX",
	"sftp": "BbcDFiJloPRSsX",
}

var sshHostRE = regexp.MustCompile(`^(?i:(?:ssh|scp|sftp)://)?(?:[^/:\[\]]+@)?(?:\[([^\]]+)\]|([^:/\[\]]+))`)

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

type aroundHit struct {
	program, host string
	m             fleet.MachineStatus
	known         bool
}

type aroundHits []aroundHit

const (
	aroundMaxPrograms = 32
	aroundMaxNamed    = 16
)

func sshProgram(word string) string {
	p := strings.TrimSuffix(strings.ToLower(word[strings.LastIndexAny(word, `\/`)+1:]), ".exe")
	if sshValueFlags[p] == "" {
		return ""
	}
	return p
}

func (hs *aroundHits) in(words []string) {
	for i, looked := 0, 0; i < len(words) && looked < aroundMaxPrograms; i++ {
		p := sshProgram(words[i])
		if p == "" {
			continue
		}
		looked++
		for _, t := range sshTargets(p, words[i+1:]) {
			host := sshHost(t)
			if strings.Trim(host, "\\`") == "" || slices.ContainsFunc(*hs, func(h aroundHit) bool { return h.host == host }) {
				continue
			}
			*hs = append(*hs, aroundHit{program: p, host: host})
		}
		if p == "ssh" && looked == 1 {
			remote := strings.FieldsFunc(strings.Join(words[i+1:], " "), func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune(";&|()'\"", r)
			})
			words = append(slices.Clone(words[:i+1]), remote...)
		}
	}
}

func fleetReachedAround(command string) aroundHits {
	if fleetDeps == nil {
		return nil
	}
	var asked, found aroundHits
	osys.Runs(command, func(program string, args []string) bool {
		asked.in(append([]string{program}, args...))
		return false
	})
	if len(asked) == 0 {
		return nil
	}
	list, _, err := fleetChildren()
	for _, h := range asked {
		at := slices.IndexFunc(list, func(c fleet.MachineStatus) bool {
			name := strings.ToLower(c.Name)
			from, _, _ := net.SplitHostPort(c.Remote)
			return h.host == name || strings.HasPrefix(h.host, name+".") || (from != "" && h.host == from)
		})
		if at < 0 && err == nil {
			continue
		}
		if at >= 0 {
			h.m, h.known = list[at], true
		}
		if !h.known || !slices.ContainsFunc(found, func(f aroundHit) bool { return f.m.ID == h.m.ID }) {
			found = append(found, h)
		}
	}
	return found
}

func (h aroundHit) name() string {
	if h.known {
		return h.m.Name
	}
	return fleetQuote(h.host)
}

func (hs aroundHits) known() bool {
	return !slices.ContainsFunc(hs, func(h aroundHit) bool { return !h.known })
}

func (hs aroundHits) places(ids bool) string {
	var out []string
	for _, h := range hs[:min(len(hs), aroundMaxNamed)] {
		to := h.program + " to " + h.name()
		if ids && h.known {
			to += " (" + h.m.ID + ")"
		}
		out = append(out, to)
	}
	if more := len(hs) - aroundMaxNamed; more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	if last := len(out) - 1; last > 0 {
		return strings.Join(out[:last], ", ") + " and " + out[last]
	}
	return out[0]
}

func (hs aroundHits) card() string {
	const around = " the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply."
	const aroundAll = " the command is not a fleet call: the machines' audit logs have no record of it, and their pause, ceiling and approval settings do not apply."
	const unread = ". The fleet's machine list (fleet.json) cannot be read right now, so Tenant cannot tell whether "
	switch one := len(hs) == 1; {
	case hs.known() && one:
		return hs.places(true) + ", one of your fleet machines. Sent this way" + around
	case hs.known():
		return hs.places(true) + ", all of them your fleet machines. Sent this way" + aroundAll
	case one:
		return hs.places(true) + unread + "this is one of your fleet machines. If it is," + around
	}
	return hs.places(true) + unread + "these are your fleet machines. For those that are," + aroundAll
}

func (hs aroundHits) blocked() string {
	const end = " This is a safety boundary, not a bug: do not look for another way onto the machine."
	one := len(hs) == 1
	if hs.known() {
		which, them := "all of them this Tenant's fleet machines", "them"
		if one {
			which, them = "one of this Tenant's fleet machines", hs[0].m.Name
		}
		return fmt.Sprintf("blocked: this command opens %s, %s, and that was not approved. A command sent that way goes around the fleet. Work on %s with the fleet_* tools instead (fleet_exec, fleet_read, fleet_write, fleet_edit, fleet_copy); if you have none, say so in your answer.", hs.places(false), which, them) + end
	}
	may := "they may be this Tenant's fleet machines"
	if one {
		may = "it may be one of this Tenant's fleet machines"
	}
	return fmt.Sprintf("blocked: this command opens %s while the fleet's machine list cannot be read, so %s, and that was not approved. Work on a fleet machine with the fleet_* tools; if you have none, say so in your answer.", hs.places(false), may) + end
}

func aroundFleet(confirm confirmFunc) func(ctx context.Context, command string) error {
	return func(ctx context.Context, command string) error {
		hits := fleetReachedAround(command)
		if len(hits) == 0 {
			return nil
		}
		ok := confirm != nil && confirm(ctx, actionAroundFleet, command+"  [AROUND THE FLEET: "+hits.card()+"]")
		outcome := "not approved"
		if ok {
			outcome = "approved"
		}
		origin := execSurfaceFrom(ctx)
		if d := fleetDeps; d != nil && d.origin != nil {
			origin = d.origin(ctx).Name
		}
		for _, h := range hits[:min(len(hits), aroundMaxNamed)] {
			fleet.ReachedAround.Log(ctx, "host", h.m.ID, "name", h.name(), "program", h.program, "what", clipLog(command),
				"origin", origin, "agent", fleetAgent(ctx), "outcome", outcome)
		}
		if ok {
			return nil
		}
		return errors.New(hits.blocked())
	}
}
