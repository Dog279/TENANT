package dashboard

// access.go is the server-rendered "Access" admin section (TEN-208): manage who
// can reach the agent over the offsite channels, from the web GUI. It mirrors
// the TUI's /imessage, /relay and /telegram commands — the iMessage
// drive-allowlist + responder + per-category permissions, the Discord and
// Telegram relays (operator / on-off / exec / per-category permissions), and
// where scheduled job and goal results go (/deliver). Same idiom as cron.go: an
// AccessControl interface (satisfied in cmd/tenant via dashAccess), unconditional
// route mounting with nil-guarded handlers, and form mutations answered by
// formDone: in place when Datastar posts them (the page keeps its scroll and a
// toast says what happened), else a 303 so a refresh can't double-submit. All
// values render through html/template auto-escaping (no template.HTML) — a
// hostile handle/operator-id can't inject markup. Every route rides the
// dashboard's existing auth (Run wraps the mux in secure()); mutations are POST.

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"
)

// AccessControl is the runtime Access surface the dashboard drives. cmd/tenant
// adapts its imessageAllowManager + relayManager to it (see dashAccess).
// A nil control renders an "isn't configured" state rather than 404ing the nav
// link; each channel degrades independently via the *Available flags on
// AccessView (iMessage responder needs a Mac or a BlueBubbles server; Discord needs a bot token).
type AccessControl interface {
	// View is the whole render-ready page state in one read (called per GET).
	View() AccessView

	// iMessage drive-allowlist (deny-by-default).
	IMessageAllow(handle string) (norm string, added bool, err error)
	IMessageDeny(handle string) (norm string, removed bool, err error)
	IMessageClear() (removed int, err error)
	// iMessage autonomous responder + per-category permissions.
	SetIMessageResponder(on bool) (msg string, err error)
	SetIMessagePassive(on bool) (msg string, err error) // TEN-485: read only vs answer
	SetIMessagePermission(category, mode string) (changed bool, err error)

	// Discord relay.
	SetRelayEnabled(on bool) error
	SetRelayOperator(id string) error
	SetRelayExec(on bool) error
	SetRelayPermission(category, mode string) (changed bool, err error)

	// Telegram relay (TEN-526): Discord's controls. Setting the operator
	// restarts a running relay.
	SetTelegramEnabled(on bool) error
	SetTelegramOperator(id string) error
	SetTelegramExec(on bool) error
	SetTelegramPermission(category, mode string) (changed bool, err error)

	// SetDeliver points scheduled job and goal results at "feed" or a
	// channel (TEN-527). A channel that is off or has no operator is refused,
	// with a PlainError saying why.
	SetDeliver(target string) error
}

// PermissionRow is one safety category's current mode, render-ready. It mirrors
// tui.PermissionInfo but lives in this package so the dashboard never imports
// internal/tui; the cmd/tenant adapter translates between them.
type PermissionRow struct {
	Category string
	Mode     string // "ask" | "allow" | "deny"
	Desc     string
	Title    string // plain name: "Run commands"
	Can      string // what Allow lets the agent do
	New      bool   // an update added it and nobody chose it, so it asks (TEN-343)
}

// AccessView is the whole page in one struct. The *Available / *Configured
// flags drive per-channel graceful degradation; when false the section renders
// a muted note and its action forms are omitted.
type AccessView struct {
	// iMessage
	IMessageAvailable  bool // the allowlist + permissions surface is wired
	ResponderAvailable bool // the responder can run here (a Mac, or a BlueBubbles server)
	ResponderOn        bool
	Passive            bool     // the responder reads every text and answers none (TEN-485)
	Handles            []string // sorted, normalized drive-allowlist
	SingleHandle       bool     // exactly one handle ⇒ deny confirms ("removing the last entry")
	IMessagePerms      []PermissionRow

	// Discord
	DiscordAvailable bool // the relay permission surface is wired
	RelayConfigured  bool // a bot token is set (the relay can actually run)
	RelayRunning     bool
	OperatorSet      bool
	OperatorID       string
	ExecOn           bool
	DiscordPerms     []PermissionRow

	// Telegram (TEN-526): its relay may run with no operator, answering
	// /start with the sender's user ID.
	Telegram RelayView

	// Where scheduled job and goal results go besides the activity feed
	// (TEN-527): "feed" or a channel's name. No targets: not available here.
	Deliver        string
	DeliverTargets []string // "feed" first
}

