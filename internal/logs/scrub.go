package logs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const minSecretLen = 8

const scrubWindow = 8 << 10

type Scrubber struct {
	known atomic.Pointer[knownSecrets]

	mu    sync.Mutex
	base  map[string]string
	extra map[string]string
	order []string
}

type knownSecrets struct {
	named map[string]string
	r     *strings.Replacer
	min   int
}

const maxExtraSecrets = 256

func (s *Scrubber) SetSecrets(named map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base = maps.Clone(named)
	s.rebuild()
}

func (s *Scrubber) AddSecrets(named map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.extra == nil {
		s.extra = map[string]string{}
	}
	for _, name := range slices.Sorted(maps.Keys(named)) {
		if _, seen := s.extra[name]; !seen {
			s.order = append(s.order, name)
		}
		s.extra[name] = named[name]
	}
	for len(s.order) > maxExtraSecrets {
		delete(s.extra, s.order[0])
		s.order = s.order[1:]
	}
	s.rebuild()
}

func (s *Scrubber) rebuild() {
	named := make(map[string]string, len(s.base)+len(s.extra))
	maps.Copy(named, s.extra)
	maps.Copy(named, s.base)
	if cur := s.known.Load(); cur != nil && maps.Equal(cur.named, named) {
		return
	}
	type needle struct{ text, repl string }
	var needles []needle
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(named)) {
		v := named[name]
		if len(v) < minSecretLen {
			continue
		}
		for _, f := range secretForms(v) {
			if !seen[f] {
				seen[f] = true
				needles = append(needles, needle{f, "«secret:" + name + "»"})
			}
		}
	}
	slices.SortStableFunc(needles, func(a, b needle) int { return len(b.text) - len(a.text) })
	k := &knownSecrets{named: maps.Clone(named)}
	if len(needles) > 0 {
		pairs := make([]string, 0, 2*len(needles))
		for _, n := range needles {
			pairs = append(pairs, n.text, n.repl)
		}
		k.r, k.min = strings.NewReplacer(pairs...), len(needles[len(needles)-1].text)
	}
	s.known.Store(k)
}

func secretForms(v string) []string {
	forms := []string{v, url.QueryEscape(v), url.PathEscape(v)}
	if b, err := json.Marshal(v); err == nil {
		forms = append(forms, string(b[1:len(b)-1]))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) == nil {
		b := bytes.TrimSpace(buf.Bytes())
		forms = append(forms, string(b[1:len(b)-1]))
	}
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		forms = append(forms, base64Forms(v, e)...)
	}
	return forms
}

func base64Forms(v string, enc *base64.Encoding) []string {
	raw := enc.WithPadding(base64.NoPadding)
	forms := []string{enc.EncodeToString([]byte(v)), raw.EncodeToString([]byte(v))}
	for k := range 3 {
		s := raw.EncodeToString(append(make([]byte, k), v...))
		head := [3]int{0, 2, 3}[k]
		tail := 0
		if (k+len(v))%3 != 0 {
			tail = 1
		}
		forms = append(forms, s[head:len(s)-tail])
	}
	return forms
}

type detector struct {
	min  int
	hint func(text, lower string) bool
	re   *regexp.Regexp
	repl string
}

const secretKey = `(?:passw(?:or)?d|secret|token|api[_-]?key)`

var keyHint = inLower("passw", "token", "secret", "key")

func jsonHint(t, l string) bool {
	return strings.IndexByte(t, '"') >= 0 && strings.IndexByte(t, ':') >= 0 && keyHint(t, l)
}

const (
	shellGap  = "(?:\\s|[\\\\`]\\r?\\n)"
	shellWord = `(?:\\"(?:[^"\\«]|\\[^"])*\\"|"(?:[^"\\«]|\\.)*"|'[^'«]*'|\\.|[^\s"'\\«])+`
)

var sshpassRE = regexp.MustCompile(`(\b(?i:sshpass)(?:\s*=\s*|(?i:\.exe)?` + shellGap + `+(?:-[ehvV]+` + shellGap + `+|-[fdP]` + shellGap + `*` + shellWord + shellGap + `+)*-[ehvV]*p` + shellGap + `*))` + shellWord)

