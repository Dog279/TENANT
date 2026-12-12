package archtest

import (
	"fmt"
	"go/ast"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Verified cores (docs/VERIFIED-CORES.md, TEN-631). A core is a small Go
// file that holds one security decision and nothing else, written so that the
// Gobra verifier can read it whole: it carries Gobra's header, imports nothing
// Gobra has no stand-in for, and uses no generics. Its specifications sit in
// the file as comments, the claims built on it in a .gobra file beside it, and
// the Proofs job (scripts/proofs.sh, .github/workflows/proofs.yml) checks both
// whenever one of them changes.
//
// A proof says something about the program only while the proven function is
// the one that decides. So a core names what is its alone: the evidence types
// only it makes, and the functions only named callers may use.
type core struct {
	File     string              // the Go file, from the module root: *_core.go
	Claims   string              // the .gobra file of claims beside it
	Evidence []string            // unexported struct types: only File makes a value of one or writes its fields
	Callers  map[string][]string // a function of File: the functions that may name it, and do: in its package as Func or Type.method, elsewhere as dir:Func
}

var cores = []core{
	{
		// A command may be uid 0 in its container only on an engine where
		// that is the account Tenant runs as (the plan's decision D10).
		File:     "internal/sandbox/container_idmap_core.go",
		Claims:   "internal/sandbox/container_idmap_claims.gobra",
		Evidence: []string{"mappedRoot"},
		Callers:  map[string][]string{"proveMappedRoot": {"containerBackend.settleMappedRoot"}},
	},
	{
		// A fleet machine refuses by itself what its own ceiling rules out,
		// and its master is asked about the rest and nothing else.
		File:     "internal/fleet/gate_core.go",
		Claims:   "internal/fleet/gate_claims.gobra",
		Evidence: []string{"forMaster"},
		Callers:  map[string][]string{"leaveToMaster": {"Gate.Confirm"}, "gateAnswer": {"Gate.Confirm"}},
	},
	{
		// The master reads a frame only of a machine fleet.json says is
		// confirmed, and of the calls that refuse a machine its link one
		// tells it, and only a machine that is owed the notice.
		File:    "internal/fleet/refuse_core.go",
		Claims:  "internal/fleet/refuse_claims.gobra",
		Callers: map[string][]string{"frameStep": {"guard.admit"}, "owesNotice": {"link.refuse"}, "refuseStep": {"link.refuse"}},
	},
	{
		// A fleet machine's audit log: the next line keeps the chain only
		// when it names the hash of the line before and the next number.
		File:    "internal/fleet/auditchain_core.go",
		Claims:  "internal/fleet/auditchain_claims.gobra",
		Callers: map[string][]string{"auditStep": {"auditCheck.line"}},
	},
	{
		// The Security log's chain: a record is taken only when the link
		// computed from the link of the record before it is the hash it
		// states. Verify and VerifyBundle both walk it through checker.
		File:   "internal/logs/store/chainwalk_core.go",
		Claims: "internal/logs/store/chainwalk_claims.gobra",
		Callers: map[string][]string{
			"chainStep": {"checker.check"}, "chainFrom": {"checker.record"}, "chainOpen": {"checker.endSource"},
		},
	},
	{
		// The screen tools send a terminal no keys and no text, and of the
		// pointer only a plain left click and the wheel.
		File:    "internal/plugins/desktop/terminal_core.go",
		Claims:  "internal/plugins/desktop/terminal_claims.gobra",
		Callers: map[string][]string{"ruleFor": {"Target.allows"}},
	},
	{
		// The wildcard match behind a tool rule: for a pattern and an action
		// the answer is what '*' and '?' mean. What matchRank does around the
		// answer is not in the proof.
		File:    "internal/approval/glob_core.go",
		Claims:  "internal/approval/glob_claims.gobra",
		Callers: map[string][]string{"globMatch": {"matchRank"}},
	},
	{
		// Only a turn an operator stamped, with no relay, scheduled job or
		// script behind it, has the screen tools; the exec switches of the
		// relay and of scheduled jobs are the only way to what they guard.
		File:    "cmd/tenant/origin_core.go",
		Claims:  "cmd/tenant/origin_claims.gobra",
		Callers: map[string][]string{"screenAllowed": {"operatorTurn"}, "switchAllows": {"discordRelayManager.execLocked", "buildCronRunner"}},
	},
	{
		// A binary is swapped in only on a verdict: a release whose signature
		// verified with a key the build carries, a release's checksums on a
		// build that carries none, or the master's hash under `updates
		// master` (TEN-636). Swap refuses without one; the two drivers of an
		// update ask for it at their swap and nowhere else.
		File:     "internal/selfupdate/verdict_core.go",
		Claims:   "internal/selfupdate/verdict_claims.gobra",
		Evidence: []string{"verdict"},
		Callers: map[string][]string{"Decide": {"cmd/tenant:updateEnv.swapIn", "cmd/tenant:childSwap"},
			"MasterChecks": {"cmd/tenant:childUpdater.checksFor"}},
	},
}

// coreImports is what a core may import: the standard packages Gobra v26.09
// carries a stand-in for. A stand-in holds some functions of its package, not
// all, and the Proofs job is what says whether a call is one of them. fmt is
// not here: its stand-in is empty.
var coreImports = map[string]bool{
	"bytes": true, "encoding/binary": true, "errors": true, "net": true,
	"strconv": true, "strings": true, "sync": true, "time": true,
}

// gobraHeader is the line that marks a file for the verifier. It is put
// together here so that this file does not carry it: gobraTakes is Gobra's own
// test (Config.sourceHasHeader in v26.09), and that test is the marker
// anywhere in a file, in a comment or a string too, not only on line one.
const gobraHeader = "// " + "+gobra"

var gobraTakes = regexp.MustCompile(`//\s*\+gobra`)

// markedFiles lists the files under root that Gobra takes in header mode, and
// for each whether the header is its first line. Gobra reads .go and .gobra
// files and skips tests and testdata; so does this.
func markedFiles(root string) (map[string]bool, error) {
	out := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, "_test.go") || !(strings.HasSuffix(name, ".go") || strings.HasSuffix(name, ".gobra")) {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !gobraTakes.Match(src) {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		first, _, _ := strings.Cut(string(src), "\n")
		out[filepath.ToSlash(rel)] = strings.TrimRight(first, "\r") == gobraHeader
		return nil
	})
	return out, err
}

