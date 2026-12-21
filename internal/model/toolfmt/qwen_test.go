package toolfmt

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCallShapesIsBounded(t *testing.T) {
	call := func(object string) string { return "<tool_call>" + object + "</tool_call>" }
	long := strings.Repeat("é", 50000)
	var many []string
	for i := range 20 {
		many = append(many, fmt.Sprintf(`"k%02d":1`, i))
	}
	wide := make([]string, 8)
	for i := range wide {
		wide[i] = fmt.Sprintf(`"%d%s":1`, i, long)
	}
	cut := strings.Repeat("é", 39) + "…"
	for name, c := range map[string]struct{ content, want string }{
		"a huge key":      {call(`{"` + long + `":1}`), "JSON keys " + cut},
		"a huge tag":      {"<function=f><" + strings.Repeat("a", 50000) + "></function>", "no tool_call block, <function=> holding <" + strings.Repeat("a", 39) + "…"},
		"many keys":       {call("{" + strings.Join(many, ",") + "}"), "JSON keys k00,k01,k02,k03,k04,k05,k06,k07 and 12 more"},
		"many calls":      {strings.Repeat(call(`{"name":"f"}`), 6), "JSON keys name; JSON keys name; JSON keys name; JSON keys name and 2 more"},
		"control letters": {call(`{"a\nb\u001b\u202ec":1}`), "JSON keys a\uFFFDb\uFFFD\uFFFDc"},
	} {
		if got := CallShapes(c.content); got != c.want {
			t.Errorf("%s: got %d runes, %.120q; want %q", name, utf8.RuneCountInString(got), got, c.want)
		}
	}
	got := CallShapes(call("{" + strings.Join(wide, ",") + "}"))
	if n := utf8.RuneCountInString(got); n != 300 || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Errorf("eight huge keys: %d runes, valid %v, want 300 ending in …", n, utf8.ValidString(got))
	}
}
