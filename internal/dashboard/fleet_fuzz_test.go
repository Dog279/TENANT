package dashboard

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"
)

func loopbackPart(s string, name bool) bool {
	h := s
	if i := strings.LastIndexByte(s, ':'); i >= 0 && (strings.HasSuffix(s[:i], "]") || strings.Count(s, ":") == 1) {
		h = s[:i]
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if name {
		if h = strings.TrimSuffix(h, "."); strings.ToLower(h) == "localhost" {
			return true
		}
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.Zone() == "" && a.Unmap().IsLoopback()
}

var proxyHeader = regexp.MustCompile(`(?i)^(forwarded|via|x-forwarded-.*|x-real-.*|tailscale-.*|cf-.*)$`)

func FuzzAtThisComputer(f *testing.F) {
	for _, seed := range [][5]string{
		{"127.0.0.1:9770", "127.0.0.1:50000", "", "", testSession},
		{"localhost:9770", "[::1]:50000", "Accept", "text/html", testSession},
		{"[::1]:9770", "[::ffff:127.0.0.1]:1", "", "", testSession},
		{"LOCALHOST.:9770", "127.0.0.1:50000", "", "", testSession},
		{"127.0.0.0.", "127.0.0.0", "0", "0", testSession},
		{"loCAlhost: 0", "127.0.0.1", "", "", testSession},
		{"box.tailnet.ts.net", "127.0.0.1:50000", "X-Forwarded-For", "100.64.0.7", testSession},
		{"127.0.0.1:9770", "127.0.0.1:50000", "x-forwarded-for", "203.0.113.9", testSession},
		{"127.0.0.1:9770", "127.0.0.1:50000", "X-Forwarded-For ", "203.0.113.9", testSession},
		{"127.0.0.1:9770", "127.0.0.1:50000", "Tailscale-User-Login", "a@b.c", testSession},
		{"127.0.0.1:9770", "127.0.0.1:50000", "Cookie", dashCookieName + "=" + testSession, "stale"},
		{"127.0.0.1:9770", "192.168.1.20:50000", "", "", testSession},
		{"127.0.0.1:9770", "[fe80::1%lo]:50000", "", "", testSession},
		{"127.0.0.1:9770", "localhost:50000", "", "", testSession},
		{"127.0.0.1.evil.example:9770", "127.0.0.1:50000", "", "", testSession},
		{"localhost.evil.example", "127.0.0.1:50000", "", "", testSession},
		{"evil.example@127.0.0.1:9770", "127.0.0.1:50000", "", "", testSession},
		{"127.0.0.1:9770/x", "127.0.0.1:50000", "", "", testSession},
		{"127.0.0.1:9770#localhost", "127.0.0.1:50000", "", "", testSession},
		{" localhost", "127.0.0.1:50000", "", "", testSession},
		{"0x7f.0.0.1", "127.0.0.1:50000", "", "", testSession},
		{"[::1%25eth0]:9770", "::1", "", "", testSession},
		{"127.0.0.1:9770", "127.0.0.1:50000", "", "", "s3cret"},
		{"127.0.0.1:9770", "127.0.0.1:50000", "Authorization", "Bearer s3cret", ""},
		{"127.0.0.1:9770", "127.0.0.1:50000", "", "", `"` + testSession + `"; ` + dashCookieName + "=x"},
		{"", "", "", "", ""},
	} {
		f.Add(seed[0], seed[1], seed[2], seed[3], seed[4])
	}
	s := fleetServer(nil)
	f.Fuzz(func(t *testing.T, host, remote, name, value, cookie string) {
		r := httptest.NewRequest(http.MethodPost, "/fleet/confirm", nil)
		r.Host, r.RemoteAddr, r.Header = host, remote, http.Header{}
		if name != "" {
			r.Header[name] = []string{value}
		}
		r.Header.Add("Cookie", dashCookieName+"="+cookie)
		if !s.atThisComputer(r) {
			return
		}
		switch {
		case !loopbackPart(remote, false):
			t.Errorf("a request from %q counts as this computer's", remote)
		case !loopbackPart(host, true) || strings.ContainsAny(host, "/@?#"):
			t.Errorf("a request for host %q counts as this computer's", host)
		case proxyHeader.MatchString(name):
			t.Errorf("a request with the header %q counts as this computer's", name)
		case !strings.Contains(cookie, testSession) && !(http.CanonicalHeaderKey(name) == "Cookie" && strings.Contains(value, testSession)):
			t.Errorf("a request with the cookie %q (and %q: %q) counts as signed in", cookie, name, value)
		}
	})
}
