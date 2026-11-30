package dashboard

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// updRows is the Updates table by machine name: the status cell and the
// button cell of each row.
func updRows(t *testing.T, page string) map[string][2]string {
	t.Helper()
	_, table, ok := strings.Cut(page, `<div id="fl-upd-live"`)
	if !ok {
		t.Fatalf("the page has no Updates table:\n%.2000s", page)
	}
	table, _, _ = strings.Cut(table, "</table>")
	rows := map[string][2]string{}
	for _, row := range strings.Split(table, "<tr>")[2:] { // past the heading
		_, name, _ := strings.Cut(row, `">`)
		name, _, _ = strings.Cut(name, "</a>")
		cells := strings.Split(row, "<td")
		if len(cells) != 5 {
			t.Fatalf("the row of %s has %d cells: %s", name, len(cells)-1, row)
		}
		status, _, _ := strings.Cut(strings.TrimPrefix(cells[3], ">"), "</td>")
		button, _, _ := strings.Cut(strings.TrimPrefix(cells[4], ">"), "</td>")
		rows[name] = [2]string{strings.TrimSpace(status), strings.TrimSpace(button)}
	}
	return rows
}

// The Updates card is where machines are updated and where each one's last
// update is shown: a running one as a bar and its step, a finished one as
// Done and the version or ERROR and a code, nothing more. A row's button
// updates that machine to the release this Tenant runs.
func TestFleetUpdatesCard(t *testing.T) {
	const greyed = `<button type="button" class="btn sm" disabled>Update</button>`
	f := fleetFake(7)
	f.view.OwnRelease = "v2.0.0"
	m := f.view.Machines
	for i := range m {
		m[i].Online = m[i].State == "confirmed" // the fixture's machines all have a link here
	}
	m[1].OwnIs = "newer"
	m[2].OwnIs, m[2].Update = "same", &FleetUpdate{From: "1.2.3", To: "2.0.0", Stage: "done", Lines: []string{"back on the new version 2.0.0"}}
	m[3].OwnIs, m[3].Update = "newer", &FleetUpdate{To: "2.0.0", Stage: "rolled_back", Code: 30, Lines: []string{`rolled back to "1.2.3": "<b>it exited</b>"`}}
	m[5].OwnIs, m[5].Update = "newer", &FleetUpdate{To: "2.0.0", Stage: "sending", Running: true, Step: "Sending", Percent: 45}
	m[6].OwnIs, m[6].Update = "older", &FleetUpdate{To: "2.0.0", Stage: "failed", Away: "2026-11-26 09:08", Lines: []string{"this Tenant stopped while the machine was applying the update"}}
	s := fleetServer(f)
	page := get(t, s, "/fleet").Body.String()
	for _, want := range []string{
		`<div class="card-head">Updates</div>`, `<div class="card-head">Command Fleet</div>`,
		`<input type="hidden" name="all" value="shown">`, `placeholder="v2.0.0"`, `name="at_once" class="cinput short" min="1" max="8" value="1"`,
		`<button type="submit" name="action" value="update" class="btn sm">Update all</button>`,
		`<tr><th>Machine</th><th>Version</th><th>Status</th><th></th></tr>`,
		`data-on-interval__duration.2s="document.getElementById('fl-upd-live') && @get('\/fleet\/live')"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, gone := range []string{"Change many machines at once", "happen at once", "each machine's version, and the last update", "How it went", "Reported by the machine. A machine",
		"Rollout <span", "The last rollout is kept", "none sent from this Tenant", "has not redialled", "it exited", "allow an older version</label>\n    <label class=\"dim\">at once"} {
		if strings.Contains(page, gone) {
			t.Errorf("the list still says %q", gone)
		}
	}
	rows := updRows(t, page)
	for name, want := range map[string]struct {
		status string
		button []string
	}{
		longName(1): {"", []string{`<span class="c-open">Update</span>`, `data-preserve-attr="open"`, `name="machine" value="` + m[1].ID + `"`, `name="list" value="yes"`, "restarts on v2.0.0."}},
		longName(2): {`<span class="on-tag">Done 2.0.0</span>`, []string{greyed}},                                 // it runs this Tenant's release
		longName(3): {`<span class="act-errtag">ERROR 30</span>`, []string{`<span class="c-open">Update</span>`}}, // rolled back: the code, not the sentence
		longName(4): {"", []string{greyed}},                                                                       // revoked
		longName(5): {`<progress class="fl-bar" max="100" value="45" aria-label="Sending">45%</progress><div class="dim">Sending · 45%</div>`, []string{greyed}},
		longName(6): {`<span class="act-errtag">ERROR</span>`, []string{`<span class="c-open">Downgrade</span>`, `name="allow_older" value="yes"`, "an older version"}}, // a record from before there were codes
	} {
		got, ok := rows[name]
		if !ok || got[0] != want.status {
			t.Errorf("%s: status %q, want %q", name, got[0], want.status)
		}
		for _, w := range want.button {
			if !strings.Contains(got[1], w) {
				t.Errorf("%s: the button lacks %q: %s", name, w, got[1])
			}
		}
	}

	// A rollout that runs: what it aims at, Stop, and the machines that wait.
	f.mu.Lock()
	f.view.Rollout = &FleetRollout{Version: "v2.0.0", Limit: 3, Running: true, Machines: []FleetRolloutMachine{
		{ID: m[5].ID, Status: "running"}, {ID: m[1].ID, Status: "waiting"}, {ID: m[3].ID, Status: "skipped"}}}
	f.mu.Unlock()
	page = get(t, s, "/fleet").Body.String()
	rows = updRows(t, page)
	if got := rows[longName(1)]; got[0] != `<span class="dim">Queued</span>` || got[1] != greyed {
		t.Errorf("a machine that waits its turn: %q %q", got[0], got[1])
	}
	if rows[longName(3)][0] != `<span class="act-errtag">ERROR 30</span>` {
		t.Errorf("a machine the rollout skipped lost its own record: %q", rows[longName(3)][0])
	}
	for _, want := range []string{`<span class="risk">Updating 3 to v2.0.0</span>`, `action="/fleet/rollout/stop"`, `name="at_once" class="cinput short" min="1" max="8" value="3"`} {
		if !strings.Contains(page, want) {
			t.Errorf("a running rollout: the page lacks %q", want)
		}
	}
	// One that stopped says where; one that ended on its own says nothing.
	f.mu.Lock()
	f.view.Rollout.Running, f.view.Rollout.Stopped = false, "stopped at web2"
	f.mu.Unlock()
	if page := get(t, s, "/fleet").Body.String(); !strings.Contains(page, `<div class="dim">Last rollout stopped at web2</div>`) || strings.Contains(page, `action="/fleet/rollout/stop"`) {
		t.Error("a stopped rollout does not say where it stopped, or still offers Stop")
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

	// A group that is not one shows no machine and no card; a process that
	// does not hold the fleet has no record to show, and nothing to start.
	if body := get(t, s, "/fleet?group=nope").Body.String(); strings.Contains(body, `<div class="card-head">Updates</div>`) {
		t.Error("the Updates card shows for a group that is not one")
	}
	f.mu.Lock()
	f.view.Here = false
	f.mu.Unlock()
	if body := get(t, s, "/fleet").Body.String(); !strings.Contains(body, "The process that holds the fleet keeps the record of updates.") || strings.Contains(body, "Update all") {
		t.Error("a process that does not hold the fleet shows the updates, or does not say who has them")
	}
	// A machine's and a group's own page are not polled.
	for _, path := range []string{"/fleet/" + m[1].ID, "/fleet/group/web"} {
		if strings.Contains(get(t, s, path).Body.String(), "data-on-interval__duration.2s") {
			t.Errorf("%s polls the list's table", path)
		}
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

// The list's table is drawn again on its own: GET /fleet/live answers with
// the table alone, for the group shown, and with nothing where there is no
// table. It is a poll, so it is not filed as a request.
func TestFleetLive(t *testing.T) {
	c := installCapture(t)
	f := fleetFake(6)
	f.view.Machines[1].Update = &FleetUpdate{To: "2.0.0", Stage: "applying", Running: true, Step: "Establishing connection", Percent: 85}
	s := fleetServer(f)
	h := s.served()
	rec := sendForm(h, http.MethodGet, "/fleet/live", nil, here)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `data: elements <div id="fl-upd-live"`) || strings.Count(body, "<tr>") != 7 ||
		!strings.Contains(body, `value="85" aria-label="Establishing connection"`) || strings.Contains(body, "Command Fleet") || strings.Contains(body, "Update all") {
		t.Errorf("the live answer: %d\n%.1500s", rec.Code, body)
	}
	if web := sendForm(h, http.MethodGet, "/fleet/live?group=web", nil, here).Body.String(); strings.Count(web, "<tr>") != 3 || !strings.Contains(web, longName(2)) || strings.Contains(web, longName(3)) {
		t.Errorf("the live answer for the group web: %.1500s", web)
	}
	if c.has("GET", "/fleet/live") {
		t.Errorf("the poll is filed as a request: %q", c.lines())
	}
	// Signed out, it is refused as any page is.
	if rec := sendForm(h, http.MethodGet, "/fleet/live", nil, func(r *http.Request) { here(r); r.Header.Del("Cookie") }); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusSeeOther {
		t.Errorf("signed out: %d", rec.Code)
	}
	// Nothing to draw: no group by that name, another process holds the
	// fleet, the fleet cannot be read, or there is no fleet control.
	for name, change := range map[string]func(*FleetView){
		"held elsewhere": func(v *FleetView) { v.Here = false },
		"unreadable":     func(v *FleetView) { v.Machines, v.Err = nil, http.ErrBodyNotAllowed },
		"no machines":    func(v *FleetView) { v.Machines = nil },
	} {
		g := fleetFake(3)
		change(&g.view)
		if rec := sendForm(fleetServer(g).served(), http.MethodGet, "/fleet/live", nil, here); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Body.String())
		}
	}
	if rec := sendForm(h, http.MethodGet, "/fleet/live?group=nope", nil, here); rec.Code != http.StatusNoContent {
		t.Errorf("a group that is not one: %d", rec.Code)
	}
	if rec := sendForm(fleetServer(nil).served(), http.MethodGet, "/fleet/live", nil, here); rec.Code != http.StatusNoContent {
		t.Errorf("no fleet control: %d", rec.Code)
	}
}

// A row's button starts that machine's update to this Tenant's release and
// answers with the list; the machine's own page still answers with itself.
func TestFleetUpdateFromTheList(t *testing.T) {
	f := fleetFake(3)
	s := fleetServer(f)
	h := s.served()
	form := url.Values{"machine": {fleetConfirmed}, "list": {"yes"}, "group": {""}, "confirm": {"yes"}}
	rec := sendForm(h, http.MethodPost, "/fleet/update", form, here)
	if page, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || page != "/fleet" || errMsg != "" || msg != "Updating "+longName(1)+"." {
		t.Fatalf("from the list: %d %s msg %q err %q", rec.Code, page, msg, errMsg)
	}
	rec = sendForm(h, http.MethodPost, "/fleet/update", withField(form, "allow_older", "yes"), and(here, datastar))
	if body := rec.Body.String(); !strings.Contains(body, `data: elements <div id="fleet-body">`) || !strings.Contains(body, `<div class="card-head">Updates</div>`) {
		t.Errorf("the list's button did not answer with the list:\n%.1500s", body)
	}
	rec = sendForm(h, http.MethodPost, "/fleet/update", url.Values{"machine": {fleetConfirmed}, "confirm": {"yes"}}, here)
	if page, _, _ := fleetFlash(rec); page != "/fleet/"+fleetConfirmed {
		t.Errorf("from the machine's own page the answer went to %s", page)
	}
	if got := f.called(); !slices.Equal(got, []string{"update|" + fleetConfirmed + "|||false", "update|" + fleetConfirmed + "|||true", "update|" + fleetConfirmed + "|||false"}) {
		t.Errorf("the control was asked %q", got)
	}
	if rec := sendForm(h, http.MethodPost, "/fleet/update", withField(form, "confirm", ""), here); rec.Code != http.StatusPreconditionRequired {
		t.Errorf("without the second click: %d", rec.Code)
	}
}
