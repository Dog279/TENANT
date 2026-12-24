package dashboard

import (
	"crypto/subtle"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"tenant/internal/logs/catalog"
)

var settingsTmpl = template.Must(template.ParseFS(ssrFS, "templates/signin.html"))

type settingsData struct{ Error, Next string }

func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsFunc(next, func(r rune) bool {
		return r == '\\' || unicode.IsControl(r)
	}) {
		return "/"
	}
	path, query, ok := strings.Cut(next, "?")
	if !ok {
		return next
	}
	q, _ := url.ParseQuery(query)
	dropFlash(q)
	q.Del("token")
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

const sessionTTL = 7 * 24 * time.Hour

func (s *Server) newSession() string {
	id, now := GenerateToken(), time.Now()
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]time.Time{}
	}
	for k, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, k)
		}
	}
	s.sessions[id] = now.Add(sessionTTL)
	return id
}

func (s *Server) validSession(id string) bool {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	exp, ok := s.sessions[id]
	return ok && time.Now().Before(exp)
}

func (s *Server) anySession() bool {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	now := time.Now()
	for _, exp := range s.sessions {
		if now.Before(exp) {
			return true
		}
	}
	return false
}

func (s *Server) endSessions() {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	clear(s.sessions)
}

func (s *Server) validCookie(r *http.Request) bool {
	c, err := r.Cookie(dashCookieName)
	return err == nil && s.validSession(c.Value)
}

func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Auth == "" || s.validCookie(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = settingsTmpl.Execute(w, settingsData{Next: r.URL.Query().Get("next")})
}

func signInFailed(w http.ResponseWriter, r *http.Request, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = settingsTmpl.Execute(w, settingsData{Error: msg, Next: r.FormValue("next")})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Auth == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	token, ok := bodyOnly(r, "token")
	if !ok {
		KeyInURL.Log(r.Context(), "cred", "dashboard sign-in key")
		signInFailed(w, r, http.StatusBadRequest, "Paste the key into the form, not the address bar. The key in that address may now be in your browser's history: to change it, delete the file dashboard-auth-token and restart Tenant.")
		return
	}
	if wait := s.loginWait(r.RemoteAddr); wait > 0 {
		SignInFailed.Log(r.Context(), "remote", r.RemoteAddr, "throttled", wait.String())
		refused(r, "sign_in", "/auth/login")
		signInFailed(w, r, http.StatusTooManyRequests, fmt.Sprintf("Too many wrong keys from this address. Try again in %d seconds.", int(wait/time.Second)+1))
		return
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Auth)) != 1 {
		s.loginFailed(r.RemoteAddr)
		SignInFailed.Log(r.Context(), "remote", r.RemoteAddr)
		refused(r, "sign_in", "/auth/login")
		signInFailed(w, r, http.StatusForbidden, "That key didn't match. Check the file dashboard-auth-token on the computer running Tenant.")
		return
	}
	s.loginOK(r.RemoteAddr)
	http.SetCookie(w, &http.Cookie{
		Name:     dashCookieName,
		Value:    s.newSession(),
		Path:     "/",
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.overTLS(r),
	})
	_ = catalog.SignedIn.Audit(auditCtx(r), "remote", r.RemoteAddr, "actor", "operator", "surface", "dashboard")
	http.Redirect(w, r, safeNext(r.FormValue("next")), http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	signedIn := s.validCookie(r)
	if signedIn {
		c, _ := r.Cookie(dashCookieName)
		s.sessMu.Lock()
		delete(s.sessions, c.Value)
		s.sessMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     dashCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	if signedIn {
		_ = catalog.SignedOut.Audit(auditCtx(r), "remote", r.RemoteAddr, "actor", "operator", "surface", "dashboard")
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

const (
	loginFreeTries = 5
	loginMaxWait   = time.Minute
)

var loginNow = time.Now

func remoteIP(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func (s *Server) loginWait(addr string) time.Duration {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if f, ok := s.fails[remoteIP(addr)]; ok {
		if d := f.until.Sub(loginNow()); d > 0 {
			return d
		}
	}
	return 0
}

func (s *Server) loginFailed(addr string) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if s.fails == nil || len(s.fails) > 10000 {
		s.fails = map[string]loginFails{}
	}
	f := s.fails[remoteIP(addr)]
	f.n++
	if f.n > loginFreeTries {
		wait := time.Second << uint(min(f.n-loginFreeTries-1, 10))
		if wait > loginMaxWait {
			wait = loginMaxWait
		}
		f.until = loginNow().Add(wait)
	}
	s.fails[remoteIP(addr)] = f
}

func (s *Server) loginOK(addr string) {
	s.failMu.Lock()
	delete(s.fails, remoteIP(addr))
	s.failMu.Unlock()
}
