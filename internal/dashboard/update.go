package dashboard

// update.go is the Update page, the last link of the left pane: everything
// that updates is here. First this Tenant: the version that runs, a check for
// what is published, and a button for each stage. Then its fleet: the machines
// with a box each, their groups, Update selected and Update all, and how each
// machine's update goes.
//
// A stage (stable, rc, beta, alpha) offers the newest version that is at
// least as finished as it. Its button says Update for a newer version and
// Downgrade for an older one, and is greyed out for the version that runs.
//
// Starting an update takes a signed-in browser's session, as every change to
// many machines does: the API key starts none. This Tenant's own update holds
// to what the page showed: the version the row named is sent back with the
// form, and an update is not started for another one. An update of machines
// first names each machine it will update and each it leaves out, and only
// its second post starts anything (fleetBulkStep).
//
// This Tenant's update is `tenant update`, run by serve as a process of its
// own (cmd/tenant, dashSelfUpdate): the same verified download, backup, swap
// and rollback. While it runs the page draws its card again every second
// (GET /update/run): a bar with the step it is on, and what it has printed.
// Tenant then starts again by itself, which ends every sign-in: the page says
// so in a popup whose button leads to the sign-in page, and what the update
// printed is on the page after signing in. The machines are updated by the
// fleet's rollout (FleetControl.StartRollout), a few at a time.
//
// The Fleet card is drawn again every two seconds (GET /update/live). Each
// box has an id, so a tick stays on its own machine when it is.

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// UpdateControl is Tenant's own update, as the Update page drives it. A nil
// control leaves this Tenant's card out.
type UpdateControl interface {
	// View is what the page shows without asking anyone: the version that
	// runs, the last check's answer, and the update started from here.
	View() UpdateView
	// Check asks the release source what there is, for each stage. The
	// answer is in the next View; an error leaves the last answer as it was.
	Check(ctx context.Context) error
	// Start installs the release tagged tag and has Tenant start again by
	// itself. It returns once the update has started; View says how it goes.
	Start(tag string) error
}

// UpdateView is the Update page's state.
type UpdateView struct {
	Version string // the version that runs
	Refused string // why this Tenant is not updated from here, when it is not
	// Checked is when the release source last answered ("" never, in this
	// run of Tenant), and Offers what it said.
	Checked string
	Offers  []UpdateOffer // by stage, the most finished first
	Run     *UpdateRun    // the update under way or last started from this page; nil for none
}

// UpdateOffer is what one stage has to update to.
type UpdateOffer struct {
	Stage string // stable | rc | beta | alpha
	Tag   string // the newest version at least as finished as Stage; "" when nothing is published
	// Is says how Tag stands to the version that runs: "newer", "same",
	// "older", or "" when there is no Tag or the two cannot be ordered.
	Is string
}

// Label is the stage as the page names it.
func (o UpdateOffer) Label() string {
	switch o.Stage {
	case "stable":
		return "Stable"
	case "rc":
		return "RC"
	case "beta":
		return "Beta"
	case "alpha":
		return "Alpha"
	}
	return o.Stage
}

// Button is what the row's button does: "Update" to a newer version,
// "Downgrade" to an older one (or one that cannot be ordered against what
// runs), and "" where there is nothing to do: no version, or the one that
// runs. The page greys the button out for "".
func (o UpdateOffer) Button() string {
	switch {
	case o.Tag == "" || o.Is == "same":
		return ""
	case o.Is == "newer":
		return "Update"
	}
	return "Downgrade"
}

// UpdateRun is an update started from the page.
type UpdateRun struct {
	To      string   // the version asked for
	Started string   // when, as the page shows it
	Running bool     // it has not ended
	Lines   []string // what the update has printed so far
	// Step and Percent are where a running update is, for its bar. Restarting
	// is the step in which Tenant stops and starts again: the page's sign-in
	// ends with it, so the page says so before it loses the server.
	Step       string
	Percent    int
	Restarting bool
}

// SetUpdate installs the control after construction (mirrors SetFleet).
func (s *Server) SetUpdate(c UpdateControl) { s.update = c }

