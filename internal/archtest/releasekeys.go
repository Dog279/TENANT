package archtest

import (
	"go/ast"
	"go/token"
)

func releaseKeyWrites(files []srcFile) []string {
	var out []string
	for _, f := range files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			var lhs []ast.Expr
			switch s := n.(type) {
			case *ast.AssignStmt:
				lhs = s.Lhs
			case *ast.IncDecStmt:
				lhs = []ast.Expr{s.X}
			case *ast.UnaryExpr:
				if s.Op == token.AND {
					lhs = []ast.Expr{s.X}
				}
			}
			for _, e := range lhs {
				if sel, ok := e.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReleaseKeys" {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "version" {
						out = append(out, f.rel+": "+f.fset.Position(sel.Pos()).String())
					}
				}
			}
			return true
		})
	}
	return out
}
