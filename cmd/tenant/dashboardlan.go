package main

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"tenant/internal/config"
	"tenant/internal/dashboard"
	"tenant/internal/logs/catalog"
	"tenant/internal/secrets"
)

const (
	defaultDashboardLANAddr = "0.0.0.0:9771"

	dashboardLANCertFile = "dashboard-lan-cert.pem"
	dashboardLANKeyFile  = "dashboard-lan-key.pem"

	lanCertLife  = 2 * 365 * 24 * time.Hour
	lanCertRenew = 30 * 24 * time.Hour
)

type lanFlag struct {
	on   bool
	addr string
}

func (f *lanFlag) String() string { return f.addr }

func (f *lanFlag) IsBoolFlag() bool { return true }

func (f *lanFlag) Set(v string) error {
	switch v {
	case "true":
		f.on = true
	case "false":
		*f = lanFlag{}
	default:
		if _, _, err := net.SplitHostPort(v); err != nil {
			return fmt.Errorf("%s is not a host:port address", fleetQuote(v))
		}
		f.on, f.addr = true, v
	}
	return nil
}

type dashLAN struct {
	cfgDir string
	lc     *launchConfig
	want   bool
	addr   string

	cancel context.CancelFunc
	done   chan struct{}
	bound  string
	about  string
}

func newDashLAN(c *commonFlags, flag lanFlag) *dashLAN {
	l := &dashLAN{cfgDir: c.cfgDir, lc: c.lc, addr: defaultDashboardLANAddr}
	if c.lc != nil {
		l.want = c.lc.Dashboard.LAN.Enabled
		if c.lc.Dashboard.LAN.Addr != "" {
			l.addr = c.lc.Dashboard.LAN.Addr
		}
	}
	if flag.on {
		l.want = true
		if flag.addr != "" {
			l.addr = flag.addr
		}
	}
	return l
}

func lanNames() []string {
	name, err := os.Hostname()
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if err != nil || name == "" {
		return nil
	}
	short, _, _ := strings.Cut(name, ".")
	out := []string{name}
	for _, n := range []string{short, short + ".local"} {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func lanAddresses() []net.IP {
	out := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() {
			out = append(out, n.IP)
		}
	}
	return out
}

func certFingerprint(cert tls.Certificate) string {
	if len(cert.Certificate) == 0 {
		return ""
	}
	sum := sha256.Sum256(cert.Certificate[0])
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func newLANCertificate(now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	names := lanNames()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Tenant dashboard", Organization: []string{"Tenant"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(lanCertLife),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              append(names, "localhost"),
		IPAddresses:           lanAddresses(),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

func lanCertificate(cfgDir string, lc *launchConfig) (cert tls.Certificate, about string, err error) {
	if lc != nil && lc.Dashboard.TLSCert != "" && lc.Dashboard.TLSKey != "" {
		if cert, err = tls.LoadX509KeyPair(lc.Dashboard.TLSCert, lc.Dashboard.TLSKey); err != nil {
			return cert, "", fmt.Errorf("dashboard.tls_cert and tls_key: %w", err)
		}
		return cert, "your own (dashboard.tls_cert), SHA-256 fingerprint " + certFingerprint(cert), nil
	}
	certPath, keyPath := lanCertPaths(cfgDir, nil)
	if cert, err = tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		if leaf, perr := x509.ParseCertificate(cert.Certificate[0]); perr == nil && time.Now().Before(leaf.NotAfter.Add(-lanCertRenew)) {
			return cert, "self-signed, SHA-256 fingerprint " + certFingerprint(cert), nil
		}
	}
	certPEM, keyPEM, err := newLANCertificate(time.Now())
	if err != nil {
		return cert, "", fmt.Errorf("making the certificate: %w", err)
	}
	if err := secrets.WriteFile(keyPath, keyPEM); err != nil {
		return cert, "", fmt.Errorf("saving the certificate's key: %w", err)
	}
	if err := secrets.WriteFile(certPath, certPEM); err != nil {
		return cert, "", fmt.Errorf("saving the certificate: %w", err)
	}
	if cert, err = tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return cert, "", err
	}
	return cert, "self-signed, made now, SHA-256 fingerprint " + certFingerprint(cert), nil
}

func lanCertPaths(cfgDir string, lc *launchConfig) (certPath, keyPath string) {
	if lc != nil && lc.Dashboard.TLSCert != "" && lc.Dashboard.TLSKey != "" {
		return lc.Dashboard.TLSCert, lc.Dashboard.TLSKey
	}
	return filepath.Join(cfgDir, dashboardLANCertFile), filepath.Join(cfgDir, dashboardLANKeyFile)
}

func lanNote(cfgDir string, lc *launchConfig) string {
	if lc == nil || !lc.Dashboard.LAN.Enabled {
		return ""
	}
	certPath, keyPath := lanCertPaths(cfgDir, lc)
	fingerprint := "not made yet: it is made when the listener first starts"
	if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		fingerprint = "SHA-256 fingerprint " + certFingerprint(cert)
	}
	return "; also served to the local network on " + cmp.Or(lc.Dashboard.LAN.Addr, defaultDashboardLANAddr) + " over HTTPS (certificate " + fingerprint + ")"
}

