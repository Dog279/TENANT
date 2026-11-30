package dashboard

// update.go is the Update page, the last link of the left pane: the version
// that runs, a check for what there is to update to, and the update itself.
//
// The page picks a stage, not a version: stable, rc, beta or alpha. Each
// offers the newest version that is at least as finished as it, so "beta"
// offers a release once the release is out. The list starts on the stage
// that runs, and any other can be picked.
//
// Starting an update takes a signed-in browser's session, as a fleet rollout
// does: the API key starts none. It also holds to what the page showed: the
// version the page named for the stage is sent back with the form, and an
// update is not started for another one. A version older than the one that
// runs is confirmed twice, the second time on a page of its own that says
// what going back can cost.
//
// The update is `tenant update`, run by serve as a process of its own
// (cmd/tenant, dashSelfUpdate): the same verified download, backup, swap and
// rollback. Tenant then starts again by itself, so the page is away for a
// while; what the update printed is on the page when it is back.

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// UpdateControl is Tenant's own update, as the Update page drives it. A nil
// control renders the "isn't available" notice.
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
	Stage   string // its stage: stable, rc, beta or alpha; "" for a build that is on none
	Commit  string
	Built   string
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

// Words says where the offer stands, for the table.
func (o UpdateOffer) Words() string {
	switch {
	case o.Tag == "":
		return "nothing published yet"
	case o.Is == "newer":
		return "newer than what runs"
	case o.Is == "same":
		return "this is what runs"
	case o.Is == "older":
		return "older than what runs"
	}
	return "cannot be compared with what runs"
}

// UpdateRun is an update started from the page.
type UpdateRun struct {
	To      string   // the version asked for
	Started string   // when, as the page shows it
	Running bool     // it has not ended
	Lines   []string // what the update has printed so far
}

// SetUpdate installs the control after construction (mirrors SetFleet).
func (s *Server) SetUpdate(c UpdateControl) { s.update = c }

func (s *Server) mountUpdateSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /update", s.handleUpdatePage)
	mux.HandleFunc("POST /update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /update/start", needConfirm(nil, s.handleUpdateStart))
}

// updateStep is the second confirmation, for a version older than the one
// that runs.
type updateStep struct {
	Stage, Label, Tag, From string
}

type updatePageData struct {
	layoutData
	Configured bool
	View       UpdateView
	Pick       string      // the stage the list starts on: the one that runs, when it is offered
	Step       *updateStep // in place of the page: confirm going back
	Msg, Err   string
}

// Busy: an update started here has not ended. No other is offered meanwhile.
func (d updatePageData) Busy() bool { return d.View.Run != nil && d.View.Run.Running }

func (s *Server) updateData() updatePageData {
	d := updatePageData{layoutData: layoutData{Title: "Update", Page: "update"}}
	if s.update == nil {
		return d
	}
	d.Configured, d.View = true, s.update.View()
	if len(d.View.Offers) > 0 {
		d.Pick = d.View.Offers[0].Stage
		if slices.ContainsFunc(d.View.Offers, func(o UpdateOffer) bool { return o.Stage == d.View.Stage }) {
			d.Pick = d.View.Stage
		}
	}
	return d
}

func (s *Server) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	d := s.updateData()
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("err")
	s.render(w, s.tmpl.update, d)
}

// updateDone is every Update form's answer: in place for a Datastar post,
// with the toast and #update-body drawn again; a 303 with the flash otherwise.
func (s *Server) updateDone(w http.ResponseWriter, r *http.Request, d updatePageData, msg, errMsg string) {
	s.formDone(w, r, "/update", msg, errMsg, func() (string, error) { return part(s.tmpl.update, "update-body", d) })
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.update == nil {
		s.updateDone(w, r, s.updateData(), "", "")
		return
	}
	if err := s.update.Check(r.Context()); err != nil {
		s.updateDone(w, r, s.updateData(), "", s.flashFor(r.Context(), "update check", err, "Couldn't ask what there is to update to. Nothing changed."))
		return
	}
	s.updateDone(w, r, s.updateData(), "Checked. What each stage offers is below.", "")
}

const (
	updateNeedsBrowser = "Updating Tenant takes a browser signed in to this dashboard. The API key can't start an update."
	updateStale        = "What is available has changed since this page was shown, so nothing was started. Look at the list again."
)

// handleUpdateStart is POST /update/start (stage, tag, confirm=yes, and
// again=yes for an older version): start the update the page offered.
func (s *Server) handleUpdateStart(w http.ResponseWriter, r *http.Request) {
	d := s.updateData()
	if s.update == nil {
		s.updateDone(w, r, d, "", "")
		return
	}
	if _, ok := s.signedInBrowser(r); !ok {
		s.updateDone(w, r, d, "", updateNeedsBrowser)
		return
	}
	stage := strings.ToLower(strings.TrimSpace(r.FormValue("stage")))
	i := slices.IndexFunc(d.View.Offers, func(o UpdateOffer) bool { return o.Stage == stage })
	switch {
	case d.View.Refused != "":
		s.updateDone(w, r, d, "", d.View.Refused)
		return
	case d.Busy():
		s.updateDone(w, r, d, "", "An update is running already. This page shows how it goes when you reload it.")
		return
	case i < 0 || d.View.Offers[i].Tag == "":
		s.updateDone(w, r, d, "", "Nothing is published for that choice, so nothing was started. Check for updates first.")
		return
	}
	offer := d.View.Offers[i]
	// The page named a version for this stage: that one, or nothing.
	if shown := r.FormValue("tag_" + stage); shown != offer.Tag {
		s.updateDone(w, r, d, "", updateStale)
		return
	}
	switch offer.Is {
	case "same":
		s.updateDone(w, r, d, "Tenant already runs "+offer.Tag+". Nothing changed.", "")
		return
	case "newer":
	default: // older, or not comparable: going back is confirmed a second time, on its own page
		if r.FormValue("again") != "yes" {
			d.Step = &updateStep{Stage: stage, Label: offer.Label(), Tag: offer.Tag, From: d.View.Version}
			// A plain post gets the step as the page itself: a redirect
			// would lose it.
			if r.Header.Get("Datastar-Request") == "" {
				s.render(w, s.tmpl.update, d)
				return
			}
			s.updateDone(w, r, d, "", "")
			return
		}
	}
	if err := s.update.Start(offer.Tag); err != nil {
		s.updateDone(w, r, s.updateData(), "", s.flashFor(r.Context(), "update start", err, "Couldn't start the update. Nothing changed."))
		return
	}
	s.updateDone(w, r, s.updateData(), "Updating to "+offer.Tag+". Tenant starts again when the new version is in place, so this page is away for a minute or so. Reload it to see how it went.", "")
}
