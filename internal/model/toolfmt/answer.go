package toolfmt

import (
	"regexp"
	"strings"
)

var (
	thinkingEndRE   = regexp.MustCompile(`(?is)^.*(?:</think(?:ing)?>|\[/think\]|<channel\|>|<\|channel\|>\s*final\s*<\|message\|>)`)
	thinkingStartRE = regexp.MustCompile(`(?is)^\s*(?:<think(?:ing)?>|\[think\]|<\|?channel\|?>\s*(?:analysis|thought))`)
)

func Answer(reply string) string {
	reply = thinkingEndRE.ReplaceAllString(reply, "")
	if thinkingStartRE.MatchString(reply) {
		return ""
	}
	return strings.TrimSpace(reply)
}
