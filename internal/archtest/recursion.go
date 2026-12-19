package archtest

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"path"
	"slices"
	"strings"
)

var recursionBound = map[string]string{
	"cmd/tenant/logsecrets.go:addSecretJSON":     "JSON; a document inside a string doubles its escaping at each level, so those levels are few",
	"internal/agent/infoflow.go:walkJSONStrings": "JSON: tool arguments after json.Unmarshal",
	"internal/config/audit.go:diffValue":         "JSON: config.json after json.Unmarshal",
	"internal/fleet/store.go:uniqueKeys":         "JSON: decodeStrict runs Decode on the same bytes first",
	"internal/model/schema_minify.go:minifyNode": "JSON: a tool's schema after json.Unmarshal",
	"internal/plugins/gsuite/gmail.go:walkParts": "JSON: the Gmail API's reply, decoded by encoding/json",
	"internal/privacy/archive.go:walkStrings":    "JSON: one log line after json.Unmarshal",

	"internal/attach/attach.go:normalize":                     "once: the second call is on the JPEG sips made of a HEIC or WebP image",
	"internal/fleet/shadow/hash.go:hashValue":                 "once: the default case passes a string",
	"internal/plugins/osys/classify.go:selfRuns":              "its depth argument, 8",
	"internal/fsperm/repair_unix.go:repairFD":                 "the depth of the folders under the one repaired; each level holds a descriptor open, so the process's descriptor limit (tens of thousands) is the ceiling",
	"internal/dashboard/ssr_logs.go:tidy":                     "the log catalog's groups, a table in the code, three deep",
	"internal/logs/slog.go:addAttr":                           "the groups this program's own log calls nest",
	"reference/logging/tenantlog.go:addAttr":                  "the groups the caller's own log calls nest",
	"internal/archtest/coverage.go:warnLevel":                 "an expression in this module's own source",
	"internal/tui/cmd_setup.go:model.advanceConfigureSession": "not on the stack: a picker calls it for the next field on a later key press",
	"internal/tui/components.go:model.formNext":               "not on the stack: a picker or prompt calls it for the next field on a later key press",

	"internal/logs/hub.go:Hub.appendLocked":                    "once: appendLocked asks for the source with native false, and only native true reads the tail",
	"internal/logs/hub.go:Hub.sourceLocked":                    "once: as appendLocked",
	"internal/logs/hub.go:Hub.tailReadLocked":                  "once: as appendLocked",
	"internal/logs/store/store.go:Store.Commit":                "once: the batch commitWithoutSecurity hands back holds no security record",
	"internal/logs/store/store.go:Store.commitWithoutSecurity": "once: as Commit",
	"internal/plugins/osys/classify.go:selfCommand":            "its depth argument, 8",
	"internal/plugins/osys/classify.go:selfStart":              "it hands selfRuns the last depth, 8",

	"internal/tui/routewizard.go:model.routeApplyPolicyCmd":   "not on the stack: a picker calls it on a later key press",
	"internal/tui/routewizard.go:model.routeComplexityPicker": "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/routewizard.go:model.routeModePicker":       "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/routewizard.go:model.routeOffloadPicker":    "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/routewizard.go:model.routePolicyMenu":       "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/routewizard.go:model.routePolicyStep":       "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/routewizard.go:model.routeStickyPicker":     "not on the stack: as routeApplyPolicyCmd",
	"internal/tui/setupmenu.go:model.setupPickDashboard":      "not on the stack: a picker calls it on a later key press",
	"internal/tui/setupmenu.go:model.startSetupMenu":          "not on the stack: as setupPickDashboard",

	"internal/tui/markdown.go:mdRenderer.block":      "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/tui/markdown.go:mdRenderer.blocks":     "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/tui/markdown.go:mdRenderer.inline":     "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/tui/markdown.go:mdRenderer.inlines":    "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/tui/markdown.go:mdRenderer.itemBlocks": "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/tui/markdown.go:mdRenderer.list":       "Markdown: md.Parse hands on no tree deeper than 200 levels",

	"internal/md/goldmark/ast/ast.go:dumpValue":                         "debug output only (Node.Dump, which nothing in Tenant calls): how deep one node's attribute values nest",
	"internal/md/goldmark/ast/ast.go:walkHelper":                        "Markdown: about 2,100 levels while the parser builds a tree (its three limits added up), 200 once md.Parse hands it on",
	"internal/md/goldmark/parser/parser.go:parser.walkBlock":            "Markdown: quotes and lists nest parser.MaxBlockNesting deep and no deeper, a list's items one more",
	"internal/md/goldmark/renderer/html/html.go:commonMark.renderTexts": "Markdown: md.Parse hands on no tree deeper than 200 levels",
	"internal/md/goldmark/text/value_v1.go:ParseAttributeValue":         "not built: only with the goldmark_v1_attribute tag, which no build of Tenant sets; then as deep as one attribute's value nests",
	"internal/md/goldmark/text/value_v1.go:parseAttributeArray":         "not built: as ParseAttributeValue",
	"internal/md/goldmark/text/value_v1.go:parseAttributeMap":           "not built: as ParseAttributeValue",
	"internal/md/goldmark/testutil/testutil.go:simpleDiffAux":           "test helper: the lines of two short texts",
}