// coreViolations holds the tree to the convention. files is the parsed tree,
// marked what markedFiles found, and script and workflow the text of
// scripts/proofs.sh and of .github/workflows/proofs.yml.
func coreViolations(cs []core, files []srcFile, marked map[string]bool, script, workflow string) []string {
	var out []string
	say := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	byRel := map[string]*ast.File{}
	for _, f := range files {
		byRel[f.rel] = f.ast
	}
	listed := map[string]bool{}
	dirs := map[string]bool{}
	for _, c := range cs {
		dir := path.Dir(c.File)
		dirs[dir] = true
		for _, name := range []string{c.File, c.Claims} {
			listed[name] = true
			if first, ok := marked[name]; !ok {
				say("%s is listed as a core's file, but it is missing or lacks the header %q: the Proofs job would not read it", name, gobraHeader)
			} else if !first {
				say("%s: the header %q is not its first line", name, gobraHeader)
			}
		}
		if !strings.HasSuffix(c.File, "_core.go") {
			say("%s: a core's Go file is named *_core.go, the name that starts the Proofs job when the file changes", c.File)
		}
		if !strings.HasSuffix(c.Claims, ".gobra") || path.Dir(c.Claims) != dir {
			say("%s: a core's claims are a .gobra file beside %s", c.Claims, c.File)
		}
		f := byRel[c.File]
		if f == nil {
			continue
		}
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); !coreImports[p] {
				say("%s imports %q, which Gobra has no stand-in for (coreImports)", c.File, p)
			}
		}
		if usesGenerics(f) {
			say("%s uses generics, which Gobra does not read", c.File)
		}
		var others []srcFile
		for _, o := range files {
			if path.Dir(o.rel) == dir && o.rel != c.File {
				others = append(others, o)
			}
		}
		for _, typ := range c.Evidence {
			fields, ok := structFields(f, typ)
			switch {
			case !ok:
				say("%s: the evidence type %s is not a struct type declared in it", c.File, typ)
				continue
			case ast.IsExported(typ):
				say("%s: the evidence type %s is exported, so another package could make one", c.File, typ)
				continue
			}
			for _, o := range others {
				for _, v := range forgeries(o.ast, typ, fields) {
					say("%s: %s: only %s may", o.rel, v, c.File)
				}
			}
		}
		out = append(out, callerViolations(c, f, files)...)
	}
	var unlisted []string
	for name := range marked {
		if !listed[name] {
			unlisted = append(unlisted, name)
		}
	}
	sort.Strings(unlisted)
	for _, name := range unlisted {
		say("%s carries the header %q, so Gobra takes it as a file to verify, but it is no listed core (internal/archtest/cores.go)", name, gobraHeader)
	}
	return append(out, proofJobViolations(dirs, script, workflow)...)
}

