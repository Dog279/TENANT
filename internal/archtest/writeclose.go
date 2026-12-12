package archtest

import (
	"fmt"
	"go/ast"
)

// Written files (CLAUDE.md, rule 7). A file's last write error can come from
// its Close: the system may hold the bytes until then. errcheck is not asked
// about a deferred Close (scripts/lint.sh), so a function that opens a file
// for writing and only closes it by defer loses that error without a word.
// This finds them: a variable given the file of os.Create or os.CreateTemp,
// or of os.OpenFile or fsperm.OpenFile with a flag that writes, that is closed
// by defer and nowhere else. A deferred Close as the backstop beside a checked one is
// fine.
//
// ponytail: syntax only, and only the shapes above, with the flags written in
// the call. Not seen: flags held in a variable, a file passed to another
// function or a deferred function literal to close, a writer that wraps the
// file and is closed instead, a name used again in an inner scope. A file
// opened read-write only to be locked is reported though it writes nothing.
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

// deferOnlyCloses lists the variables of body (not of the functions written
// inside it) that hold a file opened for writing and are closed only by defer.
func deferOnlyCloses(body *ast.BlockStmt, imports map[string]string, mod string) []*ast.Ident {
	opened := map[string]*ast.Ident{}
	deferred, closed := map[string]bool{}, map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false // its own body, its own count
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

// closeOf is NAME for a call NAME.Close().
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

// opensForWriting reports whether e is os.Create(…) or os.CreateTemp(…), or
// os.OpenFile(…) or fsperm.OpenFile(…) whose flags name a way of writing.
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

// writes reports whether a flags expression names O_WRONLY, O_RDWR, O_APPEND,
// O_CREATE or O_TRUNC.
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
