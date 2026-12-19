package dashboard

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"
)

type AccessControl interface {
	View() AccessView

	IMessageAllow(handle string) (norm string, added bool, err error)
	IMessageDeny(handle string) (norm string, removed bool, err error)
	IMessageClear() (removed int, err error)
	SetIMessageResponder(on bool) (msg string, err error)
	SetIMessagePassive(on bool) (msg string, err error)
	SetIMessagePermission(category, mode string) (changed bool, err error)

	SetRelayEnabled(on bool) error
	SetRelayOperator(id string) error
	SetRelayExec(on bool) error
	SetRelayPermission(category, mode string) (changed bool, err error)

	SetTelegramEnabled(on bool) error
	SetTelegramOperator(id string) error
	SetTelegramExec(on bool) error
	SetTelegramPermission(category, mode string) (changed bool, err error)

	SetDeliver(target string) error
}

type PermissionRow struct {
	Category string
	Mode     string
	Desc     string
	Title    string
	Can      string
	New      bool
}

type AccessView struct {
	IMessageAvailable  bool
	ResponderAvailable bool
	ResponderOn        bool
	Passive            bool
	Handles            []string
	SingleHandle       bool
	IMessagePerms      []PermissionRow

	DiscordAvailable bool
	RelayConfigured  bool
	RelayRunning     bool
	OperatorSet      bool
	OperatorID       string
	ExecOn           bool
	DiscordPerms     []PermissionRow

	Telegram RelayView

	Deliver        string
	DeliverTargets []string
}

type RelayView struct {
	Available   bool
	Configured  bool
	Running     bool
	OperatorSet bool
	OperatorID  string
	ExecOn      bool
	Perms       []PermissionRow
	Trouble     string
}

type relaySection struct {
	RelayView
	Name, Label string
}

func (v AccessView) Relays() []relaySection {
	discord := RelayView{Available: v.DiscordAvailable, Configured: v.RelayConfigured, Running: v.RelayRunning,
		OperatorSet: v.OperatorSet, OperatorID: v.OperatorID, ExecOn: v.ExecOn, Perms: v.DiscordPerms}
	return []relaySection{{discord, "discord", "Discord"}, {v.Telegram, "telegram", "Telegram"}}
}

var targetLabels = map[string]string{"feed": "The activity feed only", "discord": "Discord", "telegram": "Telegram"}

func (AccessView) TargetLabel(t string) string { return cmp.Or(targetLabels[t], t) }

func (s *Server) SetAccess(c AccessControl) { s.access = c }

func (s *Server) mountAccessSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /access", s.handleAccessPage)
	on := confirmUnless("on", "", "false", "off")
	loosens := confirmUnless("mode", "ask", "deny")
	lastHandle := func(*http.Request) bool { return s.access != nil && s.access.View().SingleHandle }
	mux.HandleFunc("POST /access/imessage/allow", needConfirm(nil, s.handleIMessageAllowForm))
	mux.HandleFunc("POST /access/imessage/deny", needConfirm(lastHandle, s.handleIMessageDenyForm))
	mux.HandleFunc("POST /access/imessage/clear", needConfirm(nil, s.handleIMessageClearForm))
	mux.HandleFunc("POST /access/imessage/responder", needConfirm(on, s.handleIMessageResponderForm))
	mux.HandleFunc("POST /access/imessage/passive", needConfirm(confirmUnless("on", "true", "on"), s.handleIMessagePassiveForm))
	mux.HandleFunc("POST /access/imessage/permission", needConfirm(loosens, s.handleIMessagePermissionForm))
	mux.HandleFunc("POST /access/discord/enable", needConfirm(on, s.relayEnableForm("Discord", "relay enable", " It needs your Discord user ID, set below.", AccessControl.SetRelayEnabled)))
	mux.HandleFunc("POST /access/discord/operator", needConfirm(nil, s.relayOperatorForm("Discord", "relay operator", "Saved. Only that Discord account can approve your agent's risky actions from Discord.", AccessControl.SetRelayOperator)))
	mux.HandleFunc("POST /access/discord/exec", needConfirm(on, s.relayExecForm("Discord", "relay exec", AccessControl.SetRelayExec)))
	mux.HandleFunc("POST /access/discord/permission", needConfirm(loosens, s.handleRelayPermissionForm))
	mux.HandleFunc("POST /access/telegram/enable", needConfirm(on, s.relayEnableForm("Telegram", "telegram enable", "", AccessControl.SetTelegramEnabled)))
	mux.HandleFunc("POST /access/telegram/operator", needConfirm(nil, s.relayOperatorForm("Telegram", "telegram operator", "Saved. Only that Telegram account can message your agent and approve its risky actions from Telegram.", AccessControl.SetTelegramOperator)))
	mux.HandleFunc("POST /access/telegram/exec", needConfirm(on, s.relayExecForm("Telegram", "telegram exec", AccessControl.SetTelegramExec)))
	mux.HandleFunc("POST /access/telegram/permission", needConfirm(loosens, s.handleTelegramPermissionForm))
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

func (s *Server) accessDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/access", msg, errMsg, func() (string, error) {
		return part(s.tmpl.access, "access-body", s.accessData())
	})
}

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

var modeWords = map[string]string{"ask": "asks you first", "allow": "is allowed without asking", "deny": "is blocked"}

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

func formOn(r *http.Request) bool {
	v := r.FormValue("on")
	return v == "true" || v == "on"
}
