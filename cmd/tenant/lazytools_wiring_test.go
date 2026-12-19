package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/toolmux"
)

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

func TestLazyTools_EveryRegistryForwardsCoreTools(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	search, core := map[string]token.Position{}, map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			id, ok := recv.(*ast.Ident)
			if !ok {
				continue
			}
			switch {
			case fn.Name.Name == "CoreTools":
				core[id.Name] = true
			case fn.Name.Name == "Search" && isRegistrySearch(fn.Type):
				search[id.Name] = fset.Position(fn.Pos())
			}
		}
	}
	if len(search) < 4 {
		t.Fatalf("found only %d registry types; the scan is looking in the wrong place", len(search))
	}
	for name, pos := range search {
		if !core[name] {
			t.Errorf("%s: %s is a tool registry without CoreTools(); forward the core tools of what it wraps (coreToolsOf)", pos, name)
		}
	}
}

func isRegistrySearch(ft *ast.FuncType) bool {
	var params []string
	for _, f := range ft.Params.List {
		n := max(len(f.Names), 1)
		for range n {
			params = append(params, types.ExprString(f.Type))
		}
	}
	return strings.Join(params, ",") == "context.Context,[]float32,int" &&
		ft.Results != nil && len(ft.Results.List) == 2 && types.ExprString(ft.Results.List[0].Type) == "[]model.ToolSpec"
}

func TestCompositeCoreTools(t *testing.T) {
	spec := func(n string) model.ToolSpec {
		return model.ToolSpec{Name: n, Description: n, Parameters: json.RawMessage(`{}`)}
	}
	shared, local := newToolMux(), newToolMux()
	shared.Add("os", osys.NewDispatcher(nil, osys.Policy{}))
	shared.Add("stub", toolmux.Stub{Specs: []model.ToolSpec{spec("memory_search"), spec("web_search"), spec("wiki_search")}})
	local.Add("stub", toolmux.Stub{Specs: []model.ToolSpec{spec("spawn_agent"), spec("memory_recall"), spec("memory_search"), spec("memory_remember")}})
	var got []string
	for _, s := range (composite{shared: shared, local: local}).CoreTools() {
		got = append(got, s.Name)
	}
	t.Logf("composite core tools: %s", strings.Join(got, ", "))
	want := "memory_recall,memory_search,os_read_file,os_list_dir,os_write_file,os_edit_file,os_exec,os_process,wiki_search"
	if strings.Join(got, ",") != want {
		t.Errorf("composite core = %s, want %s", strings.Join(got, ","), want)
	}
}