type decl struct {
	key   string
	calls []string
}

func recursive(files []srcFile) map[string]string {
	pkgs := map[string]map[string][]*decl{}
	for _, f := range files {
		dir := path.Dir(f.rel)
		if pkgs[dir] == nil {
			pkgs[dir] = map[string][]*decl{}
		}
		for _, d := range f.ast.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				name := funcName(fd)
				pkgs[dir][name] = append(pkgs[dir][name], &decl{f.rel + ":" + name, callsOf(fd)})
			}
		}
	}
	out := map[string]string{}
	for _, byName := range pkgs {
		for _, ds := range byName {
			for _, d := range ds {
				if via, ok := comesBack(byName, d); ok {
					out[d.key] = via
				}
			}
		}
	}
	return out
}

func callsOf(fd *ast.FuncDecl) []string {
	recv, typ := "", ""
	if fd.Recv != nil && len(fd.Recv.List) > 0 {
		typ, _, _ = strings.Cut(funcName(fd), ".")
		if names := fd.Recv.List[0].Names; len(names) > 0 {
			recv = names[0].Name
		}
	}
	own := locals(fd)
	var out []string
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			for _, arg := range n.Call.Args {
				ast.Inspect(arg, visit)
			}
			return false
		case *ast.CallExpr:
			switch fun := bare(n.Fun).(type) {
			case *ast.Ident:
				if !own[fun.Name] {
					out = append(out, fun.Name)
				}
			case *ast.SelectorExpr:
				if x, ok := bare(fun.X).(*ast.Ident); ok && typ != "" && (x.Name == recv || x.Name == typ) {
					out = append(out, typ+"."+fun.Sel.Name)
				}
			}
		}
		return true
	}
	ast.Inspect(fd.Body, visit)
	return out
}

func bare(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		default:
			return e
		}
	}
}

func locals(fd *ast.FuncDecl) map[string]bool {
	out := map[string]bool{}
	fields := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, f := range fl.List {
			for _, name := range f.Names {
				out[name.Name] = true
			}
		}
	}
	defined := func(exprs ...ast.Expr) {
		for _, e := range exprs {
			if id, ok := e.(*ast.Ident); ok {
				out[id.Name] = true
			}
		}
	}
	fields(fd.Type.Params)
	fields(fd.Type.Results)
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				defined(n.Lhs...)
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				defined(n.Key, n.Value)
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				out[name.Name] = true
			}
		case *ast.FuncLit:
			fields(n.Type.Params)
			fields(n.Type.Results)
		}
		return true
	})
	return out
}

func comesBack(byName map[string][]*decl, start *decl) (string, bool) {
	calledBy := map[*decl]*decl{}
	for queue := []*decl{start}; len(queue) > 0; queue = queue[1:] {
		d := queue[0]
		for _, name := range d.calls {
			for _, c := range byName[name] {
				if c == start {
					var via []string
					for x := d; x != start; x = calledBy[x] {
						_, fn, _ := strings.Cut(x.key, ":")
						via = append(via, fn)
					}
					slices.Reverse(via)
					return strings.Join(via, ", "), true
				}
				if _, seen := calledBy[c]; !seen {
					calledBy[c] = d
					queue = append(queue, c)
				}
			}
		}
	}
	return "", false
}

func recursionRatchet(bound, got map[string]string) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(got)) {
		if bound[key] != "" {
			continue
		}
		how := "calls itself"
		if got[key] != "" {
			how = "calls itself by way of " + got[key]
		}
		out = append(out, fmt.Sprintf("%s %s: write it as a loop, or list it in recursionBound, internal/archtest/recursion.go, with what bounds its depth", key, how))
	}
	for _, key := range slices.Sorted(maps.Keys(bound)) {
		if _, ok := got[key]; !ok {
			out = append(out, fmt.Sprintf("%s no longer calls itself; take it out of recursionBound, internal/archtest/recursion.go", key))
		}
	}
	return out
}

var gotoAllowed = map[string]int{
	"internal/md/goldmark/parser/code_span.go": 1,
	"internal/md/goldmark/parser/parser.go":    5,
	"internal/plugins/mcpremote/fetcher.go":    1,
}

func gotos(files []srcFile) map[string]int {
	out := map[string]int{}
	for _, f := range files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			if b, ok := n.(*ast.BranchStmt); ok && b.Tok == token.GOTO {
				out[f.rel]++
			}
			return true
		})
	}
	return out
}

func gotoRatchet(allowed, got map[string]int) []string {
	var out []string
	for _, file := range slices.Sorted(maps.Keys(got)) {
		if n, max := got[file], allowed[file]; n > max {
			out = append(out, fmt.Sprintf("%s has %d goto statements, more than its %d: write the jump as a loop, a function or a labelled break", file, n, max))
		}
	}
	for _, file := range slices.Sorted(maps.Keys(allowed)) {
		if n, max := got[file], allowed[file]; n < max {
			out = append(out, fmt.Sprintf("%s now has %d goto statements; lower its count in gotoAllowed, internal/archtest/recursion.go, from %d to %d", file, n, max, n))
		}
	}
	return out
}
