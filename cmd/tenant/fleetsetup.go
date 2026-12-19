package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/version"
)

type enrolled struct {
	Name      string
	Code      string
	TTL       time.Duration
	Expires   time.Time
	Addresses []string
	Digits    bool
	Groups    []string
}

func (o fleetOps) issueCode(name string, ttl time.Duration, adopt, by string, groups ...string) (enrolled, error) {
	id, err := fleetIdentity(o.cfgDir)
	if err != nil {
		return enrolled{}, err
	}
	if len(groups) > 0 {
		f, err := o.schemes()
		if err != nil {
			return enrolled{}, err
		}
		for i, g := range groups {
			found, err := f.Group(g)
			if err != nil {
				return enrolled{}, err
			}
			groups[i] = found.Name
		}
		slices.Sort(groups)
		groups = slices.Compact(groups)
	}
	addrs, err := o.store.Addresses()
	if err != nil {
		return enrolled{}, err
	}
	if len(addrs) == 0 {
		return enrolled{}, errors.New("the master has no address for a machine to dial yet: tenant fleet address add HOST:PORT")
	}
	if ttl == 0 {
		ttl = fleet.DefaultEnrollTTL
	}
	expires := time.Now().Add(ttl)
	code, err := o.store.CreateEnrollment(id.Fingerprint, name, ttl, adopt)
	if err != nil {
		return enrolled{}, err
	}
	detail := "valid for " + ttl.String()
	if len(groups) > 0 {
		if err := o.store.SetEnrollmentGroups(name, groups); err != nil {
			return enrolled{}, fmt.Errorf("the code was made, but its groups were not kept, so it is not shown: make it again (%w)", err)
		}
		detail += "; joins group(s) " + strings.Join(groups, ", ")
	}
	if by != "" {
		detail += "; asked by " + by
	}
	o.audit(fleet.Machine{Name: name, ID: adopt}, "code issued", detail)
	return enrolled{Name: name, Code: code, TTL: ttl, Expires: expires, Addresses: addrs, Digits: fleetConfirmDigits(o.cfgDir), Groups: groups}, nil
}

func (o fleetOps) joinEnrollGroups(m fleet.Machine) (joined, gone []string) {
	groups, err := o.store.TakeEnrollmentGroups(m.ID)
	if err != nil || len(groups) == 0 {
		return nil, nil
	}
	f, err := o.schemes()
	if err != nil {
		return nil, groups
	}
	for _, g := range groups {
		if _, err := f.AddMembers(g, []string{m.ID}); err != nil {
			gone = append(gone, g)
			continue
		}
		joined = append(joined, g)
	}
	if len(joined) > 0 {
		o.auditSettings("groups", "machine joined as it enrolled", fleetName(m.Name)+" ("+m.ID+"): "+strings.Join(joined, ", "))
	}
	return joined, gone
}

type pasteLine struct{ For, Line string }

var (
	codeShape    = regexp.MustCompile(`^tntfleet2_[A-Za-z0-9_-]+$`)
	repoShape    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	releaseShape = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)
)

func installScripts() string {
	r := updateRepo()
	if !repoShape.MatchString(r) || strings.Contains(r, "..") {
		return ""
	}
	if !devBuild() && releaseShape.MatchString(version.Version) {
		return "https://github.com/" + r + "/releases/download/v" + version.Version + "/"
	}
	return "https://github.com/" + r + "/releases/latest/download/"
}

func enrollPaste(code string) (lines []pasteLine, note string) {
	if len(code) > 8<<10 || !codeShape.MatchString(code) {
		return nil, "This is not an enrollment code, so there is nothing to paste."
	}
	q := "'" + code + "'"
	if base := installScripts(); base == "" {
		note = "This build of Tenant names no release repository, so it cannot print the line that installs Tenant too: install it on the new machine first, then paste a line below."
	} else {
		lines = append(lines,
			pasteLine{"Linux, macOS, nothing installed (sudo asks for your password)",
				"curl -fsSL " + base + "install.sh | TENANT_CHILD=system TENANT_ENROLL_CODE=" + q + " sudo --preserve-env=TENANT_CHILD,TENANT_ENROLL_CODE sh"},
			pasteLine{"Windows, nothing installed (PowerShell run as administrator)",
				"$env:TENANT_CHILD='system'; $env:TENANT_ENROLL_CODE=" + q + "; irm " + base + "install.ps1 | iex"})
	}
	return append(lines,
		pasteLine{"Linux, macOS, Tenant in /usr/local/bin (in a root shell)", "printf '%s\\n' " + q + " | tenant child install --system"},
		pasteLine{"Windows, Tenant under Program Files (PowerShell run as administrator)", q + " | tenant child install --system"}), note
}

