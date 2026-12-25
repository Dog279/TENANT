package dashboard

import (
	"bytes"
	"cmp"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"tenant/internal/control"
)

type SafetyControl interface {
	Permissions() []control.PermissionInfo
	SetPermissionFrom(surface, category, mode string) (changed bool, err error)
}

type DesktopControl interface {
	Built() bool
	Enabled() bool
	Set(on bool, surface string) error
}

func (s *Server) SetDesktop(c DesktopControl) { s.desktop = c }

type SafetyFacts struct {
	Account     string
	System      bool
	Sandboxed   bool
	SandboxDown bool
	Unconfined  []string
}

type ApprovalItem struct {
	ID, Category, Title, Action, Detail string
	Note                                string
	From                                string
	Machine                             string
	Waited                              string
	Can                                 string
	Lines                               int
	Standing                            bool
	Pairing                             bool
	Actionable                          bool
}

func (it ApprovalItem) DecideURL(decision string) string {
	q := url.Values{"decision": {decision}}
	if decisionNeedsConfirm(decision, it.Pairing) {
		q.Set("confirm", "yes")
	}
	return "/safety/approvals/" + url.PathEscape(it.ID) + "?" + q.Encode()
}

type ModeRow struct {
	Category, Title, Can, Mode, Consequence string
	New, Session                            bool
	Discord                                 string
	Allow                                   string
}

func (s *Server) SetSafety(c SafetyControl, facts func() SafetyFacts) {
	s.safety, s.safetyFacts = c, facts
}

func (s *Server) mountSafetySSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /safety", s.handleSafetyPage)
	mux.HandleFunc("POST /safety/mode", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleSafetyModeForm))
	mux.HandleFunc("POST /safety/new", s.handleSafetyKeepNewForm)
	mux.HandleFunc("POST /safety/desktop", needConfirm(confirmUnless("enabled", "", "false"), s.handleDesktopForm))
	mux.HandleFunc("POST /safety/approvals/{id}", needConfirm(func(r *http.Request) bool {
		return decisionNeedsConfirm(r.FormValue("decision"), s.isPairing(r.PathValue("id")))
	}, s.handleSafetyDecide))
}

func decisionNeedsConfirm(decision string, pairing bool) bool {
	return decision != "deny" && (decision != "approve" || pairing)
}

func (s *Server) isPairing(id string) bool {
	if s.approvals == nil {
		return false
	}
	for _, p := range s.approvals.Pending() {
		if p.ID == id {
			return p.Category == "pairing"
		}
	}
	return false
}

const (
	approvalsOff    = "Approvals aren't available on this Tenant."
	modesOff        = "Safety settings aren't available on this Tenant."
	alreadyAnswered = "This was already answered (here, in another tab, or in the terminal) or it timed out. This tap didn't change anything."
	notAvailable    = "That choice isn't available for this request. Nothing was allowed."
)

var decisionDone = map[string]string{
	"approve":         "Allowed once. Your agent is carrying on.",
	"approve_session": "Allowed for this session.",
	"deny":            "Denied. Your agent was told no.",
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

type approvalQueue struct {
	Configured bool
	Reopens    bool
	Items      []ApprovalItem
	Msg, Err   string
}

func (s *Server) queue() approvalQueue {
	q := approvalQueue{Configured: s.approvals != nil, Reopens: s.chats != nil}
	if s.approvals == nil {
		return q
	}
	can, boxed := map[string]string{}, false
	if s.safety != nil {
		perms := s.safety.Permissions()
		for _, p := range perms {
			can[p.Category] = p.Can
		}
		boxed = sandboxed(s.facts(), perms)
	}
	pending := slices.Clone(s.approvals.Pending())
	slices.SortFunc(pending, func(a, b PendingApproval) int {
		return cmp.Or(cmp.Compare(b.AgeSecs, a.AgeSecs), strings.Compare(a.ID, b.ID))
	})
	for _, p := range pending {
		it := ApprovalItem{
			ID: p.ID, Category: p.Category, Action: p.Action, Detail: p.Detail, Note: p.Note,
			Waited: waited(p.AgeSecs), Can: can[p.Category],
			Lines:      strings.Count(p.Detail, "\n") + 1,
			Pairing:    p.Category == "pairing",
			Actionable: safeID.MatchString(p.ID),
		}
		it.Standing = s.safety != nil && p.SessionOK && p.Origin == "local" && p.Host == "" &&
			p.Category != "sandbox" && (p.Category != "exec" || boxed)
		switch {
		case p.Host != "":
			it.Machine = p.Host
			it.Title = `On the machine "` + p.HostName + `": your agent `
			if it.Can != "" {
				it.Title += "wants to " + strings.TrimSuffix(it.Can, " on this computer")
			} else {
				it.Title += "is asking for your OK"
			}
		case it.Pairing:
			it.Title = "Another computer wants to pair with this one"
		case p.Category == "investigate":
			it.Title = "Tenant wants to look into an alert"
		case it.Can != "":
			it.Title = "Your agent wants to " + it.Can
		default:
			it.Title = "Your agent is asking for your OK"
		}
		if p.Origin == "imessage" {
			it.From = "iMessage"
		}
		q.Items = append(q.Items, it)
	}
	return q
}

func sandboxed(facts SafetyFacts, perms []control.PermissionInfo) bool {
	i := slices.IndexFunc(perms, func(p control.PermissionInfo) bool { return p.Category == "sandbox" })
	return facts.Sandboxed && i >= 0 && perms[i].Mode != "allow" && !perms[i].Session
}

func (s *Server) facts() SafetyFacts {
	if s.safetyFacts == nil {
		return SafetyFacts{}
	}
	return s.safetyFacts()
}

func (s *Server) renderQueue(name string, q approvalQueue) (string, error) {
	var buf bytes.Buffer
	if err := s.tmpl.approvalQ.ExecuteTemplate(&buf, name, q); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *Server) patchApprovals(ctx context.Context, w http.ResponseWriter) bool {
	part, err := s.renderQueue("approval-queue", s.queue())
	if err != nil {
		RenderFailed.Log(ctx, "page", "approval-queue", "err", err)
		return true
	}
	if _, err := w.Write(patchElements("", "", part)); err != nil {
		return false
	}
	flush(w)
	return true
}

var queueResync = 15 * time.Second

type safetyPageData struct {
	layoutData
	Configured         bool
	Queue              approvalQueue
	HasModes           bool
	Desktop, DesktopOn bool
	Modes              []ModeRow
	New                []ModeRow
	NewHead            string
	Msg, Err           string
}

func (s *Server) handleSafetyPage(w http.ResponseWriter, r *http.Request) {
	d := s.safetyData()
	d.Queue = s.queue()
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.safety, d)
}

