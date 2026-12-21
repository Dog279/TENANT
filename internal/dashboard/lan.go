package dashboard

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"

	"tenant/internal/logs/event"
)

type LAN struct {
	Cert  tls.Certificate
	Names []string
	Allow []netip.Prefix
}

type lanKey struct{}

func lanOf(r *http.Request) *LAN {
	l, _ := r.Context().Value(lanKey{}).(*LAN)
	return l
}

func (s *Server) overTLS(r *http.Request) bool {
	return r.TLS != nil || s.cfg.TLSCert != "" && s.cfg.TLSKey != ""
}

func (l *LAN) from(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap().WithZone("")
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	return slices.ContainsFunc(l.Allow, func(p netip.Prefix) bool { return p.Contains(ip) })
}

func (s *Server) lanHost(r *http.Request, l *LAN) bool {
	local, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	host, port, ok := splitAuthority(r.Host)
	if !ok || local == nil {
		return false
	}
	if port == "" {
		port = "443"
	}
	if port != strconv.Itoa(local.Port) {
		return false
	}
	at, _ := netip.AddrFromSlice(local.IP)
	at = at.Unmap().WithZone("")
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().WithZone("") == at
	}
	if host == "localhost" {
		return at.IsLoopback()
	}
	if slices.Contains(l.Names, host) {
		return true
	}
	s.trustedMu.RLock()
	defer s.trustedMu.RUnlock()
	for _, allowed := range append(slices.Clone(s.cfg.AllowedHosts), s.trusted...) {
		if h, _, ok := splitAuthority(allowed); ok && h == host {
			return true
		}
	}
	return false
}

func (s *Server) ServeLAN(ctx context.Context, ln net.Listener, lan LAN) (err error) {
	defer ln.Close()
	ctx, act := event.Start(ctx, Serving, "addr", ln.Addr().String(), "tls", true)
	defer act.End(&err)
	switch {
	case s.cfg.Auth == "":
		return errors.New("dashboard requires an auth token")
	case len(lan.Cert.Certificate) == 0:
		return errors.New("the dashboard is served to the local network over TLS only, and there is no certificate")
	}
	srv := newDashboardHTTPServer(ln.Addr().String(), s.served(), &tls.Config{Certificates: []tls.Certificate{lan.Cert}, MinVersion: tls.VersionTLS12})
	srv.ErrorLog = log.New(serverErrors{ctx}, "", 0)
	srv.BaseContext = func(net.Listener) context.Context { return context.WithValue(context.Background(), lanKey{}, &lan) }
	return serveUntil(ctx, srv, ln, true, stopGrace)
}
