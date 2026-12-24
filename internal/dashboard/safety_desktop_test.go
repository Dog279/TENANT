package dashboard

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type fakeDesktop struct {
	built, on bool
	calls     []string
}

func (f *fakeDesktop) Built() bool   { return f.built }
func (f *fakeDesktop) Enabled() bool { return f.on }
func (f *fakeDesktop) Set(on bool, surface string) error {
	f.on, f.calls = on, append(f.calls, fmt.Sprint(on, " from ", surface))
	return nil
}

func TestComputerUseSwitchOnTheSafetyPage(t *testing.T) {
	f := &fakeDesktop{built: true}
	s := fleetServer(nil)
	s.SetSafety(&fakeSafety{perms: safetyPerms()}, func() SafetyFacts { return SafetyFacts{Sandboxed: true} })
	s.SetDesktop(f)
	post := func(set func(*http.Request), body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/safety/desktop", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		set(r)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec
	}
	page := func() string {
		r := httptest.NewRequest("GET", "/safety", nil)
		here(r)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec.Body.String()
	}
	if body := page(); !strings.Contains(body, `id="computer-use"`) || !strings.Contains(body, `<span class="dim">off</span>`) || !strings.Contains(body, "/safety/desktop") {
		t.Fatal("the page does not show the switch, off, with its form")
	}

	post(here, "enabled=true")
	if f.on {
		t.Fatal("computer use was switched on without the confirmation step")
	}
	script := func(r *http.Request) {
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		bearer("s3cret")(r)
	}
	if rec := post(script, "enabled=true&confirm=yes"); f.on {
		t.Fatalf("computer use was switched on with the API key, by nobody signed in (HTTP %d)", rec.Code)
	}
	proxied := and(here, header("Tailscale-User-Login", "someone@example.com"))
	if post(proxied, "enabled=true&confirm=yes"); !f.on || len(f.calls) != 1 || f.calls[0] != "true from the dashboard" {
		t.Fatalf("switching it on from a signed-in browser on another computer: on %v, calls %v", f.on, f.calls)
	}
	if body := page(); !strings.Contains(body, `<span class="on-tag">on</span>`) || !strings.Contains(body, "Turn off") {
		t.Error("the page does not show the switch on")
	}
	if post(script, "enabled=false"); f.on {
		t.Error("switching it off with the API key was not taken")
	}
	if post(here, "enabled=true&confirm=yes"); !f.on {
		t.Error("switching it on from this computer was not taken")
	}
	if post(proxied, "enabled=false"); f.on {
		t.Error("switching it off from elsewhere was not taken")
	}

	f.built, f.calls = false, nil
	if body := page(); strings.Contains(body, `id="computer-use"`) {
		t.Error("the page shows a switch where the screen tools are not built")
	}
	if post(here, "enabled=true&confirm=yes"); f.on || len(f.calls) != 0 {
		t.Error("a switch that is not built was turned")
	}
}

func TestComputerUseOnAFleetMachinesPage(t *testing.T) {
	f := fleetFake(3)
	s := fleetServer(f)
	page := func(id string) string {
		r := httptest.NewRequest("GET", "/fleet/"+id, nil)
		here(r)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		return rec.Body.String()
	}
	post := func(set func(*http.Request), kv ...string) *httptest.ResponseRecorder {
		return sendForm(s.Handler(), http.MethodPost, "/fleet/desktop", withField(url.Values{"machine": {fleetConfirmed}}, kv...), set)
	}
	asked := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "desktop|") })
	}
	set := func(fn func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fn()
	}
	isOn := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.desktop[fleetConfirmed]
	}

	body := page(fleetConfirmed)
	if !strings.Contains(body, `id="fleet-computer-use"`) || !strings.Contains(body, "Your agent may see and work this machine's screen:</strong> <span class=\"dim\">off</span>") {
		t.Fatal("a confirmed, connected machine's page does not show its switch, off")
	}
	if strings.Contains(page(fleetPending), `id="fleet-computer-use"`) {
		t.Error("a machine that is not confirmed has a switch on its page")
	}

	if rec := post(here, "enabled", "true"); rec.Code != http.StatusPreconditionRequired || asked() {
		t.Fatalf("switching on without the confirmation step: HTTP %d, reached the machine %v", rec.Code, asked())
	}
	script := func(r *http.Request) {
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		bearer("s3cret")(r)
	}
	if rec := post(script, "enabled", "true", "confirm", "yes"); asked() {
		t.Fatalf("switched on with the API key, by nobody signed in (HTTP %d)", rec.Code)
	}
	proxied := and(here, header("Tailscale-User-Login", "someone@example.com"))
	if rec := post(proxied, "enabled", "true", "confirm", "yes"); !isOn() {
		_, msg, errMsg := fleetFlash(rec)
		t.Fatalf("switching on from a signed-in browser on another computer did not reach the machine: %q %q", msg, errMsg)
	}
	if body := page(fleetConfirmed); !strings.Contains(body, `<span class="on-tag">on</span>`) || !strings.Contains(body, "Turn off") {
		t.Error("the page does not show the switch on")
	}
	if post(proxied, "enabled", "false"); isOn() {
		t.Error("switching off from elsewhere was not taken")
	}

	set(func() { f.noDesktop = true })
	if body := page(fleetConfirmed); !strings.Contains(body, "not built for this machine") || strings.Contains(body, `action="/fleet/desktop"`) {
		t.Error("a machine with no screen tools has a switch on its page")
	}
	set(func() {
		f.noDesktop, f.desktopErr = false, PlainError("Its switch can't be read: this machine's Tenant is older than computer use.")
	})
	if body := page(fleetConfirmed); !strings.Contains(body, "older than computer use") || strings.Contains(body, `action="/fleet/desktop"`) {
		t.Error("a machine that did not answer has a switch, or no word why")
	}
}

