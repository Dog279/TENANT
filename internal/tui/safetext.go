package tui

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/control"
)

var completeEsc = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\))`)

func termText(s string) string {
	if utf8.ValidString(s) && strings.IndexFunc(s, drawsNothingSafe) < 0 {
		return s
	}
	s = completeEsc.ReplaceAllString(strings.ReplaceAll(s, "\r\n", "\n"), "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\r':
			b.WriteByte('\n')
		case drawsNothingSafe(r):
			fmt.Fprintf(&b, "⟨U+%04X⟩", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var ownSGR = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

func styledText(s string) string {
	if utf8.ValidString(s) && strings.IndexFunc(s, drawsNothingSafe) < 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, at := range ownSGR.FindAllStringIndex(s, -1) {
		b.WriteString(termText(s[last:at[0]]))
		if !conceals(s[at[0]:at[1]]) {
			b.WriteString(s[at[0]:at[1]])
		}
		last = at[1]
	}
	b.WriteString(termText(s[last:]))
	return b.String()
}

func conceals(sgr string) bool {
	params := strings.Split(strings.TrimSuffix(strings.TrimPrefix(sgr, "\x1b["), "m"), ";")
	for i := 0; i < len(params); i++ {
		switch params[i] {
		case "8":
			return true
		case "38", "48", "58":
			if i+1 < len(params) && params[i+1] == "5" {
				i += 2
			} else if i+1 < len(params) && params[i+1] == "2" {
				i += 4
			}
		}
	}
	return false
}

func drawsNothingSafe(r rune) bool {
	return r != '\n' && r != '\t' && unicode.IsControl(r)
}

func promptText(s string) string {
	return control.VisibleText(strings.ToValidUTF8(s, string(utf8.RuneError)))
}

func safeEvent(e agent.Event) agent.Event {
	e.Text, e.Tool, e.Args, e.Result = termText(e.Text), termText(e.Tool), termText(e.Args), termText(e.Result)
	e.Agent, e.Source = termText(e.Agent), termText(e.Source)
	return e
}

func safeTimeline(u ResearchTimelineUpdate) ResearchTimelineUpdate {
	each := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = termText(s)
		}
		return out
	}
	if u.Started != nil {
		u.Started = &ResearchStartedData{Question: termText(u.Started.Question)}
	}
	if u.Plan != nil {
		u.Plan = &ResearchPlanData{SubQuestions: each(u.Plan.SubQuestions)}
	}
	if u.Reflect != nil {
		u.Reflect = &ResearchReflectData{Gaps: each(u.Reflect.Gaps)}
	}
	if u.Agent != nil {
		row := *u.Agent
		row.ID, row.SubQ, row.Status = termText(row.ID), termText(row.SubQ), termText(row.Status)
		u.Agent = &row
	}
	if u.Done != nil {
		done := *u.Done
		done.Status, done.Error = termText(done.Status), termText(done.Error)
		u.Done = &done
	}
	return u
}

func safeApproval(r ApprovalRequest) ApprovalRequest {
	r.Category, r.Action, r.Detail, r.Note = promptText(r.Category), promptText(r.Action), promptText(r.Detail), promptText(r.Note)
	return r
}
