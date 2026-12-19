package wiki

import (
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type noteMeta struct {
	Aliases []string      `json:"aliases,omitempty"`
	Tags    []string      `json:"tags,omitempty"`
	Targets []linkTarget  `json:"targets,omitempty"`
	Virtual []VirtualLink `json:"virtual,omitempty"`
}

type VirtualLink struct {
	Target string  `json:"target"`
	Score  float64 `json:"score"`
}

type linkTarget struct {
	Target  string `json:"target"`
	Heading string `json:"heading,omitempty"`
	Alias   string `json:"alias,omitempty"`
	Embed   bool   `json:"embed,omitempty"`
}

func (l linkTarget) display() string {
	switch {
	case l.Alias != "":
		return l.Alias
	case l.Target != "":
		return l.Target
	default:
		return l.Heading
	}
}

var (
	fmRE     = regexp.MustCompile(`(?s)\A---[ \t]*\r?\n(.*?)\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|\z)(.*)`)
	wikiRE   = regexp.MustCompile(`(!?)\[\[\s*([^\[\]]+?)\s*\]\]`)
	fenceRE  = regexp.MustCompile("(?s)```.*?```")
	inlineRE = regexp.MustCompile("`[^`]*`")
	tagRE    = regexp.MustCompile(`(?:^|[\s(>\[!])#([A-Za-z0-9_][A-Za-z0-9_/-]*)`)
)

type flexList []string

func (f *flexList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.SequenceNode:
		var xs []string
		if err := n.Decode(&xs); err != nil {
			return err
		}
		*f = normList(xs)
	case yaml.ScalarNode:
		*f = normList(splitLoose(n.Value))
	}
	return nil
}

type fmDoc struct {
	Aliases flexList `yaml:"aliases"`
	Alias   flexList `yaml:"alias"`
	Tags    flexList `yaml:"tags"`
	Tag     flexList `yaml:"tag"`
}

func splitFrontmatter(content string) (aliases, tags []string, body string) {
	m := fmRE.FindStringSubmatch(content)
	if m == nil {
		return nil, nil, content
	}
	var d fmDoc
	_ = yaml.Unmarshal([]byte(m[1]), &d)
	aliases = normList(append(append([]string{}, d.Aliases...), d.Alias...))
	tags = normTags(append(append([]string{}, d.Tags...), d.Tag...))
	return aliases, tags, m[2]
}

func parseNote(content string) (noteMeta, string) {
	aliases, fmTags, body := splitFrontmatter(content)
	clean := stripCode(body)
	meta := noteMeta{
		Aliases: aliases,
		Tags:    mergeUnique(fmTags, extractTags(clean)),
		Targets: extractWikiLinks(clean),
	}
	return meta, body
}

func stripCode(s string) string {
	s = fenceRE.ReplaceAllString(s, " ")
	return inlineRE.ReplaceAllString(s, " ")
}

func extractWikiLinks(body string) []linkTarget {
	var out []linkTarget
	for _, m := range wikiRE.FindAllStringSubmatch(body, -1) {
		inner := strings.TrimSpace(m[2])
		if inner == "" {
			continue
		}
		var lt linkTarget
		lt.Embed = m[1] == "!"
		if i := strings.Index(inner, "|"); i >= 0 {
			lt.Alias = strings.TrimSpace(inner[i+1:])
			inner = strings.TrimSpace(inner[:i])
		}
		if i := strings.Index(inner, "#"); i >= 0 {
			lt.Heading = strings.TrimSpace(inner[i+1:])
			inner = strings.TrimSpace(inner[:i])
		}
		lt.Target = inner
		if lt.Target == "" {
			continue
		}
		out = append(out, lt)
	}
	return out
}

func extractTags(body string) []string {
	var out []string
	for _, m := range tagRE.FindAllStringSubmatch(body, -1) {
		t := strings.ToLower(strings.Trim(m[1], "/"))
		if t == "" || isAllDigitsOrSlash(t) {
			continue
		}
		out = append(out, t)
	}
	return uniqueStable(out)
}

type resolver struct {
	byKey map[string]string
}

func newResolver(notes map[string]noteMeta) *resolver {
	r := &resolver{byKey: map[string]string{}}
	put := func(k, rel string) {
		k = strings.ToLower(k)
		if k == "" {
			return
		}
		if cur, ok := r.byKey[k]; !ok || rel < cur {
			r.byKey[k] = rel
		}
	}
	for rel, m := range notes {
		slash := filepath.ToSlash(rel)
		put(slash, rel)
		put(strings.TrimSuffix(slash, filepath.Ext(slash)), rel)
		put(baseNoExt(slash), rel)
		for _, a := range m.Aliases {
			put(a, rel)
		}
	}
	return r
}

func (r *resolver) resolve(target string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(filepath.ToSlash(target)))
	if t == "" {
		return "", false
	}
	for _, k := range []string{t, strings.TrimSuffix(t, ".md"), strings.TrimSuffix(t, ".markdown"), baseNoExt(t)} {
		if rel, ok := r.byKey[k]; ok {
			return rel, true
		}
	}
	return "", false
}

func baseNoExt(p string) string {
	b := path_Base(p)
	return strings.TrimSuffix(b, filepath.Ext(b))
}

func path_Base(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func splitLoose(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

func normList(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return uniqueStable(out)
}

func normTags(xs []string) []string {
	var out []string
	for _, x := range xs {
		x = strings.ToLower(strings.Trim(strings.TrimSpace(x), "#/"))
		if x != "" && !isAllDigitsOrSlash(x) {
			out = append(out, x)
		}
	}
	return uniqueStable(out)
}

func isAllDigitsOrSlash(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r == '/') {
			return false
		}
	}
	return true
}

func uniqueStable(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func mergeUnique(a, b []string) []string { return uniqueStable(append(append([]string{}, a...), b...)) }
