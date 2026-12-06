package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

// updateFake is Tenant's own update as the page sees it: an alpha that runs,
// a check that has answered, and nothing started.
type updateFake struct {
	mu       sync.Mutex
	view     UpdateView
	calls    []string
	checkErr error
	startErr error
}

func newUpdateFake() *updateFake {
	return &updateFake{view: UpdateView{Version: "0.4.0-alpha.2", Checked: "2026-11-28 20:00",
		Offers: []UpdateOffer{
			{Stage: "stable", Tag: "v0.2.0", Is: "older"},
			{Stage: "rc", Tag: "v0.4.0-alpha.2", Is: "same"},
			{Stage: "beta"},
			{Stage: "alpha", Tag: "v0.4.0-alpha.3", Is: "newer"},
		}}}
}

func (f *updateFake) View() UpdateView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view
}

func (f *updateFake) Check(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "check")
	return f.checkErr
}

func (f *updateFake) Start(tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start|"+tag)
	if f.startErr == nil {
		f.view.Run = &UpdateRun{To: tag, Started: "2026-11-28 20:01", Running: true}
	}
	return f.startErr
}

func (f *updateFake) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *updateFake) set(change func(*UpdateView)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.view)
}

func init() {
	harnessFakes = append(harnessFakes, func(s *Server, mode fakeMode) {
		f := newUpdateFake()
		f.view.Run = &UpdateRun{To: "v0.4.0-alpha.2", Started: "2026-11-28 19:40", Lines: []string{longURL(1), "updated 0.4.0-alpha.1 -> 0.4.0-alpha.2"}}
		if mode == failing { // an update that was interrupted: no button starts anything
			f.view.Refused = "The update from 0.4.0-alpha.1 to 0.4.0-alpha.2 was interrupted."
		}
		s.SetUpdate(f)
	})
	harnessPages = append(harnessPages, "/update")
}

func updateServer(f *updateFake) *Server {
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, nil, nil, nil, nil, nil))
	if f != nil {
		s.SetUpdate(f)
	}
	return s
}

// rowButtons is the third cell of each row of the page's table, by stage.
func rowButtons(t *testing.T, page string) map[string]string {
	t.Helper()
	rows := map[string]string{}
	for _, row := range strings.Split(page, "<tr><td>")[1:] {
		stage, rest, _ := strings.Cut(row, "</td>")
		cells := strings.SplitN(rest, "<td>", 3)
		if len(cells) != 3 {
			t.Fatalf("the %s row has %d cells: %s", stage, len(cells), row)
		}
		rows[stage], _, _ = strings.Cut(cells[2], "</td></tr>")
	}
	return rows
}