// RelayView is a relay channel's state: Telegram's. Discord's is
// AccessView's own fields, which came first; Relays draws both alike.
type RelayView struct {
	Available   bool // the relay permission surface is wired
	Configured  bool // a bot token is set (the relay can actually run)
	Running     bool
	OperatorSet bool
	OperatorID  string
	ExecOn      bool
	Perms       []PermissionRow
	Trouble     string // what the running relay is waiting out, e.g. its token polled elsewhere
}

// relaySection is one relay's section of the page: its state, and its name
// in the form paths (/access/<Name>/...) and in a sentence.
type relaySection struct {
	RelayView
	Name, Label string
}

// Relays are the page's relay sections, Discord's then Telegram's, both
// drawn by the template access-relay.
func (v AccessView) Relays() []relaySection {
	discord := RelayView{Available: v.DiscordAvailable, Configured: v.RelayConfigured, Running: v.RelayRunning,
		OperatorSet: v.OperatorSet, OperatorID: v.OperatorID, ExecOn: v.ExecOn, Perms: v.DiscordPerms}
	return []relaySection{{discord, "discord", "Discord"}, {v.Telegram, "telegram", "Telegram"}}
}

// targetLabels name the deliver targets on the page.
var targetLabels = map[string]string{"feed": "The activity feed only", "discord": "Discord", "telegram": "Telegram"}

// TargetLabel names a deliver target; one it doesn't know shows as it is.
func (AccessView) TargetLabel(t string) string { return cmp.Or(targetLabels[t], t) }

// SetAccess installs the access control after construction (mirrors SetCron).
// Safe to call before serving; handlers nil-guard until it's set.
func (s *Server) SetAccess(c AccessControl) { s.access = c }

// mountAccessSSR registers the Access page + its form actions. Mounted
// unconditionally; handlers nil-guard on s.access.
func (s *Server) mountAccessSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /access", s.handleAccessPage)
	// Letting someone in, cutting everyone off, and loosening what a channel
	// may do all confirm (TEN-211); turning things off and asking or
	// blocking don't. Removing one person confirms only when they're the
	// last, which cuts everyone off.
	on := confirmUnless("on", "", "false", "off")
	loosens := confirmUnless("mode", "ask", "deny")
	lastHandle := func(*http.Request) bool { return s.access != nil && s.access.View().SingleHandle }
	// iMessage
	mux.HandleFunc("POST /access/imessage/allow", needConfirm(nil, s.handleIMessageAllowForm))
	mux.HandleFunc("POST /access/imessage/deny", needConfirm(lastHandle, s.handleIMessageDenyForm))
	mux.HandleFunc("POST /access/imessage/clear", needConfirm(nil, s.handleIMessageClearForm))
	mux.HandleFunc("POST /access/imessage/responder", needConfirm(on, s.handleIMessageResponderForm))
	mux.HandleFunc("POST /access/imessage/passive", needConfirm(confirmUnless("on", "true", "on"), s.handleIMessagePassiveForm))
	mux.HandleFunc("POST /access/imessage/permission", needConfirm(loosens, s.handleIMessagePermissionForm))
	// Discord
	mux.HandleFunc("POST /access/discord/enable", needConfirm(on, s.relayEnableForm("Discord", "relay enable", " It needs your Discord user ID, set below.", AccessControl.SetRelayEnabled)))
	mux.HandleFunc("POST /access/discord/operator", needConfirm(nil, s.relayOperatorForm("Discord", "relay operator", "Saved. Only that Discord account can approve your agent's risky actions from Discord.", AccessControl.SetRelayOperator)))
	mux.HandleFunc("POST /access/discord/exec", needConfirm(on, s.relayExecForm("Discord", "relay exec", AccessControl.SetRelayExec)))
	mux.HandleFunc("POST /access/discord/permission", needConfirm(loosens, s.handleRelayPermissionForm))
	// Telegram (TEN-526): Discord's forms. It may run with no user ID set.
	mux.HandleFunc("POST /access/telegram/enable", needConfirm(on, s.relayEnableForm("Telegram", "telegram enable", "", AccessControl.SetTelegramEnabled)))
	mux.HandleFunc("POST /access/telegram/operator", needConfirm(nil, s.relayOperatorForm("Telegram", "telegram operator", "Saved. Only that Telegram account can message your agent and approve its risky actions from Telegram.", AccessControl.SetTelegramOperator)))
	mux.HandleFunc("POST /access/telegram/exec", needConfirm(on, s.relayExecForm("Telegram", "telegram exec", AccessControl.SetTelegramExec)))
	mux.HandleFunc("POST /access/telegram/permission", needConfirm(loosens, s.handleTelegramPermissionForm))
	// Where results go (TEN-527): picked from a list, undone the same way.
	mux.HandleFunc("POST /access/deliver", s.handleDeliverForm)
}

