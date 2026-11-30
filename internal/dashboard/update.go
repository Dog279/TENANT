package dashboard

// update.go is the Update page, the last link of the left pane: the version
// that runs, a check for what is published, and a button for each stage.
//
// A stage (stable, rc, beta, alpha) offers the newest version that is at
// least as finished as it. Its button says Update for a newer version and
// Downgrade for an older one, and is greyed out for the version that runs.
//
// Starting an update takes a signed-in browser's session, as a fleet rollout
// does: the API key starts none. It also holds to what the page showed: the
// version the row named is sent back with the form, and an update is not
// started for another one.
//
// The update is `tenant update`, run by serve as a process of its own
// (cmd/tenant, dashSelfUpdate): the same verified download, backup, swap and
// rollback. Tenant then starts again by itself; what the update printed is on
// the page when it is back.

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
}

// SetUpdate installs the control after construction (mirrors SetFleet).
func (s *Server) SetUpdate(c UpdateControl) { s.update = c }

func (s *Server) mountUpdateSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /update", s.handleUpdatePage)
	mux.HandleFunc("POST /update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /update/start", needConfirm(nil, s.handleUpdateStart))
}

type updatePageData struct {
	layoutData
	Configured bool
	View       UpdateView
	Msg, Err   string
}

// Busy: an update has not ended.
func (d updatePageData) Busy() bool { return d.View.Run != nil && d.View.Run.Running }

// Locked: no button starts anything, because an update runs or this Tenant
// is not updated from here.
func (d updatePageData) Locked() bool { return d.Busy() || d.View.Refused != "" }

func (s *Server) updateData() updatePageData {
	d := updatePageData{layoutData: layoutData{Title: "Update", Page: "update"}}
	if s.update != nil {
		d.Configured, d.View = true, s.update.View()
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
func (s *Server) updateDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/update", msg, errMsg, func() (string, error) { return part(s.tmpl.update, "update-body", s.updateData()) })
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
)

// handleUpdateStart is POST /update/start (stage, tag, confirm=yes): start
// the update the row offered.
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
		s.updateDone(w, r, "Updating to "+tag+". Tenant restarts; reload this page in a minute.", "")
	}
}