// The page is the last link of the left pane. It shows the version that runs,
// the check, and a row for each stage with its newest version and one button:
// Update for a newer version, Downgrade for an older one, greyed out for the
// version that runs and where nothing is published. It explains nothing more.
func TestUpdatePage(t *testing.T) {
	f := newUpdateFake()
	page := get(t, updateServer(f), "/update").Body.String()
	for _, want := range []string{
		`<strong>Tenant 0.4.0-alpha.2</strong>`, `action="/update/check"`, "Last checked 2026-11-28 20:00", `<div id="update-body">`,
		`<td>Stable</td><td><span class="nm">v0.2.0</span></td>`, `<td>Beta</td><td><span class="dim">none</span></td>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, gone := range []string{"<select", "Stage:", "commit", "at least as finished", "release source", "older than what runs", "this is what runs"} {
		if strings.Contains(page, gone) {
			t.Errorf("the page still says %q", gone)
		}
	}
	const greyed = `<button type="button" class="btn sm" disabled>Update</button>`
	rows := rowButtons(t, page)
	for stage, want := range map[string][]string{
		"Stable": {`<span class="c-open">Downgrade</span>`, `class="btn sm danger"`, `name="stage" value="stable"`, `name="tag" value="v0.2.0"`, `action="/update/start"`, "Yes, downgrade", "A backup is made first."},
		"RC":     {greyed}, // the version that runs
		"Beta":   {greyed}, // nothing published
		"Alpha":  {`<span class="c-open">Update</span>`, `name="stage" value="alpha"`, `name="tag" value="v0.4.0-alpha.3"`, "Yes, update", "Tenant restarts on v0.4.0-alpha.3."},
	} {
		for _, w := range want {
			if !strings.Contains(rows[stage], w) {
				t.Errorf("the %s row lacks %q: %s", stage, w, rows[stage])
			}
		}
	}
	if strings.Contains(rows["RC"]+rows["Beta"], "<form") || strings.Contains(rows["Alpha"], "danger") || strings.Contains(rows["Alpha"], "disabled") {
		t.Errorf("a greyed row has a form, or the Update row is red or greyed:\nRC %s\nBeta %s\nAlpha %s", rows["RC"], rows["Beta"], rows["Alpha"])
	}
	nav := page[strings.Index(page, `<nav`):]
	keys, update, out := strings.Index(nav, `href="/settings/keys"`), strings.Index(nav, `<a href="/update" class="on">Update</a>`), strings.Index(nav, "/auth/logout")
	if keys < 0 || update < keys || out < update {
		t.Errorf("the Update link is not the last of the left pane: Provider keys at %d, Update at %d, Log out at %d", keys, update, out)
	}
	if n := len(f.called()); n != 0 {
		t.Errorf("showing the page asked the control %q", f.called())
	}

	// Nothing checked yet: the button, and no table.
	f.set(func(v *UpdateView) { v.Checked, v.Offers = "", nil })
	if page := get(t, updateServer(f), "/update").Body.String(); !strings.Contains(page, `action="/update/check"`) || strings.Contains(page, "<table") || strings.Contains(page, "Last checked") {
		t.Error("with nothing checked the page shows a table or a time, or no check button")
	}
	// While an update runs, and on a Tenant that is not updated from here,
	// every button is greyed out.
	for name, change := range map[string]func(*UpdateView){
		"an update runs": func(v *UpdateView) {
			v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Started: "2026-11-28 20:01", Running: true}
		},
		"not updated from here": func(v *UpdateView) { v.Refused = "A development build is not updated from here." },
	} {
		f = newUpdateFake()
		f.set(change)
		page := get(t, updateServer(f), "/update").Body.String()
		if strings.Contains(page, `action="/update/start"`) || strings.Count(page, greyed) != 4 {
			t.Errorf("%s: a row can still start an update (%d greyed buttons)", name, strings.Count(page, greyed))
		}
	}
	// What the last update printed is shown as text, whatever it is.
	f = newUpdateFake()
	f.set(func(v *UpdateView) {
		v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Started: "2026-11-28 20:01", Lines: []string{"backup written: C:\\x", "<b>rolled the binary back</b>"}}
	})
	page = get(t, updateServer(f), "/update").Body.String()
	if !strings.Contains(page, `<div class="card-head">Last update</div>`) || !strings.Contains(page, htmlText("<b>rolled the binary back</b>")) || strings.Contains(page, "<b>rolled") {
		t.Error("the last update's lines are missing or unescaped")
	}
	// No control (the terminal's dashboard): the page says where to update.
	if page := get(t, updateServer(nil), "/update").Body.String(); !strings.Contains(page, "This Tenant isn&#39;t updated from this page.") || strings.Contains(page, `action="/update/`) {
		t.Error("with no control the page offers a form, or does not say it is unavailable")
	}
}

// Check asks the control, and its refusal is shown in its own plain words.
func TestUpdateCheck(t *testing.T) {
	f := newUpdateFake()
	h := updateServer(f).served()
	rec := sendForm(h, http.MethodPost, "/update/check", nil, here)
	if page, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || page != "/update" || errMsg != "" || msg != "Checked." {
		t.Fatalf("check: %d %s msg %q err %q", rec.Code, page, msg, errMsg)
	}
	rec = sendForm(h, http.MethodPost, "/update/check", nil, and(here, header("Datastar-Request", "true")))
	if body := rec.Body.String(); !strings.Contains(body, `data: elements <div id="update-body">`) || !strings.Contains(body, "Checked.") {
		t.Errorf("a Datastar check is not answered in place: %s", body)
	}
	f.checkErr = PlainError("Couldn't check for updates: offline")
	rec = sendForm(h, http.MethodPost, "/update/check", nil, here)
	if _, msg, errMsg := fleetFlash(rec); msg != "" || errMsg != "Couldn't check for updates: offline" {
		t.Errorf("a failed check: msg %q err %q", msg, errMsg)
	}
	f.checkErr = errors.New(rawStoreClosed)
	rec = sendForm(h, http.MethodPost, "/update/check", nil, here)
	if _, _, errMsg := fleetFlash(rec); errMsg != "Couldn't check for updates." {
		t.Errorf("a raw error reached the page, or the plain message is gone: %q", errMsg)
	}
	if got := f.called(); !slices.Equal(got, []string{"check", "check", "check", "check"}) {
		t.Errorf("the control was asked %q", got)
	}
}

