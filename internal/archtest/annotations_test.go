package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// In every core, an annotation inside a function does nothing a program can
// see, and nothing is taken on trust.
func TestCoreAnnotations(t *testing.T) {
	root, _ := moduleRoot(t)
	for _, c := range cores {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.File)))
		if err != nil {
			t.Fatal(err)
		}
		claims, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Claims)))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range annotationViolations(c.File, src, c.Claims, claims) {
			t.Error(v)
		}
	}
}

// annotated is a core in small that uses every form an annotation may take.
const annotated = `package p

/*@
ghost
decreases
func lemma(n int) {
	if n > 0 {
		return
	}
}
@*/

// @ ensures r == n
// @ decreases
func f(rows []int, n int) (r int) {
	// @ ghost at := -1
	// @ invariant 0 <= i0
	// @ decreases len(rows) - i0
	for _, x := range rows /*@ with i0 @*/ {
		// @ at = i0
		_ = x
	}
	/*@
	ghost if n > 0 {
		lemma(n)
	} else {
		assert n <= 0
	}
	lemma(n)
	@*/
	return n
}
`

func TestAnnotationViolationsOnAFixture(t *testing.T) {
	const claims = "package p\n\n// a claim may say assume in a comment\ndecreases\nfunc claim(n int) {\n\tassert f(nil, n) == n\n}\n"
	if v := annotationViolations("p.go", []byte(annotated), "p.gobra", []byte(claims)); len(v) != 0 {
		t.Fatalf("the fixture as it stands: %v", v)
	}
	for _, c := range []struct {
		name, old, new, want string
	}{
		{"a statement of the function moved into an annotation", "\t\t_ = x\n", "\t\t// @ n++\n", `"n++" is none of the forms`},
		{"a return in a ghost block", "\treturn n\n}", "\t/*@ ghost if n == 0 { return 0 } @*/\n\treturn n\n}", "leaves or re-enters the function"},
		{"part of an expression in an annotation", "\treturn n\n}", "\treturn n /*@ + 1 @*/\n}", "shares a line with code"},
		{"an annotation that wraps code", "\t\t_ = x\n", "\t\t// @ ghost if n > 0 {\n\t\t_ = x\n\t\t// @ }\n", "is not closed in it"},
		{"a plain if that wraps code", "\t\t_ = x\n", "\t\t// @ if n > 0 {\n\t\t_ = x\n\t\t// @ }\n", `"if n > 0 {" is none of the forms`},
		{"a call of a function that is not ghost", "\tlemma(n)\n\t@*/", "\tf(nil, n)\n\t@*/", `"f(nil, n)" is none of the forms`},
		{"a loop in an annotation", "\tlemma(n)\n\t@*/", "\tfor n > 0 { n-- }\n\t@*/", "is none of the forms"},
		{"an assignment to a variable that is not ghost", "\t// @ ghost at := -1\n", "\tat := -1\n", `"at = i0" is none of the forms`},
		{"something taken on trust", "\t// @ ghost at := -1\n", "\t// @ ghost at := -1\n\t// @ assume n > 0\n", "takes something on trust"},
		{"a lemma taken on trust", "ghost\ndecreases\nfunc lemma", "ghost\ntrusted\ndecreases\nfunc lemma", "takes something on trust"},
		{"a parameter only Gobra sees", "n int) (r int) {", "n int /*@, m int @*/) (r int) {", "outside a function body"},
	} {
		src := strings.Replace(annotated, c.old, c.new, 1)
		if src == annotated {
			t.Fatalf("%s: the fixture has no %q", c.name, c.old)
		}
		if msg := strings.Join(annotationViolations("p.go", []byte(src), "p.gobra", []byte(claims)), "\n"); !strings.Contains(msg, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, msg, c.want)
		}
	}
	// A Windows checkout has CRLF line ends. Go's scanner takes the '\r' out
	// of a comment's text, so a comment's End() is not where it ends in the
	// file: the first CI run on Windows read every multi-line annotation as
	// sharing a line with code.
	crlf := func(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }
	if v := annotationViolations("p.go", crlf(annotated), "p.gobra", crlf(claims)); len(v) != 0 {
		t.Errorf("the fixture with CRLF line ends: %v", v)
	}
	if msg := strings.Join(annotationViolations("p.go", crlf(strings.Replace(annotated, "\t\t_ = x\n", "\t\t// @ n++\n", 1)), "p.gobra", crlf(claims)), "\n"); !strings.Contains(msg, `"n++" is none of the forms`) {
		t.Errorf("a statement in an annotation, with CRLF line ends: got %q", msg)
	}
	ghostParam := strings.Replace(annotated, "n int) (r int) {", "n int /*@, ghost m int @*/) (r int) {", 1)
	if v := annotationViolations("p.go", []byte(ghostParam), "p.gobra", []byte(claims)); len(v) != 0 {
		t.Errorf("a ghost parameter is allowed: %v", v)
	}
	trusting := strings.Replace(claims, "\tassert f(nil, n) == n\n", "\tassume false\n", 1)
	if msg := strings.Join(annotationViolations("p.go", []byte(annotated), "p.gobra", []byte(trusting)), "\n"); !strings.Contains(msg, "p.gobra:6:") {
		t.Errorf("a claim that assumes: got %q, want a message for p.gobra line 6", msg)
	}
}
