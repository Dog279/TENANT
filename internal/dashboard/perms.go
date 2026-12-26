package dashboard

import (
	"cmp"
	"strings"
)

type PermSeg struct {
	Action                string
	Category, Title, Mode string
	Allow                 string
	Hidden                []HiddenField
	Unset                 bool
	UnsetSaid             string
	UnsetLabel            string
	NoAsk                 bool
	AllowLabel, DenyLabel string
}

func (p PermSeg) AllowName() string { return cmp.Or(p.AllowLabel, "Allow") }

func (p PermSeg) DenyName() string { return cmp.Or(p.DenyLabel, "Deny") }

func (p PermSeg) AllowStep() (ConfirmView, error) {
	v, err := confirmGo(p.Action, p.AllowName(), p.Allow, append(flat(p.Hidden), "category", p.Category, "mode", "allow")...)
	return inlineStep(v), err
}

func (p PermSeg) UnsetName() string { return cmp.Or(p.UnsetLabel, "From this Tenant") }

func (p PermSeg) UnsetStep() (ConfirmView, error) {
	v, err := confirmGo(p.Action, p.UnsetName(), p.UnsetSaid, append(flat(p.Hidden), "category", p.Category, "mode", "unset")...)
	return inlineStep(v), err
}

type RuleEditor struct {
	Add, Remove        string
	Hidden             []HiddenField
	Rules              []ToolRuleRow
	Empty, Placeholder string
	AllowSaid          string
	RemoveSaid         string
}

func (e RuleEditor) RemoveStep(r ToolRuleRow) (ConfirmView, error) {
	v, err := confirmGo(e.Remove, "Remove", strings.ReplaceAll(e.RemoveSaid, "%s", r.Plain()), append(flat(e.Hidden), "pattern", r.Pattern)...)
	return inlineStep(v), err
}

func flat(fields []HiddenField) []string {
	out := make([]string, 0, 2*len(fields)+4)
	for _, f := range fields {
		out = append(out, f.Name, f.Value)
	}
	return out
}

func (m ModeRow) Seg() PermSeg {
	return PermSeg{Action: "/safety/mode", Category: m.Category, Title: m.Title, Mode: m.Mode, Allow: m.Allow}
}

func (d toolsData) Editor() RuleEditor {
	return RuleEditor{Add: "/tools/rules/add", Remove: "/tools/rules/remove", Rules: d.Rules,
		Empty:       "No rules yet. A tool your safety settings don't cover asks you every time; add its name here to let it run, block it, or always ask.",
		Placeholder: "a tool name, for example write_note or delete_*",
		AllowSaid:   "Your agent can use the tools this rule matches without asking you, whatever their safety setting says.",
		RemoveSaid:  "%s then follows its safety setting, which may let your agent use it without asking you."}
}
