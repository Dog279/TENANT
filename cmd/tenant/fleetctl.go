package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	xterm "github.com/charmbracelet/x/term"
	"github.com/mattn/go-isatty"

	"tenant/internal/approval"
	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/logs/catalog"
	"tenant/internal/secrets"
	"tenant/internal/tui"
)

func fleetQuote(s string) string { return fleetQuoteN(s, 64) }

func fleetSaid(s string) string { return fleetQuoteN(s, 512) }

func fleetQuoteN(s string, most int) string {
	cut := len(s) > utf8.UTFMax*most
	if cut {
		s = s[:utf8.UTFMax*most]
	}
	if r := []rune(s); len(r) > most {
		s, cut = string(r[:most]), true
	}
	q := strconv.QuoteToASCII(s)
	if cut {
		q += "..."
	}
	return q
}

func fleetName(s string) string {
	plain := s != "" && len(s) <= 63
	for i := 0; plain && i < len(s); i++ {
		c := s[i]
		plain = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || i > 0 && (c == '.' || c == '-' || c == '_')
	}
	if plain {
		return s
	}
	return fleetQuote(s)
}

func fleetTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func reportedLines(r fleet.Reported, indent string) []string {
	out := []string{indent + "Reported by the machine (its own words; the master has not checked them):"}
	for _, kv := range [][2]string{{"os", r.OS}, {"user", r.User}, {"version", r.Version}, {"sandbox", r.Sandbox}, {"ceiling", r.Ceiling}} {
		out = append(out, fmt.Sprintf("%s  %-9s %s", indent, kv[0], fleetQuote(kv[1])))
	}
	return out
}

func schemeLines(s approval.Scheme, indent string, catNote func(cat, mode string) string, ruleNote func(pattern, mode string) string) []string {
	var out []string
	modes := approval.SavedModes(s.Permissions)
	for _, c := range approval.Categories {
		mode, note := modes[c].String(), ""
		if catNote != nil {
			note = catNote(c, mode)
		}
		out = append(out, strings.TrimRight(fmt.Sprintf("%s%-12s %-5s  %s", indent, c, mode, note), " "))
	}
	if len(s.ToolRules) == 0 {
		return append(out, indent+"tool rules: none")
	}
	out = append(out, indent+"tool rules (checked before the category):")
	for _, p := range slices.Sorted(maps.Keys(s.ToolRules)) {
		note := ""
		if ruleNote != nil {
			note = ruleNote(p, s.ToolRules[p])
		}
		out = append(out, strings.TrimRight(fmt.Sprintf("%s  %-40s %-5s  %s", indent, fleetRule(p), s.ToolRules[p], note), " "))
	}
	return out
}

func fleetRule(p string) string {
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] > 0x7e {
			return fleetQuote(p)
		}
	}
	return p
}

type fleetOps struct {
	cfgDir  string
	dataDir string
	store   *fleet.Store
	surface string
	by      string
	shown   string
	schemes func() (*approval.Fleet, error)
	local   func() (approval.Scheme, error)
}

func (o fleetOps) find(ref string) (fleet.Machine, error) {
	m, err := o.store.ByName(ref)
	if errors.Is(err, fleet.ErrUnknown) {
		return o.store.Machine(ref)
	}
	return m, err
}

func (o fleetOps) machine(ref string) (fleet.Machine, error) {
	m, err := o.find(ref)
	if errors.Is(err, fleet.ErrUnknown) {
		return fleet.Machine{}, fmt.Errorf("no machine %s in this fleet (tenant fleet list)", fleetQuote(ref))
	}
	return m, err
}

type fleetPreview struct {
	Scheme     approval.Scheme
	Kept       bool
	Master     map[string]approval.Mode
	Defaults   map[string]string
	FleetRules map[string]string
	Groups     []approval.Group
	Set        map[string]string
}

func parseSet(pairs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range pairs {
		cat, mode, ok := strings.Cut(p, "=")
		cat = strings.ToLower(strings.TrimSpace(cat))
		m, valid := approval.ParseMode(strings.TrimSpace(mode))
		if !ok || !valid || !slices.Contains(approval.Categories, cat) {
			return nil, fmt.Errorf("%s is not category=mode: a category is one of %s, a mode ask, allow or deny",
				fleetQuote(p), strings.Join(approval.Categories, ", "))
		}
		out[cat] = m.String()
	}
	return out, nil
}

func (o fleetOps) preview(m fleet.Machine, set map[string]string) (*approval.Fleet, fleetPreview, error) {
	p := fleetPreview{Set: set}
	f, err := o.schemes()
	if err != nil {
		return nil, p, err
	}
	local, err := o.local()
	if err != nil {
		return nil, p, err
	}
	p.Master, p.FleetRules = approval.SavedModes(local.Permissions), f.Rules().Snapshot()
	if kept, err := f.Scheme(m.ID); err == nil {
		p.Scheme, p.Kept = kept, true
	} else if p.Scheme, err = f.Fresh(m.ID, local); err != nil {
		return nil, p, err
	} else {
		p.Defaults, _ = f.Defaults()
		p.Groups, _ = f.GroupsOf(m.ID)
	}
	for cat, mode := range set {
		p.Scheme.Permissions[cat] = mode
	}
	return f, p, nil
}

func (o fleetOps) actor() string {
	if o.surface == surfaceEnrollCode {
		return actorTenant
	}
	return actorOperator
}

func (o fleetOps) audit(m fleet.Machine, change, detail string) {
	_ = catalog.FleetMachineChanged.Audit(context.Background(), "name", m.Name, "machine", m.ID, "change", change, "detail", detail,
		"actor", o.actor(), "surface", o.surface)
	if change != "initialised" {
		_ = fleet.MachineChanged.Audit(context.Background(), "name", m.Name, "machine", m.ID, "change", change, "detail", detail, "surface", o.surface)
	}
}

func (o fleetOps) confirmMachine(ref, code string, set map[string]string) (fleet.Machine, fleetPreview, error) {
	m, err := o.machine(ref)
	if err != nil {
		return m, fleetPreview{}, err
	}
	refuse := func(err error) (fleet.Machine, fleetPreview, error) {
		reason := err.Error()
		if o.by != "" {
			reason += "; asked by " + o.by
		}
		_ = catalog.FleetConfirmRefused.Audit(context.Background(), "name", m.Name, "machine", m.ID, "reason", reason,
			"actor", o.actor(), "surface", o.surface)
		_ = fleet.ConfirmRefused.Audit(context.Background(), "name", m.Name, "machine", m.ID, "reason", reason, "surface", o.surface)
		return m, fleetPreview{}, err
	}
	if m.State != fleet.StatePending {
		return refuse(fmt.Errorf("%s is %s, not waiting for confirmation", fleetName(m.Name), m.State))
	}
	id, err := fleetIdentity(o.cfgDir)
	if err != nil {
		return m, fleetPreview{}, err
	}
	code = strings.Join(strings.Fields(code), "")
	if subtle.ConstantTimeCompare([]byte(fleet.ConfirmCode(id.Fingerprint, m.Fingerprint)), []byte(code)) != 1 {
		return refuse(fleet.ErrWrongCode)
	}
	f, p, err := o.preview(m, set)
	if err != nil {
		return m, p, err
	}
	if o.shown != "" && schemeShown(p.Scheme) != o.shown {
		return refuse(errors.New("what this machine would start with changed since the screen you read (a default, a fleet rule or one of its groups was edited): look at it again, then confirm"))
	}
	if err := f.Put(m.ID, p.Scheme); err != nil {
		return m, p, err
	}
	got, err := o.store.Confirm(id.Fingerprint, m.ID, code)
	if err != nil {
		if !p.Kept {
			f.Delete(m.ID)
		}
		return refuse(err)
	}
	inventory := ""
	if err := markInventory(o.dataDir, got.ID); err != nil {
		inventory = "; its inventory was not recorded: " + err.Error()
	}
	detail, _ := json.Marshal(struct {
		Reported fleet.Reported    `json:"reported_by_the_machine"`
		Set      map[string]string `json:"set_by_the_operator,omitempty"`
		Kept     bool              `json:"scheme_kept_with_the_id,omitempty"`
		By       string            `json:"asked_by,omitempty"`
		Defaults map[string]string `json:"fleet_defaults,omitempty"`
		Groups   []string          `json:"groups_laid,omitempty"`
	}{got.Reported, set, p.Kept, o.by, p.Defaults, groupNames(p.Groups)})
	o.audit(got, "confirmed", string(detail)+inventory)
	return got, p, nil
}