// An update is started by a signed-in browser sending a row's own form, with
// the second click, for the version the row showed. Nothing else reaches the
// control.
func TestUpdateStartRefusals(t *testing.T) {
	f := newUpdateFake()
	h := updateServer(f).served()
	form := url.Values{"stage": {"alpha"}, "tag": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}
	apiKey := func(r *http.Request) {
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		bearer("s3cret")(r)
	}
	for _, tc := range []struct {
		name   string
		form   url.Values
		set    func(*http.Request)
		change func(*UpdateView)
		code   int
		want   string
	}{
		{"signed out", form, func(r *http.Request) { here(r); r.Header.Del("Cookie") }, nil, http.StatusUnauthorized, ""},
		{"a wrong API key", form, bearer("nope"), nil, http.StatusForbidden, ""},
		{"another site", form, and(here, header("Origin", "http://evil.example")), nil, http.StatusForbidden, ""},
		{"the API key", form, apiKey, nil, http.StatusSeeOther, updateNeedsBrowser},
		{"without the second click", withField(form, "confirm", ""), here, nil, http.StatusPreconditionRequired, notConfirmed},
		{"a version the row did not show", withField(form, "tag", "v0.4.0-alpha.2"), here, nil, http.StatusSeeOther, updateStale},
		{"no version sent back", url.Values{"stage": {"alpha"}, "confirm": {"yes"}}, here, nil, http.StatusSeeOther, updateStale},
		{"a stage with nothing published", url.Values{"stage": {"beta"}, "tag": {""}, "confirm": {"yes"}}, here, nil, http.StatusSeeOther, "Nothing is published for that stage"},
		{"a word that is no stage", withField(form, "stage", "nightly"), here, nil, http.StatusSeeOther, "Nothing is published for that stage"},
		{"while one runs", form, here, func(v *UpdateView) { v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Running: true} }, http.StatusSeeOther, "An update is already running."},
		{"a build that is not updated here", form, here, func(v *UpdateView) { v.Refused = "A development build is not updated from here." }, http.StatusSeeOther, "A development build is not updated from here."},
		{"nothing checked", form, here, func(v *UpdateView) { v.Offers = nil }, http.StatusSeeOther, "Check for updates first"},
	} {
		was := f.View()
		if tc.change != nil {
			f.set(tc.change)
		}
		rec := sendForm(h, http.MethodPost, "/update/start", tc.form, tc.set)
		_, msg, errMsg := fleetFlash(rec)
		if rec.Code != tc.code || msg != "" || !strings.Contains(errMsg+rec.Body.String(), tc.want) {
			t.Errorf("%s: %d, msg %q, err %q, want %d with %q", tc.name, rec.Code, msg, errMsg, tc.code, tc.want)
		}
		if got := f.called(); len(got) != 0 {
			t.Fatalf("%s reached the control: %q", tc.name, got)
		}
		f.set(func(v *UpdateView) { *v = was })
	}
	// The version that runs already (its button is greyed out; a form sent
	// all the same): said, and nothing started.
	rec := sendForm(h, http.MethodPost, "/update/start", url.Values{"stage": {"rc"}, "tag": {"v0.4.0-alpha.2"}, "confirm": {"yes"}}, here)
	if _, msg, errMsg := fleetFlash(rec); errMsg != "" || msg != "Tenant already runs v0.4.0-alpha.2." || len(f.called()) != 0 {
		t.Errorf("the version that runs: msg %q err %q calls %q", msg, errMsg, f.called())
	}
}

