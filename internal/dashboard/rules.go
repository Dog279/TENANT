package dashboard

import (
	"net/http"
	"strings"
)

type ToolRuleRow struct {
	Pattern string
	Mode    string
	Kind    string
}

type RuleControl interface {
	Rules() []ToolRuleRow
	SetRule(pattern, mode string) error
	RemoveRule(pattern string) (bool, error)
}

func (s *Server) SetRules(c RuleControl) { s.rules = c }

func (r ToolRuleRow) Plain() string {
	rest, ok := strings.CutPrefix(r.Pattern, "mcp:")
	i := strings.LastIndexByte(rest, ':')
	if !ok || i <= 0 {
		return r.Pattern
	}
	if tool := rest[i+1:]; tool != "*" {
		return tool + " on " + rest[:i]
	}
	return "every tool on " + rest[:i]
}

var ruleWords = map[string]string{
	"ask":   "asks you first",
	"allow": "runs without asking",
	"deny":  "is blocked",
}

func (s *Server) handleRuleAddForm(w http.ResponseWriter, r *http.Request) {
	if s.rules == nil {
		s.toolsDone(w, r, "", "")
		return
	}
	pattern := strings.TrimSpace(r.FormValue("pattern"))
	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	if pattern == "" || ruleWords[mode] == "" {
		s.toolsDone(w, r, "", "A rule needs a tool name or pattern, and Ask first, Don't ask or Block.")
		return
	}
	if err := s.rules.SetRule(pattern, mode); err != nil {
		s.toolsDone(w, r, "", s.flashFor(r.Context(), "tool rule add", err, "Couldn't add that rule. Check the tool name or pattern."))
		return
	}
	s.toolsDone(w, r, "Rule added: "+ToolRuleRow{Pattern: pattern}.Plain()+" "+ruleWords[mode]+".", "")
}

func (s *Server) ruleMode(pattern string) string {
	if s.rules != nil {
		for _, rule := range s.rules.Rules() {
			if rule.Pattern == pattern {
				return strings.ToLower(rule.Mode)
			}
		}
	}
	return ""
}

func (s *Server) handleRuleRemoveForm(w http.ResponseWriter, r *http.Request) {
	if s.rules == nil {
		s.toolsDone(w, r, "", "")
		return
	}
	pattern := strings.TrimSpace(r.FormValue("pattern"))
	removed, err := s.rules.RemoveRule(pattern)
	switch {
	case err != nil:
		s.toolsDone(w, r, "", s.flashFor(r.Context(), "tool rule remove", err, "Couldn't remove that rule."))
	case !removed:
		s.toolsDone(w, r, "", "There's no rule for "+pattern+".")
	default:
		s.toolsDone(w, r, "Rule removed: "+ToolRuleRow{Pattern: pattern}.Plain()+".", "")
	}
}
