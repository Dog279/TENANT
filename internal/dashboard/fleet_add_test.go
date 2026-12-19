package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func enrollCalls(f *fakeFleet) []string {
	var out []string
	for _, c := range f.called() {
		if strings.HasPrefix(c, "enroll|") {
			out = append(out, c)
		}
	}
	return out
}

func (c *capture) everything() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, e := range c.events {
		b.WriteString(e.Msg + " " + e.Actor + " " + e.Surface)
		for _, f := range e.Data {
			b.WriteString(" " + f.Key + "=" + f.Text())
		}
		b.WriteString("\n")
	}
	return b.String()
}

func TestFleetAddRefusals(t *testing.T) {
	c := installCapture(t)
	f := fleetFake(3)
	h := fleetServer(f).served()
	good := url.Values{"name": {"web9"}}
	for _, tc := range []struct {
		name   string
		form   url.Values
		set    func(*http.Request)
		code   int
		reason string
	}{
		{"signed out", good, func(r *http.Request) { here(r); r.Header.Del("Cookie") }, http.StatusUnauthorized, "token"},
		{"a stale sign-in", good, func(r *http.Request) { here(r); r.Header.Set("Cookie", dashCookieName+"=old") }, http.StatusUnauthorized, "token"},
		{"no Origin", good, func(r *http.Request) { here(r); r.Header.Del("Origin") }, http.StatusForbidden, "csrf"},
		{"another port on this computer", good, and(here, header("Origin", "http://127.0.0.1:9999")), http.StatusForbidden, "origin"},
		{"another site", good, and(here, header("Origin", "http://evil.example")), http.StatusForbidden, "origin"},
		{"an opaque origin", good, and(here, header("Origin", "null")), http.StatusForbidden, "origin"},
		{"the API key", good, func(r *http.Request) { here(r); r.Header.Del("Cookie"); bearer("s3cret")(r) }, http.StatusForbidden, ""},
		{"the API key with no Origin", good, func(r *http.Request) {
			r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
			bearer("s3cret")(r)
		}, http.StatusForbidden, ""},
		{"the API key beside a stale sign-in", good, func(r *http.Request) {
			here(r)
			r.Header.Set("Cookie", dashCookieName+"=old")
			bearer("s3cret")(r)
		}, http.StatusForbidden, ""},
		{"the API key and the session, with no Origin", good, func(r *http.Request) {
			here(r)
			r.Header.Del("Origin")
			bearer("s3cret")(r)
		}, http.StatusForbidden, ""},
	} {
		before := c.countSecurity("fleet code without a signed-in browser")
		rec := sendForm(h, http.MethodPost, "/fleet/add", tc.form, tc.set)
		if rec.Code != tc.code || envelope(rec) != tc.reason {
			t.Errorf("%s: %d (refused for %q), want %d for %q:\n%s", tc.name, rec.Code, envelope(rec), tc.code, tc.reason, rec.Body.String())
		}
		if tc.reason == "" {
			if !strings.Contains(rec.Body.String(), fleetAddSignIn) {
				t.Errorf("%s: the refusal doesn't say where a code is made:\n%s", tc.name, rec.Body.String())
			}
			if c.countSecurity("fleet code without a signed-in browser") != before+1 {
				t.Errorf("%s: no Security record of the refusal:\n%s", tc.name, strings.Join(c.security(), "\n"))
			}
		}
		if got := enrollCalls(f); len(got) != 0 {
			t.Fatalf("%s reached the fleet: %q", tc.name, got)
		}
	}

	for _, tc := range []struct {
		name string
		form url.Values
		want string
	}{
		{"no name", url.Values{}, fleetAddName},
		{"a blank name", url.Values{"name": {"   "}}, fleetAddName},
		{"a name longer than any the fleet takes", url.Values{"name": {strings.Repeat("a", 64)}}, fleetAddName},
	} {
		rec := sendForm(h, http.MethodPost, "/fleet/add", tc.form, here)
		page, msg, errMsg := fleetFlash(rec)
		if rec.Code != http.StatusSeeOther || page != "/fleet" || msg != "" || !strings.Contains(errMsg, tc.want) {
			t.Errorf("%s: %d to %q, msg %q, err %q", tc.name, rec.Code, page, msg, errMsg)
		}
		if got := enrollCalls(f); len(got) != 0 {
			t.Fatalf("%s reached the fleet: %q", tc.name, got)
		}
	}

	if rec := sendForm(h, http.MethodPost, "/fleet/add", url.Values{"name": {strings.Repeat("a", 1<<20)}}, here); rec.Code < 400 || len(enrollCalls(f)) != 0 {
		t.Errorf("a megabyte of name: %d, calls %q", rec.Code, enrollCalls(f))
	}

	for _, name := range []string{"web 1", "taken"} {
		rec := sendForm(h, http.MethodPost, "/fleet/add", url.Values{"name": {name}}, here)
		if _, _, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || errMsg != fleetAddName {
			t.Errorf("%q: %d, err %q", name, rec.Code, errMsg)
		}
		if strings.Contains(rec.Body.String()+rec.Header().Get("Location"), fakeEnrollCode) {
			t.Errorf("%q: a refusal carries a code", name)
		}
	}
	f.err = errors.New("fleet.json: locked")
	if rec := sendForm(h, http.MethodPost, "/fleet/add", good, here); rec.Code != http.StatusSeeOther {
		t.Errorf("a fleet that fails: %d", rec.Code)
	}
}

