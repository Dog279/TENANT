package imessage

import "strings"

func sanitizeOutbound(text string) string {
	return strings.TrimFunc(text, isStripRune)
}

func isStripRune(r rune) bool {
	switch r {
	case '\uFEFF',
		'\u200B',
		'\u200C',
		'\u200D',
		'\u2060':
		return true
	default:
		return false
	}
}
