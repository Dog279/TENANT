package main

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A serve as a real process. `tenant update --self-restart`, as the
// dashboard's Update page runs it and as an update runs where no service
// manager has Tenant, puts a new version in place and asks serve to start
// again (the helper's stand-in for the service manager would otherwise claim
// a service is installed). Serve does, by itself, and
// the process the test started is still the one that runs. A version that
// does not come up is rolled back, and the old one is running again
// afterwards.
func TestServeStartsAgainAfterAnUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("starts serve as a process and updates it")
	}
	h := thisHost(t)
	rel := newE2EReleases(t, h.join("releases"))
	h.bin = e2eBuild(t, h.join("bin"), "1.0.0", "")

	addr := keptAddr(t)
	m := h.master(true)
	m.dashAddr = addr
	m.env = map[string]string{"TENANT_UPDATE_REPO": "test/tenant", "TENANT_E2E_RELEASE_API": rel.srv.URL, "TENANT_E2E_UPDATE_HEALTH": "25s"}
	m.serve()
	t.Cleanup(func() {
		if !m.proc.exited() {
			m.proc.stop()
		}
	})
	running := func() string {
		t.Helper()
		var st struct {
			Version string `json:"version"`
		}
		if code, body := m.api(http.MethodGet, "/api/status", nil, &st); code != http.StatusOK {
			t.Fatalf("/api/status: %d %s", code, body)
		}
		return st.Version
	}
	if v := running(); v != "1.0.0" {
		t.Fatalf("serve runs %q, want the build it was started from, 1.0.0", v)
	}
	update := func(tag string) (string, int) {
		out, errOut, exit := h.run(e2eSpec{Env: m.env,
			Argv: []string{"update", "--yes", "--now", "--self-restart", "--version", tag, "--hub", "http://" + addr, "--config", m.cfg, "--data", m.data}})
		return out + errOut, exit
	}

	rel.publish("v2.0.0", e2eBuild(t, filepath.Join(h.join("builds"), "2.0.0"), "2.0.0", ""))
	from := m.proc.out.count()
	out, exit := update("v2.0.0")
	if exit != 0 || !strings.Contains(out, "updated 1.0.0 -> 2.0.0") {
		t.Fatalf("the update: exit %d\n%s\nserve said:\n%s", exit, out, m.proc.said())
	}
	t.Logf("the update said:\n%s", out)
	from, _ = m.proc.await(from, "starting again as ", "serve says it starts again")
	m.proc.await(from, "running 24/7", "the new version is up")
	if v := running(); v != "2.0.0" {
		t.Errorf("after the update serve runs %q, want 2.0.0", v)
	}
	if m.proc.exited() {
		t.Fatalf("the process that was started has ended: whoever watches it would see serve stop\n%s", m.proc.said())
	}

	// A version that does not come up: the old binary goes back, and serve
	// is started again on it.
	rel.publish("v3.0.0", e2eBuild(t, filepath.Join(h.join("builds"), "3.0.0"), "3.0.0", "exit"))
	from = m.proc.out.count()
	out, exit = update("v3.0.0")
	if exit == 0 || !strings.Contains(out, "rolled the binary back") {
		t.Fatalf("an update to a version that does not start: exit %d\n%s\nserve said:\n%s", exit, out, m.proc.said())
	}
	t.Logf("the failed update said:\n%s", out)
	m.proc.await(from, "running 24/7", "the old version is up again after the rollback")
	if v := running(); v != "2.0.0" {
		t.Errorf("after the rollback serve runs %q, want 2.0.0", v)
	}
	if m.proc.exited() {
		t.Fatalf("the process that was started ended in the rollback\n%s", m.proc.said())
	}
}

// keptAddr is an address a dashboard can keep across its starts.
func keptAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// page is one request of the operator's browser to a master's dashboard,
// from the dashboard's own pages, redirects not followed. flash is the
// message a redirect carries.
func (m *e2eMaster) page(session *http.Cookie, method, route string, form url.Values) (code int, body, flash string, cookies []*http.Cookie) {
	m.t.Helper()
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, m.dash+route, rd)
	if err != nil {
		m.t.Fatal(err)
	}
	req.Header.Set("Origin", m.dash)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if session != nil {
		req.AddCookie(session)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		m.t.Fatalf("%s %s: %v\n%s", method, route, err, m.proc.said())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if to, err := url.Parse(resp.Header.Get("Location")); err == nil {
		flash = to.Query().Get("msg") + to.Query().Get("err")
	}
	return resp.StatusCode, string(raw), flash, resp.Cookies()
}

// signIn signs the operator's browser in with the dashboard's key. A serve
// that started again knows no browser from before.
func (m *e2eMaster) signIn() *http.Cookie {
	m.t.Helper()
	code, body, _, cookies := m.page(nil, http.MethodPost, "/auth/login", url.Values{"token": {m.token}})
	if code != http.StatusSeeOther || len(cookies) == 0 {
		m.t.Fatalf("signing in: %d %s", code, body)
	}
	return cookies[0]
}

