package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"tenant/internal/logs/catalog"
)

func (s *Server) secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Content-Security-Policy", contentSecurityPolicy)
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("X-Content-Type-Options", "nosniff")
		ctx, route := r.Context(), s.route(r)
		lan := lanOf(r)
		if lan != nil && !lan.from(r.RemoteAddr) {
			SourceRejected.Log(ctx, "remote", r.RemoteAddr, "method", r.Method, "route", route)
			refused(r, "source", route)
			writeError(w, http.StatusForbidden, "the dashboard is served to the local network only")
			return
		}
		if lan != nil && !s.lanHost(r, lan) || lan == nil && !s.checkHost(r.Host) {
			HostRejected.Log(ctx, "host", r.Host, "method", r.Method, "route", route, "remote", r.RemoteAddr)
			refused(r, "host", route)
			writeError(w, http.StatusForbidden, "unrecognized dashboard host")
			return
		}
		if !s.checkOrigin(r) {
			OriginRejected.Log(ctx, "origin", r.Header.Get("Origin"), "method", r.Method, "route", route, "remote", r.RemoteAddr)
			refused(r, "origin", route)
			writeError(w, http.StatusForbidden, "cross-origin request rejected")
			return
		}
		if !s.checkAuth(r) {
			cred := credential(r)
			AuthRejected.Log(ctx, "method", r.Method, "route", route, "remote", r.RemoteAddr, "credential", cred)
			if cred == "invalid" {
				refused(r, "token", route)
			}
			if signInPage(r) {
				http.Redirect(w, r, "/settings?"+url.Values{"next": {r.URL.RequestURI()}}.Encode(), http.StatusSeeOther)
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		if !s.checkCSRF(r) {
			CSRFRejected.Log(ctx, "method", r.Method, "route", route, "remote", r.RemoteAddr)
			refused(r, "csrf", route)
			writeError(w, http.StatusForbidden, "CSRF validation failed")
			return
		}
		dropForeignFlash(r)
		h.ServeHTTP(w, r)
	})
}

func dropForeignFlash(r *http.Request) {
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "" || site == "same-origin" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return
	}
	q := r.URL.Query()
	if !q.Has("msg") && !q.Has("err") {
		return
	}
	q.Del("msg")
	q.Del("err")
	r.URL.RawQuery = q.Encode()
	r.Form = nil
}

const contentSecurityPolicy = "frame-ancestors 'none'; script-src 'self' 'unsafe-eval'; object-src 'none'; base-uri 'none'; img-src 'self' data:; media-src 'self'"

func signInPage(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	return r.Method == http.MethodGet && r.Header.Get("Datastar-Request") == "" &&
		(mode == "" || mode == "navigate") && strings.Contains(r.Header.Get("Accept"), "text/html")
}

func refused(r *http.Request, reason, route string) {
	_ = catalog.AccessRefused.Audit(auditCtx(r), "reason", reason, "remote", r.RemoteAddr, "method", r.Method, "route", route,
		"actor", r.RemoteAddr, "surface", "dashboard")
}

func auditCtx(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }

func credential(r *http.Request) string {
	if _, err := r.Cookie(dashCookieName); err == nil {
		if crossSiteFetch(r) {
			return "cross-site cookie"
		}
		return "invalid"
	}
	if r.Header.Get("Authorization") != "" || r.URL.Query().Has("token") {
		return "invalid"
	}
	return "missing"
}

func crossSiteFetch(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return (site == "cross-site" || site == "same-site") && r.Header.Get("Sec-Fetch-Mode") != "navigate"
}

const dashCookieName = "tenant-dash"

func (s *Server) checkAuth(r *http.Request) bool {
	if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		return true
	}
	switch r.URL.Path {
	case "/settings", "/auth/login", "/auth/logout":
		return true
	}
	if s.cfg.Auth == "" {
		return false
	}
	if s.validCookie(r) && !crossSiteFetch(r) {
		return true
	}
	return s.hasValidBearer(r)
}