func TestFleetAddShowsTheCodeOnce(t *testing.T) {
	c := installCapture(t)
	f := fleetFake(3)
	s := fleetServer(f)
	s.SetTrustedHosts([]string{"box.tailnet.ts.net"})
	h := s.served()
	tailnet := func(r *http.Request) {
		r.RemoteAddr, r.Host = "100.64.0.7:50000", "box.tailnet.ts.net"
		r.Header.Set("Origin", "https://box.tailnet.ts.net")
		signedIn(r)
	}
	datastar := and(here, header("Datastar-Request", "true"))
	tag := regexp.MustCompile(`^enroll\|web9\|dashboard session [0-9a-f]{8} from (127\.0\.0\.1|100\.64\.0\.7):50000$`)
	for _, tc := range []struct {
		name string
		form url.Values
		set  func(*http.Request)
		sse  bool
	}{
		{"a plain post", url.Values{"name": {" web9 "}}, here, false},
		{"a page from before a child was always the machine's own, which still says how it runs", url.Values{"name": {" web9 "}, "runs": {"user"}}, here, false},
		{"the page's own Datastar post", url.Values{"name": {" web9 "}}, datastar, true},
		{"a browser on the tailnet", url.Values{"name": {" web9 "}}, tailnet, false},
	} {
		f.calls = nil
		rec := sendForm(h, http.MethodPost, "/fleet/add", tc.form, tc.set)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" {
			t.Fatalf("%s: %d to %q:\n%s", tc.name, rec.Code, rec.Header().Get("Location"), body)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" && !(tc.sse && got == "no-cache") {
			t.Errorf("%s: Cache-Control %q", tc.name, got)
		}
		if tc.sse != strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Errorf("%s: answered as %q", tc.name, rec.Header().Get("Content-Type"))
		}
		for _, want := range []string{fakeEnrollCode, "TENANT_ENROLL_CODE=&#39;" + fakeEnrollCode + "&#39; sudo", ", in an elevated terminal</div>", "works once, until 2026-11-19 10:15",
			"192.168.1.5:9777", "a machine at another site cannot dial these", "Copy", "el.previousElementSibling.textContent"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the answer lacks %q:\n%s", tc.name, want, body)
			}
		}
		if strings.Contains(body, `"`+fakeEnrollCode) || strings.Contains(body, `writeText('`) {
			t.Errorf("%s: the code is in an attribute or an expression:\n%s", tc.name, body)
		}
		for _, ck := range rec.Result().Cookies() {
			if strings.Contains(ck.Value, fakeEnrollCode) {
				t.Errorf("%s: a cookie carries the code", tc.name)
			}
		}
		calls := enrollCalls(f)
		if len(calls) != 1 || !tag.MatchString(calls[0]) || strings.Contains(calls[0], testSession) {
			t.Errorf("%s: the fleet was asked %q", tc.name, calls)
		}
		if again := sendForm(h, http.MethodGet, "/fleet", nil, tc.set); again.Code != http.StatusOK || strings.Contains(again.Body.String(), fakeEnrollCode) {
			t.Errorf("%s: the page shows the code again (%d)", tc.name, again.Code)
		}
	}
	if all := c.everything(); strings.Contains(all, fakeEnrollCode) || strings.Contains(all, "eyJuIjoid2ViMSJ9") {
		t.Errorf("a log line holds the code:\n%s", all)
	}
}

