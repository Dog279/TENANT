package main

// dashboardctl.go is `tenant dashboard`: where the dashboard is served, and
// the one-shot way to change whether the local network reaches it (TEN-608).
//
// A fresh install runs as a service with the dashboard on this computer
// only, and the terminal app's /dashboard serve lan cannot be typed while
// that service holds the data directory. This command writes dashboard.lan
// in config.json, which the running Tenant follows (dashboardManager.followLAN),
// waits to see the listener answer, and says where a browser finds it.
//
// It writes config.json and nothing else, so the rule in dashboardlan.go
// stands: only the keyboard, a launch flag or the config file turns the
// listener on, never the dashboard, the API key or a tool.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

const dashboardUsage = `usage: tenant dashboard [status]
       tenant dashboard serve lan [HOST:PORT]
       tenant dashboard serve off`

// dashboardApplyWait is how long the command waits for a running Tenant to
// take a change up: it looks at config.json every settingsWatchInterval.
var dashboardApplyWait = 4 * settingsWatchInterval

func cmdDashboard(ctx context.Context, args []string) error {
	return runDashboard(ctx, args, os.Stdout)
}

func runDashboard(ctx context.Context, args []string, out io.Writer) error {
	var words []string // the verbs come before the flags, or after them
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		words, args = append(words, args[0]), args[1:]
	}
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	c := bindCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	words = append(words, fs.Args()...)
	if err := c.resolveDirs(); err != nil {
		return err
	}
	verb := func(i int) string {
		if i < len(words) {
			return strings.ToLower(words[i])
		}
		return ""
	}
	switch {
	case len(words) == 0, len(words) == 1 && verb(0) == "status":
		return dashboardStatus(ctx, c, out)
	case verb(0) == "serve" && verb(1) == "lan" && len(words) <= 3:
		return dashboardReach(ctx, c, true, verb(2), out)
	case verb(0) == "serve" && verb(1) == "off" && len(words) == 2:
		return dashboardReach(ctx, c, false, "", out)
	}
	return errors.New(dashboardUsage)
}

// dashboardReach saves whether the local network reaches the dashboard, then
// says what a running Tenant did about it.
func dashboardReach(ctx context.Context, c *commonFlags, on bool, addr string, out io.Writer) error {
	if addr != "" {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return fmt.Errorf("%s is not a host:port address, like %s", fleetQuote(addr), defaultDashboardLANAddr)
		}
	}
	if _, err := os.Stat(launchConfigPath(c.cfgDir)); err != nil {
		return fmt.Errorf("there is no %s yet: run `tenant setup` first, which asks this too", launchConfigPath(c.cfgDir))
	}
	defer fileEvents(c)() // config.json's change record
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return err
	}
	// The certificate is made before the choice is saved, so the running
	// Tenant finds this one instead of making its own a moment later.
	if on {
		if _, _, err := lanCertificate(c.cfgDir, lc); err != nil {
			return err
		}
	}
	if err := persistLaunchConfig(c.cfgDir, lc, func(lc *launchConfig) {
		lc.Dashboard.LAN.Enabled = on
		if addr != "" {
			lc.Dashboard.LAN.Addr = addr
		}
	}); err != nil {
		return err
	}
	return dashboardSaid(ctx, c.cfgDir, lc, out)
}

// dashboardSaid says what dashboard.lan in a config.json just saved does now:
// whether a running Tenant took it up, and for a listener that is on, where a
// browser finds it, its certificate, what the system asks the first time and
// where the sign-in key is. `tenant dashboard serve` and `tenant setup` end
// with it. The error is a change the running Tenant did not take up.
func dashboardSaid(ctx context.Context, cfgDir string, lc *launchConfig, out io.Writer) error {
	bound := cmp.Or(lc.Dashboard.LAN.Addr, defaultDashboardLANAddr)
	running := tenantAt(cmp.Or(lc.Dashboard.Addr, defaultDashboardAddr))
	cert, cerr := tls.LoadX509KeyPair(lanCertPaths(cfgDir, lc))

	if !lc.Dashboard.LAN.Enabled {
		fmt.Fprintln(out, "dashboard: no longer served to the local network; this computer and the tailnet reach it as before")
		if running && cerr == nil && !awaitLAN(ctx, bound, cert, false) {
			return fmt.Errorf("saved, but the running Tenant is still serving %s after %s: restart it (`tenant service restart`)", bound, dashboardApplyWait)
		}
		return nil
	}
	if cerr != nil {
		return fmt.Errorf("the listener's certificate: %w", cerr)
	}
	switch {
	case !lc.Dashboard.IsEnabled():
		fmt.Fprintln(out, "dashboard: saved, but the dashboard itself is switched off (dashboard.enabled): /dashboard on in the terminal app turns it on. Then:")
	case !running:
		fmt.Fprintln(out, "dashboard: saved. No Tenant is running now; the next one that starts (`tenant service start`, `tenant serve` or `tenant tui`) serves it:")
	case !awaitLAN(ctx, bound, cert, true):
		why := "It may be a Tenant from before this command (restart it: `tenant service restart`), or the system refused the port: the log book has its reason (`tenant logs`)."
		if conn, derr := net.DialTimeout("tcp", hereAddr(bound), time.Second); derr == nil {
			_ = conn.Close()
			_, port, _ := net.SplitHostPort(bound)
			why = "Another program answers on port " + port + ": give Tenant another one (`tenant dashboard serve lan 0.0.0.0:PORT`)."
		}
		return fmt.Errorf("saved, but the running Tenant has not opened %s after %s. %s", bound, dashboardApplyWait, why)
	}
	fmt.Fprintln(out, lanSaid(bound, "SHA-256 fingerprint "+certFingerprint(cert)))
	fmt.Fprintln(out, "  sign in: "+dashboardTokenHint(cfgDir, lc))
	if running {
		fmt.Fprintln(out, "  "+lanReachedHere(bound))
	}
	return nil
}

