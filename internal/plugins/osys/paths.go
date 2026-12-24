package osys

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

type Roots struct {
	Deny    []string
	Write   []string
	Protect []string
	Secret  []string
}

const maxLinkHops = 40

func resolve(p string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(p))
	if err != nil {
		return "", fmt.Errorf("cannot resolve %q: %w", p, err)
	}
	abs = filepath.Clean(abs)
	probe := abs
	for hops := 0; ; {
		if real, rerr := filepath.EvalSymlinks(probe); rerr == nil {
			if probe == abs {
				return filepath.Clean(real), nil
			}
			rel, relErr := filepath.Rel(probe, abs)
			if relErr != nil {
				return "", fmt.Errorf("cannot resolve %q: %w", p, relErr)
			}
			return filepath.Clean(filepath.Join(real, rel)), nil
		}
		if fi, lerr := os.Lstat(probe); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
			dest, rerr := os.Readlink(probe)
			if rerr != nil {
				return "", fmt.Errorf("cannot resolve %q: %w", p, rerr)
			}
			if hops++; hops > maxLinkHops {
				return "", fmt.Errorf("cannot resolve %q: too many levels of symbolic links", p)
			}
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(filepath.Dir(probe), dest)
			}
			rel, relErr := filepath.Rel(probe, abs)
			if relErr != nil {
				return "", fmt.Errorf("cannot resolve %q: %w", p, relErr)
			}
			abs = filepath.Clean(filepath.Join(dest, rel))
			probe = abs
			continue
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return abs, nil
		}
		probe = parent
	}
}

