package dashboard

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// updateFleetServer is a dashboard whose Update page has both of its cards:
// this Tenant's own update, and f's machines.
func updateFleetServer(f *fakeFleet) *Server {
	s := fleetServer(f)
	s.SetUpdate(newUpdateFake())
	return s
}

// updRows is the Update page's table of machines by machine name: the cell
// with the machine's box, and its status cell.
func updRows(t *testing.T, page string) map[string][2]string {
	t.Helper()
	_, table, ok := strings.Cut(page, `<div id="upd-fleet"`)
	if !ok {
		t.Fatalf("the page has no Fleet card:\n%.2000s", page)
	}
	table, _, _ = strings.Cut(table, "</table>")
	rows := map[string][2]string{}
	for _, row := range strings.Split(table, `<tr id="upd-row-`)[1:] {
		cells := strings.Split(row, "<td")
		if len(cells) != 4 {
			t.Fatalf("a row has %d cells: %s", len(cells)-1, row)
		}
		pick, _, _ := strings.Cut(cells[1], "</td>")
		_, name, _ := strings.Cut(pick, `<a class="linkbtn" href="`)
		_, name, _ = strings.Cut(name, `">`)
		name, _, _ = strings.Cut(name, "</a>")
		status, _, _ := strings.Cut(strings.TrimPrefix(cells[3], ">"), "</td>")
		rows[name] = [2]string{pick, strings.TrimSpace(status)}
	}
	return rows
}