func lanURLs(addr string) []string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	if ip, perr := netip.ParseAddr(host); perr != nil || !ip.IsUnspecified() {
		return []string{"https://" + net.JoinHostPort(host, port)}
	}
	var out []string
	for _, ip := range lanAddresses() {
		if v4 := ip.To4(); v4 != nil && v4.IsPrivate() {
			out = append(out, "https://"+net.JoinHostPort(v4.String(), port))
		}
	}
	if len(out) == 0 {
		out = []string{"https://<this computer's address>:" + port}
	}
	return out
}

func (m *dashboardManager) lanSaidLocked() string {
	l := m.lan
	if l == nil || l.bound == "" {
		return ""
	}
	return lanSaid(l.bound, l.about)
}

func lanSaid(bound, about string) string {
	return "dashboard: also serving the local network at " + strings.Join(lanURLs(bound), ", ") + " (listening on " + bound + ")\n" +
		"  certificate: " + about + "\n" +
		"  A browser warns about this certificate the first time: compare the fingerprint it shows with this one before you go on. " +
		"Sign in with the same key as on this computer. Only this computer and private network addresses may connect.\n" +
		"  " + lanFirewallNote(runtime.GOOS, bound)
}

func lanFirewallNote(goos, bound string) string {
	_, port, err := net.SplitHostPort(bound)
	if err != nil {
		_, port, _ = net.SplitHostPort(defaultDashboardLANAddr)
	}
	switch goos {
	case "windows":
		return "Windows asks once whether Tenant may accept connections: choose Allow access. " +
			"Where it does not ask (a service is asked nothing) or was refused before, let the port in from an elevated PowerShell: " +
			`New-NetFirewallRule -DisplayName "Tenant dashboard" -Direction Inbound -Action Allow -Protocol TCP -LocalPort ` + port
	case "darwin":
		return "If the macOS firewall is on, it asks once whether tenant may accept incoming connections: choose Allow. " +
			"If that was refused before, allow tenant under System Settings > Network > Firewall > Options."
	}
	return "If this computer runs a firewall, it has to let this port in from the local network: " +
		"sudo ufw allow " + port + "/tcp, or sudo firewall-cmd --permanent --add-port=" + port + "/tcp and then sudo firewall-cmd --reload."
}

func (m *dashboardManager) startLANLocked() error {
	l := m.lan
	if l == nil || !m.running || m.srv == nil {
		return errors.New("the dashboard is not running: /dashboard on first")
	}
	if l.bound != "" {
		return nil
	}
	lan := dashboard.LAN{Names: lanNames()}
	if l.lc != nil {
		for _, n := range l.lc.Dashboard.LAN.Allow {
			p, err := netip.ParsePrefix(strings.TrimSpace(n))
			if err != nil {
				return fmt.Errorf("dashboard.lan.allow: %s is not a network like 100.64.0.0/10", fleetQuote(n))
			}
			lan.Allow = append(lan.Allow, p.Masked())
		}
	}
	var err error
	if lan.Cert, l.about, err = lanCertificate(l.cfgDir, l.lc); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", l.addr)
	if err != nil {
		return listenTrouble(l.addr, err)
	}
	lctx, cancel := context.WithCancel(m.base)
	done := make(chan struct{})
	srv := m.srv
	go func() {
		err := srv.ServeLAN(lctx, ln, lan)
		close(done)
		if err == nil {
			return
		}
		m.mu.Lock()
		current := l.done == done
		if current {
			l.cancel, l.done, l.bound = nil, nil, ""
		}
		m.mu.Unlock()
		if current && m.notify != nil {
			m.notify("dashboard: no longer served to the local network: " + err.Error())
		}
	}()
	l.cancel, l.done, l.bound = cancel, done, ln.Addr().String()
	return nil
}

