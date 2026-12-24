package osys

import (
	"regexp"
	"strings"
)

func commandWords(command string) [][]string {
	var out [][]string
	for _, sh := range []bool{true, false} {
		for _, seg := range selfSegments(command, sh) {
			if words := shellWords(seg, sh); len(words) > 0 {
				out = append(out, words)
			}
		}
	}
	return out
}

func shellWords(seg string, sh bool) []string {
	var words []string
	var w strings.Builder
	in, quote, esc := false, byte(0), byte('`')
	if sh {
		esc = '\\'
	}
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
			} else {
				w.WriteByte(ch)
			}
		case ch == esc && i+1 < len(seg) && (quote == 0 || !sh || strings.IndexByte("$`\"\\\n", seg[i+1]) >= 0):
			i++
			w.WriteByte(seg[i])
			in = true
		case quote == '"':
			if ch == '"' {
				quote = 0
			} else {
				w.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote, in = ch, true
		case ch == ' ' || ch == '\t':
			if in {
				words = append(words, w.String())
				w.Reset()
				in = false
			}
		default:
			w.WriteByte(ch)
			in = true
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words
}

func settingLines(text string, sh bool) []string {
	var lines []string
	var open []byte
	start, esc := 0, byte('`')
	if sh {
		esc = '\\'
	}
	for i := 0; i < len(text); i++ {
		ch, in := text[i], byte(0)
		if len(open) > 0 {
			in = open[len(open)-1]
		}
		switch {
		case in == '\'' && ch != '\'':
		case in != 0 && ch == in:
			open = open[:len(open)-1]
		case ch == esc:
			i++
		case ch == '$' && i+1 < len(text) && text[i+1] == '(':
			open = append(open, ')')
			i++
		case ch == '$' && i+1 < len(text) && text[i+1] == '{':
			open = append(open, '}')
			i++
		case ch == '(' && in == ')':
			open = append(open, ')')
		case ch == '"' || ch == '`' || (ch == '\'' && in != '"'):
			open = append(open, ch)
		case in != 0:
		case ch == '&' && ((i > 0 && strings.IndexByte("<>", text[i-1]) >= 0) || (i+1 < len(text) && text[i+1] == '>')):
		case strings.IndexByte(";&|\n\r", ch) >= 0:
			lines = append(lines, text[start:i])
			start = i + 1
		}
	}
	return append(lines, text[start:])
}

type settingFamily struct {
	what string
	re   *regexp.Regexp
}

const settingBrowsers = `com\.apple\.safari|com\.google\.chrome|org\.chromium\.chromium|com\.microsoft\.edgemac|org\.mozilla\.firefox|com\.brave\.browser|company\.thebrowser\.browser|com\.operasoftware\.opera|com\.vivaldi\.vivaldi`

var settingFamilies = []settingFamily{
	{"the macOS privacy database (TCC)", regexp.MustCompile(`(?i)com\.apple\.tcc\b|\btcc\.db\b`)},
	{"tccutil, which resets macOS privacy permissions", regexp.MustCompile(`(?i)\btccutil\b`)},
	{"a browser's settings (defaults)", regexp.MustCompile(`(?is)\bdefaults\b.*\b(write|delete|rename|import)\b.*(` + settingBrowsers + `|-app +(safari|google chrome|chromium|microsoft edge|firefox|brave browser|arc|opera|vivaldi)\b)`)},
	{"a browser's developer or automation switch", regexp.MustCompile(`(?is)allow[ _]*javascript[ _]*(from[ _]*)?apple[ _]*events|allow[ _]*remote[ _]*automation|(include|show)[ _]*develop[ _]*menu|\bsafaridriver\b.*--enable\b`)},
	{"a browser's settings (defaults)", regexp.MustCompile(`(?i)(` + settingBrowsers + `)[^ /]*\.plist\b`)},
}

var settingQuotes = strings.NewReplacer(`"`, "", `'`, "")

const (
	settingsMax     = 64 << 10
	SettingsTooLong = "text too long to check"
)

func SettingsChange(command string) string {
	if len(command) > settingsMax {
		return SettingsTooLong
	}
	var texts []string
	for _, words := range commandWords(command) {
		texts = append(texts, settingQuotes.Replace(strings.Join(words, " ")))
	}
	for _, sh := range []bool{true, false} {
		for _, line := range settingLines(command, sh) {
			texts = append(texts, settingQuotes.Replace(strings.Join(shellWords(line, sh), " ")))
		}
	}
	for _, f := range settingFamilies {
		for _, text := range texts {
			if f.re.MatchString(text) {
				return f.what
			}
		}
	}
	return ""
}
