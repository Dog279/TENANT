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

func TestSessionTitles_OnlyWhereTheOperatorTalks(t *testing.T) {
	wired := map[string]int{}
	for _, lit := range packageLiterals(t, "agent.Config") {
		if _, ok := lit.keys["TitlesUntil"]; !ok {
			continue
		}
		wired[lit.file]++
		if on := lit.keys["TitlesOn"]; on != "followTitles(c.cfgDir, c.lc)" {
			t.Errorf("%s: TitlesOn is %q, so conversation_titles in config.json does not turn this agent's titles off", lit.pos, on)
		}
		if _, ok := lit.keys["RenderAgents"]; !ok || lit.keys["Origin"] != "archive.OriginOperator" {
			t.Errorf("%s: this agent asks its model for titles; only the main agent of tenant serve and of the terminal app may", lit.pos)
		}
	}
	for _, lit := range packageLiterals(t, "dashChatSessions") {
		if on := lit.keys["titles"]; on != "followTitles(c.cfgDir, c.lc)" {
			t.Errorf("%s: titles is %q, so the list shows the agent's titles with conversation_titles off", lit.pos, on)
		}
	}
	if len(wired) != 2 || wired["serve.go"] != 1 || wired["commands.go"] != 1 {
		t.Errorf("agents that write titles, by file: %v; want one in serve.go and one in commands.go", wired)
	}
}

func TestChatSessions_WiredInServeOnly(t *testing.T) {
	dropsGrants := map[string]bool{}
	for _, lit := range packageLiterals(t, "agent.Config") {
		if _, ok := lit.keys["OnSessionLoad"]; ok {
			dropsGrants[lit.file] = true
		}
	}
	managers, wired := map[string]int{}, map[string]bool{}
	for _, lit := range packageLiterals(t, "dashboardManager") {
		managers[lit.file]++
		if _, ok := lit.keys["chats"]; !ok {
			continue
		}
		wired[lit.file] = true
		if !dropsGrants[lit.file] {
			t.Errorf("%s: chats is set, but no agent.Config in this file sets OnSessionLoad: a reopened session would keep its approvals", lit.pos)
		}
	}
	if managers["serve.go"] != 1 || managers["commands.go"] != 1 {
		t.Fatalf("dashboardManager literals by file: %v; want one in serve.go and one in commands.go", managers)
	}
	if !wired["serve.go"] {
		t.Error("serve.go: the dashboardManager has no chats: tenant serve does not offer earlier conversations")
	}
	if wired["commands.go"] {
		t.Error("commands.go: the dashboardManager has chats: the terminal app's tasks do not pass the dashboard's hold, so it must not offer earlier conversations")
	}
}
