package archtest

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// No function calls itself without a bound on its depth in recursionBound.
func TestRecursionRatchet(t *testing.T) {
	root, _ := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range recursionRatchet(recursionBound, recursive(files)) {
		t.Error(v)
	}
}

// No new goto statement.
func TestGotoRatchet(t *testing.T) {
	root, _ := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range gotoRatchet(gotoAllowed, gotos(files)) {
		t.Error(v)
	}
}

// The bound the "JSON" entries of recursionBound rest on.
func TestJSONNestingIsCapped(t *testing.T) {
	var v any
	deep := strings.Repeat("[", 10_001) + strings.Repeat("]", 10_001)
	if json.Unmarshal([]byte(deep), &v) == nil {
		t.Error("encoding/json decoded a value nested 10,001 deep: the walkers recursionBound lists under JSON need a depth limit of their own")
	}
}

func TestRecursiveOnAFixture(t *testing.T) {
	dir := t.TempDir()
	src := "package p\n\ntype T struct{}\n\n" +
		"func walk(n int) { if n > 0 { walk(n - 1) } }\n" +
		"func (t *T) down(n int) { if n > 0 { t.down(n - 1) } }\n" +
		"func (t *T) other(u *T) { u.other(nil); loop() }\n" + // another value: not seen
		"func loop() { for i := 0; i < 3; i++ {} }\n" +
		"func ping(n int) { pong(n) }\n" +
		"func pong(n int) { func() { peng(n) }() }\n" +
		"func peng(n int) { if n > 0 { ping(n - 1) } }\n" +
		"func (t *T) a() { t.b() }\n" +
		"func (t *T) b() { t.a() }\n" +
		"func (t *T) start() { go t.run() }\n" + // a stack of its own
		"func (t *T) run() { t.start() }\n" +
		"func spawn() { go func() { spawn() }() }\n" +
		// What can stand around the name, and what is worked out before a go statement starts.
		"func par(n int) { if n > 0 { (par)(n - 1) } }\n" +
		"func gen[K any](n int) { if n > 0 { gen[K](n - 1) } }\n" +
		"func arg(n int) int { if n > 0 { go loop2(arg(n - 1)) }; return n }\n" +
		"func loop2(int) {}\n" +
		"func (t *T) expr(n int) { if n > 0 { (*T).expr(t, n-1) } }\n" +
		// A name the function declares for itself is not the package's function.
		"func emit() { run(nil) }\n" +
		"func run(emit func()) { emit() }\n" +
		"func jump() {\n\tgoto end\nend:\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := parseTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := recursive(files)
	want := map[string]string{
		"p.go:walk": "", "p.go:T.down": "",
		"p.go:ping": "pong, peng", "p.go:pong": "peng, ping", "p.go:peng": "ping, pong",
		"p.go:T.a": "T.b", "p.go:T.b": "T.a",
		"p.go:par": "", "p.go:gen": "", "p.go:arg": "", "p.go:T.expr": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("recursive = %v, want %v", got, want)
	}
	if n := gotos(files); !reflect.DeepEqual(n, map[string]int{"p.go": 1}) {
		t.Fatalf("gotos = %v, want one in p.go", n)
	}
	for _, c := range []struct {
		allowed map[string]int
		want    string
	}{
		{map[string]int{"p.go": 1}, ""},
		{nil, "p.go has 1 goto statements, more than its 0"},
		{map[string]int{"p.go": 2}, "from 2 to 1"},
		{map[string]int{"p.go": 1, "gone.go": 1}, "from 1 to 0"},
	} {
		msg := strings.Join(gotoRatchet(c.allowed, gotos(files)), "\n")
		if c.want == "" && msg != "" || !strings.Contains(msg, c.want) {
			t.Errorf("gotoRatchet(%v) = %q, want %q", c.allowed, msg, c.want)
		}
	}
	all := map[string]string{}
	for key := range want {
		all[key] = "n"
	}
	less := maps.Clone(all)
	delete(less, "p.go:pong")
	more := maps.Clone(all)
	more["p.go:gone"] = "x"
	for _, c := range []struct {
		bound map[string]string
		want  string
	}{
		{all, ""},
		{less, "p.go:pong calls itself by way of peng, ping"},
		{map[string]string{}, "p.go:walk calls itself:"},
		{more, "p.go:gone no longer calls itself"},
	} {
		msg := strings.Join(recursionRatchet(c.bound, got), "\n")
		if c.want == "" && msg != "" || !strings.Contains(msg, c.want) {
			t.Errorf("recursionRatchet(%v) = %q, want %q", c.bound, msg, c.want)
		}
	}
}
