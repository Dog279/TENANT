package dashboard

// ssr_forms.go is TEN-107: the form-action handlers behind the server-rendered
// pages. Each is a POST that mutates state through the SAME ToolControl methods
// the REST API uses, then 303-redirects (POST/redirect/GET) so a browser refresh
// can't double-submit. Values come from r.FormValue, not JSON. The posture and
// rule forms answer a Datastar post in place instead (toolsDone).

import (
	"errors"
	"net/http"
	"slices"
)

// toolsView is the Tools page's data: the tools by group, the posture, and
// the rules card.
func (s *Server) toolsView() toolsData {
	tools := s.toolList()
	var order []string
	groups := map[string]*toolGroup{}
	for _, t := range tools {
		g, ok := groups[t.Plugin]
		if !ok {
			g = &toolGroup{Plugin: t.Plugin, Label: groupLabel(t.Plugin), AllOn: true}
			groups[t.Plugin] = g
			order = append(order, t.Plugin)
		}
		g.Tools = append(g.Tools, t)
		g.AllOn = g.AllOn && t.Enabled
	}
	d := toolsData{
		layoutData: layoutData{Title: "Tools", Page: "tools"},
		Groups:     make([]toolGroup, 0, len(order)),
		AllowSend:  posture(tools),
		ActTools:   actTools(tools),
	}
	for _, p := range order {
		d.Groups = append(d.Groups, *groups[p])
	}
	if s.rules != nil {
		d.RulesOn = true
		d.Rules = s.rules.Rules()
	}
	return d
}

// toolsDone answers the posture and rule forms: in place for a Datastar
// post, with #tools-body re-rendered; a 303 with the flash otherwise.
func (s *Server) toolsDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/tools", msg, errMsg, func() (string, error) {
		return part(s.tmpl.tools, "tools-body", s.toolsView())
	})
}

// toolsPatch answers a tool's or a group's toggle. A Datastar post gets what
// changed and nothing else: the rows named (every row of the group when rows
// is nil), the group's head, which counts the tools that are on, and the
// posture bar. The group's <details> is not among them, so it stays as open
// as it was, and the page stays where it was scrolled. A plain post gets a
// 303 to the page.
func (s *Server) toolsPatch(w http.ResponseWriter, r *http.Request, plugin string, rows []string) {
	if r.Header.Get("Datastar-Request") == "" {
		http.Redirect(w, r, "/tools", http.StatusSeeOther)
		return
	}
	d := s.toolsView()
	html, err := part(s.tmpl.tools, "tools-posture", d)
	for _, g := range d.Groups {
		if g.Plugin != plugin {
			continue
		}
		head, herr := part(s.tmpl.tools, "tgroup-head", g)
		html, err = html+head, errors.Join(err, herr)
		for _, t := range g.Tools {
			if rows != nil && !slices.Contains(rows, t.Name) {
				continue
			}
			row, rerr := s.renderToolRow(t)
			html, err = html+row, errors.Join(err, rerr)
		}
	}
	if err != nil {
		RenderFailed.Log(r.Context(), "page", "tools", "err", err)
	}
	if perr := writeDatastarPatch(w, html); perr != nil {
		s.log.Debug("dashboard: tools patch not sent", "plugin", plugin, "err", perr) // the page went away
	}
}

// handleToolToggleForm is POST /tools/{name}/toggle: one tool on or off.
func (s *Server) handleToolToggleForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.tools != nil {
		// r.FormValue reads the ?enabled= query param too (ParseForm merges them).
		if _, _, err := s.tools.SetEnabled(name, r.FormValue("enabled") == "true"); err != nil {
			ActionFailed.Log(r.Context(), "action", "tool toggle", "target", name, "err", err)
		}
	}
	s.toolsPatch(w, r, s.findTool(name).Plugin, []string{name})
}

// handlePluginToggleForm is POST /plugins/toggle (plugin, enabled): every
// tool of one group on or off.
func (s *Server) handlePluginToggleForm(w http.ResponseWriter, r *http.Request) {
	label := r.FormValue("plugin")
	if s.tools != nil && label != "" {
		if _, _, err := s.tools.SetPluginEnabled(label, r.FormValue("enabled") == "true"); err != nil {
			ActionFailed.Log(r.Context(), "action", "plugin toggle", "target", label, "err", err)
		}
	}
	s.toolsPatch(w, r, label, nil)
}

// handlePostureForm flips every gated tool to allow_send — mirrors the REST
// handleSetPosture; per-tool failures are best-effort + logged, never fatal.
func (s *Server) handlePostureForm(w http.ResponseWriter, r *http.Request) {
	if s.tools == nil {
		s.toolsDone(w, r, "", "")
		return
	}
	allow := r.FormValue("allow_send") == "true"
	for _, t := range s.tools.ToolList() {
		if !t.Gated {
			continue
		}
		if _, _, err := s.tools.SetEnabled(t.Name, allow); err != nil {
			ActionFailed.Log(r.Context(), "action", "posture", "target", t.Name, "err", err)
		}
	}
	if allow {
		s.toolsDone(w, r, "Tools that change things are on. Your safety settings still decide which of them ask you first.", "")
		return
	}
	s.toolsDone(w, r, "Tools that change things are off.", "")
}
