package archtest

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// No new function over the limit, and no listed one longer than it was.
func TestFunctionLengthRatchet(t *testing.T) {
	root, _ := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := longFuncs(root, files, funcMaxLines)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(funcLenGolden)
	if err != nil {
		t.Fatal(err) // a list that is gone is not written again: bring it back from git
	}
	allowed, err := readFuncLens(data)
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		allowed = loweredFuncLens(allowed, got)
		if err := os.WriteFile(funcLenGolden, formatFuncLens(allowed), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range funcLenRatchet(allowed, got, funcMaxLines) {
		t.Error(v)
	}
}

func TestLongFuncsOnAFixture(t *testing.T) {
	dir := t.TempDir()
	src := "package p\n\ntype T[K any] struct{}\n\nfunc short() {}\n\n" +
		"func (t *T[K]) long() {\n\t// a comment\n\n\ta := 1\n\t_ = a\n}\n\n" +
		"var seam, other = func() {\n\ta := 1\n\t_ = a\n\t_ = a\n}, 3\n\n" +
		// A table is one line, however long; a function in it is code.
		"func table() []int {\n\treturn []int{\n\t\t1,\n\t\t2,\n\t\t3,\n\t\t4,\n\t\t5,\n\t}\n}\n\n" +
		"var rows = []struct{ run func() }{\n\t{run: func() {\n\t\ta := 1\n\t\t_ = a\n\t\t_ = a\n\t}},\n\t{run: nil},\n\t{run: nil},\n\t{run: nil},\n}\n\n" +
		"func init() {}\n\nfunc init() {\n\ta := 1\n\t_ = a\n\t_ = a\n\t_ = a\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := parseTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := longFuncs(dir, files, 3)
	if err != nil {
		t.Fatal(err)
	}
	const key = "p.go:T.long"
	if want := map[string]int{key: 4, "p.go:seam": 5, "p.go:rows": 5, "p.go:init#2": 6}; !reflect.DeepEqual(got, want) {
		t.Fatalf("longFuncs = %v, want %v", got, want)
	}
	got = map[string]int{key: 4} // the cases below are about one function
	for _, c := range []struct {
		allowed map[string]int
		want    string
		lowered map[string]int
	}{
		{map[string]int{key: 4}, "", map[string]int{key: 4}},
		{map[string]int{key: 9}, "", map[string]int{key: 4}},
		{map[string]int{key: 9, "gone.go:f": 70}, "gone.go:f is listed", map[string]int{key: 4}},
		{map[string]int{key: 3}, "grew from 3 to 4", map[string]int{key: 3}},
		{nil, "over the 3-line limit", map[string]int{}},
	} {
		msg := strings.Join(funcLenRatchet(c.allowed, got, 3), "\n")
		if c.want == "" && msg != "" || !strings.Contains(msg, c.want) {
			t.Errorf("funcLenRatchet(%v) = %q, want %q", c.allowed, msg, c.want)
		}
		if l := loweredFuncLens(c.allowed, got); !reflect.DeepEqual(l, c.lowered) {
			t.Errorf("loweredFuncLens(%v) = %v, want %v", c.allowed, l, c.lowered)
		}
		back, err := readFuncLens(formatFuncLens(c.lowered))
		if err != nil || !reflect.DeepEqual(back, c.lowered) {
			t.Errorf("readFuncLens(formatFuncLens(%v)) = %v, %v", c.lowered, back, err)
		}
	}
}