// A row's button starts its version: a newer one, an older one, and one that
// cannot be ordered against what runs, each with the one confirmation.
// This Tenant's update is followed without a reload: the page holds the
// element that asks every second while #upd-running is there, and the answer
// (GET /update/run) is its card alone, with the bar and the step above what
// the update printed. In the step that restarts Tenant the card carries the
// mark that opens the "sign in again" popup. Once the update has ended the
// card has no bar and no #upd-running, so the asking stops.
func TestUpdateRunIsFollowedLive(t *testing.T) {
	f := newUpdateFake()
	s := updateServer(f)
	run := func() string {
		r := httptest.NewRequest("GET", "/update/run", nil)
		here(r)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec.Body.String()
	}
	page := get(t, s, "/update").Body.String()
	for _, want := range []string{`@get('/update/run', {retryMaxCount:0})`, `document.getElementById('upd-running')`, `<div id="upd-run">`, `data-show="$_updgone"`, "Sign in again", `fetch('/healthz'`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(page, `id="upd-running"`) || strings.Contains(run(), "<progress") {
		t.Error("with no update running the page has a bar, or would keep asking")
	}

	f.set(func(v *UpdateView) {
		v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Started: "2026-11-28 20:01", Running: true, Step: "Backing up your data", Percent: 45, Lines: []string{"update available: a -> b"}}
	})
	got := run()
	for _, want := range []string{`data: elements <div id="upd-run">`, `<div id="upd-running" class="mt">`, `<progress class="fl-bar upd-bar" max="100" value="45" aria-label="Backing up your data">`, "Backing up your data · 45%", "update available: a -&gt; b"} {
		if !strings.Contains(got, want) {
			t.Errorf("a running update's card lacks %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, "upd-restarting") || strings.Contains(got, `id="update-body"`) {
		t.Errorf("before the restart the card opens the popup, or the answer draws the whole page:\n%s", got)
	}
	if strings.Index(got, "<progress") > strings.Index(got, "<pre") {
		t.Error("the bar is not above what the update printed")
	}

	f.set(func(v *UpdateView) { v.Run.Step, v.Run.Percent, v.Run.Restarting = "Restarting Tenant", 82, true })
	if got := run(); !strings.Contains(got, `<div id="upd-restarting" data-init="$_updgone = true"></div>`) {
		t.Errorf("the restarting step does not open the popup:\n%s", got)
	}

	f.set(func(v *UpdateView) { v.Run.Running, v.Run.Restarting = false, false })
	if got := run(); strings.Contains(got, "upd-running") || strings.Contains(got, "<progress") || !strings.Contains(got, "Last update") {
		t.Errorf("an ended update still has its bar, or its card is gone:\n%s", got)
	}
}

func TestUpdateStart(t *testing.T) {
	ds := and(here, header("Datastar-Request", "true"))
	f := newUpdateFake()
	h := updateServer(f).served()
	rec := sendForm(h, http.MethodPost, "/update/start", url.Values{"stage": {" Alpha "}, "tag": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}, ds)
	if body := rec.Body.String(); !strings.Contains(body, "Updating to v0.4.0-alpha.3.") || !strings.Contains(body, `data: elements <div id="update-body">`) ||
		!strings.Contains(body, `<div class="card-head">Updating</div>`) || strings.Contains(body, `action="/update/start"`) {
		t.Errorf("a started update: %s", body)
	}
	if got := f.called(); !slices.Equal(got, []string{"start|v0.4.0-alpha.3"}) {
		t.Fatalf("the control was asked %q", got)
	}

	f = newUpdateFake()
	h = updateServer(f).served()
	rec = sendForm(h, http.MethodPost, "/update/start", url.Values{"stage": {"stable"}, "tag": {"v0.2.0"}, "confirm": {"yes"}}, here)
	if _, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || errMsg != "" || !strings.Contains(msg, "Updating to v0.2.0.") {
		t.Errorf("a downgrade: %d msg %q err %q", rec.Code, msg, errMsg)
	}
	if got := f.called(); !slices.Equal(got, []string{"start|v0.2.0"}) {
		t.Errorf("the control was asked %q", got)
	}

	// A version that cannot be ordered against what runs is offered as a
	// downgrade, with its warning.
	f = newUpdateFake()
	f.set(func(v *UpdateView) { v.Offers[3].Is = "" })
	if row := rowButtons(t, get(t, updateServer(f), "/update").Body.String())["Alpha"]; !strings.Contains(row, `<span class="c-open">Downgrade</span>`) {
		t.Errorf("a version that cannot be ordered: %s", row)
	}

	// The control's own refusal, in its plain words; a raw error is not shown.
	f = newUpdateFake()
	h = updateServer(f).served()
	start := url.Values{"stage": {"alpha"}, "tag": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}
	f.startErr = PlainError("An update is already running.")
	if _, _, errMsg := fleetFlash(sendForm(h, http.MethodPost, "/update/start", start, here)); errMsg != "An update is already running." {
		t.Errorf("the control's refusal: %q", errMsg)
	}
	f.startErr = errors.New(rawStoreClosed)
	if _, _, errMsg := fleetFlash(sendForm(h, http.MethodPost, "/update/start", start, here)); errMsg != "Couldn't start the update." {
		t.Errorf("a raw error reached the page, or the plain message is gone: %q", errMsg)
	}
}
