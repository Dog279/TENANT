package dashboard

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

type UpdateControl interface {
	View() UpdateView
	Check(ctx context.Context) error
	Start(tag string) error
}

type UpdateView struct {
	Version string
	Refused string
	Checked string
	Offers  []UpdateOffer
	Run     *UpdateRun
}

type UpdateOffer struct {
	Stage string
	Tag   string
	Is    string
}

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

func (o UpdateOffer) Button() string {
	switch {
	case o.Tag == "" || o.Is == "same":
		return ""
	case o.Is == "newer":
		return "Update"
	}
	return "Downgrade"
}

type UpdateRun struct {
	To         string
	Started    string
	Running    bool
	Lines      []string
	Step       string
	Percent    int
	Restarting bool
}

func (s *Server) SetUpdate(c UpdateControl) { s.update = c }

func (s *Server) mountUpdateSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /update", s.handleUpdatePage)
	mux.HandleFunc("GET /update/live", s.handleUpdateLive)
	mux.HandleFunc("GET /update/run", s.handleUpdateRun)
	mux.HandleFunc("POST /update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /update/start", needConfirm(nil, s.handleUpdateStart))
	mux.HandleFunc("POST /update/fleet", s.handleUpdateFleet)
	mux.HandleFunc("POST /update/fleet/stop", s.handleUpdateFleetStop)
}

type updatePageData struct {
	layoutData
	Configured   bool
	View         UpdateView
	Fleet        *FleetView
	FleetProblem string
	fleetErr     error
	Step         *fleetBulkStep
	Result       *fleetBulkReply
	Msg, Err     string
}

func (d updatePageData) Busy() bool { return d.View.Run != nil && d.View.Run.Running }

func (d updatePageData) Locked() bool { return d.Busy() || d.View.Refused != "" }

func (d updatePageData) Queued(id string) bool {
	if d.Fleet == nil || d.Fleet.Rollout == nil || !d.Fleet.Rollout.Running {
		return false
	}
	return slices.ContainsFunc(d.Fleet.Rollout.Machines, func(m FleetRolloutMachine) bool { return m.ID == id && m.Status == "waiting" })
}

func (d updatePageData) Rolling() bool {
	return d.Fleet != nil && d.Fleet.Rollout != nil && d.Fleet.Rollout.Running
}

func (d updatePageData) AtOnce() int {
	if d.Fleet != nil && d.Fleet.Rollout != nil && d.Fleet.Rollout.Limit > 0 {
		return d.Fleet.Rollout.Limit
	}
	return 1
}

func (m FleetMachine) Updatable() bool {
	return m.State == "confirmed" && m.Online && !(m.Update != nil && m.Update.Running)
}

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
	if d.fleetErr != nil {
		d.FleetProblem = s.flashFor(r.Context(), "fleet list", d.fleetErr, fleetUnreadable)
	}
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("err")
	s.render(w, s.tmpl.update, d)
}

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

func (s *Server) updateDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/update", msg, errMsg, func() (string, error) { return part(s.tmpl.update, "update-body", s.updateData()) })
}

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
	case r.FormValue("tag") != d.View.Offers[i].Tag:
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