type accessPageData struct {
	layoutData
	Configured bool
	View       AccessView
	Err        string
	Msg        string
}

func (s *Server) accessData() accessPageData {
	d := accessPageData{layoutData: layoutData{Title: "Access", Page: "access"}}
	if s.access != nil {
		d.Configured = true
		d.View = s.access.View()
	}
	return d
}

func (s *Server) handleAccessPage(w http.ResponseWriter, r *http.Request) {
	d := s.accessData()
	d.Err = r.URL.Query().Get("err")
	d.Msg = r.URL.Query().Get("msg")
	s.render(w, s.tmpl.access, d)
}

// accessDone is every Access form's answer: in place for a Datastar post,
// with #access-body re-rendered; a 303 with the flash otherwise.
func (s *Server) accessDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/access", msg, errMsg, func() (string, error) {
		return part(s.tmpl.access, "access-body", s.accessData())
	})
}

// --- iMessage POST handlers ---

func (s *Server) handleIMessageAllowForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	handle := strings.TrimSpace(r.FormValue("handle"))
	if handle == "" {
		s.accessDone(w, r, "", "Enter a phone number or email to allow.")
		return
	}
	norm, added, err := s.access.IMessageAllow(handle)
	if err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "imessage allow", err, "Couldn't save that. The Logs page has the reason."))
		return
	}
	if !added {
		s.accessDone(w, r, norm+" can already message your agent.", "")
		return
	}
	s.accessDone(w, r, norm+" can now message your agent on iMessage.", "")
}

func (s *Server) handleIMessageDenyForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	handle := strings.TrimSpace(r.FormValue("handle"))
	if handle == "" {
		s.accessDone(w, r, "", "Enter a phone number or email to remove.")
		return
	}
	norm, removed, err := s.access.IMessageDeny(handle)
	if err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "imessage deny", err, "Couldn't remove "+handle+"."))
		return
	}
	if !removed {
		s.accessDone(w, r, norm+" wasn't on the list.", "")
		return
	}
	s.accessDone(w, r, norm+" can no longer message your agent.", "")
}

func (s *Server) handleIMessageClearForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	n, err := s.access.IMessageClear()
	if err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "imessage clear", err, "Couldn't clear the list."))
		return
	}
	s.accessDone(w, r, fmt.Sprintf("Removed everyone (%d). Nobody can message your agent on iMessage until you add someone.", n), "")
}

func (s *Server) handleIMessageResponderForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	on := formOn(r)
	if _, err := s.access.SetIMessageResponder(on); err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "imessage responder", err, "Couldn't change whether your agent answers iMessages."))
		return
	}
	if on {
		s.accessDone(w, r, "Your agent answers iMessages from the people listed below.", "")
		return
	}
	s.accessDone(w, r, "Your agent no longer answers iMessages.", "")
}

// handleIMessagePassiveForm switches between reading only (on=true) and
// answering (on=false; that loosens, so it confirms). Either starts the
// responder if it is off.
func (s *Server) handleIMessagePassiveForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	on := formOn(r)
	if _, err := s.access.SetIMessagePassive(on); err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "imessage mode", err, "Couldn't change how your agent handles iMessages."))
		return
	}
	if on {
		s.accessDone(w, r, "Your agent reads your iMessages and answers none.", "")
		return
	}
	s.accessDone(w, r, "Your agent answers iMessages from the people listed below. Everyone else's are only read.", "")
}

func (s *Server) handleIMessagePermissionForm(w http.ResponseWriter, r *http.Request) {
	s.permissionForm(w, r, "iMessage", "imessage permission", func(v AccessView) []PermissionRow { return v.IMessagePerms }, AccessControl.SetIMessagePermission)
}

// --- relay POST handlers (Discord's and Telegram's) ---

// relayEnableForm starts or stops a relay. hint ends the flash when the
// control fails with an error of its own.
func (s *Server) relayEnableForm(label, action, hint string, set func(AccessControl, bool) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.access == nil {
			s.accessDone(w, r, "", "")
			return
		}
		on := formOn(r)
		if err := set(s.access, on); err != nil {
			s.accessDone(w, r, "", s.flashFor(r.Context(), action, err, "Couldn't change the "+label+" relay."+hint))
			return
		}
		if on {
			s.accessDone(w, r, "The "+label+" relay is starting.", "")
		} else {
			s.accessDone(w, r, "The "+label+" relay stopped.", "")
		}
	}
}