func (o fleetOps) revoke(ref string, deleteScheme bool) (fleet.Machine, error) {
	m, err := o.machine(ref)
	if err != nil {
		return m, err
	}
	if err := o.store.Revoke(m.ID); err != nil {
		return m, err
	}
	if !deleteScheme {
		o.audit(m, "revoked", "its approval scheme is kept under its id")
		return m, nil
	}
	f, err := o.schemes()
	if err != nil {
		return m, fmt.Errorf("%s is revoked, but its approval scheme was not deleted: %w", fleetName(m.Name), err)
	}
	f.Delete(m.ID)
	groups, groupsErr := f.LeaveGroups(m.ID)
	if err := o.store.Remove(m.ID); err != nil {
		return m, fmt.Errorf("%s is revoked, but its record was not removed: %w", fleetName(m.Name), err)
	}
	memory, err := removeFleetMemory(o.cfgDir, o.dataDir, m.ID, "")
	switch {
	case groupsErr != nil:
		memory = "it is still listed in the groups, which can't be read; " + memory
	case len(groups) > 0:
		memory = "it left group(s) " + strings.Join(groups, ", ") + "; " + memory
	}
	if err != nil {
		o.audit(m, "removed", "revoked; its record and approval scheme are deleted; its memory was not: "+err.Error())
		return m, fmt.Errorf("%s is revoked and its record and approval scheme are deleted, but its memory was not: %w", fleetName(m.Name), err)
	}
	o.audit(m, "removed", "revoked; its record and approval scheme are deleted; "+memory)
	if groupsErr != nil {
		return m, fmt.Errorf("%s is revoked and its record and approval scheme are deleted, but it is still listed in the groups: %w", fleetName(m.Name), groupsErr)
	}
	return m, nil
}

const removeWords = "The machine deletes everything of its child's: its fleet key and child.json, the copies of its memory, its audit log, " +
	"its scheduled jobs, its working files and its own service. Only the Tenant binary stays, as after a fresh install. " +
	"Here its record and approval settings are deleted, it leaves its groups, and its scheduled jobs are removed. Its memory is moved to an archive folder. " +
	"To use the machine again it has to be enrolled again."

func (o fleetOps) remove(ref string) (m fleet.Machine, said string, err error) {
	if m, err = o.machine(ref); err != nil {
		return m, "", err
	}
	if m.State == fleet.StateRevoked {
		return m, "", fmt.Errorf("%s is revoked already: a revoked machine no longer connects, so it cannot be told to wipe itself. "+
			"Its record is deleted with revoke (delete), by its id %s; on the machine itself, `tenant child uninstall` removes its child", fleetName(m.Name), m.ID)
	}
	if err := o.store.Wipe(m.ID); err != nil {
		return m, "", err
	}
	var done, kept []string
	if f, err := o.schemes(); err != nil {
		kept = append(kept, "its approval scheme was not deleted ("+err.Error()+")")
	} else {
		f.Delete(m.ID)
		if groups, err := f.LeaveGroups(m.ID); err != nil {
			kept = append(kept, "it is still listed in the groups, which can't be read")
		} else if len(groups) > 0 {
			done = append(done, "it left group(s) "+strings.Join(groups, ", "))
		}
	}
	if memory, err := removeFleetMemory(o.cfgDir, o.dataDir, m.ID, m.Name); err != nil {
		kept = append(kept, "its memory was not moved to the archive ("+err.Error()+")")
	} else {
		done = append(done, memory)
	}
	said = strings.Join(append(done, kept...), "; ")
	o.audit(m, "removed", "revoked, and its child is told to wipe itself when it next connects; its approval scheme is deleted; "+said)
	if len(kept) > 0 {
		return m, said, fmt.Errorf("%s is removed and will wipe itself, but %s", fleetName(m.Name), strings.Join(kept, "; "))
	}
	return m, said, nil
}

func removedText(m fleet.Machine, said string) string {
	return fmt.Sprintf("removed %s (%s): it is revoked, its record and approval settings are deleted here, and %s.\n"+
		"Its child deletes itself the next time it connects: within seconds if it is online, otherwise when the machine is next up. "+
		"Until then it is listed as removed.", fleetName(m.Name), m.ID, said)
}

func (o fleetOps) rename(ref, name string) (fleet.Machine, error) {
	m, err := o.machine(ref)
	if err != nil {
		return m, err
	}
	if err := o.store.Rename(m.ID, name); err != nil {
		return m, err
	}
	o.audit(m, "renamed", "now "+name)
	return m, nil
}

func confirmScreen(m fleet.Machine, p fleetPreview) string {
	lines := []string{
		fmt.Sprintf("Confirm machine %s", fleetName(m.Name)),
		fmt.Sprintf("  id          %s   (given by this master; the name is the one it was enrolled under)", m.ID),
		fmt.Sprintf("  enrolled    %s", fleetTime(m.EnrolledAt)),
		fmt.Sprintf("  certificate %s", m.Fingerprint),
	}
	lines = append(lines, reportedLines(m.Reported, "  ")...)
	if p.Kept {
		lines = append(lines, "  Approval scheme it starts with (kept under this id from the machine that had it before; nothing is copied from this master):")
	} else {
		lines = append(lines, "  Approval scheme it starts with (a copy of this master's local scheme: what the master allows unasked, this machine",
			"  does too; then the fleet's defaults for new machines, then the rules of its groups, each laid over the one before",
			"  and winning):")
	}
	lines = append(lines, schemeLines(p.Scheme, "    ", p.catNote, p.ruleNote)...)
	lines = append(lines, "  After this the two schemes are independent: a later change on the master does not move this machine.")
	return strings.Join(lines, "\n")
}

func (p fleetPreview) catNote(cat, mode string) string {
	switch master, known := p.Master[cat]; {
	case p.Set[cat] != "":
		return "set by you, for this machine only"
	case !p.Kept && p.Defaults[cat] != "":
		return "fleet default"
	case !p.Kept && known && master.String() != mode:
		return "(this master: " + master.String() + ")"
	}
	return ""
}

func (p fleetPreview) ruleNote(pattern, mode string) string {
	for _, g := range slices.Backward(p.Groups) {
		if g.ToolRules[pattern] != "" {
			if g.ToolRules[pattern] == mode {
				return "group " + g.Name
			}
			break
		}
	}
	if p.FleetRules[pattern] == mode {
		return "fleet rule"
	}
	return ""
}