// callerViolations holds each function of core c that has a list of callers
// to that list. In the core's package a caller is named as it is declared
// (allowed, Type.method). An exported function is held in the rest of the
// tree too, where a caller is named by its directory and then its name
// ("cmd/tenant:childSwap"), and a use is the function's name after the name
// the file imports the core's package as.
func callerViolations(c core, f *ast.File, files []srcFile) []string {
	var out []string
	say := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	dir := path.Dir(c.File)
	fns := make([]string, 0, len(c.Callers))
	for fn := range c.Callers {
		fns = append(fns, fn)
	}
	sort.Strings(fns)
	for _, fn := range fns {
		if !declaresFunc(f, fn) {
			say("%s: %s has a list of callers, but is not a function declared in it", c.File, fn)
			continue
		}
		calls := map[string]bool{}
		for _, o := range files {
			names, prefix := func(d ast.Decl) bool { return namesIdent(d, fn) }, ""
			if od := path.Dir(o.rel); od != dir {
				pkgs := importedAs(o.ast, dir)
				if len(pkgs) == 0 {
					continue
				}
				names = func(d ast.Decl) bool { return namesFrom(d, pkgs, fn) }
				prefix = od + ":"
			} else if o.rel == c.File {
				continue
			}
			for _, decl := range o.ast.Decls {
				if !names(decl) {
					continue
				}
				in := prefix + declName(decl)
				if calls[in] = true; !slices.Contains(c.Callers[fn], in) {
					say("%s: %s names %s, which only %s may outside %s", o.rel, in, fn, strings.Join(c.Callers[fn], ", "), c.File)
				}
			}
		}
		// A listed caller that no longer asks the core decides by itself,
		// and the proof says nothing of what it decides.
		for _, caller := range c.Callers[fn] {
			if !calls[caller] {
				say("%s: %s is listed as a caller of %s and does not name it", c.File, caller, fn)
			}
		}
	}
	return out
}

// importedAs lists every name f imports the package in directory dir of this
// module under ("." for a dot import): a file may import it twice, under two
// names. None when it does not import it. It reads the imports themselves,
// not a map by name: two dot imports share the name ".".
func importedAs(f *ast.File, dir string) []string {
	var out []string
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); strings.HasSuffix(p, "/"+dir) {
			name := path.Base(dir)
			if im.Name != nil {
				name = im.Name.Name
			}
			out = append(out, name)
		}
	}
	return out
}

// namesFrom reports whether d names fn under any of the names its file
// imports fn's package as.
func namesFrom(d ast.Decl, pkgs []string, fn string) bool {
	for _, pkg := range pkgs {
		if pkg == "." && namesIdent(d, fn) || pkg != "." && namesSelector(d, pkg, fn) {
			return true
		}
	}
	return false
}

// namesSelector reports whether n uses pkg.name. A selector of the same name
// on something else, later in n, does not undo one found earlier.
func namesSelector(n ast.Node, pkg, name string) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
			id, ok := sel.X.(*ast.Ident)
			found = found || ok && id.Name == pkg
		}
		return !found
	})
	return found
}

var (
	scriptPackages = regexp.MustCompile(`(?m)^PACKAGES="([^"]*)"\r?$`)
	scriptImage    = regexp.MustCompile(`(?m)^IMAGE="([^"]*)"\r?$`)
	pinnedImage    = regexp.MustCompile(`^[a-z0-9./-]+:v[0-9][0-9.]*@sha256:[0-9a-f]{64}$`)
)

// jobTriggers are the paths whose change starts the Proofs job.
var jobTriggers = []string{"'**/*_core.go'", "'**/*.gobra'", "'scripts/proofs.sh'", "'.github/workflows/proofs.yml'"}

// proofJobViolations holds the proof run to the cores: the script verifies
// each directory that has one and no other, from an image named by a release
// and a digest, and the workflow runs that script whenever a core changes.
func proofJobViolations(dirs map[string]bool, script, workflow string) []string {
	var out []string
	say := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	verified := map[string]bool{}
	if m := scriptPackages.FindStringSubmatch(script); m == nil {
		say(`scripts/proofs.sh has no PACKAGES="..." line`)
	} else {
		for _, p := range strings.Fields(m[1]) {
			verified[p] = true
		}
	}
	var all []string
	for d := range dirs {
		all = append(all, d)
	}
	for d := range verified {
		if !dirs[d] {
			all = append(all, d)
		}
	}
	sort.Strings(all)
	for _, d := range all {
		switch {
		case !verified[d]:
			say("scripts/proofs.sh does not verify %s, which holds a core", d)
		case !dirs[d]:
			say("scripts/proofs.sh verifies %s, which holds no listed core", d)
		}
	}
	if m := scriptImage.FindStringSubmatch(script); m == nil {
		say(`scripts/proofs.sh has no IMAGE="..." line`)
	} else if !pinnedImage.MatchString(m[1]) {
		say("scripts/proofs.sh takes Gobra from %q: the image is named by a release and its digest (name:vNN.NN@sha256:...), never by a tag alone", m[1])
	}
	if !strings.Contains(workflow, "sh scripts/proofs.sh") {
		say(".github/workflows/proofs.yml does not run scripts/proofs.sh")
	}
	for _, p := range jobTriggers {
		if n := strings.Count(workflow, p); n != 2 {
			say(".github/workflows/proofs.yml names the path %s %d times: once for a push and once for a pull request is what starts the job when it changes", p, n)
		}
	}
	return out
}

