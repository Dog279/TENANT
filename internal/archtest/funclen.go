package archtest

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Function length (CLAUDE.md, rule 4): a function fits on one page,
// funcMaxLines lines of code. testdata/funclen.golden is the ratchet: the
// functions that were longer when the rule came in, each with its length
// then. No other function may pass the limit, a listed one may not pass its
// listed length, and one that is no longer over the limit may not stay
// listed. go test ./internal/archtest -update lowers the list to what the
// tree has now; it never raises a length and never adds a function.
//
// What the list does not hold: a listed function that was shortened can grow
// back to its listed length until -update is run, and a length raised by
// hand in the file is for review to catch.
const (
	funcMaxLines  = 60
	funcLenGolden = "testdata/funclen.golden"
)

// longFuncs returns the lines of code of each function longer than max, keyed
// "file:Func" or "file:Type.Method"; a second function of the same name in a
// file is "…#2". A function literal outside any function (a package
// variable's value, or inside one) is measured too, under the variable's
// name.
//
// A line of code is one that is neither blank nor only a // comment, from the
// func keyword to the closing brace. The lines of a table do not count: those
// inside a composite literal after its opening line. A function literal in
// the table is code, and its lines do.
//
// ponytail: lines, not statements. The lines inside a /* */ comment count,
// and several statements written on one line with ';' count as one. Test
// files are not measured.
func longFuncs(root string, files []srcFile, max int) (map[string]int, error) {
	out := map[string]int{}
	for _, f := range files {
		line := func(p token.Pos) int { return f.fset.PositionFor(p, false).Line }
		var lines [][]byte // read for the first function long enough to matter
		seen := map[string]int{}
		names, nodes := bodies(f.ast)
		for i, n := range nodes {
			key := f.rel + ":" + names[i]
			if seen[key]++; seen[key] > 1 {
				key += "#" + strconv.Itoa(seen[key])
			}
			first, last := line(n.Pos()), line(n.End())
			if last-first < max {
				continue
			}
			if lines == nil {
				src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.rel)))
				if err != nil {
					return nil, err
				}
				lines = bytes.Split(src, []byte("\n"))
			}
			table, code := tableLines(line, n), 0
			for l := first; l <= last; l++ {
				if text := bytes.TrimSpace(lines[l-1]); len(text) > 0 && !bytes.HasPrefix(text, []byte("//")) && !table[l] {
					code++
				}
			}
			if code > max {
				out[key] = code
			}
		}
	}
	return out, nil
}

// tableLines marks the lines of n that hold a table and no code: those inside
// a composite literal after its opening line, less the lines of a function
// literal in it.
func tableLines(line func(token.Pos) int, n ast.Node) map[int]bool {
	table := map[int]bool{}
	ast.Inspect(n, func(c ast.Node) bool {
		switch c := c.(type) {
		case *ast.CompositeLit:
			for l := line(c.Lbrace) + 1; l <= line(c.Rbrace); l++ {
				table[l] = true
			}
		case *ast.FuncLit:
			for l := line(c.Pos()); l <= line(c.End()); l++ {
				delete(table, l)
			}
		}
		return true
	})
	return table
}

// bodies lists what longFuncs measures in a file, name beside node: each
// function that has a body, and each function literal in the value of a
// package-level variable, under the variable's name.
func bodies(file *ast.File) (names []string, nodes []ast.Node) {
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				names, nodes = append(names, funcName(d)), append(nodes, d)
			}
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				for i := 0; ok && i < len(vs.Values) && len(vs.Names) > 0; i++ {
					ast.Inspect(vs.Values[i], func(c ast.Node) bool {
						lit, isFunc := c.(*ast.FuncLit)
						if isFunc {
							names, nodes = append(names, vs.Names[0].Name), append(nodes, lit)
						}
						return !isFunc // what is inside a function literal counts for it
					})
				}
			}
		}
	}
	return names, nodes
}

// funcName is Func for a function and Type.Method for a method.
func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	recv, _, _ := strings.Cut(strings.TrimPrefix(types.ExprString(fd.Recv.List[0].Type), "*"), "[")
	return recv + "." + fd.Name.Name
}

// funcLenRatchet holds each long function to its listed length, every other
// function to max, and the list to the functions that are still long.
func funcLenRatchet(allowed, got map[string]int, max int) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(got)) {
		n := got[key]
		switch was, listed := allowed[key]; {
		case !listed:
			out = append(out, fmt.Sprintf("%s is %d lines of code, over the %d-line limit: split it. (A listed function that was renamed or moved keeps its line in internal/archtest/%s under its new name.)", key, n, max, funcLenGolden))
		case n > was:
			out = append(out, fmt.Sprintf("%s grew from %d to %d lines of code; a function over the %d-line limit may only shrink. Put the new code in a function of its own", key, was, n, max))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(allowed)) {
		if _, long := got[key]; !long {
			out = append(out, fmt.Sprintf("%s is listed in internal/archtest/%s and is no longer over the %d-line limit, or is gone: go test ./internal/archtest -update takes it out", key, funcLenGolden, max))
		}
	}
	return out
}

// loweredFuncLens is allowed without the functions that are no longer long,
// and with the rest at their length now when that is shorter.
func loweredFuncLens(allowed, got map[string]int) map[string]int {
	out := map[string]int{}
	for key, was := range allowed {
		if n, ok := got[key]; ok {
			out[key] = min(n, was)
		}
	}
	return out
}

// readFuncLens parses the golden file: "key lines" per line, # for a comment.
func readFuncLens(data []byte) (map[string]int, error) {
	out := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if len(f) != 2 {
			return nil, fmt.Errorf("%s: want \"file:Func lines\", got %q", funcLenGolden, line)
		}
		n, err := strconv.Atoi(f[1])
		if err != nil {
			return nil, fmt.Errorf("%s: %q: %w", funcLenGolden, line, err)
		}
		out[f[0]] = n
	}
	return out, nil
}

// formatFuncLens writes the golden file, sorted by key.
func formatFuncLens(m map[string]int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Functions over %d lines of code when the rule came in, and their length then\n", funcMaxLines)
	b.WriteString("# (internal/archtest/funclen.go). A length only goes down:\n")
	b.WriteString("# go test ./internal/archtest -update lowers this list, and nothing adds to it.\n")
	for _, key := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "%s %d\n", key, m[key])
	}
	return b.Bytes()
}