// The dashboard's Update page, on a serve that is a real process: check, pick
// a stage from the list, confirm. Tenant installs that stage's newest version
// and starts again by itself, and the page then shows what the update said.
// The second update is started by a serve that is itself kept by the process
// of the first version: the update outlives the serve that started it. An
// older version is asked about twice, and then installed too.
func TestUpdateFromTheDashboard(t *testing.T) {
	if testing.Short() {
		t.Skip("starts serve as a process and updates it from its dashboard")
	}
	h := thisHost(t)
	rel := newE2EReleases(t, h.join("releases"))
	rel.lists = true
	h.bin = e2eBuild(t, h.join("bin"), "1.0.0", "")
	m := h.master(true)
	m.dashAddr = keptAddr(t)
	m.env = map[string]string{"TENANT_UPDATE_REPO": "test/tenant", "TENANT_E2E_RELEASE_API": rel.srv.URL, "TENANT_E2E_UPDATE_HEALTH": "25s"}
	m.serve()
	t.Cleanup(func() {
		if !m.proc.exited() {
			m.proc.stop()
		}
	})
	running := func() string {
		t.Helper()
		var st struct {
			Version string `json:"version"`
		}
		if code, body := m.api(http.MethodGet, "/api/status", nil, &st); code != http.StatusOK {
			t.Fatalf("/api/status: %d %s", code, body)
		}
		return st.Version
	}
	publish := func(v string) {
		t.Helper()
		rel.publish("v"+v, e2eBuild(t, filepath.Join(h.join("builds"), v), v, ""))
	}
	// update is the operator at the page: it checks, finds the list on the
	// stage that runs (on), picks stage, whose newest version is tag, and
	// confirms; twice when that version is older than the one that runs.
	update := func(on, stage, tag string, older bool) {
		t.Helper()
		from := running()
		b := m.signIn()
		if code, body, flash, _ := m.page(b, http.MethodPost, "/update/check", url.Values{}); code != http.StatusSeeOther || !strings.Contains(flash, "Checked.") {
			t.Fatalf("check: %d %q %s", code, flash, body)
		}
		_, page, _, _ := m.page(b, http.MethodGet, "/update", nil)
		for _, want := range []string{`<strong>Tenant ` + from + `</strong>`, `<option value="` + on + `" selected>`, `name="tag_` + stage + `" value="` + tag + `"`} {
			if !strings.Contains(page, want) {
				t.Fatalf("on %s the Update page lacks %q:\n%s", from, want, page)
			}
		}
		form := url.Values{"stage": {stage}, "tag_" + stage: {tag}, "confirm": {"yes"}}
		at := m.proc.out.count()
		code, body, flash, _ := m.page(b, http.MethodPost, "/update/start", form)
		if older {
			if code != http.StatusOK || !strings.Contains(body, "Go back from "+from+" to "+tag+"?") {
				t.Fatalf("an older version was not asked about a second time: %d %q %s", code, flash, body)
			}
			if v := running(); v != from {
				t.Fatalf("the first confirmation of an older version changed what runs: %s", v)
			}
			form.Set("again", "yes")
			code, body, flash, _ = m.page(b, http.MethodPost, "/update/start", form)
		}
		if code != http.StatusSeeOther || !strings.Contains(flash, "Updating to "+tag+".") {
			t.Fatalf("start: %d %q %s\nserve said:\n%s", code, flash, body, m.proc.said())
		}
		at, _ = m.proc.await(at, "starting again as ", "serve says it starts again")
		m.proc.await(at, "running 24/7", "the version picked is up")
		to := strings.TrimPrefix(tag, "v")
		if v := running(); v != to {
			t.Fatalf("after the update from the page serve runs %q, want %s\n%s", v, to, m.proc.said())
		}
		// The update ends once the new version has answered it; the page of
		// the serve it started then shows what it said.
		done := "updated " + from + " -&gt; " + to
		deadline := time.Now().Add(time.Minute)
		for {
			_, page, _, _ = m.page(m.signIn(), http.MethodGet, "/update", nil)
			if strings.Contains(page, "The last update from this page: "+tag) && strings.Contains(page, done) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the page never showed the update as ended with %q:\n%s", done, page)
			}
			time.Sleep(250 * time.Millisecond)
		}
		if m.proc.exited() {
			t.Fatalf("the process that was started has ended: whoever watches it would see serve stop\n%s", m.proc.said())
		}
	}

	publish("2.0.0")
	update("stable", "stable", "v2.0.0", false)
	// A release candidate comes out. Stable still offers what runs; the
	// list is switched to RC. This serve is kept by the first process.
	publish("2.1.0-rc.1")
	update("stable", "rc", "v2.1.0-rc.1", false)
	// And back to the release: the list now starts on RC, and Stable's
	// newest is older than what runs.
	update("rc", "stable", "v2.0.0", true)
}