// usesGenerics reports whether f declares a type or a function with type
// parameters.
func usesGenerics(f *ast.File) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncType:
			found = found || n.TypeParams != nil
		case *ast.TypeSpec:
			found = found || n.TypeParams != nil
		}
		return !found
	})
	return found
}

// structFields returns the field names of the struct type name declared in f.
func structFields(f *ast.File, name string) (map[string]bool, bool) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != name {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return nil, false
			}
			fields := map[string]bool{}
			for _, fl := range st.Fields.List {
				for _, n := range fl.Names {
					fields[n.Name] = true
				}
			}
			return fields, true
		}
	}
	return nil, false
}

func declaresFunc(f *ast.File, name string) bool {
	for _, decl := range f.Decls {
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == name {
			return true
		}
	}
	return false
}

// declName is the function a declaration is, or a name for the rest.
func declName(decl ast.Decl) string {
	fd, ok := decl.(*ast.FuncDecl)
	if !ok {
		return "(package level)"
	}
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	// A method is named with its type: Gate.Confirm is not the package's Confirm.
	t := fd.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return "(method)." + fd.Name.Name
}

// namesIdent reports whether n uses the identifier name. A field or method
// after a dot, the name of a struct field and the key of a literal are other
// things with the same name.
func namesIdent(n ast.Node, name string) bool {
	found := false
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			ast.Inspect(n.X, visit)
			return false
		case *ast.Field:
			ast.Inspect(n.Type, visit)
			return false
		case *ast.KeyValueExpr:
			if _, ok := n.Key.(*ast.Ident); ok {
				ast.Inspect(n.Value, visit)
				return false
			}
		case *ast.Ident:
			found = found || n.Name == name
		}
		return !found
	}
	ast.Inspect(n, visit)
	return found
}

// forgeries lists the places where f makes a value of the evidence type typ,
// keeps one by value, or writes one of its fields. Evidence is only ever a
// pointer the core returned.
//
// ponytail: syntax only. A field of another type with the same name counts as
// a write, and a write through a pointer to a field is not seen.
func forgeries(f *ast.File, typ string, fields map[string]bool) []string {
	var out []string
	is := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == typ
	}
	isOrPoints := func(e ast.Expr) bool {
		if star, ok := e.(*ast.StarExpr); ok {
			e = star.X
		}
		return is(e)
	}
	field := func(e ast.Expr) (string, bool) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || !fields[sel.Sel.Name] {
			return "", false
		}
		return sel.Sel.Name, true
	}
	for _, decl := range f.Decls {
		in := declName(decl)
		say := func(format string, a ...any) { out = append(out, in+" "+fmt.Sprintf(format, a...)) }
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				var elem ast.Expr
				switch t := n.Type.(type) {
				case *ast.ArrayType:
					elem = t.Elt
				case *ast.MapType:
					elem = t.Value
				}
				switch {
				case is(n.Type):
					say("makes a %s value", typ)
				case elem != nil && isOrPoints(elem):
					for _, el := range n.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							el = kv.Value
						}
						if lit, ok := el.(*ast.CompositeLit); ok && lit.Type == nil {
							say("makes a %s value in a list", typ)
						}
					}
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == typ || id.Name == "new" && len(n.Args) == 1 && is(n.Args[0])) {
					say("makes a %s value", typ)
				}
			case *ast.ValueSpec:
				if is(n.Type) {
					say("declares a %s by value, a zero value nobody proved", typ)
				}
			case *ast.Field:
				if is(n.Type) {
					say("holds a %s by value", typ)
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if name, ok := field(lhs); ok {
						say("writes the field %s of a %s", name, typ)
					}
				}
			case *ast.IncDecStmt:
				if name, ok := field(n.X); ok && (n.Tok == token.INC || n.Tok == token.DEC) {
					say("writes the field %s of a %s", name, typ)
				}
			}
			return true
		})
	}
	return out
}
