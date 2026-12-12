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

// Annotations (docs/VERIFIED-CORES.md, "What a proof does not say"). Go reads
// a core's "// @" lines and the text between "/*@" and "@*/" as comments.
// Gobra reads them as code, and does not hold them to being harmless: it
// verified the rule matcher with a statement of the function moved into an
// annotation, and with a return written in one, and the program Go builds
// had neither. So the proof says something about that program only while an
// annotation inside a function does nothing a program can see. This holds
// each one to a short list of forms that cannot:
//
//   - a loop's invariant and decreases, an assert, a fold or an unfold;
//   - a statement that begins with ghost, and the closing of its block;
//   - a call of a function that is declared ghost in the core or its claims;
//   - an assignment to a variable an annotation of the same function declared
//     ghost;
//   - on a line of code, only "with NAME" (a range loop's ghost index).
//
// None may hold return, break, continue, goto, defer or go; a block opened in
// one run of annotations closes in it, so none can wrap code; and nowhere in
// a core or its claims is anything taken on trust (assume, inhale, trusted).
//
// ponytail: this reads lines, not Gobra's grammar. A statement spread over
// lines so that a later line begins with none of the forms is refused though
// it is harmless: put it on one line. A function declared without a body is
// taken on trust as well, and is not looked for.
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

// annotation is one annotation comment of a core: its text without the
// marks, where it starts, and whether code shares its line.
type annotation struct {
	text   string
	line   int
	body   int // which function body it is inside, of those Go compiles; -1 for none
	onCode bool
	group  int // which run of comments it belongs to
}

// annotationViolations holds the annotations of one core, and its claims, to
// the forms above. file and claims are names for the messages.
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
	braces := map[int]int{} // by run of comments: blocks opened, less blocks closed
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

// refused says why st may not stand as an annotation inside a function, or ""
// when it may. onCode says code shares its line; ghostFuncs and ghostVars are
// the names it may call and assign to.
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

// ghostVarNames is, for each function body, the variables its annotations
// declare ghost: "ghost NAME :=", "ghost var NAME" and "with NAME".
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

// annotations parses a core and returns its annotation comments in order.
// CRLF line ends, as a Windows checkout has them, are read as LF: Go's
// scanner takes the '\r' out of a comment's text, so with them a comment's
// End() falls short of where it ends in the file.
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

// statements is the lines of an annotation that say something: trimmed, and
// without the blank ones and the comments.
func statements(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			out = append(out, l)
		}
	}
	return out
}

// ghostFuncNames is the functions declared ghost in a core's annotations and
// in its claims: a func line that follows a line of ghost, with only the
// lines of its specification between.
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
