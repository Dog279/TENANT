package dashboard

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"tenant/internal/logs/catalog"
)

type FleetControl interface {
	View() FleetView
	Init(listen string, addresses []string, by string) error
	Confirm(machine, code string, set []string, by string) error
	Rename(machine, name string) error
	Revoke(machine string, deleteSettings bool) error
	Remove(machine string) error
	SetPermission(machine, category, mode string) error
	SetRule(machine, pattern, mode string) error
	RemoveRule(machine, pattern string) (removed bool, err error)
	Recopy(machine, from string) error
	Update(machine, version, build string, allowOlder bool) error
	Desktop(machine string) (FleetDesktop, error)
	SetDesktop(machine string, on bool) error
	AskDesktop(machine string) error
	Recover(machine, was string, identity []byte) (string, error)
	Enroll(name, by string, groups []string) (FleetEnrollment, error)

	SetDefault(category, mode string) error
	SetDefaultRule(pattern, mode string) error
	RemoveDefaultRule(pattern string) (removed bool, err error)
	CreateGroup(name string) error
	DeleteGroup(group string) error
	AddMembers(group string, machines []string) error
	RemoveMembers(group string, machines []string) error
	SetGroupRule(group, pattern, mode string) error
	RemoveGroupRule(group, pattern string) (removed bool, err error)
	Bulk(op FleetBulkOp, machines []string) []FleetBulkResult
	StartRollout(machines []string, version string, allowOlder bool, limit int) error
	StopRollout() bool
}

const (
	FleetBulkPermission = "permission"
	FleetBulkRule       = "rule"
	FleetBulkUnrule     = "unrule"
	FleetBulkApply      = "apply"
	FleetBulkCopy       = "copy"
)

type FleetBulkOp struct {
	Action            string
	Category, Pattern string
	Mode              string
}

type FleetBulkResult struct {
	ID, Name string
	Done     bool
	Said     string
}

type FleetEnrollment struct {
	Name, Code string
	Expires    string
	Addresses  []string
	Digits     bool
	Warning    string
	Lines      []FleetPasteLine
	Note       string
}

type FleetPasteLine struct{ For, Line string }

const (
	FleetMemoryUnknown  = ""
	FleetMemoryInStep   = "in_step"
	FleetMemoryBehind   = "behind"
	FleetMemoryNeedsKey = "needs_recovery_key"
)

type FleetView struct {
	Master        bool
	Listen, Dial  string
	NoRecovery    bool
	Holder        string
	OwnRelease    string
	Here          bool
	Err           error
	NoFresh       bool
	RemoteConfirm bool
	ConfirmDigits bool
	Machines      []FleetMachine
	Rules         []ToolRuleRow

	Defaults    []FleetDefault
	DefaultsErr error
	Groups      []FleetGroup
	GroupsErr   error
	LayersKey   string
	Rollout     *FleetRollout
}

type FleetDefault struct {
	PermissionRow
	Inherited string
}

type FleetGroup struct {
	Name    string
	Members []string
	Rules   []ToolRuleRow
	Differ  int
}

func (g FleetGroup) Href() string { return "/fleet/group/" + url.PathEscape(g.Name) }

type FleetRollout struct {
	Version  string
	Limit    int
	Running  bool
	Stopped  string
	Machines []FleetRolloutMachine
}

type FleetRolloutMachine struct {
	ID, Status string
}

type FleetMachine struct {
	ID, Name                                  string
	State                                     string
	Online                                    bool
	Link                                      string
	Remote                                    string
	LinkVersion                               int
	Calls                                     int
	LastEnded                                 string
	Certificate, Enrolled, Confirmed, Revoked string

	OS, User, Version, Sandbox, Ceiling string

	Memory       string
	MemoryDetail string

	HasScheme bool
	Perms     []PermissionRow
	Rules     []ToolRuleRow
	Drift     []FleetDrift
	Start     *FleetStart
	Update    *FleetUpdate
	Groups    []string
	Wipe      bool
}

type FleetUpdate struct {
	From, To          string
	Stage             string
	Running           bool
	Lines             []string
	Started, Finished string
	Away              string
	Code              int
	Step              string
	Percent           int
}

func (u FleetUpdate) Words() string {
	return strings.ReplaceAll(u.Stage, "_", " ")
}

func (u FleetUpdate) Status() string {
	switch {
	case u.Stage == "done":
		return strings.TrimSpace("Done " + u.To)
	case u.Code != 0:
		return "ERROR " + strconv.Itoa(u.Code)
	}
	return "ERROR"
}

