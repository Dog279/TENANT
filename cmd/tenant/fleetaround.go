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

const sshCut = "\x00"

var (
	sshBraces = regexp.MustCompile(`\$\{(\w*)[^{}]*\}`)
	sshByPath = regexp.MustCompile(`(?i)[\\/](?:ssh|scp|sftp)(?:\.exe)?(?:["'\s]|$)`)
)

type sshText struct {
	text  strings.Builder
	tick  bool
	depth int
}

func sshUncut(command string) []string {
	stack, inner := []*sshText{{}}, []string(nil)
	leave := func() {
		last := len(stack) - 1
		inner, stack = append(inner, stack[last].text.String()), stack[:last]
		stack[last-1].text.WriteString(sshCut)
	}
	for i := 0; i < len(command); i++ {
		ch, rest, top := command[i], command[i+1:], stack[len(stack)-1]
		within := len(stack) > 1 && !top.tick
		switch {
		case ch == '`' && top.tick, ch == ')' && within && top.depth == 0:
			leave()
			continue
		case (ch == '`' || ch == '\\') && strings.HasPrefix(strings.TrimPrefix(rest, "\r"), "\n"):
			ch = ' '
			i += strings.IndexByte(rest, '\n') + 1
		case ch == '`':
			stack = append(stack, &sshText{tick: true})
			continue
		case strings.IndexByte("$<>", ch) >= 0 && strings.HasPrefix(rest, "("):
			stack = append(stack, &sshText{})
			i++
			continue
		case ch == '(' && within:
			top.depth++
		case ch == ')' && within:
			top.depth--
		}
		top.text.WriteByte(ch)
	}
	for last := len(stack) - 1; last > 0; last-- {
		if !stack[last].tick {
			leave()
			continue
		}
		stack[last-1].text.WriteString("`" + stack[last].text.String())
		stack = stack[:last]
	}
	texts := append([]string{stack[0].text.String()}, inner...)
	for i, t := range texts {
		texts[i] = sshBraces.ReplaceAllString(t, "$$${1}")
	}
	return texts
}

func sshWord(word string) string {
	m := sshHostRE.FindStringSubmatch(word)
	if m == nil {
		return ""
	}
	return cmp.Or(m[1], m[2])
}

func sshHost(word string) string { return strings.ToLower(strings.TrimSuffix(sshWord(word), ".")) }

func sshOption(value string) (hosts []string, own bool) {
	value = strings.TrimSpace(value)
	at := strings.IndexAny(value, "= \t")
	if at < 0 {
		return nil, isSSHCut(value)
	}
	if isSSHCut(value[:at]) {
		return nil, true
	}
	v := strings.Trim(value[at:], "= \t\"")
	switch strings.ToLower(strings.Trim(value[:at], "\"")) {
	case "hostname", "proxyjump":
		return strings.Split(v, ","), false
	case "proxycommand":
		return nil, !strings.EqualFold(v, "none")
	}
	return nil, false
}

func sshTargets(program string, args []string) (out []string, own bool) {
	takes, dest := sshValueFlags[program], false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || a[0] != '-' {
			if program == "scp" && !strings.Contains(a, ":") {
				continue
			}
			if dest {
				return out, own
			}
			out, dest = append(out, a), program == "ssh"
			if program == "sftp" {
				return out, own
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
		case 'F':
			own = own || !strings.EqualFold(value, "none")
		case 'J':
			out = append(out, strings.Split(value, ",")...)
		case 'o':
			hosts, brings := sshOption(value)
			out, own = append(out, hosts...), own || brings
		}
	}
	return out, own
}

type aroundHit struct {
	program, host, word string
	own, alias          bool
	why                 string
	m                   fleet.MachineStatus
	known               bool
}

type aroundHits []aroundHit

func isSSHCut(word string) bool { return strings.Contains(word, sshCut) }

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

func (hs *aroundHits) in(words []string, whole bool) {
	for i, looked := 0, 0; i < len(words) && looked < aroundMaxPrograms; i++ {
		p := sshProgram(words[i])
		if p == "" {
			continue
		}
		looked++
		targets, own := sshTargets(p, words[i+1:])
		targets = slices.DeleteFunc(targets, func(t string) bool {
			host := sshHost(t)
			return strings.Trim(host, "\\`$") == "" || (!whole && strings.ContainsAny(host, "`@"))
		})
		starts := whole && looked == 1 && (i == 0 || words[0] == "sshpass")
		if len(targets) == 0 && starts && (own || slices.ContainsFunc(words[i+1:], isSSHCut)) {
			targets = []string{sshCut}
		}
		for _, t := range targets {
			hit := aroundHit{program: p, host: sshHost(t)}
			if looked == 1 {
				hit.word, hit.own = sshWord(t), own
			}
			if (isSSHCut(hit.host) && !starts && !hit.own) || slices.ContainsFunc(*hs, func(h aroundHit) bool {
				return h.host == hit.host && h.word == hit.word && h.own == hit.own
			}) {
				continue
			}
			*hs = append(*hs, hit)
		}
		if p == "ssh" && looked == 1 {
			remote := strings.FieldsFunc(strings.Join(words[i+1:], " "), func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune(";&|()'\"", r)
			})
			words = append(slices.Clone(words[:i+1]), remote...)
		}
	}
}

