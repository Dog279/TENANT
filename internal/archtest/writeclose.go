package archtest

import (
	"fmt"
	"go/ast"
)

func uncheckedCloses(files []srcFile, mod string) []string {
	var out []string
	for _, f := range files {
		imports := importNames(f.ast)
		ast.Inspect(f.ast, func(n ast.Node) bool {
			var body *ast.BlockStmt
			switch fn := n.(type) {
			case *ast.FuncDecl:
				body = fn.Body
			case *ast.FuncLit:
				body = fn.Body
			}
			if body == nil {
				return true
			}
			for _, name := range deferOnlyCloses(body, imports, mod) {
				out = append(out, fmt.Sprintf("%s:%d: %s is opened for writing and only closed by defer, so its last write error is lost: check what %s.Close returns",
					f.rel, f.fset.PositionFor(name.Pos(), false).Line, name.Name, name.Name))
			}
			return true
		})
	}
	return out
}

func deferOnlyCloses(body *ast.BlockStmt, imports map[string]string, mod string) []*ast.Ident {
	opened := map[string]*ast.Ident{}
	deferred, closed := map[string]bool{}, map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			if len(n.Rhs) == 1 && len(n.Lhs) >= 1 && opensForWriting(n.Rhs[0], imports, mod) {
				if id, ok := n.Lhs[0].(*ast.Ident); ok && id.Name != "_" {
					opened[id.Name] = id
				}
			}
		case *ast.DeferStmt:
			if name := closeOf(n.Call); name != "" {
				deferred[name] = true
			}
			return false
		case *ast.CallExpr:
			if name := closeOf(n); name != "" {
				closed[name] = true
			}
		}
		return true
	})
	var out []*ast.Ident
	for name, id := range opened {
		if deferred[name] && !closed[name] {
			out = append(out, id)
		}
	}
	return out
}

func closeOf(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Close" || len(call.Args) != 0 {
		return ""
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func opensForWriting(e ast.Expr, imports map[string]string, mod string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch pkg := imports[id.Name]; {
	case pkg == "os" && (sel.Sel.Name == "Create" || sel.Sel.Name == "CreateTemp"):
		return true
	case pkg == "os" && sel.Sel.Name == "OpenFile" && len(call.Args) >= 2:
		return writes(call.Args[1])
	case pkg == mod+"/internal/fsperm" && sel.Sel.Name == "OpenFile" && len(call.Args) >= 2:
		return writes(call.Args[1])
	}
	return false
}

func writes(flags ast.Expr) bool {
	found := false
	ast.Inspect(flags, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			switch sel.Sel.Name {
			case "O_WRONLY", "O_RDWR", "O_APPEND", "O_CREATE", "O_TRUNC":
				found = true
			}
		}
		return !found
	})
	return found
}
