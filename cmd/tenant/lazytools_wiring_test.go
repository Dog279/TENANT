package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every agent this package builds, and every deps struct or TeamConfig that
// builds agents later, takes config.json's lazy_tools (TEN-687):
// one left out would load tools on demand above 40 tools even when the
// operator set "lazy_tools": false. A source scan, so a new constructor
// that forgets the field fails here.
func TestLazyTools_EveryAgentConfigSetsIt(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			field, ok := lazyCarrier(lit.Type)
			if !ok {
				return true
			}
			seen++
			for _, el := range lit.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if k, ok := kv.Key.(*ast.Ident); ok && k.Name == field {
						return true
					}
				}
			}
			t.Errorf("%s: literal without %s; pass launchLazyTools(c.lc) or the deps' lazyTools", fset.Position(lit.Pos()), field)
			return true
		})
	}
	if seen < 25 {
		t.Fatalf("found only %d agent.Config literals; the scan is looking in the wrong place", seen)
	}
}

// lazyCarrier names the field that carries lazy_tools in a literal of type
// expr: agent.Config itself, and the deps structs and TeamConfig that hand it
// to the agents they build.
func lazyCarrier(expr ast.Expr) (string, bool) {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := t.X.(*ast.Ident); ok && pkg.Name == "agent" && t.Sel.Name == "Config" {
			return "LazyTools", true
		}
	case *ast.Ident:
		switch t.Name {
		case "TeamConfig":
			return "LazyTools", true
		case "cronAgentDeps", "discordAgentDeps", "imessageAgentDeps", "investigator":
			return "lazyTools", true
		}
	}
	return "", false
}