func TestFleetPageOffersAddMachine(t *testing.T) {
	h := fleetServer(fleetFake(3)).served()
	rec := sendForm(h, http.MethodGet, "/fleet", nil, here)
	body := rec.Body.String()
	for _, want := range []string{`action="/fleet/add"`, `name="name"`, `maxlength="63"`, "Make a code"} {
		if !strings.Contains(body, want) {
			t.Errorf("the Fleet page lacks %q", want)
		}
	}
	if strings.Contains(body, `name="runs"`) {
		t.Error("the page still asks how the child runs")
	}
	if strings.Contains(body, fakeEnrollCode) {
		t.Error("the page shows a code nobody asked for")
	}
}

func FuzzFleetAdd(f *testing.F) {
	for _, seed := range [][4]string{
		{"name=web1&runs=user", "http://127.0.0.1:9770", testSession, ""},
		{"name=+web1+&runs=boot", "http://127.0.0.1:9770", testSession, ""},
		{"name=web1&runs=user", "http://127.0.0.1:9770", "", "Bearer s3cret"},
		{"name=web1&runs=user", "", testSession, "Bearer s3cret"},
		{"name=web1&runs=user&runs=boot", "http://127.0.0.1:9770", testSession, ""},
		{"runs=boot&name=" + strings.Repeat("a", 63), "http://127.0.0.1:9770", testSession, ""},
		{"name=%00web&runs=user", "http://127.0.0.1:9770", testSession, ""},
		{"name=web1;runs=user", "http://127.0.0.1:9770", testSession, ""},
		{"name=web%0A1&runs=USER", "http://127.0.0.1:9770", testSession, ""},
		{"name=web1&runs=user", "null", testSession, ""},
		{"name=web1&runs=user", "http://127.0.0.1:9770", "old", ""},
		{"%", "http://127.0.0.1:9770", testSession, ""},
	} {
		f.Add(seed[0], seed[1], seed[2], seed[3])
	}
	fake := fleetFake(1)
	h := fleetServer(fake).served()
	f.Fuzz(func(t *testing.T, body, origin, cookie, auth string) {
		fake.mu.Lock()
		fake.calls = nil
		fake.mu.Unlock()
		r := httptest.NewRequest(http.MethodPost, "/fleet/add", strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		r.Header.Set("Cookie", dashCookieName+"="+cookie)
		r.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code >= 500 {
			t.Fatalf("%d for %q", rec.Code, body)
		}
		if strings.Contains(rec.Header().Get("Location"), fakeEnrollCode) {
			t.Fatalf("a redirect carries the code")
		}
		calls := enrollCalls(fake)
		if len(calls) == 0 {
			if strings.Contains(rec.Body.String(), fakeEnrollCode) {
				t.Fatalf("a code nobody made is in the answer")
			}
			return
		}
		form, _ := url.ParseQuery(body)
		name := strings.TrimSpace(form.Get("name"))
		switch {
		case cookie != testSession || !sameOrigin(origin):
			t.Errorf("a code for cookie %q, origin %q, auth %q", cookie, origin, auth)
		case name == "" || len(name) > maxFleetName:
			t.Errorf("a code for name %q", name)
		}
	})
}

func sameOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Scheme, "http") && sameAuthority(u.Host, "127.0.0.1:9770")
}
