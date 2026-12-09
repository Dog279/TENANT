package sandbox

// container_idmap_test.go holds the rule "a sandboxed command is never root on
// the machine" to what container_idmap_core.go claims, three ways:
//
//   - the claims on outsideID, rootIsOnly and proveMappedRoot are checked for
//     every id map of up to three rows over a small set of numbers, the edges
//     included (TestMappedRoot_ClaimsHoldForEveryMap);
//   - the source of this package is read, and the evidence can be made in one
//     function only, uid 0 spelled in one place only (TestMappedRoot_IsSealed);
//   - whatever a spec holds, an argv with uid 0 or gid 0 in --user carries the
//     evidence and starts in the guard (TestBuildRunArgv_MappedRoot).
//
// What the engine and the kernel then do is not provable here: the guard is
// run for real in container_live_test.go.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The maps real engines print, and what each means for uid 0.
func TestMappedRoot_KnownEngines(t *testing.T) {
	const whole = 4294967295
	for name, tc := range map[string]struct {
		uid, gid       string
		ownUID, ownGID int
		want           bool
	}{
		"rootless Docker, the account itself":      {"0 1001 1\n1 165536 65536", "0 1002 1\n1 165536 65536", 1001, 1002, true},
		"rootless Docker, as the kernel spaces it": {"         0       1000          1\n         1     100000      65536\n", "         0       1000          1\n         1     100000      65536\n", 1000, 1000, true},
		"rootless Docker, another account":         {"0 1001 1\n1 165536 65536", "0 1002 1\n1 165536 65536", 1000, 1000, false},
		"rootless Docker, the gid is not ours":     {"0 1001 1\n1 165536 65536", "0 1002 1\n1 165536 65536", 1001, 1001, false},
		"a Docker Engine run by root":              {"0 0 " + strconv.Itoa(whole), "0 0 " + strconv.Itoa(whole), 1000, 1000, false},
		"a Docker Engine run by root, Tenant root": {"0 0 " + strconv.Itoa(whole), "0 0 " + strconv.Itoa(whole), 0, 0, false},
		"userns-remap":                          {"0 100000 65536", "0 100000 65536", 1000, 1000, false},
		"userns-remap that starts at our uid":   {"0 1000 65536", "0 1000 65536", 1000, 1000, false},
		"a rootless engine run by root":         {"0 0 1\n1 100000 65536", "0 0 1\n1 100000 65536", 0, 0, false},
		"uid 0 is ours, and so is another id":   {"0 1000 1\n1 1000 1", "0 1000 1", 1000, 1000, false},
		"uid 0 is ours, inside a wider row too": {"0 1000 1\n1 900 200", "0 1000 1", 1000, 1000, false},
		"no gid map":                            {"0 1000 1\n1 100000 65536", "", 1000, 1000, false},
		"no uid map":                            {"", "0 1000 1", 1000, 1000, false},
		"Windows (no ids)":                      {"0 1000 1", "0 1000 1", -1, -1, false},
	} {
		uidMap, err := parseIDMap(tc.uid)
		if err != nil {
			t.Fatalf("%s: uid map: %v", name, err)
		}
		gidMap, err := parseIDMap(tc.gid)
		if err != nil {
			t.Fatalf("%s: gid map: %v", name, err)
		}
		root := proveMappedRoot(uidMap, gidMap, tc.ownUID, tc.ownGID)
		if (root != nil) != tc.want {
			t.Errorf("%s: mapped root = %v, want %v", name, root != nil, tc.want)
		}
		if root != nil && (int(root.uid) != tc.ownUID || int(root.gid) != tc.ownGID || root.uid == 0 || root.gid == 0) {
			t.Errorf("%s: the evidence names %d:%d, not Tenant's own %d:%d", name, root.uid, root.gid, tc.ownUID, tc.ownGID)
		}
	}
}

