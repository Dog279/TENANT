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
	// Rare, and worth a line in a run that passed: the keeper could not read
	// the update's marker at once (updateMarked).
	if _, line, ok := m.proc.out.find(0, "update-state.json"); ok {
		t.Logf("serve said: %s", line)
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

// The dashboard's Update page, on a serve that is a real process: check, then
// press a stage's button. Tenant installs that stage's newest version and
// starts again by itself, and the page then shows what the update said. The
// second update is started by a serve that is itself kept by the process of
// the first version: the update outlives the serve that started it. The third
// is a downgrade, from the button that says so.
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
	// update is the operator at the page: it checks, finds stage's row with
	// tag as its newest version and button on its button, and presses it.
	update := func(stage, tag, button string) {
		t.Helper()
		from := running()
		b := m.signIn()
		if code, body, flash, _ := m.page(b, http.MethodPost, "/update/check", url.Values{}); code != http.StatusSeeOther || flash != "Checked." {
			t.Fatalf("check: %d %q %s", code, flash, body)
		}
		_, page, _, _ := m.page(b, http.MethodGet, "/update", nil)
		row := strings.Index(page, `<input type="hidden" name="stage" value="`+stage+`"><input type="hidden" name="tag" value="`+tag+`">`)
		if row < 0 || !strings.Contains(page, `<strong>Tenant `+from+`</strong>`) {
			t.Fatalf("on %s the Update page has no button for %s at %s:\n%s", from, stage, tag, page)
		}
		const label = `<span class="c-open">`
		if at := strings.LastIndex(page[:row], label); at < 0 || !strings.HasPrefix(page[at+len(label):], button+"</span>") {
			t.Fatalf("on %s the %s row's button does not say %s:\n%s", from, stage, button, page)
		}
		at := m.proc.out.count()
		code, body, flash, _ := m.page(b, http.MethodPost, "/update/start", url.Values{"stage": {stage}, "tag": {tag}, "confirm": {"yes"}})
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
			if strings.Contains(page, `<div class="card-head">Last update</div>`) && strings.Contains(page, done) {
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
	update("stable", "v2.0.0", "Update")
	// A release candidate comes out, and the RC row offers it. This serve is
	// kept by the first process.
	publish("2.1.0-rc.1")
	update("rc", "v2.1.0-rc.1", "Update")
	// And back to the release: Stable's newest is now older than what runs.
	update("stable", "v2.0.0", "Downgrade")
}