func (s *Server) hasValidBearer(r *http.Request) bool {
	got := bearerToken(r.Header.Get("Authorization"))
	return got != "" && s.cfg.Auth != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.Auth)) == 1
}

func bearerToken(h string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(h, prefix) {
		return ""
	}
	return strings.TrimPrefix(h, prefix)
}

func (s *Server) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return sameAuthority(u.Host, r.Host)
}

func (s *Server) checkHost(requestHost string) bool {
	for _, allowed := range append([]string{s.cfg.Addr}, s.cfg.AllowedHosts...) {
		if authorityAllowed(requestHost, allowed) {
			return true
		}
	}
	if lh, lp, ok := splitAuthority(s.cfg.Addr); ok && isLoopbackHost(lh) {
		if rh, rp, rok := splitAuthority(requestHost); rok && isLoopbackHost(rh) && (lp == "" || lp == "0" || rp == lp) {
			return true
		}
	}
	s.trustedMu.RLock()
	defer s.trustedMu.RUnlock()
	for _, allowed := range s.trusted {
		if authorityAllowed(requestHost, allowed) {
			return true
		}
	}
	return false
}

func (s *Server) SetTrustedHosts(hosts []string) {
	s.trustedMu.Lock()
	s.trusted = append([]string(nil), hosts...)
	s.trustedMu.Unlock()
}

func authorityAllowed(requestHost, allowed string) bool {
	rh, rp, rok := splitAuthority(requestHost)
	ah, ap, aok := splitAuthority(allowed)
	if !rok || !aok || !strings.EqualFold(rh, ah) {
		return false
	}
	return ap == "" || ap == "0" || strings.EqualFold(rp, ap)
}

func sameAuthority(a, b string) bool {
	ah, ap, aok := splitAuthority(a)
	bh, bp, bok := splitAuthority(b)
	return aok && bok && strings.EqualFold(ah, bh) && strings.EqualFold(ap, bp)
}

func splitAuthority(authority string) (host, port string, ok bool) {
	if authority == "" || strings.TrimSpace(authority) != authority || strings.ContainsAny(authority, "/@?#") {
		return "", "", false
	}
	if h, p, err := net.SplitHostPort(authority); err == nil {
		if h == "" || p == "" {
			return "", "", false
		}
		return strings.TrimSuffix(strings.ToLower(h), "."), p, true
	}
	if strings.HasPrefix(authority, "[") && strings.HasSuffix(authority, "]") {
		h := strings.TrimSuffix(strings.TrimPrefix(authority, "["), "]")
		if ip := net.ParseIP(h); ip != nil {
			return strings.ToLower(h), "", true
		}
		return "", "", false
	}
	if strings.Contains(authority, ":") {
		return "", "", false
	}
	host = strings.TrimSuffix(strings.ToLower(authority), ".")
	if host == "" {
		return "", "", false
	}
	return host, "", true
}

func (s *Server) checkCSRF(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if s.hasValidBearer(r) {
		return true
	}
	return r.Header.Get("Origin") != "" && s.checkOrigin(r)
}

func (s *Server) checkBindPolicy() error {
	if s.cfg.Auth == "" {
		return fmt.Errorf("dashboard requires an auth token, including on loopback")
	}
	host, _, err := net.SplitHostPort(s.cfg.Addr)
	if err != nil {
		host = s.cfg.Addr
	}
	if isLoopbackHost(host) {
		return nil
	}
	if s.cfg.TLSCert != "" && s.cfg.TLSKey != "" {
		return nil
	}
	return fmt.Errorf("dashboard refuses to bind %q without TLS — set dashboard.tls_cert/tls_key, or bind 127.0.0.1", s.cfg.Addr)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (s *Server) tlsConfig() (*tls.Config, error) {
	if s.cfg.TLSCert == "" || s.cfg.TLSKey == "" {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(s.cfg.TLSCert, s.cfg.TLSKey)
	if err != nil {
		return nil, fmt.Errorf("dashboard: load TLS keypair: %w", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}, nil
}

func GenerateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("dashboard: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