func TestParseIDMap(t *testing.T) {
	rows, err := parseIDMap("         0       1001          1\r\n         1     165536      65536\n\n")
	if err != nil || len(rows) != 2 || rows[0] != (idMapRow{0, 1001, 1}) || rows[1] != (idMapRow{1, 165536, 65536}) {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	for _, bad := range []string{
		"0 1001", "0 1001 1 1", "0 x 1", "0 -1 1", "0 +1 1", "0 01 1", "0 1.0 1", "0 0x10 1",
		"0 4294967296 1", "0 1001 1\nroot", "a b c",
	} {
		if rows, err := parseIDMap(bad); err == nil {
			t.Errorf("%q read as a map: %+v", bad, rows)
		}
	}
	if rows, err := parseIDMap(strings.Repeat("1 1 1\n", maxIDMapRows+1)); err == nil {
		t.Errorf("a map of %d rows was read", len(rows))
	}
}

// Every map of up to three rows over these numbers, against every account:
// the claims written on outsideID, rootIsOnly and proveMappedRoot hold for
// all of them. The numbers are the edges (0, 1, the whole 32-bit range) and
// enough ordinary ones for rows to overlap, touch and miss.
func TestMappedRoot_ClaimsHoldForEveryMap(t *testing.T) {
	insides := []uint32{0, 1, 2}
	outsides := []uint32{0, 1, 2, 5}
	counts := []uint32{0, 1, 2, 3, 4294967295}
	owns := []int{-1, 0, 1, 2, 5, 6}
	ids := []uint64{0, 1, 2, 3, 4, 5, 6, 4294967294}

	var all []idMapRow
	for _, i := range insides {
		for _, o := range outsides {
			for _, c := range counts {
				all = append(all, idMapRow{i, o, c})
			}
		}
	}
	maps, proved := 0, 0
	check := func(rows []idMapRow) {
		maps++
		for _, own := range owns {
			// outsideID: an answer comes from a row that covers the id.
			for _, id := range ids {
				out, ok := outsideID(rows, id)
				if !ok {
					continue
				}
				covered := false
				for _, r := range rows {
					in, n := uint64(r.inside), uint64(r.count)
					covered = covered || (id >= in && id-in < n && out == uint64(r.outside)+(id-in))
				}
				if !covered {
					t.Fatalf("outsideID(%v, %d) = %d from no row", rows, id, out)
				}
			}
			if own >= 0 && rootIsOnly(rows, uint64(own)) {
				if own == 0 {
					t.Fatalf("rootIsOnly(%v, 0): uid 0 on the machine passed", rows)
				}
				if out, ok := outsideID(rows, 0); !ok || out != uint64(own) {
					t.Fatalf("rootIsOnly(%v, %d), but uid 0 inside is %d (%v) outside", rows, own, out, ok)
				}
				for _, id := range ids[1:] {
					if out, ok := outsideID(rows, id); ok && out == uint64(own) {
						t.Fatalf("rootIsOnly(%v, %d), but id %d inside is the account too", rows, own, id)
					}
				}
				// And uid 0 inside is nobody else: no second row gives it another id.
				for _, r := range rows {
					if r.inside == 0 && r.count > 0 && uint64(r.outside) != uint64(own) {
						t.Fatalf("rootIsOnly(%v, %d), but a row maps uid 0 to %d as well", rows, own, r.outside)
					}
				}
			}
			// proveMappedRoot: evidence only for an account that is not root,
			// named as it is, with both maps saying so.
			for _, gidRows := range [][]idMapRow{rows, {{0, 5, 1}}, nil} {
				m := proveMappedRoot(rows, gidRows, own, own)
				if m == nil {
					continue
				}
				proved++
				if own <= 0 || int(m.uid) != own || int(m.gid) != own || !rootIsOnly(rows, uint64(m.uid)) || !rootIsOnly(gidRows, uint64(m.gid)) {
					t.Fatalf("proveMappedRoot(%v, %v, %d, %d) = %+v", rows, gidRows, own, own, m)
				}
				if user, ok := mappedRootUser(m); !ok || user != rootUser {
					t.Fatalf("evidence %+v gives the run user %q, %v", m, user, ok)
				}
			}
		}
	}
	check(nil)
	for _, a := range all {
		check([]idMapRow{a})
		for _, b := range all {
			check([]idMapRow{a, b})
			for _, c := range all {
				check([]idMapRow{a, b, c})
			}
		}
	}
	if proved == 0 {
		t.Fatal("no map gave a mapped root: the check checks nothing")
	}
	t.Logf("%d maps, %d of them with a mapped root for some account", maps, proved)

	// Without evidence there is no uid 0, whatever is asked.
	if user, ok := mappedRootUser(nil); ok || user != "" {
		t.Errorf("no evidence gives the run user %q", user)
	}
	for _, m := range []*mappedRoot{{}, {uid: 0, gid: 5}, {uid: 5, gid: 0}} {
		if user, ok := mappedRootUser(m); ok || user != "" {
			t.Errorf("evidence %+v that names root gives the run user %q", m, user)
		}
	}
}

// uid 0 reaches --user only with the evidence, and then the container starts
// in the guard, with the account's ids, before anything of the command's.
func TestBuildRunArgv_MappedRoot(t *testing.T) {
	root := proveMappedRoot([]idMapRow{{0, 1001, 1}, {1, 165536, 65536}}, []idMapRow{{0, 1002, 1}, {1, 165536, 65536}}, 1001, 1002)
	if root == nil {
		t.Fatal("no mapped root from a rootless engine's maps")
	}
	userOf := func(argv []string) string {
		i := slices.Index(argv, "--user")
		if i < 0 || i+1 >= len(argv) || slices.Index(argv[i+1:], "--user") >= 0 {
			t.Fatalf("argv has not exactly one --user: %q", argv)
		}
		return argv[i+1]
	}

	for name, shape := range map[string]func(*containerSpec){
		"a command":           func(*containerSpec) {},
		"a command, no clock": func(s *containerSpec) { s.limits.Wall = 0 },
		"a supervised job": func(s *containerSpec) {
			s.supervisor = []string{"anchor", "5", "3"}
			s.supervisorFile = mount{host: "/cache/supervisor", ctr: supervisorInContainer, ro: true}
		},
		"a supervised program": func(s *containerSpec) {
			s.supervisor = []string{"anchor", "5", "3"}
			s.supervisorFile = mount{host: "/cache/supervisor", ctr: supervisorInContainer, ro: true}
			s.argv = []string{"python3", "-c", "print(1)"}
		},
	} {
		plain := sampleSpec()
		shape(&plain)
		want, err := buildRunArgv(plain)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s := plain
		s.root = root
		got, err := buildRunArgv(s)
		if err != nil {
			t.Fatalf("%s as the mapped root: %v", name, err)
		}
		if userOf(got) != "0:0" {
			t.Errorf("%s: --user %q, want 0:0", name, userOf(got))
		}
		// The same hardening as any other run: nothing is traded for uid 0.
		joined := strings.Join(got, "\x00")
		for _, keep := range []string{"--user\x000:0\x00--cap-drop\x00ALL\x00--security-opt\x00no-new-privileges", "--read-only", ",mode=0700,uid=0,gid=0"} {
			if !strings.Contains(joined, keep) {
				t.Errorf("%s: argv lacks %q: %q", name, keep, got)
			}
		}
		// After the image: the guard, the account's ids, then exactly the
		// command an ordinary run would have had.
		img := slices.Index(got, s.image)
		guard := []string{"sh", "-c", mappedRootGuard, "tenant-mapped-root", "1001", "1002"}
		if img < 0 || len(got) < img+1+len(guard) || !slices.Equal(got[img+1:img+1+len(guard)], guard) {
			t.Fatalf("%s: the container does not start in the guard: %q", name, got)
		}
		if tail, plainTail := got[img+1+len(guard):], want[slices.Index(want, plain.image)+1:]; !slices.Equal(tail, plainTail) {
			t.Errorf("%s: the guard runs %q, want the command as it was: %q", name, tail, plainTail)
		}
		// An ordinary run has no guard, and no uid 0.
		if strings.Contains(strings.Join(want, "\x00"), "tenant-mapped-root") || strings.HasPrefix(userOf(want), "0:") || strings.HasSuffix(userOf(want), ":0") {
			t.Errorf("%s: an ordinary run has a guard or uid 0: %q", name, want)
		}
	}

	// No spelling of root gets there without the evidence, and the evidence
	// does not ride beside another run user or name root itself.
	for name, s := range map[string]func(*containerSpec){
		"uid 0 as a run user":            func(s *containerSpec) { s.user = "0:0" },
		"evidence beside a run user":     func(s *containerSpec) { s.user, s.root = "1001:1002", root },
		"evidence beside uid 0":          func(s *containerSpec) { s.user, s.root = "0:0", root },
		"evidence that names uid 0":      func(s *containerSpec) { s.root = &mappedRoot{uid: 0, gid: 1002} },
		"evidence that names gid 0":      func(s *containerSpec) { s.root = &mappedRoot{uid: 1001, gid: 0} },
		"evidence that names nobody":     func(s *containerSpec) { s.root = &mappedRoot{} },
		"id files without any run user":  func(s *containerSpec) { s.idFiles = []mount{{host: "/c/passwd", ctr: passwdInContainer, ro: true}} },
		"a writable passwd for the root": func(s *containerSpec) { s.root, s.idFiles = root, []mount{{host: "/c/passwd", ctr: passwdInContainer}} },
	} {
		spec := sampleSpec()
		s(&spec)
		if argv, err := buildRunArgv(spec); err == nil {
			t.Errorf("%s was accepted: %q", name, argv)
		}
	}

	// The guard refuses by default: the command is its last word, after `exec`,
	// and every test before it is joined by `&&`, so one that fails, or a map
	// that cannot be read, reaches the refusal.
	tests, tail, ok := strings.Cut(mappedRootGuard, " || ")
	if !ok || !strings.HasSuffix(tail, `exit 126; }; shift 2; exec "$@"`) || strings.Count(mappedRootGuard, "exec") != 1 {
		t.Fatalf("the guard does not end in its refusal and then the command: %q", mappedRootGuard)
	}
	for _, want := range []string{
		`read -r i o n </proc/self/uid_map && [ "$i" = 0 ] && [ "$o" = "$1" ] && [ "$n" = 1 ]`,
		`read -r i o n </proc/self/gid_map && [ "$i" = 0 ] && [ "$o" = "$2" ] && [ "$n" = 1 ]`,
	} {
		if !strings.Contains(tests, want) {
			t.Errorf("the guard does not test %q: %q", want, tests)
		}
	}
	if strings.Contains(tests, "||") || strings.Contains(tests, ";") {
		t.Errorf("a test of the guard can be skipped: %q", tests)
	}
}

// The largest number a row can hold does not make a second id the account
// (TEN-645). The fields hold 32 bits and outsideID adds in 64, so the sum has
// room. With 64-bit fields this map passed rootIsOnly while the sum for id 1006
// wrapped round to the account: the claim on rootIsOnly was false for it, and
// the bounded test above never tried a number that large. The Gobra proof
// (docs/VERIFIED-CORES.md) covers every value; this is the one that failed.
func TestMappedRoot_TheLargestRowDoesNotWrap(t *testing.T) {
	var r idMapRow
	top := ^r.outside // the largest value the field's type holds
	const own = 1000
	rows := []idMapRow{{0, own, 1}, {5, top, 2000}}
	if !rootIsOnly(rows, own) {
		t.Fatalf("rootIsOnly(%v, %d) = false: the second row starts far above the account", rows, own)
	}
	if out, ok := outsideID(rows, 0); !ok || out != own {
		t.Fatalf("outsideID(%v, 0) = %d, %v, want the account", rows, out, ok)
	}
	for id := uint64(1); id < 2100; id++ {
		out, ok := outsideID(rows, id)
		if ok && out == own {
			t.Fatalf("rootIsOnly(%v, %d), but id %d inside is the account too", rows, own, id)
		}
		if covered := id >= 5 && id < 2005; ok != covered {
			t.Fatalf("outsideID(%v, %d) = %d, %v, want an answer: %v", rows, id, out, ok, covered)
		}
		if ok && out-uint64(top) != id-5 {
			t.Fatalf("outsideID(%v, %d) = %d, want %d ids above %d", rows, id, out, id-5, top)
		}
	}
	if m := proveMappedRoot(rows, rows, own, own); m == nil {
		t.Fatalf("proveMappedRoot(%v) = nil for account %d", rows, own)
	}
}

// The evidence is made in one function, and uid 0 is spelled in one place.
// This reads the package's own source (tests aside), so a later change that
// makes a mappedRoot somewhere else, writes its fields, or types "0:0" into an
// argv fails here, whatever its tests say.
func TestMappedRoot_IsSealed(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source to read: %v", err)
	}
	// Who may name what. Everything else in the package may not.
	allowed := map[string][]string{
		"a mappedRoot value":      {"proveMappedRoot"},
		"rootUser":                {"mappedRootUser", "summary", "grantedRun", "confinement"},
		"mappedRootUser":          {"ids"},
		"proveMappedRoot":         {"settleMappedRoot"},
		"mappedRootArgv":          {"buildRunArgv"},
		"a write to .uid or .gid": {},
	}
	seen := map[string]int{}
	report := func(what, fn string, pos token.Pos) {
		seen[what]++
		if !slices.Contains(allowed[what], fn) {
			t.Errorf("%s: %s in %s, which is not one of %q", fset.Position(pos), what, fn, allowed[what])
		}
	}
	literals := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if imp.Path.Value == `"unsafe"` && (name == "container_idmap.go" || name == "container_idmap_core.go") {
				t.Errorf("%s imports unsafe", name)
			}
		}
		for _, decl := range f.Decls {
			fn := "(package level)"
			if d, ok := decl.(*ast.FuncDecl); ok {
				fn = d.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if id, ok := n.Type.(*ast.Ident); ok && id.Name == "mappedRoot" {
						report("a mappedRoot value", fn, n.Pos())
					}
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok {
						switch {
						case id.Name == "new" && len(n.Args) == 1 && isIdent(n.Args[0], "mappedRoot"),
							id.Name == "mappedRoot": // new(mappedRoot), or a conversion to it
							report("a mappedRoot value", fn, n.Pos())
						case id.Name == "mappedRootUser", id.Name == "proveMappedRoot", id.Name == "mappedRootArgv":
							report(id.Name, fn, n.Pos())
						}
					}
				case *ast.ValueSpec:
					// A variable of the struct type itself is a zero value nobody
					// proved. Only pointers from the maker are passed around.
					if isIdent(n.Type, "mappedRoot") {
						report("a mappedRoot value", fn, n.Pos())
					}
				case *ast.Field:
					if isIdent(n.Type, "mappedRoot") {
						report("a mappedRoot value", fn, n.Pos()) // a field or parameter that holds one by value
					}
				case *ast.AssignStmt:
					for _, lhs := range n.Lhs {
						if sel, ok := lhs.(*ast.SelectorExpr); ok && (sel.Sel.Name == "uid" || sel.Sel.Name == "gid") {
							report("a write to .uid or .gid", fn, n.Pos())
						}
					}
				case *ast.IncDecStmt:
					if sel, ok := n.X.(*ast.SelectorExpr); ok && (sel.Sel.Name == "uid" || sel.Sel.Name == "gid") {
						report("a write to .uid or .gid", fn, n.Pos())
					}
				case *ast.Ident:
					if n.Name == "rootUser" && fn != "(package level)" {
						report("rootUser", fn, n.Pos())
					}
				case *ast.BasicLit:
					if n.Kind == token.STRING {
						if s, err := strconv.Unquote(n.Value); err == nil && (s == "0:0" || strings.Contains(s, "--user") && strings.Contains(s, "0:0")) {
							literals++
							if fn != "(package level)" || name != "container_idmap.go" {
								t.Errorf("%s: uid 0 is spelled out as a run user in %s", fset.Position(n.Pos()), fn)
							}
						}
					}
				}
				return true
			})
		}
	}
	if literals != 1 {
		t.Errorf("uid 0 is spelled as a run user %d times in the package, want once (rootUser)", literals)
	}
	// The scan found what it guards: a rule that matches nothing proves nothing.
	for _, what := range []string{"a mappedRoot value", "rootUser", "mappedRootUser", "proveMappedRoot", "mappedRootArgv"} {
		if seen[what] == 0 {
			t.Errorf("the scan found no %s at all", what)
		}
	}
	if seen["a mappedRoot value"] != 1 {
		t.Errorf("a mappedRoot is made in %d places, want one", seen["a mappedRoot value"])
	}
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
