package osys

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	maxNamedText  = 1 << 20
	maxNamedWord  = 1024
	maxNamedWork  = 50000
	maxNamedBases = 4
	maxNamedSpan  = 3
	maxNamedTime  = 10 * time.Second
	namedMarks    = 0xF0000

	namedQuotes = "'\"`‘’‚‛“”„"
	namedBreaks = ";|&<>(){},=!@$%"
)

var errNamedTooLong = errors.New("blocked: this is too long for Tenant to check for the names of secret files (more than 1 MiB of text, a workdir over 1,024 bytes, or more words and paths than it checks in one call), so it was not run. Send it in smaller parts")

var namedVar = regexp.MustCompile(`\$\{(?:(?i:env):)?([A-Za-z_][A-Za-z0-9_]*)\}|\$(?i:env):([A-Za-z_][A-Za-z0-9_]*)|\$([A-Za-z_][A-Za-z0-9_]*)|%([A-Za-z_][A-Za-z0-9_]*)%`)

var namedVarNames = []string{"HOME", "USERPROFILE", "PWD", "TMPDIR", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA",
	"ProgramData", "ALLUSERSPROFILE", "SystemRoot", "windir", "SystemDrive", "HOMEDRIVE", "HOMEPATH"}

type namedCheck struct {
	guards      []guard
	by          string
	windows     bool
	home, start string
	vars        []string
	began       time.Time
	work        int
	checked     map[string]bool
	exists      map[string]bool
	dirs        map[string]bool
	real        map[string]string
	mounts      map[string]bool
	listed      map[string][]guard
}

func (r Roots) Named(text, start, by string) error {
	if len(r.Secret) == 0 {
		return nil
	}
	if len(text) > maxNamedText || len(start) > maxNamedWord {
		return errNamedTooLong
	}
	c := &namedCheck{guards: resolveGuards(r.Secret), windows: filepath.Separator == '\\', began: time.Now(),
		checked: map[string]bool{}, exists: map[string]bool{}, dirs: map[string]bool{}, real: map[string]string{}, mounts: map[string]bool{}, listed: map[string][]guard{}}
	c.home, _ = os.UserHomeDir()
	if start != "" {
		c.by = "it is the workdir"
		if err := c.at(start); err != nil {
			return err
		}
	} else if start = c.home; start == "" {
		start, _ = os.Getwd()
	}
	c.start, c.by, c.vars = start, by, namedValues(c.home, start)
	return c.run(namedLines(namedText(text, c.vars, c.windows), c.windows))
}

func namedValues(home, start string) []string {
	vars := make([]string, len(namedVarNames))
	for i, name := range namedVarNames {
		switch name {
		case "HOME", "USERPROFILE":
			vars[i] = home
		case "PWD":
			vars[i] = start
		default:
			vars[i] = os.Getenv(name)
		}
	}
	return vars
}

func namedMark(name string) rune { return namedMarks + rune(slices.Index(namedVarNames, name)) }

func namedText(text string, vars []string, windows bool) string {
	return namedVar.ReplaceAllStringFunc(text, func(m string) string {
		sub := namedVar.FindStringSubmatch(m)
		name := sub[1] + sub[2] + sub[3] + sub[4]
		for i, known := range namedVarNames {
			if vars[i] != "" && (name == known || (windows && strings.EqualFold(name, known))) {
				return string(namedMark(known))
			}
		}
		return " "
	})
}