func TestAFleetMacsAccessOnItsPage(t *testing.T) {
	const (
		off      = `<span class="dim">off</span>`
		on       = `<span class="on-tag">on</span>`
		enabled  = `action="/fleet/desktop/ask"`
		disabled = `<button type="button" class="btn" disabled>Ask on its screen</button>`
		asking   = `asking on its screen`
		reload   = `>Reload</a>`
	)
	state := func(screen, input string) string {
		return `macOS lets Tenant see the screen:</strong> ` + screen + ` <strong>click and type:</strong> ` + input
	}
	for name, c := range map[string]struct {
		on         bool
		access     *FleetAccess
		want, none []string
	}{
		"nothing reported":  {on: true, none: []string{`id="fleet-access"`, enabled, disabled}},
		"both off":          {on: true, access: &FleetAccess{}, want: []string{state(off, off), enabled}, none: []string{disabled, asking}},
		"one off":           {on: true, access: &FleetAccess{Screen: true}, want: []string{state(on, off), enabled}, none: []string{disabled}},
		"computer use off":  {access: &FleetAccess{}, want: []string{state(off, off), disabled}, none: []string{enabled}},
		"both on":           {on: true, access: &FleetAccess{Screen: true, Input: true}, want: []string{state(on, on), disabled}, none: []string{enabled}},
		"asking":            {on: true, access: &FleetAccess{Input: true, Asking: true}, want: []string{state(off, on), asking, reload, disabled}, none: []string{enabled}},
		"nobody at the Mac": {on: true, access: &FleetAccess{Problem: "Nobody is there."}, want: []string{"Nobody is there.", disabled}, none: []string{enabled, "macOS lets Tenant"}},
	} {
		f := fleetFake(3)
		f.desktop = map[string]bool{fleetConfirmed: c.on}
		f.access = map[string]*FleetAccess{fleetConfirmed: c.access}
		r := httptest.NewRequest("GET", "/fleet/"+fleetConfirmed, nil)
		here(r)
		rec := httptest.NewRecorder()
		fleetServer(f).Handler().ServeHTTP(rec, r)
		_, card, found := strings.Cut(rec.Body.String(), `id="fleet-computer-use"`)
		if !found {
			t.Fatalf("%s: the page has no computer use card", name)
		}
		card, _, _ = strings.Cut(card, `<div class="card-head">Update</div>`)
		for _, w := range c.want {
			if !strings.Contains(card, w) {
				t.Errorf("%s: missing %q in:\n%s", name, w, card)
			}
		}
		for _, w := range c.none {
			if strings.Contains(card, w) {
				t.Errorf("%s: has %q in:\n%s", name, w, card)
			}
		}
	}
}

func TestAskingAFleetMacFromTheDashboard(t *testing.T) {
	script := func(r *http.Request) {
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		bearer("s3cret")(r)
	}
	for name, c := range map[string]struct {
		as      func(*http.Request)
		machine string
		err     error
		reached bool
		page    string
		msg     string
		errMsg  string
	}{
		"signed in":       {as: here, machine: fleetConfirmed, reached: true, page: "/fleet/" + fleetConfirmed, msg: "Asked. That Mac opens System Settings at the list to switch Tenant on in. Reload to see when both are on."},
		"the API key":     {as: script, machine: fleetConfirmed, page: "/fleet/" + fleetConfirmed, errMsg: "macOS on a machine is asked from a signed-in browser or on the machine itself, not with the API key. Nothing was asked."},
		"unknown machine": {as: here, machine: "m00000000000000ff", page: "/fleet", errMsg: fleetGone},
		"a plain reason":  {as: here, machine: fleetConfirmed, err: PlainError("Nothing was asked: it is asleep."), reached: true, page: "/fleet/" + fleetConfirmed, errMsg: "Nothing was asked: it is asleep."},
		"a raw error":     {as: here, machine: fleetConfirmed, err: errors.New("dial: broken pipe"), reached: true, page: "/fleet/" + fleetConfirmed, errMsg: "Couldn't ask that machine. It has to be connected, with computer use on."},
	} {
		f := fleetFake(3)
		f.askErr = c.err
		rec := sendForm(fleetServer(f).Handler(), http.MethodPost, "/fleet/desktop/ask", url.Values{"machine": {c.machine}}, c.as)
		if got := slices.Contains(f.called(), "desktop-ask|"+c.machine); got != c.reached {
			t.Errorf("%s: reached the machine %v, want %v (HTTP %d)", name, got, c.reached, rec.Code)
		}
		if page, msg, errMsg := fleetFlash(rec); page != c.page || msg != c.msg || errMsg != c.errMsg {
			t.Errorf("%s: HTTP %d to %q, said %q, error %q", name, rec.Code, page, msg, errMsg)
		}
	}
}