type FleetStart struct {
	Kept  bool
	Perms []FleetStartPerm
	Rules []FleetStartRule
	Key   string
}

type FleetStartPerm struct {
	PermissionRow
	Note string
}

type FleetStartRule struct {
	ToolRuleRow
	Note string
}

type FleetDrift struct {
	Rule       bool
	Key, Title string
	Have, Want string
	FleetRule  bool
}

var (
	fleetModeLabel = map[string]string{"ask": "Ask first", "allow": "Allow", "deny": "Block"}
	fleetRuleLabel = map[string]string{"ask": "Ask first", "allow": "Don't ask", "deny": "Block"}
)

func (d FleetDrift) Words() string {
	if !d.Rule {
		return "this machine is set to " + fleetModeLabel[d.Have] + "; a fresh copy would be " + fleetModeLabel[d.Want] + "."
	}
	out := ""
	switch {
	case d.Want == "":
		out = "only this machine has this rule (" + fleetRuleLabel[d.Have] + "); a fresh copy would not."
	case d.Have == "":
		out = "this machine doesn't have this rule; a fresh copy would (" + fleetRuleLabel[d.Want] + ")."
	default:
		out = "this machine's rule is " + fleetRuleLabel[d.Have] + "; a fresh copy's would be " + fleetRuleLabel[d.Want] + "."
	}
	if d.FleetRule {
		out += " It is one of the fleet's rules."
	}
	return out
}

func (m FleetMachine) Href() string { return "/fleet/" + url.PathEscape(m.ID) }

func (m FleetMachine) StateWords() string {
	switch {
	case m.State == "pending":
		return "waiting for you"
	case m.State == "confirmed" && m.Online:
		return "online"
	case m.State == "confirmed" && m.Link != "":
		return "offline"
	case m.Wipe:
		return "removed"
	}
	return m.State
}

func (m FleetMachine) Pill() string {
	switch m.StateWords() {
	case "online":
		return "on-tag"
	case "waiting for you":
		return "tag-new"
	case "revoked", "removed":
		return "act-errtag"
	}
	return "risk"
}

func (m FleetMachine) MemoryWords() string {
	switch m.Memory {
	case FleetMemoryInStep:
		return "in step"
	case FleetMemoryBehind:
		return "behind"
	case FleetMemoryNeedsKey:
		return "needs recovery key"
	}
	return "unknown"
}

func (m FleetMachine) Approvals() string {
	switch {
	case m.State == "pending":
		return "none until you confirm it"
	case !m.HasScheme && m.State == "revoked":
		return "none"
	case !m.HasScheme:
		return "none that can be read: every request to it is refused"
	}
	n := map[string]int{}
	for _, p := range m.Perms {
		n[p.Mode]++
	}
	out := fmt.Sprintf("%d ask first, %d allowed, %d blocked", n["ask"], n["allow"], n["deny"])
	if r := len(m.Rules); r == 1 {
		out += ", 1 rule"
	} else if r > 1 {
		out += fmt.Sprintf(", %d rules", r)
	}
	return out
}

func (s *Server) SetFleet(c FleetControl) { s.fleet = c }

func (s *Server) mountFleetSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /fleet", s.handleFleetPage)
	mux.HandleFunc("GET /fleet/{id}", s.handleFleetMachinePage)
	mux.HandleFunc("GET /api/fleet", s.handleFleetAPI)
	mux.HandleFunc("POST /fleet/confirm", s.handleFleetConfirm)
	mux.HandleFunc("POST /fleet/init", s.handleFleetInit)
	mux.HandleFunc("POST /fleet/add", s.handleFleetAdd)
	mux.HandleFunc("POST /fleet/rename", s.handleFleetRename)
	mux.HandleFunc("POST /fleet/desktop", needConfirm(confirmUnless("enabled", "", "false"), s.handleFleetDesktop))
	mux.HandleFunc("POST /fleet/desktop/ask", s.handleFleetDesktopAsk)
	mux.HandleFunc("POST /fleet/revoke", needConfirm(nil, s.handleFleetRevoke))
	mux.HandleFunc("POST /fleet/remove", needConfirm(nil, s.handleFleetRemove))
	mux.HandleFunc("POST /fleet/permission", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleFleetPermission))
	mux.HandleFunc("POST /fleet/rules/add", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleFleetRuleAdd))
	mux.HandleFunc("POST /fleet/rules/remove", needConfirm(func(r *http.Request) bool {
		return s.fleetRuleMode(r.FormValue("machine"), strings.TrimSpace(r.FormValue("pattern"))) != "allow"
	}, s.handleFleetRuleRemove))
	mux.HandleFunc("POST /fleet/scheme", needConfirm(nil, s.handleFleetScheme))
	mux.HandleFunc("POST /fleet/update", needConfirm(nil, s.handleFleetUpdate))
	mux.HandleFunc("POST /fleet/recover", needConfirm(nil, s.handleFleetRecover))
	s.mountFleetBulk(mux)
}