func (o fleetOps) recopy(f *approval.Fleet, m fleet.Machine, from string) (said string, err error) {
	switch from {
	case "defaults":
		before, _ := f.Scheme(m.ID)
		groups, err := f.Reapply(m.ID)
		if err != nil {
			return "", err
		}
		said = "the fleet's rules laid over its approval scheme again"
		if len(groups) > 0 {
			said += ", then the rules of group(s) " + strings.Join(groups, ", ")
		}
		if after, err := f.Scheme(m.ID); err == nil {
			said += replacedRules(before, after)
		}
		o.audit(m, "scheme changed", said)
	case "master":
		if m.State == fleet.StatePending || m.State == fleet.StateRevoked {
			return "", fmt.Errorf("%s is %s: a machine gets its scheme when it is confirmed", fleetName(m.Name), m.State)
		}
		local, err := o.local()
		if err != nil {
			return "", err
		}
		s, err := f.Fresh(m.ID, local)
		if err != nil {
			return "", err
		}
		groups, _ := f.GroupsOf(m.ID)
		if err := f.Put(m.ID, s); err != nil {
			return "", err
		}
		said = "a fresh copy of the master's local scheme, with the fleet's defaults"
		if len(groups) > 0 {
			names := make([]string, len(groups))
			for i, g := range groups {
				names[i] = g.Name
			}
			said += " and the rules of group(s) " + strings.Join(names, ", ")
		}
		o.audit(m, "scheme changed", said)
	default:
		return "", fmt.Errorf("--from %s: want defaults or master", fleetQuote(from))
	}
	return said, nil
}

func schemeShown(s approval.Scheme) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func groupNames(groups []approval.Group) []string {
	var out []string
	for _, g := range groups {
		out = append(out, g.Name)
	}
	return out
}

func replacedRules(before, after approval.Scheme) string {
	var gone []string
	for _, p := range slices.Sorted(maps.Keys(before.ToolRules)) {
		if mode := before.ToolRules[p]; after.ToolRules[p] != mode {
			gone = append(gone, fleetRule(p)+" (was "+mode+")")
		}
	}
	switch n := len(gone); {
	case n == 0:
		return ""
	case n > 10:
		return fmt.Sprintf("; of its own rules, replaced: %s and %d more", strings.Join(gone[:10], ", "), n-10)
	}
	return "; of its own rules, replaced: " + strings.Join(gone, ", ")
}

func listText(machines []fleet.Machine, links map[string]fleet.MachineStatus) string {
	if len(machines) == 0 {
		return "  no machines yet: tenant fleet enroll <name>"
	}
	head := fmt.Sprintf("  %-20s %-10s", "NAME", "STATE")
	if links != nil {
		head += fmt.Sprintf(" %-30s", "LINK")
	}
	lines := []string{head + fmt.Sprintf(" %-12s %-20s %s", "OS*", "USER*", "ID")}
	for _, m := range machines {
		state := string(m.State)
		if m.Wipe {
			state = "removed"
		}
		line := fmt.Sprintf("  %-20s %-10s", fleetName(m.Name), state)
		if links != nil {
			line += fmt.Sprintf(" %-30s", linkText(m, links[m.ID]))
		}
		lines = append(lines, line+fmt.Sprintf(" %-12s %-20s %s", fleetQuote(m.Reported.OS), fleetQuote(m.Reported.User), m.ID))
	}
	return strings.Join(append(lines, "  * reported by the machine: its own words, not checked"), "\n")
}

func linkText(m fleet.Machine, st fleet.MachineStatus) string {
	switch {
	case m.State == fleet.StatePending:
		return "waits for confirmation"
	case m.Wipe:
		return "wipes itself when it connects"
	case m.State != fleet.StateConfirmed:
		return "-"
	case st.Online:
		return "online since " + fleetTime(st.Since)
	case st.Since.IsZero():
		return "offline (not seen yet)"
	}
	return "offline, last seen " + fleetTime(st.Since)
}

func showText(m fleet.Machine, link *fleet.MachineStatus, scheme *approval.Scheme, schemeErr error) string {
	lines := []string{
		"Machine " + fleetName(m.Name),
		"  id          " + m.ID,
		"  state       " + string(m.State),
		"  certificate " + m.Fingerprint,
		"  enrolled    " + fleetTime(m.EnrolledAt),
	}
	if !m.ConfirmedAt.IsZero() {
		lines = append(lines, "  confirmed   "+fleetTime(m.ConfirmedAt))
	}
	if !m.RevokedAt.IsZero() {
		lines = append(lines, "  revoked     "+fleetTime(m.RevokedAt))
	}
	if m.Wipe {
		lines = append(lines, "  removed     its child deletes itself when it next connects, and this record goes then")
	}
	if link != nil {
		l := "  link        " + linkText(m, *link)
		if link.Online {
			l += fmt.Sprintf(", from %s, link version %d, %d call(s) in flight", fleetQuote(link.Remote), link.Link, link.InFlight)
		}
		lines = append(lines, l)
		if link.LastError != "" {
			lines = append(lines, "  last ended  "+fleetQuote(link.LastError))
		}
	}
	lines = append(lines, reportedLines(m.Reported, "  ")...)
	switch {
	case scheme != nil:
		lines = append(lines, "  Approval scheme (this machine's own; tenant fleet permissions "+fleetName(m.Name)+"):")
		lines = append(lines, schemeLines(*scheme, "    ", nil, nil)...)
	case m.State == fleet.StatePending:
		lines = append(lines, "  Approval scheme: none until it is confirmed (tenant fleet confirm "+fleetName(m.Name)+")")
	default:
		lines = append(lines, fmt.Sprintf("  Approval scheme: none (%v). Every call to it is refused.", schemeErr))
	}
	return strings.Join(lines, "\n")
}

func cmdFleet(_ context.Context, args []string) error {
	if len(args) == 0 {
		return fleetUsage()
	}
	run := map[string]func([]string) error{
		"init": fleetInitCmd, "enroll": fleetEnrollCmd, "list": fleetListCmd, "ls": fleetListCmd, "show": fleetShowCmd,
		"confirm": fleetConfirmCmd, "rename": fleetRenameCmd, "revoke": fleetRevokeCmd, "remove": fleetRemoveCmd,
		"permissions": fleetPermissionsCmd, "perms": fleetPermissionsCmd, "relay": fleetRelayCmd,
		"update": fleetUpdateCmd, "recover": fleetRecoverCmd, "address": fleetAddressCmd, "group": fleetGroupCmd,
		"remote-confirm": fleetRemoteConfirmCmd, "digits": fleetDigitsCmd,
		"pause": fleetPauseCmd(true), "resume": fleetPauseCmd(false),
	}[args[0]]
	if run == nil {
		return fleetUsage()
	}
	return run(args[1:])
}

