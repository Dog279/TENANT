package archtest

import (
	"go/ast"
	"path"
	"sort"
	"testing"
)

// A tool dispatcher that wraps another one passes on the question "would you
// refuse this call?" (agent.ToolRefuser), or the agent it is handed to never
// hears the tool's answer and asks the operator about a call that was going
// to be refused anyway. That happened: the main agents are handed a retry
// decorator, which had no Refuses, so the question reached the screen tools
// only for helpers (TEN-653). The rule is by shape, so that the next wrapper
// is held to it without anybody remembering: a struct type with a Dispatch
// method and a field that is an agent.ToolDispatcher has a Refuses method.
func TestADispatcherThatWrapsAnotherPassesOnWhatItRefuses(t *testing.T) {
	root, _ := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	wraps, found := dispatcherWrappers(files)
	for _, w := range wraps {
		if _, ok := notWrappers[w]; ok {
			continue
		}
		t.Errorf("%s holds another tool dispatcher and has no Refuses method: add one that passes the question on with agent.Refusal, or say in notWrappers why no call passes through it", w)
	}
	for w := range notWrappers {
		if !found[w] {
			t.Errorf("notWrappers lists %s, which is no longer a dispatcher that holds another: take it off the list", w)
		}
	}
	// The rule finds the wrappers that exist, or it is checking nothing.
	for _, want := range []string{"internal/agent.RetryDecorator", "cmd/tenant.readCommsDispatcher", "cmd/tenant.discordRoutingDispatcher"} {
		if !found[want] {
			t.Errorf("%s was not recognised as a dispatcher that wraps another: the rule no longer sees what it is for", want)
		}
	}
}

// notWrappers are the dispatchers that hold another one and pass no call
// through to it, each with the reason.
var notWrappers = map[string]string{
	"cmd/tenant.fleetToolPlugin": "runs the fleet_* tools itself; the dispatcher it holds is the master's own tools, used for the local end of fleet_copy",
}

// dispatcherWrappers lists, as "dir.Type", the wrapping dispatchers among
// files that have no Refuses method, and every wrapping dispatcher it saw.
func dispatcherWrappers(files []srcFile) (missing []string, found map[string]bool) {
	holds := map[string]bool{}              // dir.Type: a struct with a ToolDispatcher field
	methods := map[string]map[string]bool{} // dir.Type: its methods
	for _, f := range files {
		dir := path.Dir(f.rel)
		for _, decl := range f.ast.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, field := range st.Fields.List {
						if isToolDispatcher(field.Type) {
							holds[dir+"."+ts.Name.Name] = true
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 {
					continue
				}
				recv := d.Recv.List[0].Type
				if star, ok := recv.(*ast.StarExpr); ok {
					recv = star.X
				}
				id, ok := recv.(*ast.Ident)
				if !ok {
					continue
				}
				key := dir + "." + id.Name
				if methods[key] == nil {
					methods[key] = map[string]bool{}
				}
				methods[key][d.Name.Name] = true
			}
		}
	}
	found = map[string]bool{}
	for key := range holds {
		if !methods[key]["Dispatch"] {
			continue
		}
		found[key] = true
		if !methods[key]["Refuses"] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return missing, found
}

// isToolDispatcher reports whether a field's type is the agent package's
// ToolDispatcher, as written inside that package or outside it.
func isToolDispatcher(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name == "ToolDispatcher"
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)
		return ok && x.Name == "agent" && t.Sel.Name == "ToolDispatcher"
	}
	return false
}