const (
	fleetGone         = "That machine isn't part of this fleet. Nothing changed."
	fleetStartChanged = "Nothing changed: what this machine would start with was edited since this page was drawn (a default, a fleet rule or one of its groups). Read it again below, then confirm."
	fleetUnreadable   = "The list of machines can't be read right now. Until it can, no machine is called. The Logs page has the reason."
	fleetNotHere      = "Nothing changed: a machine is confirmed in a browser on the computer running Tenant, signed in to the dashboard at its 127.0.0.1 or localhost address, or in the terminal. A signed-in browser elsewhere can confirm one only after tenant fleet remote-confirm on is run in a terminal on that computer."
	fleetKeyWrong     = "Nothing changed: that isn't the dashboard's sign-in key. From this browser a machine is confirmed with the key again, as the file dashboard-auth-token on the computer running Tenant holds it."
	fleetKeyInURL     = "Nothing changed: the sign-in key goes in the form, never in the address. The key in that address may now be in your browser's history: to change it, delete the file dashboard-auth-token and restart Tenant."
	surfaceRemote     = "dashboard-remote"
	fleetAddSignIn    = "No code was made: a code for a new machine is made from the Fleet page in a signed-in browser, or with tenant fleet enroll in a terminal on the computer running Tenant."
	fleetInitSignIn   = "Nothing changed: a fleet is set up from the Fleet page in a signed-in browser, or with tenant fleet init in a terminal on the computer running Tenant."
	fleetInitFailed   = "The fleet couldn't be set up. The Logs page has the reason."
	fleetAddName      = "No code was made. A name is up to 63 letters, digits, dots, dashes or underscores, starts with a letter or a digit, doesn't look like a machine id (m and 16 hex digits), and isn't another machine's."
)

type FleetAccess struct {
	Screen, Input bool
	Asking        bool
	Problem       string
}

type FleetDesktop struct {
	Built  bool
	On     bool
	Access *FleetAccess
}

func (d FleetDesktop) CanAsk() bool {
	a := d.Access
	return d.On && a != nil && a.Problem == "" && !a.Asking && !(a.Screen && a.Input)
}

type fleetPageData struct {
	layoutData
	Configured  bool
	View        FleetView
	Problem     string
	One         *FleetMachine
	Desktop     *FleetDesktop
	DesktopNote string
	Local       bool
	Remote      bool
	Msg, Err    string
	Added       *FleetEnrollment

	Filter                         string
	Shown                          []FleetMachine
	NoGroup                        bool
	Group                          *FleetGroup
	Members                        []FleetMachine
	Others                         []FleetMachine
	Strays                         []string
	DefaultsProblem, GroupsProblem string
	Step                           *fleetBulkStep
	Result                         *fleetBulkReply
}

func (s *Server) fleetData(r *http.Request, id string) fleetPageData {
	d := fleetPageData{layoutData: layoutData{Title: "Fleet", Page: "fleet"}}
	if s.fleet == nil {
		return d
	}
	d.Configured, d.View, d.Local = true, s.fleet.View(), s.atThisComputer(r)
	d.Remote = !d.Local && d.View.RemoteConfirm && s.validCookie(r)
	if d.View.Err != nil {
		d.Problem = s.flashFor(r.Context(), "fleet list", d.View.Err, fleetUnreadable)
	}
	if i := slices.IndexFunc(d.View.Machines, func(m FleetMachine) bool { return m.ID == id }); id != "" && i >= 0 {
		d.One = &d.View.Machines[i]
		if d.One.State == "confirmed" && d.One.Online {
			if st, err := s.fleet.Desktop(d.One.ID); err != nil {
				d.DesktopNote = s.flashFor(r.Context(), "fleet computer use", err, "This machine did not say how its switch stands.")
			} else {
				d.Desktop = &st
			}
		}
	}
	if d.View.DefaultsErr != nil {
		d.DefaultsProblem = s.flashFor(r.Context(), "fleet defaults", d.View.DefaultsErr, fleetDefaultsBroken)
	}
	if d.View.GroupsErr != nil {
		d.GroupsProblem = s.flashFor(r.Context(), "fleet groups", d.View.GroupsErr, fleetGroupsUnreadable)
	}
	d.Filter = strings.TrimSpace(r.FormValue("group"))
	d.Shown, d.NoGroup = fleetShown(d.View, d.Filter)
	return d
}

