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
	for _, f := range settingFamilies {
		for _, text := range texts {
			if f.re.MatchString(text) {
				return f.what
			}
		}
	}
	return ""
}