func fleetUsage() error {
	return errors.New(`usage: tenant fleet <command>

  init [--listen ADDR] [--address HOST:PORT]...
                          make this Tenant a fleet master (once); set where the fleet
                          port listens and the addresses its machines dial
  enroll <name> [--ttl 15m] [--adopt ID] [--group GROUP]...
                          print a one-time code and the line to paste on the new machine,
                          with Tenant on it or with nothing on it; with --group it joins
                          that group as it enrolls and starts with the group's rules
  address [list | add HOST:PORT | remove HOST:PORT]
                          the addresses a code tells a new machine to dial, one at a time
  list                    the machines, and which process holds the fleet
  show <name>             everything known about one machine
  confirm <name> [--set category=mode]...
                          confirm a pending machine: you type the six digits it shows
                          (only with "digits on": by default a machine's code confirms it)
  digits [on|off]         whether a machine that enrolled waits for you to type the six digits it
                          shows (off by default: its one-time code is enough)
  rename <name> <new-name>
  pause <name>            switch a confirmed machine off for now: no call goes to it
  resume <name>           switch a paused machine on again
  revoke <name> [--keep-scheme | --delete-scheme]
  remove <name> [--yes]   take a machine out of the fleet and have it wipe itself: its child
                          deletes its key, memory copies, audit log, scheduled jobs, files and
                          service, and only the Tenant binary stays; its scheduled jobs here are
                          removed and its memory here goes to an archive folder
  permissions <name> [set <category> <mode> | add <pattern> <mode> | rm <pattern>]
  permissions <name> --from defaults|master
                          lay the fleet's rules and its groups' rules over one machine again,
                          or copy the master's scheme again (with the fleet's defaults and groups)
  permissions --group <group> | --all  [set <category> <mode> | add <pattern> <mode> | rm <pattern>]
  permissions --group <group> | --all  --from defaults|master
                          the same change to each member of a group, or to every confirmed
                          machine: one line each; exits 1 if any was not changed
  permissions --defaults [set <category> <mode> | unset <category> | add <pattern> <mode> | rm <pattern>]
                          the categories and rules every newly confirmed machine starts with
  group [show <group> | create <group> [<machine>...] | delete <group>]
  group add|remove <group> <machine>...
  group rules <group> [add <pattern> <mode> | rm <pattern>]
                          machine groups: changing one moves no machine
  group apply <group>     lay the fleet's rules, then each member's groups' rules (by name), over
                          each confirmed member's scheme, on purpose
  relay [discord|imessage [on|off]]
                          whether a turn from that relay may reach the fleet at all (off by default)
  remote-confirm [on|off] whether a signed-in dashboard browser on another computer may confirm a
                          machine, with the sign-in key again (off by default)
  update <name> | --all | --group <group> [--version vX.Y.Z] [--allow-older]
                          send a machine a newer Tenant over its link, through the running
                          Tenant that holds the fleet; the machine rolls back if it fails.
                          With no --version it is the release this Tenant runs
  recover <name> [--was ID]
                          read a machine's memory made under another fleet key (a master rebuilt
                          from nothing): give the recovery identity at the terminal or on stdin`)
}

type fleetCLI struct {
	c     *commonFlags
	store *fleet.Store
	ops   fleetOps
	pos   []string
}

func openFleetCLI(fs *flag.FlagSet, args []string) (*fleetCLI, error) {
	c := bindCommon(fs)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return nil, err
	}
	if err := c.resolveDirs(); err != nil {
		return nil, err
	}
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return nil, err
	}
	c.lc = lc
	store := fleet.Open(c.cfgDir)
	return &fleetCLI{c: c, store: store, pos: pos, ops: fleetOps{
		cfgDir: c.cfgDir, dataDir: c.dataDir, store: store, surface: surfaceCLI,
		schemes: func() (*approval.Fleet, error) { return fileFleetSchemes(c.cfgDir, c.agent) },
		local: func() (approval.Scheme, error) {
			stg, err := loadSettings(c.cfgDir, c.agent)
			return approval.Scheme{Permissions: stg.Permissions, ToolRules: stg.ToolRules}, err
		},
	}}, nil
}

func fileFleetSchemes(cfgDir, agent string) (*approval.Fleet, error) {
	stg, err := loadSettings(cfgDir, agent)
	if err != nil {
		return nil, err
	}
	f := approval.NewFleet(categorize)
	_, problems := f.Load(stg.FleetSchemes, stg.FleetRules)
	_, more := f.LoadLayers(stg.FleetPermissions, stg.FleetGroups)
	if problems = append(problems, more...); len(problems) > 0 {
		fmt.Fprintln(fleetNotes, "note: "+strings.Join(problems, "\nnote: "))
	}
	var mu sync.Mutex
	save := func(set func(stg *settings)) {
		mu.Lock()
		defer mu.Unlock()
		if fresh, err := loadSettings(cfgDir, agent); err == nil {
			stg = fresh
		}
		set(stg)
		saveSettingsOrTell(stg, cfgDir, agent, func(s string) { fmt.Fprintln(fleetNotes, s) })
	}
	f.SetPersist(func(snapshot func() (map[string]json.RawMessage, json.RawMessage)) {
		save(func(stg *settings) { stg.FleetSchemes, stg.FleetRules = snapshot() })
	})
	f.SetPersistLayers(func(snapshot func() (json.RawMessage, json.RawMessage)) {
		save(func(stg *settings) { stg.FleetPermissions, stg.FleetGroups = snapshot() })
	})
	return f, nil
}

var fleetNotes io.Writer = os.Stderr

var fleetAsk = terminalAsk

func terminalAsk(prompt string) (string, error) {
	if fd := os.Stdin.Fd(); !isatty.IsTerminal(fd) && !isatty.IsCygwinTerminal(fd) {
		return "", errors.New("this needs a person at a terminal: standard input is not one")
	}
	fmt.Fprint(fleetNotes, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

var fleetInitWait = 2*settingsWatchInterval + 2*time.Second

func holderLine(cfgDir string, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		h, held := fleet.CurrentHolder(cfgDir)
		if held && (h.PID != 0 && h.Address != "" || !time.Now().Before(deadline)) {
			return strings.TrimPrefix((&fleet.HeldError{Holder: h}).Error(), "fleet: ")
		}
		if !time.Now().Before(deadline) {
			return "no Tenant process holds the fleet, so no machine can connect. It is held while `tenant serve` (or the terminal app) runs on this config: " +
				"a master with a fleet should run `tenant serve` as its service (tenant service install)"
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func fleetDefaultAddresses(listen string) []string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "0" {
		return nil
	}
	hosts := []string{host}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		hosts = nil
		if name, err := os.Hostname(); err == nil {
			hosts = append(hosts, name)
		}
		addrs, _ := net.InterfaceAddrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				hosts = append(hosts, n.IP.String())
			}
		}
	}
	var out []string
	for _, h := range hosts {
		if fleetName(h) == h && len(out) < 16 {
			out = append(out, net.JoinHostPort(h, port))
		}
	}
	return out
}

func initFleet(o fleetOps, lc *launchConfig, listen string, addresses []string, by string) (id fleet.Identity, created bool, err error) {
	if err := fleet.CheckAddresses(addresses); err != nil {
		return id, false, err
	}
	if listen != "" {
		if _, _, err := net.SplitHostPort(listen); err != nil {
			return id, false, fmt.Errorf("--listen %s is not a host:port address", fleetQuote(listen))
		}
		if err := persistLaunchConfig(o.cfgDir, lc, func(lc *launchConfig) { lc.Fleet.Listen = listen }); err != nil {
			return id, false, err
		}
	}
	path := fleet.MasterIdentityPath(o.cfgDir)
	if id, err = fleet.LoadMasterIdentity(o.cfgDir); errors.Is(err, fs.ErrNotExist) {
		if id, err = fleet.MintIdentity(path); err == nil {
			created = true
			o.store.Forget()
			detail := "certificate " + id.Fingerprint
			if by != "" {
				detail += "; asked by " + by
			}
			o.audit(fleet.Machine{Name: "(this master)"}, "initialised", detail)
		}
	}
	if err != nil {
		return id, false, err
	}
	if err := ensureFleetKey(o.cfgDir); err != nil {
		return id, created, err
	}
	if len(addresses) == 0 {
		if have, err := o.store.Addresses(); err != nil {
			return id, created, err
		} else if len(have) == 0 {
			addresses = fleetDefaultAddresses(cmp.Or(lc.Fleet.Listen, defaultFleetListen))
		}
	}
	before, _ := o.store.Addresses()
	if len(addresses) > 0 {
		if err := o.store.SetAddresses(addresses); err != nil {
			return id, created, err
		}
	}
	switch now, _ := o.store.Addresses(); {
	case created:
		_ = fleet.Initialised.Audit(context.Background(), "certificate", id.Fingerprint, "listen", cmp.Or(lc.Fleet.Listen, defaultFleetListen),
			"addresses", strings.Join(now, ", "), "surface", o.surface)
	case !slices.Equal(before, now):
		_ = fleet.AddressesChanged.Audit(context.Background(), "addresses", strings.Join(now, ", "), "surface", o.surface)
	}
	return id, created, nil
}