// Everything that updates is on the Update page: this Tenant's card, then its
// fleet's. A machine has a box where it can be sent an update and a greyed
// one where it can't; a group's box carries its members; a running update is
// a bar and its step, a finished one Done and the version or ERROR and a
// code. The Fleet page no longer updates machines.
func TestUpdateFleetCard(t *testing.T) {
	f := fleetFake(7)
	f.view.OwnRelease = "v2.0.0"
	m := f.view.Machines
	for i := range m {
		m[i].Online = m[i].State == "confirmed" // the fixture's machines all have a link here
	}
	m[2].Online, m[2].Update = false, &FleetUpdate{From: "1.2.3", To: "2.0.0", Stage: "done", Lines: []string{"back on the new version 2.0.0"}}
	m[3].Update = &FleetUpdate{To: "2.0.0", Stage: "rolled_back", Code: 30, Lines: []string{`rolled back to "1.2.3": "<b>it exited</b>"`}}
	m[5].Update = &FleetUpdate{To: "2.0.0", Stage: "sending", Running: true, Step: "Sending", Percent: 45}
	m[6].Update = &FleetUpdate{To: "2.0.0", Stage: "failed", Away: "2026-11-26 09:08", Lines: []string{"this Tenant stopped while the machine was applying the update"}}
	s := updateFleetServer(f)
	page := get(t, s, "/update").Body.String()
	for _, want := range []string{
		`<div class="card-head">This Tenant</div>`, `<div class="card-head">Fleet</div>`,
		`<form method="POST" action="/update/fleet"`, `placeholder="v2.0.0"`, `name="at_once" class="cinput short" min="1" max="8" value="1"`,
		`<button type="submit" class="btn sm">Update selected</button>`, `<button type="submit" name="all" value="shown" class="btn sm">Update all</button>`,
		`<input type="checkbox" id="upd-group-web" value="` + m[1].ID + " " + m[2].ID + `"`, "> web (2)</label>", `<input type="checkbox" id="upd-group-db" value="m0000000000000003 m00000000000000ff"`,
		`<input type="checkbox" id="upd-pick-all"`, `</th><th>Version</th><th>Status</th></tr>`,
		`data-on-interval__duration.2s="document.getElementById('upd-fleet') && @get('/update/live')"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, gone := range []string{"Rollout", "rollout", "How it went", "Reported by the machine", "has not redialled", "it exited", "data-groups", "allow_older"} {
		if strings.Contains(page, gone) {
			t.Errorf("the page says %q", gone)
		}
	}
	box := func(i int, greyed bool) string {
		b := `<input type="checkbox" name="machine" id="upd-pick-` + m[i].ID + `" value="` + m[i].ID + `" aria-label="Choose this machine"`
		if greyed {
			return b + " disabled>"
		}
		return b + ">"
	}
	rows := updRows(t, page)
	for i, want := range map[int]struct {
		greyed bool
		pick   string // what else the box's cell says
		status string
	}{
		0: {true, `<span class="dim">waiting for you</span>`, ""},
		1: {false, "", ""},
		2: {true, `<span class="dim">Offline</span>`, `<span class="on-tag">Done 2.0.0</span>`},
		3: {false, "", `<span class="act-errtag">ERROR 30</span>`}, // rolled back: the code, not the sentence
		4: {true, `<span class="dim">revoked</span>`, ""},
		5: {true, "", `<progress class="fl-bar" max="100" value="45" aria-label="Sending">45%</progress><div class="dim">Sending · 45%</div>`}, // being updated
		6: {false, "", `<span class="act-errtag">ERROR</span>`},                                                                                // a record from before there were codes
	} {
		got, ok := rows[longName(i)]
		if !ok || got[1] != want.status {
			t.Errorf("machine %d: status %q, want %q", i, got[1], want.status)
		}
		if !strings.Contains(got[0], box(i, want.greyed)) || !strings.Contains(got[0], want.pick) {
			t.Errorf("machine %d: its box, want greyed %v and %q: %s", i, want.greyed, want.pick, got[0])
		}
		if want.pick == "" && strings.Contains(got[0], `<span class="dim">`) {
			t.Errorf("machine %d: its cell says more than its name: %s", i, got[0])
		}
	}

	// An update of machines that runs: what it aims at, Stop, the machines
	// that wait, and no button that would start another.
	f.mu.Lock()
	f.view.Rollout = &FleetRollout{Version: "v2.0.0", Limit: 3, Running: true, Machines: []FleetRolloutMachine{
		{ID: m[5].ID, Status: "running"}, {ID: m[1].ID, Status: "waiting"}, {ID: m[3].ID, Status: "skipped"}}}
	f.mu.Unlock()
	page = get(t, s, "/update").Body.String()
	rows = updRows(t, page)
	if got := rows[longName(1)]; got[1] != `<span class="dim">Queued</span>` || !strings.Contains(got[0], box(1, true)) {
		t.Errorf("a machine that waits its turn: %q %q", got[1], got[0])
	}
	if rows[longName(3)][1] != `<span class="act-errtag">ERROR 30</span>` {
		t.Errorf("a machine the update skipped lost its own record: %q", rows[longName(3)][1])
	}
	for _, want := range []string{`<span class="risk">Updating 3 to v2.0.0</span>`, `action="/update/fleet/stop"`, `name="at_once" class="cinput short" min="1" max="8" value="3"`,
		`<button type="submit" class="btn sm" disabled>Update selected</button>`, `<button type="submit" name="all" value="shown" class="btn sm" disabled>Update all</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("a running update of machines: the page lacks %q", want)
		}
	}
	// One started with no version names the release this Tenant runs.
	f.mu.Lock()
	f.view.Rollout.Version = ""
	f.mu.Unlock()
	if page := get(t, s, "/update").Body.String(); !strings.Contains(page, `<span class="risk">Updating 3 to v2.0.0</span>`) {
		t.Error("an update of machines with no version does not name this Tenant's release")
	}
	// One that stopped says where; one that ended on its own says nothing.
	f.mu.Lock()
	f.view.Rollout.Running, f.view.Rollout.Stopped = false, "stopped at web2"
	f.mu.Unlock()
	if page := get(t, s, "/update").Body.String(); !strings.Contains(page, `<div class="dim">Last update stopped at web2</div>`) || strings.Contains(page, `action="/update/fleet/stop"`) {
		t.Error("a stopped update of machines does not say where it stopped, or still offers Stop")
	}

	// The machine's own page keeps the sentences, and the API the rest.
	if page := get(t, s, "/fleet/"+m[3].ID).Body.String(); !strings.Contains(page, htmlText(`rolled back to "1.2.3": "<b>it exited</b>"`)) || strings.Contains(page, "<b>it exited</b>") {
		t.Error("the machine's own page lost the update's lines, or shows a machine's words as markup")
	}
	if page := get(t, s, "/fleet/"+m[6].ID).Body.String(); !strings.Contains(page, "has not redialled since 2026-11-26 09:08") {
		t.Error("the machine's own page does not say it has not redialled")
	}
	var api restFleet
	if err := json.Unmarshal(get(t, s, "/api/fleet").Body.Bytes(), &api); err != nil {
		t.Fatal(err)
	}
	if u := api.Machines[6].Update; u == nil || u.Away != "2026-11-26 09:08" {
		t.Errorf("the API's not_redialled_since: %+v", u)
	}
	if u := api.Machines[3].Update; u == nil || u.Code != 30 || len(u.Lines) != 1 {
		t.Errorf("the API's code and lines: %+v", u)
	}

	// The Fleet page updates nothing any more, and is not polled.
	fleetPage := get(t, s, "/fleet").Body.String()
	if !strings.Contains(fleetPage, `<div class="card-head">Command Fleet</div>`) {
		t.Error("the Fleet page lost Command Fleet")
	}
	for _, gone := range []string{`<div class="card-head">Updates</div>`, "Update all", "fl-upd-live", "/fleet/live", "/update/live", `value="update"`, "/fleet/rollout/stop", "at_once"} {
		if strings.Contains(fleetPage, gone) {
			t.Errorf("the Fleet page still has %q", gone)
		}
	}
}

