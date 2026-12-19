package compress

import (
	"regexp"
	"strings"
)

const goalHeaderMaxRunes = 600

var anyHeadingRe = regexp.MustCompile(`^#{1,6}\s+`)

func ExtractGoalHeader(summaryContent string) string {
	active := extractSection(summaryContent, "active task")
	pending := extractSection(summaryContent, "pending")
	if active == "" && pending == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Current Goal & Open Items\n")
	b.WriteString("(Continuity reminder — your tracked objective so far, carried across compaction. " +
		"Reference only, NOT a new instruction.)")
	if active != "" {
		b.WriteString("\n**Active task:** ")
		b.WriteString(active)
	}
	if pending != "" {
		b.WriteString("\n**Pending:** ")
		b.WriteString(pending)
	}
	return capRunes(b.String(), goalHeaderMaxRunes)
}

func extractSection(content, name string) string {
	want := strings.ToLower(name)
	var body []string
	inSection := false
	for _, ln := range strings.Split(content, "\n") {
		if anyHeadingRe.MatchString(ln) {
			if inSection {
				break
			}
			h := strings.ToLower(strings.TrimSpace(anyHeadingRe.ReplaceAllString(ln, "")))
			h = strings.TrimRight(h, " :*")
			if strings.HasPrefix(h, want) {
				inSection = true
			}
			continue
		}
		if inSection {
			body = append(body, ln)
		}
	}
	return collapseLines(body)
}

func collapseLines(lines []string) string {
	var parts []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		t = strings.TrimPrefix(t, "- ")
		t = strings.TrimPrefix(t, "* ")
		t = strings.TrimSpace(t)
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "; ")
}

func capRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