func (s *Server) safetyData() safetyPageData {
	d := safetyPageData{
		layoutData: layoutData{Title: "Approvals & safety", Page: "safety"},
		Configured: s.safety != nil || s.approvals != nil,
		HasModes:   s.safety != nil,
	}
	if s.desktop != nil && s.desktop.Built() {
		d.Desktop, d.DesktopOn = true, s.desktop.Enabled()
	}
	d.Modes = s.modeRows()
	for _, m := range d.Modes {
		if m.New {
			d.New = append(d.New, m)
		}
	}
	switch n := len(d.New); n {
	case 0:
	case 1:
		d.NewHead = "An update added a new safety check. Your agent asks you first until you choose."
	default:
		d.NewHead = "An update added " + checks(n) + ". Your agent asks you first until you choose."
	}
	return d
}

func (s *Server) safetyDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/safety", msg, errMsg, func() (string, error) {
		return part(s.tmpl.safety, "safety-modes", s.safetyData())
	})
}

func (s *Server) modeRows() []ModeRow {
	if s.safety == nil {
		return nil
	}
	discord := map[string]string{}
	if s.access != nil {
		if v := s.access.View(); v.RelayRunning {
			for _, p := range v.DiscordPerms {
				discord[p.Category] = map[string]string{"ask": "asks first", "allow": "allowed without asking", "deny": "not allowed"}[p.Mode]
			}
		}
	}
	facts, perms := s.facts(), s.safety.Permissions()
	boxed := sandboxed(facts, perms)
	grantUntil := "Allowed without asking until Tenant restarts."
	if s.chats != nil {
		grantUntil = "Allowed without asking until you open an earlier conversation or Tenant restarts."
	}
	var rows []ModeRow
	for _, p := range perms {
		row := ModeRow{Category: p.Category, Title: p.Title, Can: p.Can, Mode: p.Mode, New: p.New, Session: p.Session, Discord: discord[p.Category]}
		risk := ""
		if p.Category == "sandbox" || p.Category == "exec" && !boxed {
			risk = " Commands run as " + facts.runsAs() + ". With this on, your agent could also change its own settings and answer its own requests on this page."
		}
		if p.Category == "computer" {
			risk = " This applies while computer use is switched on. No sandbox applies to a click: with this on, your agent works any program you can."
		}
		switch {
		case p.Session:
			row.Consequence = grantUntil + risk
		case p.Mode == "allow":
			row.Consequence = "Can " + p.Can + " without asking you." + risk
		case p.Mode == "deny":
			row.Consequence = "Can't " + p.Can + ". It won't ask."
		default:
			row.Consequence = "Asks you before it can " + p.Can + "."
		}
		row.Allow = "Let your agent " + p.Can + " without asking you?" + risk
		switch {
		case p.Category != "exec" || !boxed:
		case facts.SandboxDown:
			const down = " The sandbox could not start: commands ask to run outside it, or fail."
			row.Consequence, row.Allow = row.Consequence+down, row.Allow+down
		default:
			row.Allow += " Commands run inside the sandbox."
		}
		if p.Category == "exec" && boxed && len(facts.Unconfined) > 0 {
			outside := " Commands from " + strings.Join(facts.Unconfined, ", ") + " run outside the sandbox."
			row.Allow += outside
			if p.Mode == "allow" || p.Session {
				row.Consequence += outside
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func (f SafetyFacts) runsAs() string {
	switch {
	case f.System:
		return "SYSTEM, which has full control of this Windows computer"
	case f.Account != "":
		return f.Account + ", with everything that account can do"
	}
	return "the account Tenant runs under, with everything that account can do"
}

func (s *Server) permission(category string) (control.PermissionInfo, bool) {
	for _, p := range s.safety.Permissions() {
		if p.Category == category {
			return p, true
		}
	}
	return control.PermissionInfo{}, false
}

func (s *Server) handleSafetyModeForm(w http.ResponseWriter, r *http.Request) {
	if s.safety == nil {
		s.safetyDone(w, r, "", modesOff)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	p, ok := s.permission(r.FormValue("category"))
	switch {
	case !ok:
		s.safetyDone(w, r, "", "That safety check doesn't exist. Nothing changed.")
		return
	case mode != "ask" && mode != "allow" && mode != "deny":
		s.safetyDone(w, r, "", "Choose Ask, Allow or Deny. Nothing changed.")
		return
	}
	if _, err := s.safety.SetPermissionFrom("dashboard", p.Category, mode); err != nil {
		s.safetyDone(w, r, "", s.flashFor(r.Context(), "safety mode", err, "Couldn't change "+p.Title+". Nothing changed."))
		return
	}
	msg := map[string]string{
		"ask":   p.Title + ": your agent asks you first.",
		"allow": p.Title + ": your agent goes ahead without asking.",
		"deny":  p.Title + ": your agent can't do this now.",
	}[mode]
	if p.Session && mode == "ask" {
		msg = p.Title + ": your agent asks you again from now on."
	}
	s.safetyDone(w, r, msg, "")
}

func (s *Server) handleSafetyKeepNewForm(w http.ResponseWriter, r *http.Request) {
	if s.safety == nil {
		s.safetyDone(w, r, "", modesOff)
		return
	}
	var kept []string
	for _, p := range s.safety.Permissions() {
		if !p.New {
			continue
		}
		if _, err := s.safety.SetPermissionFrom("dashboard", p.Category, "ask"); err != nil {
			s.safetyDone(w, r, "", s.flashFor(r.Context(), "safety keep new", err, "Couldn't keep "+p.Title+" at Ask. Try again, or choose it below."))
			return
		}
		kept = append(kept, p.Title)
	}
	if len(kept) == 0 {
		s.safetyDone(w, r, "There are no new safety checks to review.", "")
		return
	}
	s.safetyDone(w, r, "Kept at Ask: "+strings.Join(kept, ", ")+". Your agent asks you first.", "")
}

func (s *Server) handleDesktopForm(w http.ResponseWriter, r *http.Request) {
	if s.desktop == nil || !s.desktop.Built() {
		s.safetyDone(w, r, "", "Computer use isn't available on this Tenant.")
		return
	}
	on := r.FormValue("enabled") == "true"
	if on && !s.validCookie(r) {
		s.safetyDone(w, r, "", "Computer use is switched on from a signed-in browser, or with /computer enable in the terminal app, not with the API key. It was not switched on.")
		return
	}
	if err := s.desktop.Set(on, "the dashboard"); err != nil {
		s.safetyDone(w, r, "", s.flashFor(r.Context(), "computer use", err, "Couldn't change computer use."))
		return
	}
	if on {
		s.safetyDone(w, r, "Computer use is on: your agent can ask to see this computer's screen and to click and type in it. It asks you before each look and each action, until you set Use the computer to Allow.", "")
		return
	}
	s.safetyDone(w, r, "Computer use is off: the screen tools don't run.", "")
}

func (s *Server) handleSafetyDecide(w http.ResponseWriter, r *http.Request) {
	id, decision := r.PathValue("id"), r.FormValue("decision")
	var msg, errMsg string
	it, found := ApprovalItem{}, false
	shown := map[string]bool{}
	if s.approvals != nil {
		for _, x := range s.queue().Items {
			shown[x.ID] = true
			if x.ID == id {
				it, found = x, true
			}
		}
	}
	switch done, ok := decisionDone[decision]; {
	case s.approvals == nil:
		errMsg = approvalsOff
	case !ok, decision == "approve_session" && found && !it.Standing:
		errMsg = notAvailable
	case !found:
		errMsg = alreadyAnswered
	default:
		if err := s.approvals.Decide(id, decision); err != nil {
			errMsg = s.flashFor(r.Context(), "approval decide", err, alreadyAnswered)
		} else {
			msg = done
		}
	}
	if r.Header.Get("Datastar-Request") == "" {
		redirectFlash(w, r, "/safety", msg, errMsg)
		return
	}
	q := s.queue()
	q.Msg, q.Err = msg, errMsg
	if slices.ContainsFunc(q.Items, func(x ApprovalItem) bool { return !shown[x.ID] }) {
		q.Msg = ""
	}
	part, err := s.renderQueue("approvalq", q)
	if err != nil {
		RenderFailed.Log(r.Context(), "page", "approvalq", "err", err)
		redirectFlash(w, r, "/safety", msg, errMsg)
		return
	}
	_ = writeDatastarPatch(w, part)
}