func (s *Server) mountUpdateSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /update", s.handleUpdatePage)
	mux.HandleFunc("GET /update/live", s.handleUpdateLive) // the machines' versions and statuses, which the page polls
	mux.HandleFunc("GET /update/run", s.handleUpdateRun)   // this Tenant's own update, while it runs
	mux.HandleFunc("POST /update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /update/start", needConfirm(nil, s.handleUpdateStart))
	// Updating machines draws its own confirm step: a page naming them.
	mux.HandleFunc("POST /update/fleet", s.handleUpdateFleet)
	mux.HandleFunc("POST /update/fleet/stop", s.handleUpdateFleetStop)
}

type updatePageData struct {
	layoutData
	Configured bool // this Tenant's own update is offered here
	View       UpdateView
	// Fleet is the fleet this Tenant is the master of, whose machines are
	// updated from here; nil where there is none. FleetProblem is the plain
	// line when its machines can't be listed (fleetErr is why, for the log).
	Fleet        *FleetView
	FleetProblem string
	fleetErr     error
	// Step is the confirm step of an update of machines, in place of the
	// page; Result is why none of the machines named could be updated.
	Step     *fleetBulkStep
	Result   *fleetBulkReply
	Msg, Err string
}

// Busy: an update of this Tenant has not ended.
func (d updatePageData) Busy() bool { return d.View.Run != nil && d.View.Run.Running }

// Locked: no stage button starts anything, because an update runs or this
// Tenant is not updated from here.
func (d updatePageData) Locked() bool { return d.Busy() || d.View.Refused != "" }

// Queued: the machine waits its turn in the rollout that runs.
func (d updatePageData) Queued(id string) bool {
	if d.Fleet == nil || d.Fleet.Rollout == nil || !d.Fleet.Rollout.Running {
		return false
	}
	return slices.ContainsFunc(d.Fleet.Rollout.Machines, func(m FleetRolloutMachine) bool { return m.ID == id && m.Status == "waiting" })
}

// Rolling: an update of machines runs, so no other is started.
func (d updatePageData) Rolling() bool {
	return d.Fleet != nil && d.Fleet.Rollout != nil && d.Fleet.Rollout.Running
}

// AtOnce is what the "At once" box starts on: what the last rollout used, or 1.
func (d updatePageData) AtOnce() int {
	if d.Fleet != nil && d.Fleet.Rollout != nil && d.Fleet.Rollout.Limit > 0 {
		return d.Fleet.Rollout.Limit
	}
	return 1
}

// Updatable: the machine can be sent an update now, so its box can be
// ticked: it is confirmed, has a link, and is not being updated.
func (m FleetMachine) Updatable() bool {
	return m.State == "confirmed" && m.Online && !(m.Update != nil && m.Update.Running)
}

// MemberList is the group's members' ids in one value, for the box that
// ticks them: ids, never a name, since the page's script reads it.
func (g FleetGroup) MemberList() string { return strings.Join(g.Members, " ") }

func (s *Server) updateData() updatePageData {
	d := updatePageData{layoutData: layoutData{Title: "Update", Page: "update"}}
	if s.update != nil {
		d.Configured, d.View = true, s.update.View()
	}
	if s.fleet != nil {
		if v := s.fleet.View(); v.Master {
			d.Fleet = &v
			if d.fleetErr = v.Err; v.Err != nil {
				d.FleetProblem = fleetUnreadable
			}
		}
	}
	return d
}

func (s *Server) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	d := s.updateData()
	if d.fleetErr != nil { // the page says so plainly; the reason goes to the log
		d.FleetProblem = s.flashFor(r.Context(), "fleet list", d.fleetErr, fleetUnreadable)
	}
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("err")
	s.render(w, s.tmpl.update, d)
}

