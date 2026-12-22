package dashboard

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

type MCPControl interface {
	Servers() []MCPServerView
	ServersWithHeld() []MCPServerView
	Connect(url string) error
	Remove(target string) (bool, error)
	SetTrust(target, mode string) error
	Confirm(target string, tools []string) ([]string, error)
}

type MCPServerView struct {
	Label       string
	URL         string
	Enabled     bool
	ToolCount   int
	Trust       string
	NeedsReauth bool
	AuthSince   string
	AuthErr     string
	Held        []string
	HeldUnasked []string
	HeldDetail  map[string]string
	HeldMarks   map[string]string
}

func (v MCPServerView) HeldList() string { return strings.Join(v.Held, ", ") }

func (v MCPServerView) MarkList() string {
	marks := make([]string, len(v.Held))
	for i, name := range v.Held {
		marks[i] = v.HeldMarks[name]
	}
	return strings.Join(marks, ", ")
}

func (v MCPServerView) AcceptText() string {
	s := "Your agent gets the definitions of " + v.HeldList() + " from " + v.Label + " as this page shows them: what the service now says these tools do and take."
	if len(v.HeldUnasked) > 0 {
		s += " " + strings.Join(v.HeldUnasked, ", ") + " mark themselves read-only, so once accepted they run without asking you, scheduled jobs included."
	}
	return s
}

func (v MCPServerView) Address() string {
	u, err := url.Parse(v.URL)
	if err != nil {
		return "(an address Tenant can't read)"
	}
	u.User, u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = nil, "", "", "", false
	return u.String()
}

func (s *Server) SetMCP(c MCPControl) { s.mcp = c }

func (s *Server) mountMCPSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /mcp", s.handleMCPPage)
	mux.HandleFunc("POST /mcp/connect", s.handleMCPConnectForm)
	mux.HandleFunc("POST /mcp/remove", needConfirm(nil, s.handleMCPRemoveForm))
	mux.HandleFunc("POST /mcp/trust", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleMCPTrustForm))
	mux.HandleFunc("POST /mcp/confirm", needConfirm(nil, s.handleMCPConfirmForm))
}

func (s *Server) handleMCPConfirmForm(w http.ResponseWriter, r *http.Request) {
	if s.mcp == nil {
		s.mcpDone(w, r, "", "")
		return
	}
	target := strings.TrimSpace(r.FormValue("target"))
	tools, marks := commaList(r.FormValue("tools")), commaList(r.FormValue("marks"))
	if len(tools) == 0 {
		s.mcpDone(w, r, "", "Nothing was accepted: the page showed no held tools. Refresh it.")
		return
	}
	if len(marks) != len(tools) {
		s.mcpDone(w, r, "", "Nothing was accepted: the page did not say which definitions it showed. Refresh it and read them again. If a tool has a comma in its name, accept it in the terminal: /mcp held "+target+" shows it and prints the /mcp confirm command.")
		return
	}
	for i := range tools {
		tools[i] += "@" + marks[i]
	}
	done, err := s.mcp.Confirm(target, tools)
	switch {
	case err != nil:
		s.mcpDone(w, r, "", s.flashFor(r.Context(), "mcp confirm", err, "Couldn't accept that service's tools."))
	case len(done) == 0:
		s.mcpDone(w, r, target+" has no held tools.", "")
	default:
		s.mcpDone(w, r, target+": accepted "+strings.Join(done, ", ")+". Your agent sees the definitions you accepted from its next turn.", "")
	}
}

func commaList(s string) (out []string) {
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

type mcpPageData struct {
	layoutData
	Configured bool
	Servers    []MCPServerView
	Err        string
	Msg        string
}

func (s *Server) handleMCPPage(w http.ResponseWriter, r *http.Request) {
	d := s.mcpData()
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.mcp, d)
}

func (s *Server) mcpData() mcpPageData {
	d := mcpPageData{layoutData: layoutData{Title: "Remote services", Page: "mcp"}}
	if s.mcp != nil {
		d.Configured = true
		d.Servers = s.mcp.ServersWithHeld()
	}
	return d
}

func (s *Server) mcpDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/mcp", msg, errMsg, func() (string, error) {
		return part(s.tmpl.mcp, "mcp-body", s.mcpData())
	})
}

func (s *Server) handleMCPConnectForm(w http.ResponseWriter, r *http.Request) {
	if s.mcp == nil {
		http.Redirect(w, r, "/mcp", http.StatusSeeOther)
		return
	}
	var rawURL string
	if target := strings.TrimSpace(r.FormValue("target")); target != "" {
		for _, v := range s.mcp.Servers() {
			if v.Label == target {
				rawURL = v.URL
			}
		}
		if rawURL == "" {
			redirectFlash(w, r, "/mcp", "", "That service isn't on the list any more. Connect it again below.")
			return
		}
	} else {
		v, ok := bodyOnly(r, "url")
		if !ok {
			KeyInURL.Log(r.Context(), "cred", "remote service address")
			redirectFlash(w, r, "/mcp", "", "Nothing was connected: enter the address in the form, not the page's URL.")
			return
		}
		rawURL = strings.TrimSpace(v)
	}
	if rawURL == "" {
		redirectFlash(w, r, "/mcp", "", "Enter the service's address.")
		return
	}
	if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		redirectFlash(w, r, "/mcp", "", "That isn't a service address. It starts with https:// (or http:// for one on this computer), like https://tools.example.com/v1.")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	go func(u string) {
		if err := s.mcp.Connect(u); err != nil {
			ConnectorNotAdded.Log(ctx, "url", u, "err", strings.ReplaceAll(err.Error(), u, "(the address)"))
		}
	}(rawURL)
	redirectFlash(w, r, "/mcp", "Connecting. A local service with no sign-in appears here in a moment (refresh); one that needs a sign-in opens a window on the computer running Tenant: approve it there first.", "")
}

func (s *Server) handleMCPRemoveForm(w http.ResponseWriter, r *http.Request) {
	if s.mcp == nil {
		s.mcpDone(w, r, "", "")
		return
	}
	target := strings.TrimSpace(r.FormValue("target"))
	if _, err := s.mcp.Remove(target); err != nil {
		s.mcpDone(w, r, "", s.flashFor(r.Context(), "mcp remove", err, "Couldn't disconnect that service."))
		return
	}
	s.mcpDone(w, r, "Service disconnected.", "")
}

var trustWords = map[string]string{
	"ask":   "asks you before it uses a tool that can change things",
	"allow": "uses its tools without asking you",
	"deny":  "can't use its tools",
}

func (s *Server) handleMCPTrustForm(w http.ResponseWriter, r *http.Request) {
	if s.mcp == nil {
		s.mcpDone(w, r, "", "")
		return
	}
	target := strings.TrimSpace(r.FormValue("target"))
	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	if target == "" || trustWords[mode] == "" {
		s.mcpDone(w, r, "", "Pick Ask first, Don't ask or Block for a connected service.")
		return
	}
	if err := s.mcp.SetTrust(target, mode); err != nil {
		s.mcpDone(w, r, "", s.flashFor(r.Context(), "mcp trust", err, "Couldn't change how your agent uses that service."))
		return
	}
	s.mcpDone(w, r, target+": your agent now "+trustWords[mode]+".", "")
}
