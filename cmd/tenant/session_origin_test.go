package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"
)

type packageLiteral struct {
	file string
	pos  token.Position
	keys map[string]string
}

func packageLiterals(t *testing.T, typeName string) []packageLiteral {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var found []packageLiteral
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || lit.Type == nil || types.ExprString(lit.Type) != typeName {
				return true
			}
			keys := map[string]string{}
			for _, el := range lit.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					keys[types.ExprString(kv.Key)] = types.ExprString(kv.Value)
				}
			}
			found = append(found, packageLiteral{file: f, pos: fset.Position(lit.Pos()), keys: keys})
			return true
		})
	}
	return found
}

func TestSessionOrigin_EveryArchivingAgentNamesIt(t *testing.T) {
	want := map[string]string{
		"commands.go":      "archive.OriginOperator",
		"serve.go":         "archive.OriginOperator",
		"reviewctl.go":     "archive.OriginOperator",
		"goalctl.go":       "archive.OriginOperator",
		"discordmgr.go":    "archive.OriginRelay",
		"imessagerelay.go": "archive.OriginRelay",
		"team.go":          "archive.OriginSubAgent",
		"cronmgr.go":       "archive.OriginCron",
		"eval.go":          "",
	}
	archiving := 0
	seen := map[string]bool{}
	for _, lit := range packageLiterals(t, "agent.Config") {
		_, archives := lit.keys["Archive"]
		origin, named := lit.keys["Origin"]
		if archives {
			archiving++
		}
		if !archives && !named {
			continue
		}
		seen[lit.file] = true
		expected, listed := want[lit.file]
		if !listed {
			t.Errorf("%s: an agent.Config with an archive or an origin in a file this test does not list; say where its sessions come from", lit.pos)
			continue
		}
		if origin != expected {
			t.Errorf("%s: Origin is %q, want %q", lit.pos, origin, expected)
		}
	}
	if archiving < 18 {
		t.Fatalf("found only %d agent.Config literals with an archive; the scan is looking in the wrong place", archiving)
	}
	for file := range want {
		if !seen[file] {
			t.Errorf("%s: no agent.Config there names an archive or an origin", file)
		}
	}
}

func TestSessionLoad_ServeDropsSessionGrants(t *testing.T) {
	var serve []packageLiteral
	for _, lit := range packageLiterals(t, "agent.Config") {
		if lit.file == "serve.go" {
			serve = append(serve, lit)
		}
	}
	if len(serve) != 1 {
		t.Fatalf("serve.go holds %d agent.Config literals, want 1", len(serve))
	}
	if got := serve[0].keys["OnSessionLoad"]; got != "broker.DropSessionGrants" {
		t.Errorf("%s: OnSessionLoad is %q, want broker.DropSessionGrants: a reopened session must ask for every approval again", serve[0].pos, got)
	}
}