func initSaid(o fleetOps, lc *launchConfig, id fleet.Identity, created bool) string {
	var b strings.Builder
	if created {
		b.WriteString("this Tenant is now a fleet master\n")
	} else {
		b.WriteString("this Tenant is a fleet master already; nothing was replaced\n")
	}
	fmt.Fprintf(&b, "  certificate    %s\n  listens on     %s   (fleet.listen)\n", id.Fingerprint, cmp.Or(lc.Fleet.Listen, defaultFleetListen))
	if addrs, _ := o.store.Addresses(); len(addrs) == 0 {
		b.WriteString("  machines dial  nothing yet: tenant fleet address add HOST:PORT\n")
	} else {
		fmt.Fprintf(&b, "  machines dial  %s   (change: tenant fleet address add|remove HOST:PORT)\n", strings.Join(addrs, ", "))
		if w := addressWarning(addrs); w != "" {
			b.WriteString("  " + w + "\n")
		}
	}
	return b.String() + "  fleet key      " + fleetKeyWords(o.cfgDir)
}

func fleetInitCmd(args []string) error {
	fs := flag.NewFlagSet("fleet init", flag.ContinueOnError)
	listen := fs.String("listen", "", "host:port the fleet port binds (default "+defaultFleetListen+"); saved as fleet.listen in config.json")
	var addresses stringList
	fs.Var(&addresses, "address", "a host:port the machines dial to reach this master (repeatable; replaces the list)")
	wait := fs.Duration("wait", fleetInitWait, "how long to wait for a running Tenant to take the fleet")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 0 {
		return errors.New("usage: tenant fleet init [--listen ADDR] [--address HOST:PORT]...")
	}
	id, created, err := initFleet(cli.ops, cli.c.lc, *listen, addresses, "")
	if err != nil {
		return err
	}
	fmt.Println(initSaid(cli.ops, cli.c.lc, id, created))
	recErr := ensureRecovery(cli.store)
	if rec, proven, err := cli.store.Recovery(); err == nil && rec != "" {
		fmt.Printf("  recovery key   proven %s; its identity is yours to keep, Tenant has only its public half\n", fleetTime(proven))
	}
	fmt.Println("  " + holderLine(cli.c.cfgDir, *wait))
	return recErr
}

func ensureFleetKey(cfgDir string) error {
	k, err := shadow.CreateKey(fleet.KeyPath(cfgDir))
	if errors.Is(err, shadow.ErrKeyExists) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the fleet key: %w", err)
	}
	return k.Close()
}

func fleetKeyWords(cfgDir string) string {
	if _, err := os.Lstat(fleet.KeyPath(cfgDir)); err != nil {
		return "missing: " + err.Error()
	}
	if _, err := secrets.NewUserProtector(); err == nil {
		return "sealed by this system's secret protector (" + fleet.KeyPath(cfgDir) + ")"
	}
	return "an owner-only file (" + fleet.KeyPath(cfgDir) + "): this system has no secret protector Tenant can use"
}

type recoveryTerminal struct {
	out  io.Writer
	read func() (*secrets.LockedBuffer, error)
}

var openRecoveryTerminal = func() (*recoveryTerminal, error) {
	isTTY := func(f *os.File) bool { return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()) }
	if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
		return nil, errors.New("standard input and output are not both a terminal")
	}
	return &recoveryTerminal{out: os.Stdout, read: func() (*secrets.LockedBuffer, error) {
		line, err := xterm.ReadPassword(os.Stdin.Fd())
		fmt.Fprintln(os.Stdout)
		if err != nil || len(line) == 0 {
			clear(line)
			return nil, err
		}
		return secrets.NewLockedBuffer(line)
	}}, nil
}

var errRecoveryNotSetUp = errors.New("the fleet is set up but its machines' memory is not: the recovery key needs a person at a terminal. Run `tenant fleet init` there")

const recoveryTries = 3

func ensureRecovery(store *fleet.Store) error {
	rec, proven, err := store.Recovery()
	switch {
	case err != nil:
		return err
	case rec != "" && proven.IsZero():
		return proveRecovery(store, rec)
	case rec != "":
		return nil
	}
	tty, err := openRecoveryTerminal()
	if err != nil {
		fmt.Fprintf(fleetNotes, "note: the recovery key is not made: %v.\n", err)
		return errRecoveryNotSetUp
	}
	identity, recipient, err := shadow.NewRecovery()
	if err != nil {
		return err
	}
	defer identity.Release()
	fmt.Fprint(tty.out, "\nThe fleet's RECOVERY IDENTITY is below. With it, and only with it, your machines' memory can be read\n"+
		"again if this master's fleet key is lost (a master rebuilt from nothing, or from a plain backup).\n"+
		"Tenant does not keep it and will not show it again. Save it now, away from this computer\n"+
		"(a password manager, or on paper), then clear this terminal's scrollback.\n\n    ")
	if err := identity.With(func(p []byte) error {
		_, err := tty.out.Write(p)
		return err
	}); err != nil {
		return err
	}
	fmt.Fprint(tty.out, "\n\n")
	for try := 1; try <= recoveryTries; try++ {
		fmt.Fprint(tty.out, "Type or paste it back, to prove you saved it (it is not shown as you type; Enter alone cancels): ")
		given, err := tty.read()
		if err != nil || given == nil {
			fmt.Fprintln(fleetNotes, "note: cancelled; nothing was recorded, and the identity shown above is void.")
			return errRecoveryNotSetUp
		}
		err = shadow.ProveRecovery(given, recipient)
		_ = given.Release()
		if err == nil {
			return store.SetRecovery(recipient, time.Now())
		}
		if !errors.Is(err, shadow.ErrNotRecovery) {
			return err
		}
		fmt.Fprintf(tty.out, "That is not the recovery identity shown above (%d of %d tries).\n", try, recoveryTries)
	}
	fmt.Fprintln(fleetNotes, "note: the identity was not given back; nothing was recorded, and the identity shown above is void.")
	return errRecoveryNotSetUp
}

func proveRecovery(store *fleet.Store, recipient string) error {
	tty, err := openRecoveryTerminal()
	if err != nil {
		fmt.Fprintf(fleetNotes, "note: the recovery key is not proven: %v.\n", err)
		return errRecoveryNotSetUp
	}
	for try := 1; try <= recoveryTries; try++ {
		fmt.Fprint(tty.out, "This fleet's recovery key was never proven. Type or paste the recovery identity you kept (it is not shown as you type; Enter alone cancels): ")
		given, err := tty.read()
		if err != nil || given == nil {
			fmt.Fprintln(fleetNotes, "note: cancelled; the recovery key is still not proven.")
			return errRecoveryNotSetUp
		}
		err = shadow.ProveRecovery(given, recipient)
		_ = given.Release()
		if err == nil {
			return store.SetRecovery(recipient, time.Now())
		}
		if !errors.Is(err, shadow.ErrNotRecovery) {
			return err
		}
		fmt.Fprintf(tty.out, "That is not this fleet's recovery identity (%d of %d tries).\n", try, recoveryTries)
	}
	fmt.Fprintln(fleetNotes, "note: the identity given does not open this fleet's recovery key; it is still not proven.")
	return errRecoveryNotSetUp
}