func (s *Server) handleFleetPage(w http.ResponseWriter, r *http.Request) {
	d := s.fleetData(r, "")
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.fleet, d)
}

func (s *Server) handleFleetMachinePage(w http.ResponseWriter, r *http.Request) {
	d := s.fleetData(r, r.PathValue("id"))
	if d.Configured && d.View.Master && d.View.Err == nil && d.One == nil {
		redirectFlash(w, r, "/fleet", "", fleetGone)
		return
	}
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.fleet, d)
}

func (s *Server) fleetDone(w http.ResponseWriter, r *http.Request, id, msg, errMsg string) {
	d := s.fleetData(r, id)
	page := "/fleet"
	if d.One != nil {
		page = d.One.Href()
	}
	s.formDone(w, r, page, msg, errMsg, func() (string, error) { return part(s.tmpl.fleet, "fleet-body", d) })
}

func (s *Server) fleetMachine(r *http.Request) (FleetMachine, bool) {
	id := r.FormValue("machine")
	for _, m := range s.fleet.View().Machines {
		if m.ID == id && id != "" {
			return m, true
		}
	}
	return FleetMachine{}, false
}

func (s *Server) atThisComputer(r *http.Request) bool {
	host, _, ok := splitAuthority(r.Host)
	peer := net.ParseIP(remoteIP(r.RemoteAddr))
	if !ok || !isLoopbackHost(host) || peer == nil || !peer.IsLoopback() || !s.validCookie(r) {
		return false
	}
	for name := range r.Header {
		name = strings.ToLower(name)
		if name == "forwarded" || name == "via" || strings.HasPrefix(name, "x-forwarded-") || strings.HasPrefix(name, "x-real-") ||
			strings.HasPrefix(name, "tailscale-") || strings.HasPrefix(name, "cf-") {
			return false
		}
	}
	return true
}

func confirmRefused(r *http.Request, m FleetMachine, actor, reason, surface string) {
	_ = catalog.FleetConfirmRefused.Audit(auditCtx(r), "name", m.Name, "machine", m.ID, "reason", reason, "actor", actor, "surface", surface)
}

func proxySaid(r *http.Request) string {
	if !fromLoopback(r) {
		return ""
	}
	said := r.Header.Get("Tailscale-User-Login")
	if said == "" {
		said = r.Header.Get("X-Forwarded-For")
	}
	if said == "" {
		return ""
	}
	if len(said) > 128 {
		said = said[:128]
	}
	return "; its proxy says " + strconv.QuoteToASCII(said) + " (not checked)"
}

func (s *Server) keyAgain(r *http.Request) (said, reason string) {
	key, inBody := bodyOnly(r, "key")
	wait := s.loginWait(r.RemoteAddr)
	switch {
	case !inBody:
		KeyInURL.Log(r.Context(), "cred", "dashboard sign-in key")
		return fleetKeyInURL, "the sign-in key was sent in the address"
	case wait > 0:
		SignInFailed.Log(r.Context(), "remote", r.RemoteAddr, "throttled", wait.String())
		return fmt.Sprintf("Nothing changed: too many wrong keys from this address. Try again in %d seconds.", int(wait/time.Second)+1),
			"too many wrong sign-in keys from this address"
	case s.cfg.Auth == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.cfg.Auth)) != 1:
		s.loginFailed(r.RemoteAddr)
		SignInFailed.Log(r.Context(), "remote", r.RemoteAddr)
		return fleetKeyWrong, "the sign-in key given again was wrong"
	}
	s.loginOK(r.RemoteAddr)
	return "", ""
}

