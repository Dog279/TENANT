package main

// `tenant dashboard` and a running Tenant that follows config.json (TEN-608),
// on real listeners. Every listener here is on a loopback address: a first
// listener on another one puts a firewall prompt on the screen of whoever is
// using the computer the tests run on.

import (
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// freeLoopback is a loopback address nothing listens on now.
func freeLoopback(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// runningLab is a lanLab as a Tenant that is already running: its config.json
// is on disk with both addresses in it, the dashboard is up, and (follow) it
// looks at the file as serve and the terminal app do.
func runningLab(t *testing.T, flagged lanFlag, follow bool) *lanLab {
	t.Helper()
	l := newLANLab(t, flagged)
	l.c.lc.Dashboard.Addr, l.c.lc.Dashboard.LAN.Addr = freeLoopback(t), freeLoopback(t)
	l.m.cfg.Addr, l.m.lan.addr = l.c.lc.Dashboard.Addr, l.c.lc.Dashboard.LAN.Addr
	if err := l.c.lc.Save(l.c.cfgDir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l.m.base = ctx
	if _, err := l.m.Enable(); err != nil {
		t.Fatal(err)
	}
	if follow {
		go l.m.followLAN(10 * time.Millisecond)
	}
	return l
}

// dash runs `tenant dashboard <args>` against the lab's directories.
func (l *lanLab) dash(args ...string) (string, error) {
	var out bytes.Buffer
	err := runDashboard(context.Background(), append(args, "--config", l.c.cfgDir, "--data", l.c.dataDir), &out)
	return out.String(), err
}

func shortApplyWait(t *testing.T, d time.Duration) {
	t.Helper()
	was := dashboardApplyWait
	dashboardApplyWait = d
	t.Cleanup(func() { dashboardApplyWait = was })
}

// The report in TEN-608: Tenant runs as a service, and its dashboard has to
// be opened to the local network without stopping it. The one-shot command
// writes config.json, the running Tenant brings the listener up by itself,
// and the command says where it is, with which certificate, what the system
// will ask, and where the sign-in key is. Off works the same way back.
func TestTenantDashboardServeLANReachesARunningTenant(t *testing.T) {
	shortApplyWait(t, 5*time.Second)
	l := runningLab(t, lanFlag{}, true)
	lanAddr := l.c.lc.Dashboard.LAN.Addr

	if out, err := l.dash("status"); err != nil || !strings.Contains(out, "running at http://"+l.c.lc.Dashboard.Addr) || !strings.Contains(out, "local network: off") {
		t.Fatalf("status before: %v\n%s", err, out)
	}

	out, err := l.dash("serve", "lan")
	if err != nil {
		t.Fatalf("serve lan: %v\n%s", err, out)
	}
	for _, want := range []string{"https://" + lanAddr, "SHA-256 fingerprint", lanFirewallNote(runtime.GOOS, lanAddr), "sign in: the auth token is in " + dashboardAuthTokenPath(l.c.cfgDir),
		// It answered this computer: what stops another one is a firewall.
		"This computer connected to it just now, at " + lanAddr + ".", "a firewall is dropping the connection"} {
		if !strings.Contains(out, want) {
			t.Errorf("serve lan did not say %q:\n%s", want, out)
		}
	}
	if code, err := httpStatus(t, l.client(), "https://"+lanAddr+"/healthz"); err != nil || code != 200 {
		t.Fatalf("a browser on the network after serve lan: %d, %v", code, err)
	}
	if !strings.Contains(l.said(), "also serving the local network at https://"+lanAddr) {
		t.Errorf("the running Tenant did not say it took the change up: %q", l.said())
	}
	if lc, _ := loadLaunchConfig(l.c.cfgDir); !lc.Dashboard.LAN.Enabled {
		t.Error("config.json does not have the choice")
	}
	if out, _ := l.dash("status"); !strings.Contains(out, "https://"+lanAddr) || !strings.Contains(out, ", answering") || !strings.Contains(out, "This computer connected to it just now") {
		t.Errorf("status while served:\n%s", out)
	}

	if out, err := l.dash("serve", "off"); err != nil || !strings.Contains(out, "no longer served to the local network") {
		t.Fatalf("serve off: %v\n%s", err, out)
	}
	if conn, err := net.DialTimeout("tcp", lanAddr, time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("the listener is still up after serve off")
	}
	if lc, _ := loadLaunchConfig(l.c.cfgDir); lc.Dashboard.LAN.Enabled {
		t.Error("config.json still has it on")
	}
}

// What the command says when it cannot show the listener answering: nobody
// is running (saved for the next start, and no error), a Tenant that does
// not follow the file (an error that says to restart it), another program on
// the port (an error that names the port), a bad address, and no config yet.
func TestTenantDashboardServeLANSaysWhatItCouldNotDo(t *testing.T) {
	shortApplyWait(t, 300*time.Millisecond)

	l := runningLab(t, lanFlag{}, false) // a Tenant from before this command: it never looks at the file
	out, err := l.dash("serve", "lan")
	if err == nil || !strings.Contains(err.Error(), "has not opened "+l.c.lc.Dashboard.LAN.Addr) || !strings.Contains(err.Error(), "tenant service restart") {
		t.Fatalf("a Tenant that does not follow the file: %v\n%s", err, out)
	}

	squatter, err := net.Listen("tcp", l.c.lc.Dashboard.LAN.Addr)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.c.lc.Dashboard.LAN.Addr)
	if _, err := l.dash("serve", "lan"); err == nil || !strings.Contains(err.Error(), "Another program answers on port "+port) {
		t.Fatalf("another program on the port: %v", err)
	}
	_ = squatter.Close()

	// Another program that speaks TLS there, with a certificate of its own,
	// is not taken for the listener either.
	certPEM, keyPEM, err := newLANCertificate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	other, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := tls.Listen("tcp", l.c.lc.Dashboard.LAN.Addr, &tls.Config{Certificates: []tls.Certificate{other}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := stranger.Accept()
			if err != nil {
				return
			}
			go func() { _ = conn.(*tls.Conn).Handshake(); _ = conn.Close() }()
		}
	}()
	if out, err := l.dash("serve", "lan"); err == nil || !strings.Contains(err.Error(), "Another program answers on port "+port) {
		t.Fatalf("another TLS server on the port: %v\n%s", err, out)
	}
	_ = stranger.Close()

	_ = l.m.Shutdown()
	if out, err := l.dash("serve", "lan"); err != nil || !strings.Contains(out, "No Tenant is running now") || !strings.Contains(out, "https://"+l.c.lc.Dashboard.LAN.Addr) {
		t.Fatalf("nobody running: %v\n%s", err, out)
	}
	if lc, _ := loadLaunchConfig(l.c.cfgDir); !lc.Dashboard.LAN.Enabled {
		t.Error("nobody running: the choice was not saved for the next start")
	}

	if _, err := l.dash("serve", "lan", "not-an-address"); err == nil || !strings.Contains(err.Error(), "is not a host:port address") {
		t.Errorf("a bad address: %v", err)
	}
	if _, err := l.dash("serve"); err == nil || !strings.Contains(err.Error(), "usage: tenant dashboard") {
		t.Errorf("half a command: %v", err)
	}
	if err := os.Remove(launchConfigPath(l.c.cfgDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.dash("serve", "lan"); err == nil || !strings.Contains(err.Error(), "tenant setup") {
		t.Errorf("no config.json yet: %v", err)
	}
}

// A running Tenant follows only config.json's dashboard.lan. An edit to
// anything else leaves a listener that --dashboard-lan turned on for this run
// alone, a file that cannot be read changes nothing, and an address that
// cannot be listened on leaves the listener where it was.
func TestARunningTenantFollowsOnlyTheLANPartOfConfig(t *testing.T) {
	l := runningLab(t, lanFlag{on: true}, true) // on for this run; config.json says off
	lanAddr := l.c.lc.Dashboard.LAN.Addr
	up := func(addr string) bool {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	}
	settle := func() { time.Sleep(150 * time.Millisecond) } // many looks at the file
	save := func(edit func(*launchConfig)) {
		t.Helper()
		if err := persistLaunchConfig(l.c.cfgDir, nil, edit); err != nil {
			t.Fatal(err)
		}
	}
	if !up(lanAddr) {
		t.Fatal("the flag did not bring the listener up")
	}

	save(func(lc *launchConfig) { lc.Provider = "echo" })
	settle()
	if !up(lanAddr) {
		t.Fatal("an edit to another part of config.json took the listener down")
	}

	if err := os.WriteFile(launchConfigPath(l.c.cfgDir), []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	settle()
	if !up(lanAddr) {
		t.Fatal("a config.json that cannot be read took the listener down")
	}

	// The file is whole again and moves the listener to a port something
	// else holds: it stays where it was, and says so.
	squatter, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer squatter.Close()
	whole := &launchConfig{}
	whole.Dashboard.Addr = l.m.cfg.Addr
	whole.Dashboard.LAN.Enabled, whole.Dashboard.LAN.Addr = true, squatter.Addr().String()
	if err := whole.Save(l.c.cfgDir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(l.said(), "still serving "+lanAddr) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if said := l.said(); !strings.Contains(said, "not served to the local network at "+squatter.Addr().String()) || !strings.Contains(said, "still serving "+lanAddr) || !up(lanAddr) {
		t.Fatalf("a move to a taken port: listener up=%v, said %q", up(lanAddr), said)
	}

	save(func(lc *launchConfig) { lc.Dashboard.LAN.Enabled = false })
	deadline = time.Now().Add(5 * time.Second)
	for up(lanAddr) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if up(lanAddr) {
		t.Fatal("turned off in config.json, the listener is still up")
	}
}

// A port that cannot be listened on says who holds it and what to do: the
// report was "the port was locked", with the background service still on it.
func TestAListenFailureSaysWhoHoldsThePort(t *testing.T) {
	l := runningLab(t, lanFlag{}, false)
	second := &dashboardManager{base: context.Background(), cfg: l.m.cfg}
	if _, err := second.Enable(); err == nil || !strings.Contains(err.Error(), "A Tenant is already serving there") || !strings.Contains(err.Error(), "tenant dashboard serve lan") {
		_ = second.Shutdown()
		t.Fatalf("a second Tenant on the dashboard's address: %v", err)
	}

	squatter, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer squatter.Close()
	_, port, _ := net.SplitHostPort(squatter.Addr().String())
	other := &dashboardManager{base: context.Background(), cfg: l.m.cfg}
	other.cfg.Addr = squatter.Addr().String()
	if _, err := other.Enable(); err == nil || !strings.Contains(err.Error(), "Another program is using port "+port) {
		_ = other.Shutdown()
		t.Fatalf("another program on the address: %v", err)
	}

	if runtime.GOOS != "windows" { // Winsock's own code for it is checked where it is built
		err := listenTrouble("0.0.0.0:80", &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EACCES)})
		if !strings.Contains(err.Error(), "does not let Tenant listen on port 80") {
			t.Errorf("a port the system refuses: %v", err)
		}
	}
	plain := &net.OpError{Op: "listen", Err: os.ErrInvalid}
	if got := listenTrouble("127.0.0.1:1", plain); got != error(plain) {
		t.Errorf("any other failure is passed on as it is, got %v", got)
	}
}