func fleetRecoverCmd(args []string) error {
	fs := flag.NewFlagSet("fleet recover", flag.ContinueOnError)
	was := fs.String("was", "", "the id the machine had under the master that made its copies (`tenant child status` on a re-homed machine names it)")
	hub := fs.String("hub", "", "the running Tenant's dashboard address, when it is not where config.json says")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 {
		return errors.New("usage: tenant fleet recover <name> [--was ID] [--hub ADDR]   (the recovery identity is read at the terminal or from standard input, never from an argument)")
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	base := attachBaseURL(*hub, cli.c.lc)
	if err := recoverHubSafe(base); err != nil {
		return exitError{2, err.Error()}
	}
	identity, err := readRecoveryInput()
	if err != nil {
		return err
	}
	defer clear(identity)
	token, _ := dashboardClientToken(cli.c.cfgDir, cli.c.lc, true)
	q := url.Values{"machine": {m.ID}, "confirm": {"yes"}}
	if *was != "" {
		q.Set("was", *was)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/fleet/recover?"+q.Encode(), bytes.NewReader(identity))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 3 * time.Minute, Transport: fleetRecoverTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("no running Tenant answers at %s, and only the Tenant that holds the fleet (tenant serve) can read a machine's memory: nothing was sent (%v)", base, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		return fmt.Errorf("the running Tenant at %s answered %s: nothing changed", base, resp.Status)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc == nil {
		return errors.New("the running Tenant gave no answer")
	}
	if e := loc.Query().Get("err"); e != "" {
		return exitError{1, fleetName(m.Name) + ": " + e}
	}
	fmt.Println(loc.Query().Get("msg"))
	return nil
}

var fleetRecoverTransport http.RoundTripper

func recoverHubSafe(base string) error {
	u, err := url.Parse(base)
	if err == nil && u.Scheme == "https" && u.Host != "" {
		return nil
	}
	refuse := fmt.Errorf("nothing was sent: the recovery identity would go to %s in clear text, over plain http to an address that is not this computer. "+
		"Run `tenant fleet recover` on the master itself, or give --hub the running Tenant's https:// address", base)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" {
		return refuse
	}
	var ips []net.IP
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		ips = []net.IP{ip}
	} else {
		addrs, err := net.LookupHost(u.Hostname())
		if err != nil {
			return refuse
		}
		for _, a := range addrs {
			ips = append(ips, net.ParseIP(a))
		}
	}
	if len(ips) == 0 {
		return refuse
	}
	for _, ip := range ips {
		if ip == nil || !ip.IsLoopback() {
			return refuse
		}
	}
	return nil
}

var readRecoveryInput = func() ([]byte, error) {
	var line []byte
	if isatty.IsTerminal(os.Stdin.Fd()) || isatty.IsCygwinTerminal(os.Stdin.Fd()) {
		fmt.Fprint(fleetNotes, "The fleet's recovery identity (it is not shown as you type): ")
		b, err := xterm.ReadPassword(os.Stdin.Fd())
		fmt.Fprintln(fleetNotes)
		if err != nil {
			return nil, err
		}
		line = b
	} else {
		r := bufio.NewReaderSize(io.LimitReader(os.Stdin, 1<<10), 1<<10)
		b, err := r.ReadSlice('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("read the recovery identity: %w", err)
		}
		line = bytes.Clone(b)
		clear(b)
	}
	if len(bytes.TrimSpace(line)) == 0 {
		clear(line)
		return nil, exitError{2, "no recovery identity: type it at the terminal, or give it on standard input (never as an argument)"}
	}
	return line, nil
}

func fleetEnrollCmd(args []string) error {
	fs := flag.NewFlagSet("fleet enroll", flag.ContinueOnError)
	ttl := fs.Duration("ttl", fleet.DefaultEnrollTTL, "how long the code can be spent (at most 24h)")
	adopt := fs.String("adopt", "", "give the new machine the id of a revoked one, and with it the approval scheme kept under that id")
	wait := fs.Duration("wait", fleetInitWait, "how long to wait for a running Tenant to take the fleet")
	var groups []string
	fs.Func("group", "a group the new machine joins as it enrolls, starting with its rules (repeat for more)", func(g string) error {
		groups = append(groups, g)
		return nil
	})
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 {
		return errors.New("usage: tenant fleet enroll <name> [--ttl 15m] [--adopt ID] [--group GROUP]...")
	}
	name := cli.pos[0]
	if _, _, err := initFleet(cli.ops, cli.c.lc, "", nil, ""); err != nil {
		return err
	}
	e, err := cli.ops.issueCode(name, *ttl, *adopt, "", groups...)
	if err != nil {
		return err
	}
	fmt.Println(e.Code)
	w := fleetNotes
	fmt.Fprintln(w, "\n"+enrollText(e))
	if *adopt == "" {
		if all, err := cli.store.Machines(); err == nil {
			for _, old := range all {
				if old.State == fleet.StateRevoked && strings.EqualFold(old.Name, name) {
					fmt.Fprintf(w, "note: a machine revoked on %s was named %s too (id %s). This one starts clean. To give it that id and what was kept under it, make the code with:  tenant fleet enroll %s --adopt %s\n",
						fleetTime(old.RevokedAt), fleetName(old.Name), old.ID, fleetName(name), old.ID)
				}
			}
		}
	}
	if rec, _, err := cli.store.Recovery(); err == nil && rec == "" {
		fmt.Fprintln(w, "note: the fleet has no recovery key yet, so no machine's memory is kept: run `tenant fleet init` at a terminal")
	}
	fmt.Fprintln(w, holderLine(cli.c.cfgDir, *wait))
	return nil
}

func fleetListCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet list", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if _, err := fleetIdentity(cli.c.cfgDir); err != nil {
		return err
	}
	machines, err := cli.store.Machines()
	if err != nil {
		return err
	}
	fmt.Println("Fleet: " + holderLine(cli.c.cfgDir, 0))
	fmt.Println(listText(machines, nil))
	fmt.Println("  Which machines are online is known to the process that holds the fleet: /fleet there.")
	return nil
}

func fleetShowCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet show", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 {
		return errors.New("usage: tenant fleet show <name>")
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	fmt.Println(cli.ops.show(m, nil))
	return nil
}

func (o fleetOps) show(m fleet.Machine, link *fleet.MachineStatus) string {
	var text string
	if f, err := o.schemes(); err != nil {
		text = showText(m, link, nil, err)
	} else if s, err := f.Scheme(m.ID); err != nil {
		text = showText(m, link, nil, err)
	} else {
		text = showText(m, link, &s, nil)
	}
	if m.State == fleet.StatePending {
		return text
	}
	const reported = "\n  Reported by the machine"
	if i := strings.Index(text, reported); i >= 0 {
		return text[:i] + "\n" + memoryLine(o.dataDir, m.ID) + text[i:]
	}
	return text + "\n" + memoryLine(o.dataDir, m.ID)
}

func fleetConfirmCmd(args []string) error {
	fs := flag.NewFlagSet("fleet confirm", flag.ContinueOnError)
	var pairs stringList
	fs.Var(&pairs, "set", "category=mode for this machine alone, e.g. exec=allow (repeatable)")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 {
		return errors.New("usage: tenant fleet confirm <name> [--set category=mode]...   (you are asked for the six digits the machine shows)")
	}
	set, err := parseSet(pairs)
	if err != nil {
		return err
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	if m.State != fleet.StatePending {
		return fmt.Errorf("%s is %s, not waiting for confirmation", fleetName(m.Name), m.State)
	}
	_, p, err := cli.ops.preview(m, set)
	if err != nil {
		return err
	}
	fmt.Println(confirmScreen(m, p))
	cli.ops.shown = schemeShown(p.Scheme)
	code, err := fleetAsk(fmt.Sprintf("\nType the six digits %s shows on its own screen (Enter alone cancels): ", fleetName(m.Name)))
	if err != nil {
		return err
	}
	if code == "" {
		return errors.New("not confirmed")
	}
	if _, _, err := cli.ops.confirmMachine(m.ID, code, set); err != nil {
		return err
	}
	fmt.Printf("confirmed %s (%s). The master may call it from now on; its scheme: tenant fleet permissions %s\n", fleetName(m.Name), m.ID, fleetName(m.Name))
	return nil
}

func fleetRenameCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet rename", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 2 {
		return errors.New("usage: tenant fleet rename <name> <new-name>")
	}
	m, err := cli.ops.rename(cli.pos[0], cli.pos[1])
	if err != nil {
		return err
	}
	fmt.Printf("renamed %s to %s (id %s; its scheme and everything else kept under the id stay)\n", fleetName(m.Name), fleetName(cli.pos[1]), m.ID)
	return nil
}