func (s *Server) handleFleetConfirm(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	by, actor, surface := "", "operator", "dashboard"
	if !s.atThisComputer(r) || r.Header.Get("Origin") == "" || !s.checkOrigin(r) {
		session, ok := s.signedInBrowser(r)
		if !ok || !s.fleet.View().RemoteConfirm {
			confirmRefused(r, m, r.RemoteAddr, "not asked from a browser signed in on the computer running Tenant", surface)
			http.Error(w, fleetNotHere, http.StatusForbidden)
			return
		}
		by, surface = "dashboard session "+sessionTag(session)+" from "+r.RemoteAddr+proxySaid(r), surfaceRemote
		actor = by
	}
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	s.confirmMu.Lock()
	defer s.confirmMu.Unlock()
	if by != "" {
		if said, reason := s.keyAgain(r); said != "" {
			confirmRefused(r, m, actor, reason, surface)
			s.fleetDone(w, r, m.ID, "", said)
			return
		}
	}
	if shown := r.FormValue("start"); shown != "" && (m.Start == nil || m.Start.Key != shown) {
		d := s.fleetData(r, m.ID)
		s.formWarn(w, r, m.Href(), fleetStartChanged, func() (string, error) { return part(s.tmpl.fleet, "fleet-body", d) })
		return
	}
	tries := "fleet confirm " + m.ID
	if wait := s.loginWait(tries); wait > 0 {
		confirmRefused(r, m, actor, "too many failed attempts", surface)
		in := "a second"
		if wait > time.Second {
			in = fmt.Sprintf("%d seconds", int((wait+time.Second-1)/time.Second))
		}
		s.fleetDone(w, r, m.ID, "", "Too many wrong codes for this machine. Try again in "+in+".")
		return
	}
	var set []string
	for _, pair := range r.Form["set"] {
		if pair != "" {
			set = append(set, pair)
		}
	}
	if err := s.fleet.Confirm(m.ID, r.FormValue("code"), set, by); err != nil {
		s.loginFailed(tries)
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet confirm", err, "Couldn't confirm that machine. Nothing changed."))
		return
	}
	s.loginOK(tries)
	s.fleetDone(w, r, m.ID, m.Name+" is confirmed. Your agent can work on it now, as its approval settings say.", "")
}

func (s *Server) signedInBrowser(r *http.Request) (session string, ok bool) {
	c, err := r.Cookie(dashCookieName)
	if err != nil || !s.validSession(c.Value) || r.Header.Get("Origin") == "" || !s.checkOrigin(r) {
		return "", false
	}
	return c.Value, true
}

const maxFleetAddresses = 2048

func (s *Server) handleFleetInit(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	session, ok := s.signedInBrowser(r)
	if !ok {
		refused(r, "fleet set up without a signed-in browser", "POST /fleet/init")
		http.Error(w, fleetInitSignIn, http.StatusForbidden)
		return
	}
	listen, dial := strings.TrimSpace(r.FormValue("listen")), r.FormValue("addresses")
	if len(listen) > 255 || len(dial) > maxFleetAddresses {
		s.fleetDone(w, r, "", "", "Nothing changed: that is too long for an address.")
		return
	}
	addresses := strings.FieldsFunc(dial, func(c rune) bool { return c == ',' || c == ';' || unicode.IsSpace(c) })
	if err := s.fleet.Init(listen, addresses, "dashboard session "+sessionTag(session)+" from "+r.RemoteAddr); err != nil {
		s.fleetDone(w, r, "", "", s.flashFor(r.Context(), "fleet init", err, fleetInitFailed))
		return
	}
	s.fleetDone(w, r, "", "This Tenant is a fleet master. Add the first machine below.", "")
}

const maxFleetName = 63

func (s *Server) handleFleetAdd(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	session, ok := s.signedInBrowser(r)
	if !ok {
		refused(r, "fleet code without a signed-in browser", "POST /fleet/add")
		http.Error(w, fleetAddSignIn, http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len(name) > maxFleetName {
		s.fleetDone(w, r, "", "", fleetAddName)
		return
	}
	var groups []string
	if join := r.Form["join"]; len(join) > 0 {
		v := s.fleet.View()
		for _, name := range join {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			g := findGroup(v, name)
			if g == nil || v.GroupsErr != nil {
				s.fleetDone(w, r, "", "", "No code was made: there is no group by that name.")
				return
			}
			groups = append(groups, g.Name)
		}
	}
	e, err := s.fleet.Enroll(name, "dashboard session "+sessionTag(session)+" from "+r.RemoteAddr, groups)
	if err != nil {
		s.fleetDone(w, r, "", "", s.flashFor(r.Context(), "fleet add", err, fleetAddName))
		return
	}
	d := s.fleetData(r, "")
	d.Added = &e
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Datastar-Request") != "" {
		s.formReply(w, r, "/fleet", "A code for "+e.Name+" is below. It is shown this once.", "",
			func() (string, error) { return part(s.tmpl.fleet, "fleet-body", d) })
		return
	}
	s.render(w, s.tmpl.fleet, d)
}

func sessionTag(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

func (s *Server) handleFleetRename(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	name := strings.TrimSpace(r.FormValue("name"))
	switch {
	case !found:
		s.fleetDone(w, r, "", "", fleetGone)
		return
	case name == "":
		s.fleetDone(w, r, m.ID, "", "Type the machine's new name.")
		return
	}
	if err := s.fleet.Rename(m.ID, name); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet rename", err,
			"Couldn't rename that machine. A name is up to 63 letters, digits, dots, dashes or underscores, starts with a letter or a digit, and isn't another machine's."))
		return
	}
	s.fleetDone(w, r, m.ID, "Renamed. Its approval settings and everything else stay with it.", "")
}