var detectors = []detector{
	{27, in("PRIVATE KEY"), regexp.MustCompile(`(-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----)[\s\S]*?(-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`), "${1}«secret:private-key»${2}"},
	{16, in("eyJ"), regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`), "«secret:jwt»"},
	{23, inLower("bearer"), regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/-]{16,}=*`), "${1}«secret:bearer»"},
	{23, in("sk-"), regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`), "«secret:api-key»"},
	{18, in("_live_", "_test_"), regexp.MustCompile(`\b[rs]k_(?:live|test)_[A-Za-z0-9]{10,}`), "«secret:stripe»"},
	{34, in("ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"), regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), "«secret:github»"},
	{15, in("xox"), regexp.MustCompile(`xox[a-z]-[A-Za-z0-9-]{10,}`), "«secret:slack»"},
	{39, in("AIza"), regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`), "«secret:google»"},
	{22, in("tskey-"), regexp.MustCompile(`tskey-[A-Za-z0-9-]{16,}`), "«secret:tailscale»"},
	{20, in("AKIA", "ASIA"), regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "«secret:aws»"},
	{56, inLower("accesskey", "access_key"), regexp.MustCompile(`(?i)(secret_?access_?key["']?\s*[=:]\s*["']?)[A-Za-z0-9/+]{40,}`), "${1}«secret:aws»"},
	{28, in("/api/webhooks/"), regexp.MustCompile(`(discord(?:app)?\.com/api/webhooks/\d+/)[A-Za-z0-9_-]+`), "${1}«secret:discord-webhook»"},
	{59, discordShape, regexp.MustCompile(`\b[MNO][A-Za-z0-9_-]{23,27}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,}`), "«secret:discord»"},
	{8, func(t, _ string) bool { return strings.Contains(t, "://") && strings.IndexByte(t, '@') >= 0 },
		regexp.MustCompile(`(\b[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#@:]*:)[^\s/?#@«][^\s/?#]*(@)`), "${1}«secret:url-password»${2}"},
	{8, func(t, l string) bool { return strings.IndexByte(t, '=') >= 0 && keyHint(t, l) },
		regexp.MustCompile(`(?i)([a-z0-9_.-]*` + secretKey + `=)[^\s&"'«][^\s&"']*`), "${1}«secret:param»"},
	{11, inLower("sshpass"), sshpassRE, "${1}«secret:sshpass»"},
	{10, jsonHint, regexp.MustCompile(`(?i)("[a-z0-9_-]*` + secretKey + `"\s*:\s*")(?:[^"\\«]|\\.)(?:[^"\\]|\\.)*`), "${1}«secret:json»"},
	{13, func(t, l string) bool { return strings.Contains(t, `\"`) && keyHint(t, l) },
		regexp.MustCompile(`(?i)(\\"[a-z0-9_-]*` + secretKey + `\\"\s*:\s*\\")(?:[^"\\«]|\\[^"])(?:[^"\\]|\\[^"])*`), "${1}«secret:json»"},
}

func in(words ...string) func(string, string) bool {
	return func(t, _ string) bool { return containsAny(t, words) }
}

func inLower(words ...string) func(string, string) bool {
	return func(_, l string) bool { return containsAny(l, words) }
}

func containsAny(s string, words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}

func secretField(key string) bool {
	k := strings.ToLower(key)
	return slices.ContainsFunc([]string{"password", "passwd", "secret", "token", "apikey", "api_key", "api-key"},
		func(w string) bool { return strings.HasSuffix(k, w) })
}

func discordShape(t, _ string) bool {
	for {
		i := strings.IndexByte(t, '.')
		if i < 0 || i+7 >= len(t) {
			return false
		}
		if t[i+7] == '.' {
			return true
		}
		t = t[i+1:]
	}
}

func (s *Scrubber) Scrub(text string) string {
	if len(text) < minSecretLen {
		return text
	}
	if k := s.known.Load(); k != nil && k.r != nil && len(text) >= k.min {
		text = k.r.Replace(text)
	}
	lower := strings.ToLower(text)
	for _, d := range detectors {
		if len(text) >= d.min && d.hint(text, lower) {
			text = d.re.ReplaceAllString(text, d.repl)
		}
	}
	return text
}

func (s *Scrubber) ScrubCap(v string, max int) string {
	if max > 0 && len(v) > max+scrubWindow {
		if head := s.Scrub(v[:max+scrubWindow]); len(head) >= max+scrubWindow/2 {
			cut := max
			for cut > 0 && !utf8.RuneStart(head[cut]) {
				cut--
			}
			return head[:cut] + "…(+" + strconv.Itoa(len(head)-cut+len(v)-max-scrubWindow) + " bytes)"
		}
	}
	return capValue(s.Scrub(v), max)
}

func (s *Scrubber) Entry(e Entry, max int) Entry {
	e.Msg = s.ScrubCap(e.Msg, max)
	copied := false
	for i, f := range e.Fields {
		v := s.Field(f.Key, f.Value, max)
		if v != f.Value {
			if !copied {
				e.Fields, copied = slices.Clone(e.Fields), true
			}
			e.Fields[i].Value = v
		}
	}
	return e
}

func (s *Scrubber) Field(key, v string, max int) string {
	v = s.ScrubCap(v, max)
	if v != "" && secretField(key) && !strings.HasPrefix(v, "«secret:") {
		v = "«secret:" + key + "»"
	}
	return v
}

func (h *Hub) SetSecrets(named map[string]string) { h.scrub.SetSecrets(named) }

func (h *Hub) AddSecrets(named map[string]string) { h.scrub.AddSecrets(named) }

func AddSecrets(named map[string]string) {
	if h := Default(); h != nil {
		h.AddSecrets(named)
	}
}

var shapesOnly Scrubber

func Scrub(text string) string {
	if h := Default(); h != nil {
		return h.scrub.Scrub(text)
	}
	return shapesOnly.Scrub(text)
}

func ScrubWriter(w io.Writer) io.Writer { return scrubWriter{w} }

type scrubWriter struct{ w io.Writer }

func (s scrubWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.w, Scrub(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