func (m *dashboardManager) stopLANLocked() {
	l := m.lan
	if l == nil || l.bound == "" {
		return
	}
	cancel, done := l.cancel, l.done
	l.cancel, l.done, l.bound = nil, nil, ""
	cancel()
	<-done
}

func lanRecord(state, address, surface string) {
	_ = catalog.DashboardLAN.Audit(context.Background(), "state", state, "address", address, "actor", actorOperator, "surface", surface)
}

func (l *dashLAN) persist() error {
	if l.lc == nil {
		return nil
	}
	return persistLaunchConfig(l.cfgDir, l.lc, func(lc *launchConfig) {
		lc.Dashboard.LAN.Enabled, lc.Dashboard.LAN.Addr = l.want, l.addr
	})
}

func (m *dashboardManager) ServeLAN(addr string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lan
	if l == nil {
		return "", errors.New("serving the dashboard to the local network is not available in this session")
	}
	if addr != "" {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return "", fmt.Errorf("%s is not a host:port address, like %s", fleetQuote(addr), defaultDashboardLANAddr)
		}
	}
	if !m.running {
		return "", errors.New("the dashboard is not running: /dashboard on first")
	}
	was := l.addr
	if addr != "" && addr != l.addr {
		m.stopLANLocked()
		l.addr = addr
	}
	fresh := l.bound == ""
	if err := m.startLANLocked(); err != nil {
		l.addr = was
		if l.want {
			_ = m.startLANLocked()
		}
		return "", err
	}
	l.want = true
	if fresh {
		lanRecord("on", l.bound, surfaceTUI)
	}
	return m.lanSaidLocked(), l.persist()
}

func (m *dashboardManager) StopLAN() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lan
	if l == nil || !l.want && l.bound == "" {
		return "dashboard: it is not served to the local network", nil
	}
	was := l.bound
	m.stopLANLocked()
	l.want = false
	lanRecord("off", was, surfaceTUI)
	return "dashboard: no longer served to the local network; this computer and the tailnet reach it as before", l.persist()
}

func (m *dashboardManager) followLAN(every time.Duration) {
	l := m.lan
	if l == nil || l.lc == nil {
		return
	}
	stamp := func() (s [2]int64) {
		if fi, err := os.Stat(launchConfigPath(l.cfgDir)); err == nil {
			s = [2]int64{fi.ModTime().UnixNano(), fi.Size()}
		}
		return s
	}
	m.mu.Lock()
	seen, last := stamp(), l.lc.Dashboard.LAN
	m.mu.Unlock()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-m.base.Done():
			return
		case <-t.C:
		}
		now := stamp()
		if now == seen {
			continue
		}
		seen = now
		lc, err := loadLaunchConfig(l.cfgDir)
		if err != nil {
			continue
		}
		next := lc.Dashboard.LAN
		if next.Enabled == last.Enabled && next.Addr == last.Addr && slices.Equal(next.Allow, last.Allow) {
			continue
		}
		last = next
		if said := m.applyLAN(next); said != "" && m.notify != nil {
			m.notify(said)
		}
	}
}

func (m *dashboardManager) applyLAN(next config.DashboardLAN) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lan
	addr := cmp.Or(next.Addr, defaultDashboardLANAddr)
	sameNets := slices.Equal(next.Allow, l.lc.Dashboard.LAN.Allow)
	l.lc.Dashboard.LAN = next
	if !next.Enabled {
		was := l.bound
		m.stopLANLocked()
		l.want = false
		if was == "" {
			return ""
		}
		lanRecord("off", was, surfaceConfigFile)
		return "dashboard: no longer served to the local network (config.json changed); this computer and the tailnet reach it as before"
	}
	if l.want && l.addr == addr && sameNets && (l.bound != "" || !m.running) {
		return ""
	}
	was, served := l.addr, l.bound != ""
	m.stopLANLocked()
	l.addr, l.want = addr, true
	if !m.running {
		return ""
	}
	if err := m.startLANLocked(); err != nil {
		said := "dashboard: not served to the local network at " + addr + ": " + err.Error()
		if served {
			l.addr = was
			if m.startLANLocked() == nil {
				said += "; still serving " + l.bound
			}
		}
		return said
	}
	lanRecord("on", l.bound, surfaceConfigFile)
	return m.lanSaidLocked()
}

func (m *dashboardManager) LANStatus() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lanSaidLocked()
}