func (s *Server) handleFleetDesktop(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	on := r.FormValue("enabled") == "true"
	if on && !s.validCookie(r) {
		s.fleetDone(w, r, m.ID, "", "Computer use on a machine is switched on from a signed-in browser, with /computer enable --fleet in the terminal app, or on the machine itself, not with the API key. It was not switched on.")
		return
	}
	if err := s.fleet.SetDesktop(m.ID, on); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet computer use", err, "Couldn't change computer use on that machine. It has to be connected."))
		return
	}
	if on {
		s.fleetDone(w, r, m.ID, "Computer use is on for this machine: your agent can ask to see its screen and to click and type on it. It asks you before each look and each action, until this machine's permissions allow Use the computer.", "")
		return
	}
	s.fleetDone(w, r, m.ID, "Computer use is off for this machine: it serves no screen tool.", "")
}

func (s *Server) handleFleetDesktopAsk(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	if !s.validCookie(r) {
		s.fleetDone(w, r, m.ID, "", "macOS on a machine is asked from a signed-in browser or on the machine itself, not with the API key. Nothing was asked.")
		return
	}
	if err := s.fleet.AskDesktop(m.ID); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet computer access", err, "Couldn't ask that machine. It has to be connected, with computer use on."))
		return
	}
	s.fleetDone(w, r, m.ID, "Asked. That Mac opens System Settings at the list to switch Tenant on in. Reload to see when both are on.", "")
}

func (s *Server) handleFleetRevoke(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	what := r.FormValue("settings")
	switch {
	case !found:
		s.fleetDone(w, r, "", "", fleetGone)
		return
	case what != "keep" && what != "delete":
		s.fleetDone(w, r, m.ID, "", "Choose whether its approval settings are kept or deleted. Nothing changed.")
		return
	}
	if err := s.fleet.Revoke(m.ID, what == "delete"); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet revoke", err, "Couldn't finish revoking that machine. Open its page to see where it stands; the Logs page has the reason."))
		return
	}
	if what == "delete" {
		s.fleetDone(w, r, m.ID, m.Name+" is revoked: it can no longer connect, and its record and approval settings are deleted.", "")
		return
	}
	s.fleetDone(w, r, m.ID, m.Name+" is revoked: it can no longer connect. Its approval settings are kept under its id.", "")
}

func (s *Server) handleFleetRemove(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	if err := s.fleet.Remove(m.ID); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet remove", err, "Couldn't finish removing that machine. Open its page to see where it stands; the Logs page has the reason."))
		return
	}
	s.fleetDone(w, r, m.ID, m.Name+" is removed: it can no longer connect, and its record and approval settings are deleted. "+
		"Its child deletes itself when it next connects, within seconds if it is online. Until then it is listed as removed.", "")
}

func (d fleetPageData) JoinGroups() []FleetGroup {
	var out []FleetGroup
	if d.One == nil || d.View.GroupsErr != nil {
		return nil
	}
	for _, g := range d.View.Groups {
		if !slices.Contains(g.Members, d.One.ID) {
			out = append(out, g)
		}
	}
	return out
}

func (s *Server) handleFleetPermission(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	cat, mode := r.FormValue("category"), strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	i := slices.IndexFunc(m.Perms, func(p PermissionRow) bool { return p.Category == cat })
	switch {
	case modeWords[mode] == "":
		s.fleetDone(w, r, m.ID, "", "Pick Ask first, Allow or Block.")
		return
	case i < 0:
		s.fleetDone(w, r, m.ID, "", "That safety check doesn't exist for this machine. Nothing changed.")
		return
	}
	if err := s.fleet.SetPermission(m.ID, cat, mode); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet permission", err, "Couldn't change that safety setting."))
		return
	}
	s.fleetDone(w, r, m.ID, "On "+m.Name+": "+m.Perms[i].Title+" "+modeWords[mode]+".", "")
}