func under(target, root string) bool {
	root = filepath.Clean(root)
	if root == "" || root == "." {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func normalizeForCompare(p string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(p)
	}
	return p
}

func (r Roots) Check(p string, write bool) error {
	_, err := r.Resolve(p, write)
	return err
}

func (r Roots) Resolve(p string, write bool) (string, error) {
	target, err := resolve(p)
	if err != nil {
		return "", err
	}
	line := lineage(target)

	for _, d := range append([]string{"/.vol"}, r.Deny...) {
		dr, derr := resolve(d)
		if derr != nil {
			continue
		}
		if under(foldName(target), foldName(dr)) || line.reaches(dr) {
			return "", fmt.Errorf("refused: %s is inside a protected directory (%s). "+
				"This is a hard boundary — it is not approvable", target, dr)
		}
	}
	if entry, ok := covering(r.Secret, line); ok {
		return "", secretErr(target, entry)
	}
	if !write {
		return target, nil
	}
	if entry, ok := covering(r.Protect, line); ok {
		return "", protectedErr(target, entry)
	}
	if len(r.Write) == 0 {
		return target, nil
	}
	cmp := normalizeForCompare(target)
	for _, w := range r.Write {
		wr, werr := resolve(w)
		if werr != nil {
			continue
		}
		if under(cmp, normalizeForCompare(wr)) {
			return target, nil
		}
	}
	return "", &OutsideRootsError{Target: target, Roots: r.Write}
}

type OutsideRootsError struct {
	Target string
	Roots  []string
}

func (e *OutsideRootsError) Error() string {
	return fmt.Sprintf("refused: %s is outside the writable roots. Tenant may write to: %s",
		e.Target, strings.Join(e.Roots, ", "))
}

type step struct {
	path string
	info fs.FileInfo
}

type steps []step

func lineage(target string) steps {
	var out steps
	for a := target; ; {
		s := step{path: a}
		if fi, err := os.Stat(a); err == nil {
			s.info = fi
		}
		out = append(out, s)
		parent := filepath.Dir(a)
		if parent == a {
			return out
		}
		a = parent
	}
}

func (l steps) reaches(entry string) bool {
	fi, err := os.Stat(entry)
	return err == nil && l.has(fi)
}

func (l steps) has(fi fs.FileInfo) bool {
	return slices.ContainsFunc(l, func(s step) bool { return s.info != nil && os.SameFile(fi, s.info) })
}

func covering(entries []string, line steps) (string, bool) {
	return coveredBy(resolveGuards(entries), line)
}

func coveredBy(guards []guard, line steps) (string, bool) {
	for _, g := range guards {
		if g.covers(line) {
			return g.entry, true
		}
	}
	return "", false
}

func (r Roots) CheckOpenedWrite(info fs.FileInfo) error {
	if p, entry, ok := holding(r.Secret, info); ok {
		return secretErr(p, entry)
	}
	if p, entry, ok := holding(r.Protect, info); ok {
		return protectedErr(p, entry)
	}
	return nil
}

func (r Roots) CheckOpenedRead(info fs.FileInfo) error {
	if p, entry, ok := holding(r.Secret, info); ok {
		return secretErr(p, entry)
	}
	return nil
}

func holding(entries []string, info fs.FileInfo) (path, entry string, ok bool) {
	for _, g := range resolveGuards(entries) {
		if p, held := g.holds(steps{{info: info}}); held {
			return p, g.entry, true
		}
	}
	return "", "", false
}

func protectedErr(target, entry string) error {
	return fmt.Errorf("refused: %s is a protected file (%s) that the file tools may never write. "+
		"This is a hard boundary — it is not approvable. Do not try to change it another way, a shell command or code included: "+
		"if it needs changing, ask the operator to do it", target, entry)
}

type SecretError struct {
	Target string
	Entry  string
	By     string
}

func (e *SecretError) Error() string {
	if e.By != "" {
		return fmt.Sprintf("refused: %s holds secrets or is a database Tenant keeps open (%s), and %s. "+
			"No command or code may read or write it, whatever the exec permission is. "+
			"This is a hard boundary — it is not approvable. Do not try to reach it another way. "+
			"If you need something from it, ask the operator", e.Target, e.Entry, e.By)
	}
	return fmt.Sprintf("refused: %s holds secrets or is a database Tenant keeps open (%s), and the file tools may never read or write it. "+
		"This is a hard boundary — it is not approvable. Do not try to reach it another way, a shell command or code included. "+
		"If you need something from it, ask the operator", e.Target, e.Entry)
}

func secretErr(target, entry string) error {
	return &SecretError{Target: target, Entry: entry}
}

type guard struct {
	entry   string
	dir     string
	pattern string
	dirInfo fs.FileInfo
}

func resolveGuards(entries []string) []guard {
	out := make([]guard, 0, len(entries))
	for _, e := range entries {
		d := filepath.Dir(e)
		dir, err := resolve(d)
		if err != nil {
			dir = filepath.Clean(d)
		}
		g := guard{entry: e, dir: dir, pattern: filepath.Base(e)}
		if fi, err := os.Stat(dir); err == nil {
			g.dirInfo = fi
		}
		out = append(out, g)
	}
	return out
}

func NamedPaths(entries []string) []string {
	var out []string
	for _, g := range resolveGuards(entries) {
		out = append(out, g.named()...)
	}
	return out
}

func (g guard) covers(line steps) bool {
	for i, parent := range line[1:] {
		if nameMatches(g.pattern, filepath.Base(line[i].path)) && g.isDir(parent) {
			return true
		}
	}
	_, held := g.holds(line)
	return held
}

func (g guard) isDir(dir step) bool {
	if foldName(dir.path) == foldName(g.dir) {
		return true
	}
	return g.dirInfo != nil && dir.info != nil && os.SameFile(dir.info, g.dirInfo)
}

func (g guard) holds(line steps) (string, bool) {
	if g.dirInfo == nil {
		return "", false
	}
	for _, p := range g.named() {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if line.has(fi) {
			return p, true
		}
		if fi.IsDir() && line[0].info != nil {
			if c, ok := childIs(p, line[0].info); ok {
				return c, true
			}
		}
	}
	return "", false
}

func (g guard) named() []string {
	if !strings.Contains(g.pattern, "*") {
		return []string{filepath.Join(g.dir, g.pattern)}
	}
	entries, err := os.ReadDir(g.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if nameMatches(g.pattern, e.Name()) {
			out = append(out, filepath.Join(g.dir, e.Name()))
		}
	}
	return out
}

func childIs(dir string, info fs.FileInfo) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if ci, err := e.Info(); err != nil || ci.Size() != info.Size() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if fi, err := os.Stat(p); err == nil && os.SameFile(fi, info) {
			return p, true
		}
	}
	return "", false
}

func nameMatches(pattern, name string) bool {
	if filepath.Separator == '\\' {
		if i := strings.IndexByte(name, ':'); i >= 0 {
			name = name[:i]
		}
		name = strings.TrimRight(name, ". ")
	}
	return wildcardMatch(foldName(pattern), foldName(name))
}

func wildcardMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	first, last := parts[0], parts[len(parts)-1]
	if len(name) < len(first)+len(last) || !strings.HasPrefix(name, first) || !strings.HasSuffix(name, last) {
		return false
	}
	name = name[len(first) : len(name)-len(last)]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(name, mid)
		if i < 0 {
			return false
		}
		name = name[i+len(mid):]
	}
	return true
}

func foldName(s string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, s)
}

func DefaultDeny() []string {
	if filepath.Separator == '\\' {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		return []string{
			sysRoot,
			`C:\Program Files`,
			`C:\Program Files (x86)`,
			`C:\ProgramData`,
		}
	}
	return []string{"/etc", "/bin", "/sbin", "/usr/bin", "/usr/sbin", "/boot", "/sys", "/proc", "/dev"}
}