func addressWarning(addrs []string) string {
	var names []string
	ips := 0
	for _, a := range addrs {
		host, _, err := net.SplitHostPort(a)
		ip, perr := netip.ParseAddr(host)
		if err != nil || perr != nil {
			names = append(names, a)
			continue
		}
		if ip = ip.Unmap(); !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return ""
		}
		ips++
	}
	if ips == 0 {
		return ""
	}
	w := "warning: every IP address this code carries is private, link-local or loopback: a machine at another site cannot dial these."
	if len(names) > 0 {
		w += " (" + strings.Join(names, ", ") + " is a name, and works from there only if it leads there to this computer.)"
	}
	return w + " Add one it can reach (an overlay network's address, or a public one): tenant fleet address add HOST:PORT"
}

func enrollText(e enrolled) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The code above enrolls one machine as %s. It works once and expires in %s (at %s).\n", fleetName(e.Name), e.TTL, fleetTime(e.Expires))
	fmt.Fprintf(&b, "The machine dials %s   (change: tenant fleet address add|remove HOST:PORT)\n", strings.Join(e.Addresses, ", "))
	if w := addressWarning(e.Addresses); w != "" {
		b.WriteString(w + "\n")
	}
	if len(e.Groups) > 0 {
		fmt.Fprintf(&b, "It joins group(s) %s as it enrolls, and starts with their rules.\n", strings.Join(e.Groups, ", "))
	}
	lines, note := enrollPaste(e.Code)
	b.WriteString("\nOn the new machine, paste one line in an elevated terminal. The child is a service that runs as root or SYSTEM, from boot:\n")
	if note != "" {
		b.WriteString("  " + note + "\n")
	}
	for _, l := range lines {
		fmt.Fprintf(&b, "  %s:\n    %s\n", l.For, l.Line)
	}
	if e.Digits {
		fmt.Fprintf(&b, "\nIt prints six digits and waits. Then, here:  tenant fleet confirm %s", fleetName(e.Name))
	} else {
		fmt.Fprintf(&b, "\nThat is all: the code confirms it, and it starts with a copy of this Tenant's approval settings.\n"+
			"Whoever has the code can join as %s until it is used or expires, so paste it only on that machine.\n"+
			"To have every machine wait for six digits typed here as well: tenant fleet digits on", fleetName(e.Name))
	}
	return b.String()
}

func fleetAddressCmd(args []string) error {
	cli, err := openFleetCLI(flag.NewFlagSet("fleet address", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if _, err := fleetIdentity(cli.c.cfgDir); err != nil {
		return err
	}
	have, err := cli.store.Addresses()
	if err != nil {
		return err
	}
	usage := errors.New("usage: tenant fleet address [list | add HOST:PORT | remove HOST:PORT]")
	verb := "list"
	if len(cli.pos) > 0 {
		verb = cli.pos[0]
	}
	switch {
	case verb == "list" && len(cli.pos) <= 1:
	case verb == "add" && len(cli.pos) == 2:
		if slices.Contains(have, cli.pos[1]) {
			return fmt.Errorf("%s is on the list already", fleetQuote(cli.pos[1]))
		}
		have = append(have, cli.pos[1])
		if err := cli.store.SetAddresses(have); err != nil {
			return err
		}
	case (verb == "remove" || verb == "rm") && len(cli.pos) == 2:
		i := slices.Index(have, cli.pos[1])
		if i < 0 {
			return fmt.Errorf("%s is not on the list", fleetQuote(cli.pos[1]))
		}
		have = slices.Delete(have, i, i+1)
		if err := cli.store.SetAddresses(have); err != nil {
			return err
		}
	default:
		return usage
	}
	if verb != "list" {
		_ = fleet.AddressesChanged.Audit(context.Background(), "addresses", strings.Join(have, ", "), "surface", surfaceCLI)
	}
	if len(have) == 0 {
		fmt.Println("A new machine is given no address, so no code can be made: tenant fleet address add HOST:PORT")
		return nil
	}
	fmt.Println("A new machine dials, in this order:")
	for _, a := range have {
		fmt.Println("  " + a)
	}
	if w := addressWarning(have); w != "" {
		fmt.Println(w)
	}
	return nil
}
