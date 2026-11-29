package dashboard

import (
	"context"
	"errors"
	"net/http"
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
	return &updateFake{view: UpdateView{Version: "0.4.0-alpha.2", Stage: "alpha", Commit: "93217037", Built: "2026-11-28T19:30:00Z", Checked: "2026-11-28 20:00",
		Offers: []UpdateOffer{
			{Stage: "stable", Tag: "v0.2.0", Is: "older"},
			{Stage: "rc", Tag: "v0.3.0-rc.5", Is: "older"},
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
		if mode == failing { // an update that was interrupted: nothing is offered
			f.view.Offers, f.view.Refused = nil, "The update from 0.4.0-alpha.1 to 0.4.0-alpha.2 was interrupted at the swap step."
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

// The page is the last link of the left pane. It shows the version that runs
// at the top, the check and what each stage offers, and a list of the stages
// that starts on the one that runs and offers every other.
func TestUpdatePage(t *testing.T) {
	f := newUpdateFake()
	page := get(t, updateServer(f), "/update").Body.String()
	for _, want := range []string{
		`<strong>Tenant 0.4.0-alpha.2</strong>`, "Stage: alpha", "93217037",
		`action="/update/check"`, "Last checked 2026-11-28 20:00",
		`<td>Stable</td><td><span class="nm">v0.2.0</span></td><td class="dim">older than what runs</td>`,
		`<td>Beta</td><td><span class="dim">none</span></td><td class="dim">nothing published yet</td>`,
		`<td>Alpha</td><td><span class="nm">v0.4.0-alpha.3</span></td><td class="dim">newer than what runs</td>`,
		`<option value="stable">Stable: v0.2.0</option>`, `<option value="rc">RC: v0.3.0-rc.5</option>`,
		`<option value="beta" disabled>Beta</option>`, `<option value="alpha" selected>Alpha: v0.4.0-alpha.3</option>`,
		`<input type="hidden" name="tag_alpha" value="v0.4.0-alpha.3">`, `action="/update/start"`, `<div id="update-body">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	nav := page[strings.Index(page, `<nav`):]
	keys, update, out := strings.Index(nav, `href="/settings/keys"`), strings.Index(nav, `<a href="/update" class="on">Update</a>`), strings.Index(nav, "/auth/logout")
	if keys < 0 || update < keys || out < update {
		t.Errorf("the Update link is not the last of the left pane: Provider keys at %d, Update at %d, Log out at %d", keys, update, out)
	}
	if n := len(f.called()); n != 0 {
		t.Errorf("showing the page asked the control %q", f.called())
	}

	// Nothing checked yet: no table, no update to start.
	f.set(func(v *UpdateView) { v.Checked, v.Offers = "", nil })
	if page := get(t, updateServer(f), "/update").Body.String(); !strings.Contains(page, "Not checked since Tenant started") || strings.Contains(page, `action="/update/start"`) {
		t.Error("with nothing checked the page offers an update, or does not say it has not checked")
	}
	// A stage that is not offered (a build on none): the list starts at the top.
	f = newUpdateFake()
	f.set(func(v *UpdateView) { v.Stage = "" })
	if page := get(t, updateServer(f), "/update").Body.String(); !strings.Contains(page, `<option value="stable" selected>`) || !strings.Contains(page, "Not on a release stage") {
		t.Error("a build on no stage: the list does not start on the first one")
	}
	// What the last update printed is shown as text, whatever it is.
	f.set(func(v *UpdateView) {
		v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Started: "2026-11-28 20:01", Lines: []string{"backup written: C:\\x", "<b>rolled the binary back</b>"}}
	})
	page = get(t, updateServer(f), "/update").Body.String()
	if !strings.Contains(page, "The last update from this page: v0.4.0-alpha.3") || !strings.Contains(page, htmlText("<b>rolled the binary back</b>")) || strings.Contains(page, "<b>rolled") {
		t.Error("the last update's lines are missing or unescaped")
	}
	// No control (the terminal's dashboard): the page says where to update.
	if page := get(t, updateServer(nil), "/update").Body.String(); !strings.Contains(page, "aren&#39;t available here") || strings.Contains(page, `action="/update/`) {
		t.Error("with no control the page offers a form, or does not say it is unavailable")
	}
}

// Check asks the control, and its refusal is shown in its own plain words.
func TestUpdateCheck(t *testing.T) {
	f := newUpdateFake()
	h := updateServer(f).served()
	rec := sendForm(h, http.MethodPost, "/update/check", nil, here)
	if page, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || page != "/update" || errMsg != "" || !strings.Contains(msg, "Checked.") {
		t.Fatalf("check: %d %s msg %q err %q", rec.Code, page, msg, errMsg)
	}
	rec = sendForm(h, http.MethodPost, "/update/check", nil, and(here, header("Datastar-Request", "true")))
	if body := rec.Body.String(); !strings.Contains(body, `data: elements <div id="update-body">`) || !strings.Contains(body, "Checked.") {
		t.Errorf("a Datastar check is not answered in place: %s", body)
	}
	f.checkErr = PlainError("The release source gave no answer (offline).")
	rec = sendForm(h, http.MethodPost, "/update/check", nil, here)
	if _, msg, errMsg := fleetFlash(rec); msg != "" || errMsg != "The release source gave no answer (offline)." {
		t.Errorf("a failed check: msg %q err %q", msg, errMsg)
	}
	f.checkErr = errors.New(rawStoreClosed)
	rec = sendForm(h, http.MethodPost, "/update/check", nil, here)
	if _, _, errMsg := fleetFlash(rec); strings.Contains(errMsg, rawStoreClosed) || !strings.Contains(errMsg, "Nothing changed.") {
		t.Errorf("a raw error reached the page: %q", errMsg)
	}
	if got := f.called(); !slices.Equal(got, []string{"check", "check", "check", "check"}) {
		t.Errorf("the control was asked %q", got)
	}
}

// An update is started by a signed-in browser sending the page's own form,
// with the second click, for the version the page showed. Nothing else
// reaches the control.
func TestUpdateStartRefusals(t *testing.T) {
	f := newUpdateFake()
	h := updateServer(f).served()
	form := url.Values{"stage": {"alpha"}, "tag_alpha": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}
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
		{"a version the page did not show", withField(form, "tag_alpha", "v0.4.0-alpha.2"), here, nil, http.StatusSeeOther, updateStale},
		{"no version sent back", url.Values{"stage": {"alpha"}, "confirm": {"yes"}}, here, nil, http.StatusSeeOther, updateStale},
		{"a stage with nothing published", url.Values{"stage": {"beta"}, "tag_beta": {""}, "confirm": {"yes"}}, here, nil, http.StatusSeeOther, "Nothing is published for that choice"},
		{"a word that is no stage", withField(form, "stage", "nightly"), here, nil, http.StatusSeeOther, "Nothing is published for that choice"},
		{"while one runs", form, here, func(v *UpdateView) { v.Run = &UpdateRun{To: "v0.4.0-alpha.3", Running: true} }, http.StatusSeeOther, "An update is running already"},
		{"a build that is not updated here", form, here, func(v *UpdateView) { v.Refused = "This is a development build." }, http.StatusSeeOther, "This is a development build."},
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
	// The version that runs already: said, and nothing started.
	f.set(func(v *UpdateView) { v.Offers[3] = UpdateOffer{Stage: "alpha", Tag: "v0.4.0-alpha.2", Is: "same"} })
	rec := sendForm(h, http.MethodPost, "/update/start", withField(form, "tag_alpha", "v0.4.0-alpha.2"), here)
	if _, msg, errMsg := fleetFlash(rec); errMsg != "" || !strings.Contains(msg, "already runs v0.4.0-alpha.2") || len(f.called()) != 0 {
		t.Errorf("the version that runs: msg %q err %q calls %q", msg, errMsg, f.called())
	}
}

// A newer version starts with the one confirmation. An older one is asked
// about a second time, on a page of its own, and starts only from there.
func TestUpdateStart(t *testing.T) {
	f := newUpdateFake()
	h := updateServer(f).served()
	ds := and(here, header("Datastar-Request", "true"))
	rec := sendForm(h, http.MethodPost, "/update/start", url.Values{"stage": {" Alpha "}, "tag_alpha": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}, ds)
	if body := rec.Body.String(); !strings.Contains(body, "Updating to v0.4.0-alpha.3.") || !strings.Contains(body, `data: elements <div id="update-body">`) ||
		!strings.Contains(body, "An update is running.") || strings.Contains(body, `action="/update/start"`) {
		t.Errorf("a started update: %s", body)
	}
	if got := f.called(); !slices.Equal(got, []string{"start|v0.4.0-alpha.3"}) {
		t.Fatalf("the control was asked %q", got)
	}

	// Going back: the first confirmation gets the second step and starts
	// nothing, for a Datastar post in place and for a plain one as the page.
	f = newUpdateFake()
	h = updateServer(f).served()
	older := url.Values{"stage": {"stable"}, "tag_stable": {"v0.2.0"}, "tag_alpha": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}
	for name, set := range map[string]func(*http.Request){"in place": ds, "a plain post": here} {
		rec := sendForm(h, http.MethodPost, "/update/start", older, set)
		body := rec.Body.String()
		for _, want := range []string{"Go back from 0.4.0-alpha.2 to v0.2.0?", `name="again" value="yes"`, `name="tag_stable" value="v0.2.0"`, "Yes, go back to v0.2.0", `id="update-body"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the second step lacks %q (%d)", name, want, rec.Code)
			}
		}
		if strings.Contains(body, "<select") {
			t.Errorf("%s: the second step still offers the list", name)
		}
	}
	if got := f.called(); len(got) != 0 {
		t.Fatalf("the first confirmation of an older version started it: %q", got)
	}
	// The second step holds to the version too.
	rec = sendForm(h, http.MethodPost, "/update/start", withField(older, "again", "yes", "tag_stable", "v0.1.0"), here)
	if _, _, errMsg := fleetFlash(rec); errMsg != updateStale || len(f.called()) != 0 {
		t.Errorf("a second step for another version: err %q calls %q", errMsg, f.called())
	}
	rec = sendForm(h, http.MethodPost, "/update/start", withField(older, "again", "yes"), here)
	if _, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || errMsg != "" || !strings.Contains(msg, "Updating to v0.2.0.") {
		t.Errorf("the second step: %d msg %q err %q", rec.Code, msg, errMsg)
	}
	if got := f.called(); !slices.Equal(got, []string{"start|v0.2.0"}) {
		t.Errorf("the control was asked %q", got)
	}

	// A version that cannot be ordered against what runs is asked about twice too.
	f = newUpdateFake()
	f.set(func(v *UpdateView) { v.Offers[1].Is = "" })
	h = updateServer(f).served()
	rec = sendForm(h, http.MethodPost, "/update/start", url.Values{"stage": {"rc"}, "tag_rc": {"v0.3.0-rc.5"}, "confirm": {"yes"}}, here)
	if !strings.Contains(rec.Body.String(), "Go back from") || len(f.called()) != 0 {
		t.Errorf("a version that cannot be ordered started at the first confirmation: %q", f.called())
	}

	// The control's own refusal, in its plain words; a raw error is not shown.
	f = newUpdateFake()
	h = updateServer(f).served()
	start := url.Values{"stage": {"alpha"}, "tag_alpha": {"v0.4.0-alpha.3"}, "confirm": {"yes"}}
	f.startErr = PlainError("An update is running already. Nothing was started.")
	if _, _, errMsg := fleetFlash(sendForm(h, http.MethodPost, "/update/start", start, here)); errMsg != "An update is running already. Nothing was started." {
		t.Errorf("the control's refusal: %q", errMsg)
	}
	f.startErr = errors.New(rawStoreClosed)
	if _, _, errMsg := fleetFlash(sendForm(h, http.MethodPost, "/update/start", start, here)); strings.Contains(errMsg, rawStoreClosed) || !strings.Contains(errMsg, "Couldn't start the update") {
		t.Errorf("a raw error reached the page: %q", errMsg)
	}
}
