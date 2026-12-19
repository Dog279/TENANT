package archtest

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

var (
	annLine    = regexp.MustCompile(`^//\s*@(\s|$)`)
	annForm    = regexp.MustCompile(`^(invariant|decreases|assert|fold|unfold|ghost)(\s|$)`)
	annWith    = regexp.MustCompile(`^with\s+([A-Za-z_]\w*)$`)
	annClose   = regexp.MustCompile(`^\}(\s*else(\s+if\b.*)?\s*\{)?$`)
	annCall    = regexp.MustCompile(`^([A-Za-z_]\w*)\(.*\)$`)
	annAssign  = regexp.MustCompile(`^([A-Za-z_]\w*)\s*(=[^=]|\+=|-=|\*=|\+\+|--)`)
	annVar     = regexp.MustCompile(`^ghost\s+(?:var\s+)?([A-Za-z_]\w*(?:\s*,\s*[A-Za-z_]\w*)*)\s*(?::=|\s+[A-Za-z_\[\*]|$)`)
	annJump    = regexp.MustCompile(`\b(return|break|continue|goto|defer|go)\b`)
	annTrust   = regexp.MustCompile(`\b(assume|inhale|trusted)\b`)
	annFunc    = regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)\s*[\[(]`)
	annSigOnly = regexp.MustCompile(`^,?\s*ghost\b`)
)

type annotation struct {
	text   string
	line   int
	body   int
	onCode bool
	group  int
}

func annotationViolations(file string, src []byte, claims string, claimsSrc []byte) []string {
	anns, err := annotations(file, src)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", file, err)}
	}
	var out []string
	say := func(line int, format string, a ...any) {
		out = append(out, fmt.Sprintf("%s:%d: %s", file, line, fmt.Sprintf(format, a...)))
	}
	ghostFuncs, ghostVars := ghostFuncNames(anns, claimsSrc), ghostVarNames(anns)
	braces := map[int]int{}
	for _, a := range anns {
		for _, st := range statements(a.text) {
			if annTrust.MatchString(st) {
				say(a.line, "%q takes something on trust (assume, inhale, trusted): a core proves what it claims", st)
			}
			if a.body < 0 {
				if a.onCode && !annSigOnly.MatchString(st) {
					say(a.line, "the annotation %q shares a line with code outside a function body, where only a ghost parameter or result may", st)
				}
				continue
			}
			braces[a.group] += strings.Count(st, "{") - strings.Count(st, "}")
			if why := refused(st, a.onCode, ghostFuncs, ghostVars[a.body]); why != "" {
				say(a.line, "the annotation %q %s", st, why)
			}
		}
	}
	for _, a := range anns {
		if braces[a.group] != 0 {
			say(a.line, "a block opened in this run of annotations is not closed in it (or the other way round): it would wrap code Go runs without it")
			braces[a.group] = 0
		}
	}
	for i, l := range strings.Split(string(claimsSrc), "\n") {
		if st := strings.TrimSpace(l); !strings.HasPrefix(st, "//") && annTrust.MatchString(st) {
			out = append(out, fmt.Sprintf("%s:%d: %q takes something on trust (assume, inhale, trusted): a claim is proven", claims, i+1, st))
		}
	}
	return out
}

func refused(st string, onCode bool, ghostFuncs, ghostVars map[string]bool) string {
	call, assign := annCall.FindStringSubmatch(st), annAssign.FindStringSubmatch(st)
	switch {
	case annJump.MatchString(st):
		return "leaves or re-enters the function (return, break, continue, goto, defer, go): Gobra would verify a program Go does not build"
	case onCode && !annWith.MatchString(st):
		return "shares a line with code: Gobra reads it as part of that code, and Go does not. Only \"with NAME\" may"
	case annForm.MatchString(st), annWith.MatchString(st), annClose.MatchString(st):
		return ""
	case assign != nil && ghostVars[assign[1]]:
		return ""
	case assign == nil && call != nil && ghostFuncs[call[1]]:
		return ""
	}
	return "is none of the forms an annotation in a function may take (internal/archtest/annotations.go): Gobra would read it as code Go does not build"
}

func ghostVarNames(anns []annotation) map[int]map[string]bool {
	out := map[int]map[string]bool{}
	for _, a := range anns {
		if a.body < 0 {
			continue
		}
		for _, st := range statements(a.text) {
			names := ""
			if m := annVar.FindStringSubmatch(st); m != nil {
				names = m[1]
			} else if m := annWith.FindStringSubmatch(st); m != nil {
				names = m[1]
			}
			for _, name := range strings.Split(names, ",") {
				addTo(out, a.body, strings.TrimSpace(name))
			}
		}
	}
	return out
}

func addTo(sets map[int]map[string]bool, key int, name string) {
	if sets[key] == nil {
		sets[key] = map[string]bool{}
	}
	sets[key][name] = true
}

func annotations(file string, src []byte) ([]annotation, error) {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var bodies []*ast.BlockStmt
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
			bodies = append(bodies, fd.Body)
		}
	}
	lines := bytes.Split(src, []byte("\n"))
	var out []annotation
	for g, group := range f.Comments {
		for _, c := range group.List {
			text, ok := "", false
			switch {
			case annLine.MatchString(c.Text):
				text, ok = c.Text[strings.Index(c.Text, "@")+1:], true
			case strings.HasPrefix(c.Text, "/*@") && strings.HasSuffix(c.Text, "@*/"):
				text, ok = c.Text[3:len(c.Text)-3], true
			}
			if !ok {
				continue
			}
			start, end := fset.PositionFor(c.Pos(), false), fset.PositionFor(c.End(), false)
			before := bytes.TrimSpace(lines[start.Line-1][:start.Column-1])
			after := bytes.TrimSpace(lines[end.Line-1][end.Column-1:])
			body := slices.IndexFunc(bodies, func(b *ast.BlockStmt) bool { return b.Lbrace < c.Pos() && c.Pos() < b.Rbrace })
			out = append(out, annotation{text: text, line: start.Line, body: body, onCode: len(before)+len(after) > 0, group: g})
		}
	}
	return out, nil
}

func statements(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			out = append(out, l)
		}
	}
	return out
}

func ghostFuncNames(anns []annotation, claimsSrc []byte) map[string]bool {
	var lines []string
	for _, a := range anns {
		if a.body < 0 {
			lines = append(lines, statements(a.text)...)
		}
	}
	lines = append(lines, statements(string(claimsSrc))...)
	out := map[string]bool{}
	ghost := false
	for _, l := range lines {
		switch m := annFunc.FindStringSubmatch(l); {
		case l == "ghost":
			ghost = true
		case m != nil:
			if ghost {
				out[m[1]] = true
			}
			ghost = false
		}
	}
	return out
}