func fleetAt(list []fleet.MachineStatus, host string) int {
	return slices.IndexFunc(list, func(c fleet.MachineStatus) bool {
		name := strings.ToLower(c.Name)
		from, _, _ := net.SplitHostPort(c.Remote)
		return host == name || strings.HasPrefix(host, name+".") || (from != "" && host == from)
	})
}

func (hs *aroundHits) add(h aroundHit) {
	if !slices.ContainsFunc(*hs, func(f aroundHit) bool {
		return f.known == h.known && f.m.ID == h.m.ID && (h.known || f.host == h.host)
	}) {
		*hs = append(*hs, h)
	}
}

func sshAsked(command string) (asked aroundHits) {
	scan := func(text string, whole bool) {
		osys.Runs(text, func(program string, args []string) bool {
			asked.in(append([]string{program}, args...), whole)
			return false
		})
	}
	texts := sshUncut(command)
	for _, text := range texts {
		scan(text, true)
	}
	if texts[0] != command {
		scan(command, false)
	}
	return asked
}

func fleetReachedAround(ctx context.Context, command string) aroundHits {
	d := fleetDeps
	if d == nil {
		return nil
	}
	asked, found := sshAsked(command), aroundHits(nil)
	if len(asked) == 0 {
		return nil
	}
	list, _, err := fleetChildren()
	if err == nil && len(list) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sshLookupTime)
	defer cancel()
	look := &sshLookup{goes: d.sshGoes, said: map[string]sshRoute{}, left: sshLookupMax, path: sshByPath.MatchString(command)}
	for _, h := range asked {
		hosts, sure := []string{h.host}, true
		if err == nil && h.word != "" && !h.own && fleetAt(list, h.host) < 0 {
			var names []string
			names, sure = look.names(ctx, h.word)
			hosts = append(hosts, names...)
		}
		known := false
		for i, host := range hosts {
			if at := fleetAt(list, host); at >= 0 {
				k := h
				k.m, k.known, k.alias, known = list[at], true, i > 0, true
				found.add(k)
			}
		}
		switch {
		case known:
			continue
		case err != nil:
			h.why = aroundNoList
		case h.own:
			h.why = aroundOwn
		case !sure:
			h.why = aroundNoAnswer
		case isSSHCut(h.host):
			h.why = aroundCut
		default:
			continue
		}
		if isSSHCut(h.host) {
			h.host = sshCut
		}
		found.add(h)
	}
	return found
}

func (h aroundHit) name() string {
	if h.known {
		return h.m.Name
	}
	if isSSHCut(h.host) {
		return "a destination Tenant cannot read"
	}
	return fleetQuote(h.host)
}

func (hs aroundHits) known() bool {
	return !slices.ContainsFunc(hs, func(h aroundHit) bool { return !h.known })
}

const (
	aroundNoList   = "list"
	aroundOwn      = "own"
	aroundNoAnswer = "answer"
	aroundCut      = "cut"
)

func aroundUnsure(why string) (card, blocked string) {
	switch why {
	case aroundOwn:
		return "The command brings ssh settings of its own (-F or ProxyCommand), which Tenant does not read", "with ssh settings of its own (-F or ProxyCommand)"
	case aroundNoAnswer:
		return "Tenant could not find out from ssh (ssh -G) where this goes", "and ssh did not say where that goes"
	case aroundCut:
		return "The command works it out only when it runs", "because the command works it out only when it runs"
	}
	return "The fleet's machine list (fleet.json) cannot be read right now", "while the fleet's machine list cannot be read"
}

func (hs aroundHits) why() (card, blocked string) {
	at := slices.IndexFunc(hs, func(h aroundHit) bool { return !h.known })
	if at < 0 {
		return "", ""
	}
	return aroundUnsure(hs[at].why)
}

func (hs aroundHits) untold() string {
	card, _ := hs.why()
	return ". " + card + ", so Tenant cannot tell whether "
}

func (hs aroundHits) unsure() string {
	_, how := hs.why()
	switch {
	case how == "":
		return ""
	case len(hs) == 1:
		return " " + how + ", so it may be one of this Tenant's fleet machines"
	}
	return " " + how + ", so they may be this Tenant's fleet machines"
}

func (hs aroundHits) places(ids bool) string {
	var out []string
	for _, h := range hs[:min(len(hs), aroundMaxNamed)] {
		to := h.program + " to " + h.name()
		var in []string
		if ids && h.known {
			in = append(in, h.m.ID)
		}
		if h.alias {
			in = append(in, fleetQuote(h.word)+" in the ssh configuration")
		}
		if len(in) > 0 {
			to += " (" + strings.Join(in, ", ") + ")"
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
	switch one := len(hs) == 1; {
	case hs.known() && one:
		return hs.places(true) + ", one of your fleet machines. Sent this way" + around
	case hs.known():
		return hs.places(true) + ", all of them your fleet machines. Sent this way" + aroundAll
	case one:
		return hs.places(true) + hs.untold() + "this is one of your fleet machines. If it is," + around
	}
	return hs.places(true) + hs.untold() + "all of these are your fleet machines. For those that are," + aroundAll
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
	return fmt.Sprintf("blocked: this command opens %s%s, and that was not approved. Work on a fleet machine with the fleet_* tools; if you have none, say so in your answer.", hs.places(false), hs.unsure()) + end
}

func aroundFleet(confirm confirmFunc) func(ctx context.Context, command string) error {
	return func(ctx context.Context, command string) error {
		hits := fleetReachedAround(ctx, command)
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