func (s *Server) handleFleetRuleAdd(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	pattern, mode := strings.TrimSpace(r.FormValue("pattern")), strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	switch {
	case !found:
		s.fleetDone(w, r, "", "", fleetGone)
		return
	case pattern == "" || ruleWords[mode] == "":
		s.fleetDone(w, r, m.ID, "", "A rule needs a tool name or pattern, and Ask first, Don't ask or Block.")
		return
	}
	if err := s.fleet.SetRule(m.ID, pattern, mode); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet rule add", err, "Couldn't add that rule. Check the tool name or pattern."))
		return
	}
	s.fleetDone(w, r, m.ID, "Rule added for "+m.Name+": what it matches "+ruleWords[mode]+".", "")
}

func (s *Server) fleetRuleMode(machine, pattern string) string {
	if s.fleet == nil {
		return ""
	}
	for _, m := range s.fleet.View().Machines {
		if m.ID != machine {
			continue
		}
		for _, rule := range m.Rules {
			if rule.Pattern == pattern {
				return strings.ToLower(rule.Mode)
			}
		}
	}
	return ""
}

func (s *Server) handleFleetRuleRemove(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	removed, err := s.fleet.RemoveRule(m.ID, strings.TrimSpace(r.FormValue("pattern")))
	switch {
	case err != nil:
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet rule remove", err, "Couldn't remove that rule."))
	case !removed:
		s.fleetDone(w, r, m.ID, "", "This machine has no such rule. Nothing changed.")
	default:
		s.fleetDone(w, r, m.ID, "Rule removed for "+m.Name+".", "")
	}
}

func (s *Server) handleFleetScheme(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	from := r.FormValue("from")
	switch {
	case !found:
		s.fleetDone(w, r, "", "", fleetGone)
		return
	case from != "master" && from != "defaults":
		s.fleetDone(w, r, m.ID, "", "Choose Copy again or Apply fleet rules. Nothing changed.")
		return
	}
	if err := s.fleet.Recopy(m.ID, from); err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet scheme", err, "Couldn't replace that machine's approval settings. Nothing changed."))
		return
	}
	if from == "master" {
		s.fleetDone(w, r, m.ID, m.Name+" has a fresh copy of this Tenant's approval settings.", "")
		return
	}
	s.fleetDone(w, r, m.ID, "The fleet's rules are laid over the approval settings of "+m.Name+" again.", "")
}

func (s *Server) handleFleetUpdate(w http.ResponseWriter, r *http.Request) {
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	err := s.fleet.Update(m.ID, strings.TrimSpace(r.FormValue("version")), r.FormValue("build"), r.FormValue("allow_older") == "yes")
	if err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet update", err, "Couldn't start updating that machine. Nothing was sent."))
		return
	}
	s.fleetDone(w, r, m.ID, "Updating "+m.Name+".", "")
}

const maxRecoveryIdentity = 1 << 10