// lanReachedHere says that this computer just connected to the listener, and
// what it means when another one cannot. The check dials the address the
// line names, so a listener that answers it is listening: a browser on
// another computer that waits and then gives up was stopped by a firewall,
// on this computer or between the two.
func lanReachedHere(bound string) string {
	return "This computer connected to it just now, at " + hereAddr(bound) + ". If a browser on another computer waits and then gives up, " +
		"Tenant is listening and a firewall is dropping the connection: see the line about the firewall above."
}

// dashboardStatus says where the dashboard is served and how to sign in. It
// reads config.json and asks the two addresses; it changes nothing.
func dashboardStatus(ctx context.Context, c *commonFlags, out io.Writer) error {
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return err
	}
	loop := cmp.Or(lc.Dashboard.Addr, defaultDashboardAddr)
	switch {
	case !lc.Dashboard.IsEnabled():
		fmt.Fprintln(out, "dashboard: switched off (dashboard.enabled in config.json; /dashboard on in the terminal app turns it on)")
	case tenantAt(loop):
		fmt.Fprintln(out, "dashboard: running at http://"+loop+" (this computer)")
	default:
		fmt.Fprintln(out, "dashboard: http://"+loop+" (this computer); no Tenant is running now")
	}
	if !lc.Dashboard.LAN.Enabled {
		fmt.Fprintln(out, "local network: off   ·   `tenant dashboard serve lan` turns it on (HTTPS; a running Tenant takes it up with no restart)")
	} else {
		bound := cmp.Or(lc.Dashboard.LAN.Addr, defaultDashboardLANAddr)
		cert, cerr := tls.LoadX509KeyPair(lanCertPaths(c.cfgDir, lc))
		state := "not answering now"
		if cerr == nil && lanUp(ctx, bound, cert) {
			state = "answering"
		}
		fmt.Fprintln(out, "local network: "+strings.Join(lanURLs(bound), ", ")+" (listening on "+bound+"), "+state)
		if cerr == nil {
			fmt.Fprintln(out, "  certificate: SHA-256 fingerprint "+certFingerprint(cert))
		}
		fmt.Fprintln(out, "  "+lanFirewallNote(runtime.GOOS, bound))
		if state == "answering" {
			fmt.Fprintln(out, "  "+lanReachedHere(bound))
		}
	}
	fmt.Fprintln(out, "sign in: "+dashboardTokenHint(c.cfgDir, lc))
	return nil
}

// lanUp reports whether the LAN listener answers on bound with cert: a TLS
// handshake from this computer whose certificate is the one in the config
// dir, so another program on the same port is not taken for it.
func lanUp(ctx context.Context, bound string, cert tls.Certificate) bool {
	if len(cert.Certificate) == 0 {
		return false
	}
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: time.Second},
		Config:    &tls.Config{InsecureSkipVerify: true}, // no authority signs it; the certificate is compared below
	}
	conn, err := d.DialContext(ctx, "tcp", hereAddr(bound))
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	peer := conn.(*tls.Conn).ConnectionState().PeerCertificates
	return len(peer) > 0 && bytes.Equal(peer[0].Raw, cert.Certificate[0])
}

// awaitLAN waits, for up to dashboardApplyWait, until the LAN listener is up
// (or down), and reports whether it got there.
func awaitLAN(ctx context.Context, bound string, cert tls.Certificate, up bool) bool {
	deadline := time.Now().Add(dashboardApplyWait)
	for {
		if lanUp(ctx, bound, cert) == up {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(listenRetryEvery):
		}
	}
}