// What the Fleet card is where there is less to show: another process holds
// the fleet, it has no machines, its machines can't be listed, or this
// Tenant has no fleet at all. A Tenant that is not updated from the page
// still updates its machines from it.
func TestUpdateFleetCardStates(t *testing.T) {
	c := installCapture(t)
	for name, tc := range map[string]struct {
		change func(*FleetView)
		want   []string
		card   bool
	}{
		"held elsewhere": {func(v *FleetView) { v.Here, v.Holder = false, "process 4242 holds the fleet" }, []string{`<div class="dim">process 4242 holds the fleet</div>`}, true},
		"no machines":    {func(v *FleetView) { v.Machines = nil }, []string{"No machines yet."}, true},
		"unreadable":     {func(v *FleetView) { v.Machines, v.Err = nil, http.ErrBodyNotAllowed }, []string{`<div class="banner err" role="alert">` + htmlText(fleetUnreadable) + `</div>`}, true},
		"no fleet":       {func(v *FleetView) { v.Master, v.Machines = false, nil }, nil, false},
	} {
		f := fleetFake(3)
		tc.change(&f.view)
		page := get(t, updateFleetServer(f), "/update").Body.String()
		if got := strings.Contains(page, `<div id="upd-fleet" class="card">`); got != tc.card {
			t.Errorf("%s: the Fleet card shown %v, want %v", name, got, tc.card)
		}
		if strings.Contains(page, `action="/update/fleet"`) || strings.Contains(page, "Update all") || !strings.Contains(page, `action="/update/check"`) {
			t.Errorf("%s: the page offers to update machines, or lost this Tenant's card", name)
		}
		for _, want := range tc.want {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page lacks %q", name, want)
			}
		}
	}
	if !c.has("fleet list", http.ErrBodyNotAllowed.Error()) {
		t.Errorf("why the machines can't be listed isn't in the log: %q", c.lines())
	}
	// No control for this Tenant's own update: the machines are still here.
	page := get(t, fleetServer(fleetFake(3)), "/update").Body.String()
	if !strings.Contains(page, "This Tenant isn&#39;t updated from this page.") || !strings.Contains(page, `action="/update/fleet"`) || strings.Contains(page, `action="/update/check"`) {
		t.Error("a Tenant that is not updated from the page: the note or the Fleet card is missing, or a form of its own update is offered")
	}
	// No fleet control at all: the page is as it was.
	if page := get(t, updateServer(newUpdateFake()), "/update").Body.String(); strings.Contains(page, "upd-fleet") || strings.Contains(page, "/update/live") {
		t.Error("a Tenant with no fleet control shows a Fleet card, or polls for one")
	}
}