func (s *Server) handleFleetRecover(w http.ResponseWriter, r *http.Request) {
	if !fromLoopback(r) && r.TLS == nil {
		s.fleetDone(w, r, "", "", "Nothing was read: the recovery identity is taken only from this computer or over HTTPS, and this request came over plain HTTP from another computer, not this computer. Run `tenant fleet recover` on the master itself.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRecoveryIdentity))
	defer clear(body)
	if s.fleet == nil {
		s.fleetDone(w, r, "", "", "")
		return
	}
	m, found := s.fleetMachine(r)
	if !found {
		s.fleetDone(w, r, "", "", fleetGone)
		return
	}
	if err != nil || len(body) == 0 {
		s.fleetDone(w, r, m.ID, "", "Nothing was read: the recovery identity is the body of the request.")
		return
	}
	said, err := s.fleet.Recover(m.ID, strings.TrimSpace(r.URL.Query().Get("was")), body)
	if err != nil {
		s.fleetDone(w, r, m.ID, "", s.flashFor(r.Context(), "fleet recover", err, "Couldn't read that machine's memory. Nothing changed."))
		return
	}
	s.fleetDone(w, r, m.ID, "The memory of "+m.Name+": "+said+".", "")
}

func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type restFleet struct {
	Master   bool               `json:"master"`
	Holder   string             `json:"holder,omitempty"`
	HeldHere bool               `json:"held_here"`
	Error    string             `json:"error,omitempty"`
	Machines []restFleetMachine `json:"machines"`
	Rules    map[string]string  `json:"fleet_rules,omitempty"`
}

type restFleetMachine struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	State        string            `json:"state"`
	Online       bool              `json:"online"`
	Link         string            `json:"link,omitempty"`
	LinkVersion  int               `json:"link_version,omitempty"`
	Calls        int               `json:"calls_in_flight,omitempty"`
	Certificate  string            `json:"certificate"`
	Enrolled     string            `json:"enrolled,omitempty"`
	Confirmed    string            `json:"confirmed,omitempty"`
	Revoked      string            `json:"revoked,omitempty"`
	WipePending  bool              `json:"wipe_pending,omitempty"`
	Reported     restFleetReported `json:"reported_by_the_machine"`
	Memory       string            `json:"memory"`
	MemoryDetail string            `json:"memory_detail,omitempty"`
	Permissions  map[string]string `json:"permissions,omitempty"`
	ToolRules    map[string]string `json:"tool_rules,omitempty"`
	Drift        []restFleetDrift  `json:"drift,omitempty"`
	Update       *restFleetUpdate  `json:"update,omitempty"`
}

type restFleetUpdate struct {
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Stage    string   `json:"stage"`
	Running  bool     `json:"running"`
	Lines    []string `json:"lines"`
	Started  string   `json:"started"`
	Finished string   `json:"finished,omitempty"`
	Away     string   `json:"not_redialled_since,omitempty"`
	Code     int      `json:"code,omitempty"`
}

type restFleetReported struct {
	OS      string `json:"os"`
	User    string `json:"user"`
	Version string `json:"version"`
	Sandbox string `json:"sandbox"`
	Ceiling string `json:"ceiling"`
}

type restFleetDrift struct {
	Category string `json:"category,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Have     string `json:"have,omitempty"`
	Want     string `json:"want,omitempty"`
}

func (s *Server) handleFleetAPI(w http.ResponseWriter, r *http.Request) {
	out := restFleet{Machines: []restFleetMachine{}}
	if s.fleet == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	v := s.fleet.View()
	out.Master, out.Holder, out.HeldHere, out.Rules = v.Master, v.Holder, v.Here, ruleMap(v.Rules)
	if v.Err != nil {
		out.Error = s.flashFor(r.Context(), "fleet list", v.Err, fleetUnreadable)
	}
	for _, m := range v.Machines {
		rm := restFleetMachine{
			ID: m.ID, Name: m.Name, State: m.State, Online: m.Online, Link: m.Link, LinkVersion: m.LinkVersion, Calls: m.Calls,
			Certificate: m.Certificate, Enrolled: m.Enrolled, Confirmed: m.Confirmed, Revoked: m.Revoked, WipePending: m.Wipe,
			Reported: restFleetReported{m.OS, m.User, m.Version, m.Sandbox, m.Ceiling},
			Memory:   m.Memory, MemoryDetail: m.MemoryDetail, ToolRules: ruleMap(m.Rules),
		}
		if u := m.Update; u != nil {
			rm.Update = &restFleetUpdate{From: u.From, To: u.To, Stage: u.Stage, Running: u.Running, Lines: u.Lines, Started: u.Started, Finished: u.Finished, Away: u.Away, Code: u.Code}
		}
		if rm.Memory == FleetMemoryUnknown {
			rm.Memory = "not_available"
		}
		for _, p := range m.Perms {
			if rm.Permissions == nil {
				rm.Permissions = map[string]string{}
			}
			rm.Permissions[p.Category] = p.Mode
		}
		for _, d := range m.Drift {
			rd := restFleetDrift{Have: d.Have, Want: d.Want}
			if d.Rule {
				rd.Rule = d.Key
			} else {
				rd.Category = d.Key
			}
			rm.Drift = append(rm.Drift, rd)
		}
		out.Machines = append(out.Machines, rm)
	}
	writeJSON(w, http.StatusOK, out)
}

func ruleMap(rules []ToolRuleRow) map[string]string {
	if len(rules) == 0 {
		return nil
	}
	out := make(map[string]string, len(rules))
	for _, r := range rules {
		out[r.Pattern] = r.Mode
	}
	return out
}
