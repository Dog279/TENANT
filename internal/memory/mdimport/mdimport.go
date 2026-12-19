package mdimport

import (
	"regexp"
	"strings"
)

type Claim struct {
	Text string
	Norm string
}

var (
	reBullet       = regexp.MustCompile(`^[ \t]*(?:[-*+]|\d+[.)])\s+`)
	reLink         = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	reAutoLink     = regexp.MustCompile(`<((?:https?|mailto):[^>]+)>`)
	reBoldDouble   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reBoldUnders   = regexp.MustCompile(`__([^_]+)__`)
	reItalicStar   = regexp.MustCompile(`\*([^*]+)\*`)
	reStrike       = regexp.MustCompile(`~~([^~]+)~~`)
	reInlineCode   = regexp.MustCompile("`([^`]+)`")
	reMultiSpace   = regexp.MustCompile(`\s+`)
	reHeadingHash  = regexp.MustCompile(`^[ \t]*#{1,6}\s`)
	reSetextRule   = regexp.MustCompile(`^[ \t]*(?:[-=]{3,}|\*{3,}|_{3,})[ \t]*$`)
	reBlockquote   = regexp.MustCompile(`^[ \t]*>\s?`)
	reTableDivider = regexp.MustCompile(`^[ \t]*\|?[ \t:-]+\|[ \t:|-]*$`)
	reTableRow     = regexp.MustCompile(`^[ \t]*\|`)
)

func Parse(src string) []Claim {
	const minClaimLen = 4

	var out []Claim
	seen := map[string]struct{}{}
	inFence := false
	var fenceMarker string

	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)

		if fence := fenceMarkerOf(trimmed); fence != "" {
			if !inFence {
				inFence = true
				fenceMarker = fence
				continue
			}
			if strings.HasPrefix(trimmed, fenceMarker) {
				inFence = false
				fenceMarker = ""
			}
			continue
		}
		if inFence {
			continue
		}

		if trimmed == "" {
			continue
		}
		if reHeadingHash.MatchString(line) {
			continue
		}
		if reSetextRule.MatchString(line) {
			continue
		}
		if reTableDivider.MatchString(line) {
			continue
		}
		if reTableRow.MatchString(line) {
			continue
		}

		body := line
		body = reBullet.ReplaceAllString(body, "")
		body = reBlockquote.ReplaceAllString(body, "")
		text := Clean(body)
		if len([]rune(text)) < minClaimLen {
			continue
		}

		norm := normalize(text)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, Claim{Text: text, Norm: norm})
	}
	return out
}

func Clean(s string) string {
	s = reAutoLink.ReplaceAllString(s, "$1")
	s = reLink.ReplaceAllString(s, "$1")
	s = reInlineCode.ReplaceAllString(s, "$1")
	s = reBoldDouble.ReplaceAllString(s, "$1")
	s = reBoldUnders.ReplaceAllString(s, "$1")
	s = reStrike.ReplaceAllString(s, "$1")
	s = reItalicStar.ReplaceAllString(s, "$1")
	s = reMultiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = reMultiSpace.ReplaceAllString(s, " ")
	return s
}

func Normalize(s string) string { return normalize(s) }

func fenceMarkerOf(trimmed string) string {
	switch {
	case strings.HasPrefix(trimmed, "```"):
		return "```"
	case strings.HasPrefix(trimmed, "~~~"):
		return "~~~"
	}
	return ""
}