// handleUpdateLive is GET /update/live: the Fleet card, drawn again. The
// page asks for it every two seconds (update.html's content wrapper), so an
// update shows its step and its bar as it goes, and a machine's version
// changes when it is back. It answers nothing where there is no fleet.
//
// ponytail: the whole fleet view is read for each answer, as for the page;
// give the control a read of the updates alone if a large fleet makes that
// matter.
func (s *Server) handleUpdateLive(w http.ResponseWriter, r *http.Request) {
	d := s.updateData()
	if d.Fleet == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	html, err := part(s.tmpl.update, "upd-fleet", d)
	if err != nil {
		RenderFailed.Log(r.Context(), "page", "upd-fleet", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = writeDatastarPatch(w, html)
}

// handleUpdateRun is GET /update/run: the card of this Tenant's own update,
// drawn again. The page asks for it every second while that update runs, so
// the bar and the lines move without a reload; the answer after the update
// has ended draws the card without its marker, and the asking stops.
func (s *Server) handleUpdateRun(w http.ResponseWriter, r *http.Request) {
	d := s.updateData()
	if !d.Configured {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	html, err := part(s.tmpl.update, "upd-run", d)
	if err != nil {
		RenderFailed.Log(r.Context(), "page", "upd-run", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = writeDatastarPatch(w, html)
}

// updateDone is a form's answer where the page as it is now says it all: in
// place for a Datastar post, with the toast and #update-body drawn again; a
// 303 with the flash otherwise.
func (s *Server) updateDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/update", msg, errMsg, func() (string, error) { return part(s.tmpl.update, "update-body", s.updateData()) })
}

// updateAnswer is the answer that carries more than a flash holds: the
// confirm step of an update of machines, or why none could be updated. A
// Datastar post gets #update-body in place; a plain post the page itself,
// not a redirect.
func (s *Server) updateAnswer(w http.ResponseWriter, r *http.Request, d updatePageData, msg, warn string) {
	if r.Header.Get("Datastar-Request") != "" {
		s.formReply(w, r, "/update", msg, warn, func() (string, error) { return part(s.tmpl.update, "update-body", d) })
		return
	}
	d.Msg, d.Err = msg, warn
	s.render(w, s.tmpl.update, d)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.update == nil {
		s.updateDone(w, r, "", "")
		return
	}
	if err := s.update.Check(r.Context()); err != nil {
		s.updateDone(w, r, "", s.flashFor(r.Context(), "update check", err, "Couldn't check for updates."))
		return
	}
	s.updateDone(w, r, "Checked.", "")
}

const (
	updateNeedsBrowser = "Sign in to the dashboard in a browser to update. The API key can't start an update."
	updateStale        = "The list has changed since this page was shown. Nothing was started."
	updateNoneTicked   = "Tick at least one machine, or press Update all. Nothing was sent."
)

// handleUpdateStart is POST /update/start (stage, tag, confirm=yes): start
// the update of this Tenant that the row offered.
func (s *Server) handleUpdateStart(w http.ResponseWriter, r *http.Request) {
	if s.update == nil {
		s.updateDone(w, r, "", "")
		return
	}
	if _, ok := s.signedInBrowser(r); !ok {
		s.updateDone(w, r, "", updateNeedsBrowser)
		return
	}
	d := s.updateData()
	stage := strings.ToLower(strings.TrimSpace(r.FormValue("stage")))
	i := slices.IndexFunc(d.View.Offers, func(o UpdateOffer) bool { return o.Stage == stage })
	switch {
	case d.View.Refused != "":
		s.updateDone(w, r, "", d.View.Refused)
	case d.Busy():
		s.updateDone(w, r, "", "An update is already running.")
	case i < 0 || d.View.Offers[i].Tag == "":
		s.updateDone(w, r, "", "Nothing is published for that stage. Check for updates first.")
	case r.FormValue("tag") != d.View.Offers[i].Tag: // the row named a version: that one, or nothing
		s.updateDone(w, r, "", updateStale)
	case d.View.Offers[i].Is == "same":
		s.updateDone(w, r, "Tenant already runs "+d.View.Offers[i].Tag+".", "")
	default:
		tag := d.View.Offers[i].Tag
		if err := s.update.Start(tag); err != nil {
			s.updateDone(w, r, "", s.flashFor(r.Context(), "update start", err, "Couldn't start the update."))
			return
		}
		s.updateDone(w, r, "Updating to "+tag+". This page follows it until Tenant restarts.", "")
	}
}

// updateSkip is why the step leaves a machine out of an update; "" when it
// can be sent one.
func updateSkip(m FleetMachine) string {
	switch {
	case m.State == "pending":
		return "is waiting to be confirmed"
	case m.State == "revoked":
		return "is revoked"
	case m.State != "confirmed":
		return "isn't confirmed"
	case !m.Online:
		return "is offline: nothing is queued"
	}
	return ""
}

// handleUpdateFleet is POST /update/fleet (machine… or all=shown, version,
// at_once): update machines of the fleet, a few at a time. Its first post is
// answered with the step that names each machine it will update and each it
// leaves out. The second (confirm=yes) names its machines by id: each is
// looked up again, and the rollout itself leaves out one that can't be sent
// an update by then. It takes the page's own form in a signed-in browser,
// never the API key (fleetChange).
func (s *Server) handleUpdateFleet(w http.ResponseWriter, r *http.Request) {
	if !s.fleetChange(w, r) {
		return
	}
	d := s.updateData()
	if d.Fleet == nil || d.FleetProblem != "" {
		s.updateDone(w, r, "", orElse(d.FleetProblem, "This Tenant has no fleet. Nothing was sent."))
		return
	}
	version := strings.TrimSpace(r.FormValue("version"))
	atOnce, err := strconv.Atoi(orElse(strings.TrimSpace(r.FormValue("at_once")), "1"))
	switch {
	case err != nil || atOnce < 1 || atOnce > 8:
		s.updateDone(w, r, "", "Choose how many machines update at once: 1 to 8. Nothing was sent.")
		return
	case len(version) > 48:
		s.updateDone(w, r, "", "That isn't a version. Nothing was sent.")
		return
	}
	if r.FormValue("all") != "shown" && len(r.Form["machine"]) == 0 {
		s.updateDone(w, r, "", updateNoneTicked)
		return
	}
	machines, unknown, why := fleetSelection(r, *d.Fleet)
	if why != "" {
		s.updateDone(w, r, "", why)
		return
	}
	if r.FormValue("confirm") == "yes" {
		ids := make([]string, 0, len(machines))
		for _, m := range machines {
			ids = append(ids, m.ID)
		}
		if len(ids) == 0 {
			s.updateDone(w, r, "", fleetGone)
			return
		}
		if err := s.fleet.StartRollout(ids, version, false, atOnce); err != nil {
			s.updateDone(w, r, "", s.flashFor(r.Context(), "fleet rollout", err, "Couldn't start the update. Nothing was sent."))
			return
		}
		msg := "Updating " + plural(len(ids), "machine") + "."
		if len(unknown) > 0 {
			s.formWarn(w, r, "/update", msg+" Not part of this fleet, and left out: "+strings.Join(unknown, ", ")+".", func() (string, error) { return part(s.tmpl.update, "update-body", s.updateData()) })
			return
		}
		s.updateDone(w, r, msg, "")
		return
	}
	st := &fleetBulkStep{Route: "/update/fleet", Back: "/update", Hidden: []HiddenField{{"version", version}, {"at_once", strconv.Itoa(atOnce)}}}
	for _, id := range unknown {
		st.Skips = append(st.Skips, fleetBulkLine{id, "isn't part of this fleet"})
	}
	for _, m := range machines {
		if why := updateSkip(m); why != "" {
			st.Skips = append(st.Skips, fleetBulkLine{m.Name, why})
			continue
		}
		st.Count++
		if len(st.Names) < fleetStepNames {
			st.Names = append(st.Names, m.Name)
		}
		st.Hidden = append(st.Hidden, HiddenField{"machine", m.ID})
	}
	st.More = st.Count - len(st.Names)
	if st.Count == 0 {
		d.Result = &fleetBulkReply{Head: "None of these machines can be updated now. Nothing was sent.", Lines: st.Skips}
		s.updateAnswer(w, r, d, "", d.Result.Head)
		return
	}
	n, to := plural(st.Count, "machine"), "the latest release"
	switch {
	case version != "":
		to = version
	case d.Fleet.OwnRelease != "":
		to = d.Fleet.OwnRelease + ", the version this Tenant runs"
	}
	st.What = "Update " + n + " to " + to + ", " + strconv.Itoa(atOnce) + " at a time. Each restarts into the new version and its background commands end; one whose new version does not reach this Tenant within a minute puts the old one back. The first that rolls back or fails stops the rest."
	st.Yes = "Yes, update " + n
	d.Step = st
	s.updateAnswer(w, r, d, "", "")
}

// handleUpdateFleetStop is POST /update/fleet/stop: no step, it is the safe
// direction. Machines being updated finish; no more are started.
func (s *Server) handleUpdateFleetStop(w http.ResponseWriter, r *http.Request) {
	if !s.fleetChange(w, r) {
		return
	}
	if !s.fleet.StopRollout() {
		s.updateDone(w, r, "", "No update of machines is running.")
		return
	}
	s.updateDone(w, r, "Stopped. Machines being updated now finish.", "")
}
