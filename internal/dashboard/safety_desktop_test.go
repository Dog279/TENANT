package dashboard

import (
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

// The Approvals & safety page has the switch for computer use. It is turned
// on only after the confirmation step and only from a signed-in browser on
// this computer; it is turned off from anywhere.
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
	proxied := and(here, header("Tailscale-User-Login", "someone@example.com"))
	if rec := post(proxied, "enabled=true&confirm=yes"); f.on {
		t.Fatalf("computer use was switched on from a browser that is not on this computer (HTTP %d)", rec.Code)
	}
	if post(here, "enabled=true&confirm=yes"); !f.on || len(f.calls) != 1 || f.calls[0] != "true from the dashboard" {
		t.Fatalf("switching it on from this computer: on %v, calls %v", f.on, f.calls)
	}
	if body := page(); !strings.Contains(body, `<span class="on-tag">on</span>`) || !strings.Contains(body, "Turn off") {
		t.Error("the page does not show the switch on")
	}
	if post(proxied, "enabled=false"); f.on {
		t.Error("switching it off from elsewhere was not taken")
	}

	// Where the screen tools are not built, there is no card and no switch.
	f.built, f.calls = false, nil
	if body := page(); strings.Contains(body, `id="computer-use"`) {
		t.Error("the page shows a switch where the screen tools are not built")
	}
	if post(here, "enabled=true&confirm=yes"); f.on || len(f.calls) != 0 {
		t.Error("a switch that is not built was turned")
	}
}

// A confirmed machine's page has that machine's switch for computer use,
// asked of the machine as the page is drawn. It is turned on only after the
// confirmation step and from a signed-in browser on the computer running
// Tenant; it is turned off from anywhere. An offline machine has no switch
// to turn.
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
	proxied := and(here, header("Tailscale-User-Login", "someone@example.com"))
	if rec := post(proxied, "enabled", "true", "confirm", "yes"); asked() {
		t.Fatalf("switched on from a browser that is not on this computer (HTTP %d)", rec.Code)
	}
	if rec := post(here, "enabled", "true", "confirm", "yes"); !isOn() {
		_, msg, errMsg := fleetFlash(rec)
		t.Fatalf("switching on from this computer did not reach the machine: %q %q", msg, errMsg)
	}
	if body := page(fleetConfirmed); !strings.Contains(body, `<span class="on-tag">on</span>`) || !strings.Contains(body, "Turn off") {
		t.Error("the page does not show the switch on")
	}
	if post(proxied, "enabled", "false"); isOn() {
		t.Error("switching off from elsewhere was not taken")
	}

	// What the machine cannot say or do is said in plain words, with no switch.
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