// How an update that has ended went, in the list's words.
func TestFleetUpdateStatus(t *testing.T) {
	for _, tc := range []struct {
		u    FleetUpdate
		want string
	}{
		{FleetUpdate{Stage: "done", To: "0.4.0-alpha.2"}, "Done 0.4.0-alpha.2"},
		{FleetUpdate{Stage: "done"}, "Done"},
		{FleetUpdate{Stage: "failed", Code: 21}, "ERROR 21"},
		{FleetUpdate{Stage: "rolled_back", Code: 30}, "ERROR 30"},
		{FleetUpdate{Stage: "refused", Code: 14, To: "1"}, "ERROR 14"},
		{FleetUpdate{Stage: "failed"}, "ERROR"}, // a record from before there were codes
		{FleetUpdate{Stage: "rolled_back", To: "2.0.0"}, "ERROR"},
		{FleetUpdate{Stage: "done", Code: 31, To: "2.0.0"}, "Done 2.0.0"},
	} {
		if got := tc.u.Status(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.u, got, tc.want)
		}
	}
}

// The Fleet card is drawn again on its own: GET /update/live answers with
// the card alone, and with nothing where there is no fleet. It is a poll, so
// it is not filed as a request.
func TestUpdateLive(t *testing.T) {
	c := installCapture(t)
	f := fleetFake(6)
	f.view.Machines[1].Update = &FleetUpdate{To: "2.0.0", Stage: "applying", Running: true, Step: "Establishing connection", Percent: 85}
	s := updateFleetServer(f)
	h := s.served()
	rec := sendForm(h, http.MethodGet, "/update/live", nil, here)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `data: elements <div id="upd-fleet" class="card">`) || strings.Count(body, `<tr id="upd-row-`) != 6 ||
		!strings.Contains(body, `value="85" aria-label="Establishing connection"`) || !strings.Contains(body, "Update all") ||
		strings.Contains(body, "This Tenant") || strings.Contains(body, "/update/check") || strings.Contains(body, "update-body") {
		t.Errorf("the live answer: %d\n%.1500s", rec.Code, body)
	}
	if c.has("GET", "/update/live") {
		t.Errorf("the poll is filed as a request: %q", c.lines())
	}
	// Signed out, it is refused as any page is.
	if rec := sendForm(h, http.MethodGet, "/update/live", nil, func(r *http.Request) { here(r); r.Header.Del("Cookie") }); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusSeeOther {
		t.Errorf("signed out: %d", rec.Code)
	}
	// A fleet that can't be listed says so in the card, without a line in
	// the log for every poll.
	g := fleetFake(3)
	g.view.Machines, g.view.Err = nil, http.ErrBodyNotAllowed
	if body := sendForm(updateFleetServer(g).served(), http.MethodGet, "/update/live", nil, here).Body.String(); !strings.Contains(body, `role="alert"`) || c.has("fleet list") {
		t.Errorf("a fleet that can't be listed: %.800s\nlog: %q", body, c.lines())
	}
	// Nothing to draw: this Tenant has no fleet, or no fleet control.
	g = fleetFake(3)
	g.view.Master = false
	for name, srv := range map[string]*Server{"no fleet": updateFleetServer(g), "no fleet control": updateServer(newUpdateFake())} {
		if rec := sendForm(srv.served(), http.MethodGet, "/update/live", nil, here); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Body.String())
		}
	}
}