func fleetPauseCmd(pause bool) func(args []string) error {
	verb, done := "resume", "resumed: calls go to it again, and it may link"
	if pause {
		verb, done = "pause", "paused: no call goes to it and its link is refused until `tenant fleet resume`"
	}
	return func(args []string) error {
		cli, err := openFleetCLI(flag.NewFlagSet("fleet "+verb, flag.ContinueOnError), args)
		if err != nil {
			return err
		}
		if len(cli.pos) != 1 {
			return errors.New("usage: tenant fleet " + verb + " <name>")
		}
		m, err := cli.ops.machine(cli.pos[0])
		if err != nil {
			return err
		}
		set := cli.store.Resume
		if pause {
			set = cli.store.Pause
		}
		if err := set(m.ID); err != nil {
			return fmt.Errorf("%s was not %sd: %w", fleetName(m.Name), verb, err)
		}
		cli.ops.audit(m, verb+"d", "")
		fmt.Printf("%s (%s) is %s\n", fleetName(m.Name), m.ID, done)
		return nil
	}
}

func fleetRevokeCmd(args []string) error {
	fs := flag.NewFlagSet("fleet revoke", flag.ContinueOnError)
	keep := fs.Bool("keep-scheme", false, "keep the machine's approval scheme under its id, for a machine enrolled later to adopt")
	del := fs.Bool("delete-scheme", false, "delete the machine's approval scheme and its record")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 || *keep && *del {
		return errors.New("usage: tenant fleet revoke <name> [--keep-scheme | --delete-scheme]")
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	if !*keep && !*del {
		answer, err := fleetAsk(fmt.Sprintf("Revoke %s (%s). Keep its approval scheme under its id (its scheduled jobs stay here, held), or delete it (its scheduled jobs are removed)? [keep/delete, Enter alone cancels]: ", fleetName(m.Name), m.ID))
		switch answer = strings.ToLower(answer); {
		case err != nil:
			return fmt.Errorf("%w; say --keep-scheme or --delete-scheme", err)
		case answer == "keep" || answer == "k":
		case answer == "delete" || answer == "d":
			*del = true
		default:
			return errors.New("not revoked")
		}
	}
	if _, err := cli.ops.revoke(m.ID, *del); err != nil {
		return err
	}
	if *del {
		fmt.Printf("revoked %s (%s): its certificate is refused, its record and approval scheme are deleted, and %s\n", fleetName(m.Name), m.ID, memoryGoneWords(cli.c.dataDir, m.ID))
	} else {
		fmt.Printf("revoked %s (%s): its certificate is refused. Its approval scheme is kept under its id (adopt it: tenant fleet enroll <name> --adopt %s)\n", fleetName(m.Name), m.ID, m.ID)
	}
	return nil
}

func fleetRemoveCmd(args []string) error {
	fs := flag.NewFlagSet("fleet remove", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "remove it without asking")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if len(cli.pos) != 1 {
		return errors.New("usage: tenant fleet remove <name> [--yes]")
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	if !*yes {
		answer, err := fleetAsk(fmt.Sprintf("Remove %s (%s) from the fleet and wipe it?\n%s\n[yes, Enter alone cancels]: ", fleetName(m.Name), m.ID, removeWords))
		if err != nil {
			return fmt.Errorf("%w; say --yes", err)
		}
		if answer = strings.ToLower(answer); answer != "yes" && answer != "y" {
			return errors.New("not removed")
		}
	}
	m, said, err := cli.ops.remove(m.ID)
	if err != nil {
		return err
	}
	fmt.Println(removedText(m, said))
	return nil
}

func permEdit(cats *approvalBroker, rules tui.ToolRuleControl, surface string, args []string) (string, error) {
	usage := errors.New("want: set <category> <mode> | add <pattern> <mode> | rm <pattern>")
	if len(args) < 2 {
		return "", usage
	}
	saved := func(mode string) string {
		m, _ := approval.ParseMode(mode)
		return m.String()
	}
	switch verb := strings.ToLower(args[0]); {
	case verb == "set" && len(args) == 3 && cats != nil:
		cat, mode := strings.ToLower(args[1]), strings.ToLower(args[2])
		ok, err := cats.SetPermissionFrom(surface, cat, mode)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("no such category %s (one of %s)", fleetQuote(args[1]), strings.Join(approval.Categories, ", "))
		}
		return cat + " is now " + saved(mode), nil
	case (verb == "add" || verb == "rule") && len(args) >= 3:
		pattern, mode := strings.Join(args[1:len(args)-1], " "), strings.ToLower(args[len(args)-1])
		if err := rules.SetRule(pattern, mode); err != nil {
			return "", err
		}
		return "rule " + fleetRule(strings.TrimSpace(pattern)) + " is now " + saved(mode), nil
	case verb == "rm" || verb == "remove" || verb == "del":
		pattern := strings.Join(args[1:], " ")
		if removed, err := rules.RemoveRule(pattern); err != nil || !removed {
			return "", cmp.Or(err, fmt.Errorf("no rule %s", fleetQuote(pattern)))
		}
		return "removed rule " + fleetRule(strings.TrimSpace(pattern)), nil
	}
	return "", usage
}

type fleetRuleSet struct {
	r *toolRules
	o *fleetOps
}

func (s fleetRuleSet) Rules() []tui.ToolRuleInfo { return s.r.Rules() }

func (s fleetRuleSet) SetRule(pattern, mode string) error {
	if err := s.r.Set(pattern, mode); err != nil {
		return err
	}
	if s.o != nil {
		m, _ := approval.ParseMode(mode)
		s.o.auditSettings(defaultsWhat, "rule set", strings.TrimSpace(pattern)+" "+m.String())
	}
	return nil
}

func (s fleetRuleSet) RemoveRule(pattern string) (bool, error) {
	had := s.r.Remove(pattern)
	if had && s.o != nil {
		s.o.auditSettings(defaultsWhat, "rule removed", strings.TrimSpace(pattern))
	}
	return had, nil
}

func fleetPermissionsCmd(args []string) error {
	fs := flag.NewFlagSet("fleet permissions", flag.ContinueOnError)
	defaults := fs.Bool("defaults", false, "the fleet's categories and rules for new machines, not one machine's scheme")
	from := fs.String("from", "", "defaults: lay the fleet's rules and the machine's groups' rules over it again; master: copy the master's local scheme again")
	group := fs.String("group", "", "make the change to each member of this group")
	all := fs.Bool("all", false, "make the change to every confirmed machine")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	switch {
	case (*group != "" || *all) && (*defaults || *group != "" && *all):
		return errors.New("--group, --all and --defaults go one at a time")
	case *group != "" || *all:
		return fleetBulkPermissions(cli, fleetSelection{Group: *group, All: *all}, *from)
	}
	f, err := cli.ops.schemes()
	if err != nil {
		return err
	}
	if *defaults {
		if *from != "" {
			return errors.New("usage: tenant fleet permissions --defaults [set <category> <mode> | unset <category> | add <pattern> <mode> | rm <pattern>]")
		}
		const later = ". Machines confirmed or copied again from now on start with it; it moves none: tenant fleet permissions <name> --from master"
		verb := ""
		if len(cli.pos) > 0 {
			verb = strings.ToLower(cli.pos[0])
		}
		switch {
		case verb == "set" || verb == "unset":
			said, err := defaultEdit(cli.ops, cli.pos)
			if err != nil {
				return err
			}
			fmt.Println(said + later)
			return nil
		case len(cli.pos) > 0:
			done, err := permEdit(nil, fleetRuleSet{f.Rules(), &cli.ops}, surfaceCLI, cli.pos)
			if err != nil {
				return fmt.Errorf("fleet rules: %w", err)
			}
			fmt.Println("fleet rules: " + done + ". Machines confirmed from now on start with it; one confirmed already: tenant fleet permissions <name> --from defaults")
			return nil
		}
		text, err := defaultsText(f, "tenant fleet permissions --defaults")
		if err != nil {
			return err
		}
		fmt.Println(text)
		return nil
	}
	if len(cli.pos) == 0 {
		return errors.New("usage: tenant fleet permissions <name> [set <category> <mode> | add <pattern> <mode> | rm <pattern>] [--from defaults|master]   |   tenant fleet permissions --group <group> | --all ...   |   tenant fleet permissions --defaults")
	}
	m, err := cli.ops.machine(cli.pos[0])
	if err != nil {
		return err
	}
	name := fleetName(m.Name)
	switch {
	case *from != "" && len(cli.pos) > 1:
		return errors.New("--from takes no edit beside it")
	case *from != "":
		said, err := cli.ops.recopy(f, m, *from)
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", name, said)
	case len(cli.pos) > 1:
		done, err := cli.ops.editMachine(f, m, cli.pos[1:])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Printf("%s: %s (this machine only)\n", name, done)
		return nil
	}
	fmt.Println(cli.ops.show(m, nil))
	return nil
}

func fleetRelayCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet relay", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	out, err := fleetRelaySwitch(cli.c.cfgDir, cli.c.lc, cli.pos)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

func fleetRelaySwitch(cfgDir string, lc *launchConfig, args []string) (string, error) {
	state := func(on bool) string {
		if on {
			return "on: its turns may reach the fleet, each call checked by the relay's own rules and by the machine's scheme"
		}
		return "off: its turns reach no fleet machine, reads included"
	}
	if len(args) == 0 {
		return "discord   " + state(lc.Relay.AllowFleet) + "\nimessage  " + state(lc.IMessage.AllowFleet), nil
	}
	relay := strings.ToLower(args[0])
	if relay != surfaceDiscord && relay != surfaceIMessage || len(args) > 2 {
		return "", errors.New("usage: fleet relay [discord|imessage [on|off]]")
	}
	if len(args) == 2 {
		on, err := parseOnOff(args[1])
		if err != nil {
			return "", err
		}
		if err := persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) {
			if relay == surfaceDiscord {
				lc.Relay.AllowFleet = on
			} else {
				lc.IMessage.AllowFleet = on
			}
		}); err != nil {
			return "", err
		}
		_ = fleet.RelayChanged.Audit(context.Background(), "relay", relay, "state", map[bool]string{true: "reach", false: "not reach"}[on])
	}
	on := lc.Relay.AllowFleet
	if relay == surfaceIMessage {
		on = lc.IMessage.AllowFleet
	}
	return relay + " is " + state(on), nil
}

func fleetRemoteConfirmCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet remote-confirm", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if on, err := parseOnOff(strings.Join(cli.pos, " ")); len(cli.pos) == 1 && err == nil && on {
		answer, err := fleetAsk("This lets a signed-in dashboard browser on another computer confirm a pending machine, once it gives the sign-in key again.\n" +
			"Whoever holds that key can then confirm a machine from anywhere the dashboard is reached.\nType on to turn it on (Enter alone cancels): ")
		if err != nil {
			return err
		}
		if !strings.EqualFold(answer, "on") {
			return errors.New("not turned on")
		}
	}
	out, err := fleetRemoteConfirmSwitch(cli.ops, cli.c.lc, cli.pos)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

func fleetRemoteConfirmSwitch(o fleetOps, lc *launchConfig, args []string) (string, error) {
	state := func(on bool) string {
		if on {
			return "remote confirmation is on: a signed-in dashboard browser on another computer can confirm a pending machine, after giving the sign-in key again. So can anyone else who holds that key, from wherever the dashboard is reached"
		}
		return "remote confirmation is off: a machine is confirmed at this computer only (a browser signed in at the dashboard's 127.0.0.1 address, or the terminal)"
	}
	switch len(args) {
	case 0:
		return state(fleetRemoteConfirmOn(o.cfgDir)), nil
	case 1:
		on, err := parseOnOff(args[0])
		if err != nil {
			return "", err
		}
		if err := persistLaunchConfig(o.cfgDir, lc, func(lc *launchConfig) { lc.Fleet.RemoteConfirm = on }); err != nil {
			return "", err
		}
		o.audit(fleet.Machine{Name: "(this master)"}, "remote confirmation turned "+map[bool]string{true: "on", false: "off"}[on],
			"whether a signed-in dashboard browser on another computer may confirm a machine (fleet.remote_confirm)")
		if now := fleetRemoteConfirmOn(o.cfgDir); now != on {
			return "", fmt.Errorf("config.json was written, and now says remote confirmation is %s: another process saved it at the same moment. Run this again", map[bool]string{true: "on", false: "off"}[now])
		}
		return state(on), nil
	}
	return "", errors.New("usage: fleet remote-confirm [on|off]")
}

func fleetDigitsCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet digits", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	state := func(on bool) string {
		if on {
			return "the six digits are on: a machine that enrolls waits until you type the digits it shows (tenant fleet confirm <name>)"
		}
		return "the six digits are off: a machine is confirmed by its one-time enrollment code, and you are told when it joins"
	}
	switch len(cli.pos) {
	case 0:
		fmt.Println(state(fleetConfirmDigits(cli.c.cfgDir)))
		return nil
	case 1:
		on, err := parseOnOff(cli.pos[0])
		if err != nil {
			return err
		}
		if !on && fleetConfirmDigits(cli.c.cfgDir) {
			answer, err := fleetAsk("With the digits off, whoever holds a machine's one-time code can join under its name until the code is used or expires.\n" +
				"Type off to turn them off (Enter alone cancels): ")
			if err != nil {
				return err
			}
			if !strings.EqualFold(answer, "off") {
				return errors.New("not turned off")
			}
		}
		mode := map[bool]string{true: "digits", false: ""}[on]
		if err := persistLaunchConfig(cli.c.cfgDir, cli.c.lc, func(lc *launchConfig) { lc.Fleet.Confirm = mode }); err != nil {
			return err
		}
		cli.ops.audit(fleet.Machine{Name: "(this master)"}, "six digits at enrollment turned "+map[bool]string{true: "on", false: "off"}[on],
			"whether a machine that enrolled waits for its six digits to be typed (fleet.confirm)")
		if now := fleetConfirmDigits(cli.c.cfgDir); now != on {
			return fmt.Errorf("config.json was written, and now says the six digits are %s: another process saved it at the same moment. Run this again", map[bool]string{true: "on", false: "off"}[now])
		}
		fmt.Println(state(on))
		return nil
	}
	return errors.New("usage: tenant fleet digits [on|off]")
}

func fleetConfirmDigits(cfgDir string) bool {
	lc, err := loadLaunchConfig(cfgDir)
	if err != nil {
		return true
	}
	mode := strings.ToLower(strings.TrimSpace(lc.Fleet.Confirm))
	return mode != "" && mode != "auto"
}

func fleetRemoteConfirmOn(cfgDir string) bool {
	lc, err := loadLaunchConfig(cfgDir)
	return err == nil && lc.Fleet.RemoteConfirm
}