// relayOperatorForm sets the one account that may drive a relay; saved is
// the flash when it's done.
func (s *Server) relayOperatorForm(label, action, saved string, set func(AccessControl, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.access == nil {
			s.accessDone(w, r, "", "")
			return
		}
		id := strings.TrimSpace(r.FormValue("operator"))
		if id == "" {
			s.accessDone(w, r, "", "Enter your "+label+" user ID.")
			return
		}
		if err := set(s.access, id); err != nil {
			s.accessDone(w, r, "", s.flashFor(r.Context(), action, err, "Couldn't save that "+label+" user ID."))
			return
		}
		s.accessDone(w, r, saved, "")
	}
}

// relayExecForm switches whether a relay's messages may make changes.
func (s *Server) relayExecForm(label, action string, set func(AccessControl, bool) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.access == nil {
			s.accessDone(w, r, "", "")
			return
		}
		on := formOn(r)
		if err := set(s.access, on); err != nil {
			s.accessDone(w, r, "", s.flashFor(r.Context(), action, err, "Couldn't change whether "+label+" messages may make changes."))
			return
		}
		if on {
			s.accessDone(w, r, label+" messages may make changes now, each as its safety setting below says.", "")
		} else {
			s.accessDone(w, r, label+" messages can't make changes now: running commands, changing files, irreversible actions, leaving the sandbox and sending messages are refused.", "")
		}
	}
}

func (s *Server) handleRelayPermissionForm(w http.ResponseWriter, r *http.Request) {
	s.permissionForm(w, r, "Discord", "relay permission", func(v AccessView) []PermissionRow { return v.DiscordPerms }, AccessControl.SetRelayPermission)
}

func (s *Server) handleTelegramPermissionForm(w http.ResponseWriter, r *http.Request) {
	s.permissionForm(w, r, "Telegram", "telegram permission", func(v AccessView) []PermissionRow { return v.Telegram.Perms }, AccessControl.SetTelegramPermission)
}

// handleDeliverForm sets where scheduled job and goal results go besides
// the activity feed (TEN-527).
func (s *Server) handleDeliverForm(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	t := strings.ToLower(strings.TrimSpace(r.FormValue("deliver")))
	if t == "" {
		s.accessDone(w, r, "", "Pick where results go.")
		return
	}
	if err := s.access.SetDeliver(t); err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), "deliver", err, "Couldn't change where results go."))
		return
	}
	if t == "feed" {
		s.accessDone(w, r, "Scheduled jobs and goals report to the activity feed only.", "")
		return
	}
	s.accessDone(w, r, "Scheduled jobs and goals report to "+s.access.View().TargetLabel(t)+" now, and to the activity feed.", "")
}

// modeWords says what a safety setting does, for the flash after a change.
var modeWords = map[string]string{"ask": "asks you first", "allow": "is allowed without asking", "deny": "is blocked"}

// permissionForm sets one channel's safety setting for one category. The
// mode must be exactly ask, allow or deny after trimming and lowercasing;
// anything else is refused before the control sees it (D2).
func (s *Server) permissionForm(w http.ResponseWriter, r *http.Request, channel, action string,
	rows func(AccessView) []PermissionRow, set func(c AccessControl, category, mode string) (bool, error)) {
	if s.access == nil {
		s.accessDone(w, r, "", "")
		return
	}
	cat := strings.TrimSpace(r.FormValue("category"))
	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	if modeWords[mode] == "" {
		s.accessDone(w, r, "", "Pick Ask first, Allow or Block.")
		return
	}
	if _, err := set(s.access, cat, mode); err != nil {
		s.accessDone(w, r, "", s.flashFor(r.Context(), action, err, "Couldn't change that safety setting."))
		return
	}
	title := cat
	for _, p := range rows(s.access.View()) {
		if p.Category == cat && p.Title != "" {
			title = p.Title
		}
	}
	s.accessDone(w, r, channel+" conversations: "+title+" "+modeWords[mode]+".", "")
}

// formOn parses a boolean toggle field (mirrors the cron exec checkbox parse).
func formOn(r *http.Request) bool {
	v := r.FormValue("on")
	return v == "true" || v == "on"
}