// Updating machines asks first, on a page that names each machine it will
// update and each it leaves out and why, and carries exactly the machines it
// names; Datastar gets the step in place. Nothing reaches the control.
func TestUpdateFleetStep(t *testing.T) {
	f := fleetFake(7)
	f.view.Machines[6].Online = true
	s := updateFleetServer(f)
	form := url.Values{"version": {"v2.0.0"}, "at_once": {"3"}, "machine": {fleetConfirmed, "m0000000000000002", "m0000000000000006"}}
	rec := sendForm(s.Handler(), http.MethodPost, "/update/fleet", form, here)
	body := rec.Body.String()
	for _, want := range []string{"Before this goes ahead", "Update 2 machines to v2.0.0, 3 at a time.", "<li>" + longName(1) + "</li>", "<li>" + longName(6) + "</li>",
		"<li>" + longName(2) + `: <span class="dim">is offline: nothing is queued</span></li>`, `<form method="POST" action="/update/fleet"`,
		`<button type="submit" class="btn sm on">Yes, update 2 machines</button>`, `<a class="btn sm" href="/update">Cancel</a>`,
		`<input type="hidden" name="version" value="v2.0.0">`, `<input type="hidden" name="at_once" value="3">`, `<input type="hidden" name="confirm" value="yes">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the step is missing %q:\n%.3000s", want, body)
		}
	}
	if rec.Code != http.StatusOK || strings.Count(body, `<input type="hidden" name="machine"`) != 2 || strings.Contains(body, `name="machine" value="m0000000000000002"`) {
		t.Errorf("the step (%d) does not carry exactly the two machines it names", rec.Code)
	}
	if strings.Contains(body, `name="all"`) || strings.Contains(body, `<div id="upd-fleet"`) || strings.Contains(body, "/update/check") {
		t.Error("the step carries all=shown, or the page's cards are drawn under it")
	}
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", form, and(here, datastar))
	if body := rec.Body.String(); !strings.Contains(body, `data: elements <div id="update-body">`) || !strings.Contains(body, "Yes, update 2 machines") {
		t.Errorf("the step in place:\n%.2000s", body)
	}
	// Update all is the server's: every machine the fleet has, whatever ids
	// are sent beside it.
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{"all": {"shown"}, "machine": {"m0000000000000005"}}, here)
	body = rec.Body.String()
	for _, want := range []string{"Update 2 machines to the latest release, 1 at a time.", "<li>" + longName(0) + `: <span class="dim">is waiting to be confirmed</span></li>`,
		"<li>" + longName(4) + `: <span class="dim">is revoked</span></li>`, "<li>" + longName(5) + `: <span class="dim">is offline: nothing is queued</span></li>`} {
		if !strings.Contains(body, want) {
			t.Errorf("Update all: the step is missing %q:\n%.3000s", want, body)
		}
	}
	// With no version the step and the boxes say what that is: the release
	// this Tenant runs, or the latest release where it runs none.
	for own, want := range map[string][3]string{
		"v0.3.0-rc.3": {"Update 2 machines to v0.3.0-rc.3, the version this Tenant runs, 3 at a time.", `placeholder="v0.3.0-rc.3"`, "or empty for the version this Tenant runs"},
		"":            {"Update 2 machines to the latest release, 3 at a time.", `placeholder="latest"`, "or empty for the latest release"},
	} {
		f.mu.Lock()
		f.view.OwnRelease = own
		f.mu.Unlock()
		rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{"at_once": {"3"}, "machine": {fleetConfirmed, "m0000000000000006"}}, and(here, datastar))
		if body := rec.Body.String(); !strings.Contains(body, want[0]) {
			t.Errorf("an update with no version, this Tenant on %q: the step is missing %q:\n%.2000s", own, want[0], body)
		}
		for _, page := range []string{"/update", "/fleet/" + fleetConfirmed} {
			if body := get(t, s, page).Body.String(); strings.Count(body, want[1]) != 1 || !strings.Contains(body, want[2]) {
				t.Errorf("%s, this Tenant on %q: the version box is missing %q or %q", page, own, want[1], want[2])
			}
		}
	}
	// Nothing in the selection can be updated: no step, and why for each.
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{"machine": {fleetPending, "m0000000000000004", "m9999999999999999"}}, here)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, "None of these machines can be updated now. Nothing was sent.") || strings.Contains(body, "Before this goes ahead") ||
		!strings.Contains(body, `m9999999999999999: <span class="dim">isn&#39;t part of this fleet</span>`) || !strings.Contains(body, longName(4)+`: <span class="dim">is revoked</span>`) {
		t.Errorf("a selection nothing can take: %d\n%.2000s", rec.Code, body)
	}
	// A form that is not one changes nothing and says why.
	for name, form := range map[string]url.Values{
		"nothing ticked":     {"version": {"v2.0.0"}},
		"9 at once":          {"at_once": {"9"}, "machine": {fleetConfirmed}},
		"0 at once":          {"at_once": {"0"}, "machine": {fleetConfirmed}},
		"at once, in words":  {"at_once": {"two"}, "machine": {fleetConfirmed}},
		"a version too long": {"version": {strings.Repeat("9", 49)}, "machine": {fleetConfirmed}},
		"a name, not an id":  {"machine": {longName(1)}},
		"1025 ids":           {"machine": slices.Repeat([]string{fleetConfirmed}, maxFleetSelection+1)},
	} {
		for _, confirm := range []string{"", "yes"} {
			rec := sendForm(s.Handler(), http.MethodPost, "/update/fleet", withField(form, "confirm", confirm), here)
			if page, msg, errMsg := fleetFlash(rec); page != "/update" || msg != "" || errMsg == "" {
				t.Errorf("%s (confirm %q): %d %s msg %q err %q", name, confirm, rec.Code, page, msg, errMsg)
			}
		}
	}
	if _, _, errMsg := fleetFlash(sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{}, here)); errMsg != updateNoneTicked {
		t.Errorf("nothing ticked: %q", errMsg)
	}
	if got := f.called(); len(got) != 0 {
		t.Fatalf("a step or a refused form reached the control: %q", got)
	}
}

