package sandbox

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
				for _, r := range rows {
					if r.inside == 0 && r.count > 0 && uint64(r.outside) != uint64(own) {
						t.Fatalf("rootIsOnly(%v, %d), but a row maps uid 0 to %d as well", rows, own, r.outside)
					}
				}
			}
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

	if user, ok := mappedRootUser(nil); ok || user != "" {
		t.Errorf("no evidence gives the run user %q", user)
	}
	for _, m := range []*mappedRoot{{}, {uid: 0, gid: 5}, {uid: 5, gid: 0}} {
		if user, ok := mappedRootUser(m); ok || user != "" {
			t.Errorf("evidence %+v that names root gives the run user %q", m, user)
		}
	}
}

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
		joined := strings.Join(got, "\x00")
		for _, keep := range []string{"--user\x000:0\x00--cap-drop\x00ALL\x00--security-opt\x00no-new-privileges", "--read-only", ",mode=0700,uid=0,gid=0"} {
			if !strings.Contains(joined, keep) {
				t.Errorf("%s: argv lacks %q: %q", name, keep, got)
			}
		}
		img := slices.Index(got, s.image)
		guard := []string{"sh", "-c", mappedRootGuard, "tenant-mapped-root", "1001", "1002"}
		if img < 0 || len(got) < img+1+len(guard) || !slices.Equal(got[img+1:img+1+len(guard)], guard) {
			t.Fatalf("%s: the container does not start in the guard: %q", name, got)
		}
		if tail, plainTail := got[img+1+len(guard):], want[slices.Index(want, plain.image)+1:]; !slices.Equal(tail, plainTail) {
			t.Errorf("%s: the guard runs %q, want the command as it was: %q", name, tail, plainTail)
		}
		if strings.Contains(strings.Join(want, "\x00"), "tenant-mapped-root") || strings.HasPrefix(userOf(want), "0:") || strings.HasSuffix(userOf(want), ":0") {
			t.Errorf("%s: an ordinary run has a guard or uid 0: %q", name, want)
		}
	}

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

func TestMappedRoot_TheLargestRowDoesNotWrap(t *testing.T) {
	var r idMapRow
	top := ^r.outside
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

func TestMappedRoot_IsSealed(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source to read: %v", err)
	}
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
							id.Name == "mappedRoot":
							report("a mappedRoot value", fn, n.Pos())
						case id.Name == "mappedRootUser", id.Name == "proveMappedRoot", id.Name == "mappedRootArgv":
							report(id.Name, fn, n.Pos())
						}
					}
				case *ast.ValueSpec:
					if isIdent(n.Type, "mappedRoot") {
						report("a mappedRoot value", fn, n.Pos())
					}
				case *ast.Field:
					if isIdent(n.Type, "mappedRoot") {
						report("a mappedRoot value", fn, n.Pos())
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