func namedExpand(word string, vars []string) string {
	var b strings.Builder
	for _, r := range word {
		if b.Len() > maxNamedWord {
			break
		}
		if i := int(r) - namedMarks; i >= 0 && i < len(vars) {
			b.WriteString(vars[i])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func namedLines(text string, windows bool) [][]string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !windows {
		text = strings.ReplaceAll(text, `\`, " ")
	}
	var lines [][]string
	var line []string
	var w []rune
	endWord := func() {
		if len(w) > 0 {
			line = append(line, string(w))
			w = w[:0]
		}
	}
	endLine := func() {
		endWord()
		if len(line) > 0 {
			lines = append(lines, line)
			line = nil
		}
	}
	rs := []rune(text)
	for i, r := range rs {
		switch {
		case r == ':' && i+1 < len(rs) && namedDrive(w, rs[i+1]):
			w = append(w, r)
		case r == ':':
			endLine()
		case r == ' ' || r == '\t' || strings.ContainsRune(namedQuotes, r):
			endWord()
		case unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(namedBreaks, r):
			endLine()
		default:
			w = append(w, r)
		}
	}
	endLine()
	return lines
}

func namedDrive(word []rune, next rune) bool {
	if len(word) != 1 || (next != '\\' && next != '/' && next != namedMark("HOMEPATH")) {
		return false
	}
	return (word[0] >= 'A' && word[0] <= 'Z') || (word[0] >= 'a' && word[0] <= 'z')
}

func namedSpellings(word, home string) []string {
	out := []string{word}
	if strings.HasPrefix(word, "-") {
		for _, p := range pathsIn(word)[1:] {
			if p != "" && p != word {
				out = append(out, p)
			}
		}
	}
	for i, p := range out {
		if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
			out[i] = home + p[1:]
		}
	}
	return out
}

func namedNetwork(spelled string, windows bool) bool {
	sep := func(b byte) bool { return b == '/' || b == '\\' }
	return windows && len(spelled) >= 2 && sep(spelled[0]) && sep(spelled[1])
}

func namedAutomount(abs string, windows bool) bool {
	return !windows && strings.EqualFold(namedTop(abs), "net")
}

func namedTop(abs string) string {
	top, _, _ := strings.Cut(strings.TrimLeft(filepath.ToSlash(filepath.Clean(abs)), "/"), "/")
	return top
}

func namedRooted(p string) (rel string, rooted bool) {
	rest := p[len(filepath.VolumeName(p)):]
	rel = strings.TrimLeft(rest, `/\`)
	return rel, rel != rest
}

func namedHead(p string, joined bool) string {
	from := 0
	if joined {
		if from = strings.IndexByte(p, ' '); from < 0 {
			return p
		}
	}
	if i := strings.IndexAny(p[from:], `/\`); i >= 0 {
		return p[:from+i]
	}
	return p
}

func namedMove(word string) bool {
	switch strings.ToLower(word) {
	case "cd", "chdir", "pushd", "popd", "set-location", "sl", "push-location", "pop-location", "os.chdir":
		return true
	}
	return false
}

func (c *namedCheck) run(lines [][]string) error {
	var fixed, named []string
	if c.start != "" {
		fixed = []string{c.start}
	}
	for _, line := range lines {
		moving := false
		for i, w := range line {
			dir, err := c.spans(line[i:], slices.Concat(fixed, named))
			if err != nil {
				return err
			}
			switch {
			case moving && strings.HasPrefix(w, "-"):
			case moving && dir != "":
				fixed, named, moving = []string{dir}, nil, false
			case moving:
				fixed, named, moving = nil, nil, false
			case dir != "" && !slices.Contains(fixed, dir) && !slices.Contains(named, dir):
				if named = append(named, dir); len(named) > maxNamedBases {
					named = named[1:]
				}
			}
			moving = moving || namedMove(w)
		}
		if moving {
			fixed, named = c.resting(), nil
		}
	}
	return nil
}

func (c *namedCheck) resting() []string {
	var out []string
	for _, d := range []string{c.start, c.home} {
		if d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func (c *namedCheck) spans(rest, bases []string) (dir string, err error) {
	for n := 1; n <= maxNamedSpan && n <= len(rest); n++ {
		for _, p := range namedSpellings(namedExpand(strings.Join(rest[:n], " "), c.vars), c.home) {
			d, err := c.word(p, n > 1, bases)
			if err != nil {
				return "", err
			}
			if d != "" {
				dir = d
			}
		}
	}
	return dir, nil
}

func (c *namedCheck) word(p string, joined bool, bases []string) (dir string, err error) {
	if err := c.spend(0); err != nil {
		return "", err
	}
	if p == "" || len(p) > maxNamedWord {
		return "", nil
	}
	if namedNetwork(p, c.windows) {
		if p = strings.TrimLeft(p, `/\`); p == "" {
			return "", nil
		}
	} else if rel, rooted := namedRooted(p); filepath.IsAbs(p) || rooted {
		if c.remote(p) {
			return "", nil
		}
		if err := c.at(p); err != nil {
			return "", err
		}
		if err := c.climb(p); err != nil {
			return "", err
		}
		if c.isDir(p) {
			dir = filepath.Clean(p)
		}
		if rel == "" {
			return dir, nil
		}
		p = rel
	}
	head := namedHead(p, joined)
	for _, b := range bases {
		q := filepath.Join(b, p)
		if c.remote(q) {
			continue
		}
		if !c.names(b, head) {
			ok, err := c.there(filepath.Join(b, head))
			if err != nil {
				return "", err
			}
			if !ok {
				continue
			}
		}
		if err := c.at(q); err != nil {
			return "", err
		}
		if err := c.climb(b + "/" + p); err != nil {
			return "", err
		}
		if dir == "" && c.isDir(q) {
			dir = q
		}
	}
	return dir, nil
}

func (c *namedCheck) at(abs string) error {
	if abs == "" || len(abs) > maxNamedWord || c.checked[abs] || c.remote(abs) {
		return nil
	}
	c.checked[abs] = true
	if err := c.spend(1 + strings.Count(filepath.ToSlash(abs), "/")); err != nil {
		return err
	}
	target, err := resolve(abs)
	if err != nil {
		return nil
	}
	if entry, ok := coveredBy(c.guards, lineage(target)); ok {
		return &SecretError{Target: target, Entry: entry, By: c.by}
	}
	return nil
}

func (c *namedCheck) climb(raw string) error {
	if c.windows || !strings.Contains(raw, "..") {
		return nil
	}
	at := "/"
	for el := range strings.SplitSeq(raw, "/") {
		if el != ".." {
			at = filepath.Join(at, el)
			continue
		}
		if c.remote(at) {
			return nil
		}
		real, done := c.real[at]
		if !done {
			if err := c.spend(1 + strings.Count(at, "/")); err != nil {
				return err
			}
			real, _ = filepath.EvalSymlinks(at)
			c.real[at] = real
		}
		if real == "" {
			return nil
		}
		at = filepath.Dir(real)
	}
	return c.at(at)
}

func (c *namedCheck) remote(abs string) bool {
	if namedAutomount(abs, c.windows) {
		return true
	}
	top := namedTop(abs)
	if c.windows || top == "" || top == namedTop(c.home) {
		return false
	}
	mounted, done := c.mounts[top]
	if !done {
		mounted = automounted("/" + top)
		c.mounts[top] = mounted
	}
	return mounted
}

func (c *namedCheck) there(abs string) (bool, error) {
	if known, done := c.exists[abs]; done {
		return known, nil
	}
	if err := c.spend(1); err != nil {
		return false, err
	}
	_, err := os.Lstat(abs)
	c.exists[abs] = err == nil
	return err == nil, nil
}

func (c *namedCheck) isDir(abs string) bool {
	if c.remote(abs) {
		return false
	}
	if known, done := c.dirs[abs]; done {
		return known
	}
	fi, err := os.Stat(abs)
	c.dirs[abs] = err == nil && fi.IsDir()
	return c.dirs[abs]
}

func (c *namedCheck) names(dir, name string) bool {
	held, done := c.listed[dir]
	if !done {
		at := step{path: dir}
		if real, err := resolve(dir); err == nil {
			at.path = real
		}
		if fi, err := os.Stat(dir); err == nil {
			at.info = fi
		}
		held = []guard{}
		for _, g := range c.guards {
			if g.isDir(at) {
				held = append(held, g)
			}
		}
		c.listed[dir] = held
	}
	return slices.ContainsFunc(held, func(g guard) bool { return nameMatches(g.pattern, name) })
}

func (c *namedCheck) spend(n int) error {
	if c.work += n; c.work > maxNamedWork || time.Since(c.began) > maxNamedTime {
		return errNamedTooLong
	}
	return nil
}