// The step's second post starts the update on the machines the server looks
// up again, in the list's order, each once. One the fleet does not have is
// left out and said; one that is offline by then is the rollout's to leave
// out. A second update while one runs is the control's refusal; Stop needs
// no step.
func TestUpdateFleetStarts(t *testing.T) {
	f := fleetFake(6)
	f.view.Machines[2].Online = true
	s := updateFleetServer(f)
	form := url.Values{"version": {" v2.0.0 "}, "at_once": {"2"}, "machine": {"m0000000000000002", fleetConfirmed, fleetConfirmed}, "confirm": {"yes"}}
	rec := sendForm(s.Handler(), http.MethodPost, "/update/fleet", form, and(here, datastar))
	if got := f.called(); !slices.Equal(got, []string{"rollout|" + fleetConfirmed + ",m0000000000000002|v2.0.0||false|2"}) {
		t.Errorf("the control got %q", got)
	}
	if body := rec.Body.String(); !strings.Contains(body, "Updating 2 machines.") || !strings.Contains(body, `<span class="risk">Updating 2 to v2.0.0</span>`) ||
		!strings.Contains(body, `data: elements <div id="update-body">`) || strings.Contains(body, "Before this goes ahead") {
		t.Errorf("the answer:\n%.3000s", body)
	}
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", form, here)
	if page, _, errMsg := fleetFlash(rec); page != "/update" || !strings.Contains(errMsg, "a rollout is running already") {
		t.Errorf("a second update while one runs: %s %q", page, errMsg)
	}
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet/stop", nil, here)
	if page, msg, _ := fleetFlash(rec); page != "/update" || msg != "Stopped. Machines being updated now finish." {
		t.Errorf("stop: %s %q", page, msg)
	}
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet/stop", nil, here)
	if _, _, errMsg := fleetFlash(rec); errMsg != "No update of machines is running." {
		t.Errorf("stop twice: %q", errMsg)
	}

	// An id the fleet does not have is left out, and the answer names it; a
	// machine that went offline after the step was drawn goes to the control.
	g := fleetFake(6)
	s = updateFleetServer(g)
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{"machine": {"m9999999999999999", "m0000000000000002", fleetConfirmed}, "confirm": {"yes"}}, here)
	if got := g.called(); !slices.Equal(got, []string{"rollout|" + fleetConfirmed + ",m0000000000000002|||false|1"}) {
		t.Errorf("the control got %q", got)
	}
	if page, msg, errMsg := fleetFlash(rec); page != "/update" || msg != "" || errMsg != "Updating 2 machines. Not part of this fleet, and left out: m9999999999999999." {
		t.Errorf("an update that left a machine out: %s msg %q err %q", page, msg, errMsg)
	}
	before := len(g.called())
	rec = sendForm(s.Handler(), http.MethodPost, "/update/fleet", url.Values{"machine": {"m9999999999999999"}, "confirm": {"yes"}}, here)
	if _, _, errMsg := fleetFlash(rec); errMsg != fleetGone || len(g.called()) != before {
		t.Errorf("only an id the fleet does not have: %q, calls %q", errMsg, g.called()[before:])
	}
	// A Tenant with no fleet has nothing to update.
	g = fleetFake(3)
	g.view.Master = false
	rec = sendForm(updateFleetServer(g).Handler(), http.MethodPost, "/update/fleet", url.Values{"all": {"shown"}, "confirm": {"yes"}}, here)
	if _, _, errMsg := fleetFlash(rec); errMsg != "This Tenant has no fleet. Nothing was sent." || len(g.called()) != 0 {
		t.Errorf("no fleet: %q, calls %q", errMsg, g.called())
	}
}
