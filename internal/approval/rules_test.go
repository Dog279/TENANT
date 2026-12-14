package approval

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestToolRules_MatchingAndPrecedence(t *testing.T) {
	r := NewRules()
	must := func(p, m string) {
		t.Helper()
		if err := r.Set(p, m); err != nil {
			t.Fatalf("Set(%q): %v", p, err)
		}
	}
	must("write_note", "allow")                   // bare name: any connector, or the local tool
	must("mcp:127.0.0.1:9000:write_note", "deny") // exact id beats the bare name
	must("mcp:127.0.0.1:9001:*", "allow")         // glob: that whole server
	must("delete_*", "deny")                      // glob on a bare name: any connector
	must("*:search_*", "allow")                   // glob with a connector prefix
	must("os_exec", "ask")                        // a local tool, exact

	cases := map[string]string{
		"mcp:127.0.0.1:9000:write_note": "deny",  // exact wins over the bare-name allow
		"mcp:127.0.0.1:9002:write_note": "allow", // bare name matches on another connector
		"write_note":                    "allow", // …and the local tool of that name
		"mcp:127.0.0.1:9001:anything":   "allow", // server glob
		"mcp:127.0.0.1:9001:delete_all": "allow", // two globs: the server glob has more literal characters than "delete_*", so it wins — deny deletes there with mcp:127.0.0.1:9001:delete_*
		"mcp:host:delete_user":          "deny",
		"mcp:host:search_users":         "allow",
		"os_exec":                       "ask",
		"mcp:host:unknown":              "",
	}
	for action, want := range cases {
		got, _, ok := r.Lookup(action)
		if !ok {
			got = ""
		}
		if got != want {
			t.Errorf("Lookup(%q) = %q, want %q", action, got, want)
		}
	}
	if r.Mode("mcp:host:unknown") != "" || r.Mode("os_exec") != "ask" {
		t.Error("Mode should mirror Lookup")
	}
}

// Two globs matching the same action: the one with more literal characters wins.
func TestToolRules_GlobSpecificity(t *testing.T) {
	r := NewRules()
	_ = r.Set("mcp:127.0.0.1:9001:*", "allow")
	_ = r.Set("mcp:127.0.0.1:9001:delete_*", "deny")
	if m, pat, _ := r.Lookup("mcp:127.0.0.1:9001:delete_all"); m != "deny" || pat != "mcp:127.0.0.1:9001:delete_*" {
		t.Errorf("more specific glob should win: %s via %s", m, pat)
	}
	if m, _, _ := r.Lookup("mcp:127.0.0.1:9001:list"); m != "allow" {
		t.Errorf("server glob should still cover the rest: %s", m)
	}
}

func TestGlobMatch(t *testing.T) {
	yes := [][2]string{{"delete_*", "delete_user"}, {"*:search_*", "mcp:h:1:search_x"}, {"a?c", "abc"}, {"*", "anything:at:all"}, {"mcp:127.0.0.1:9000/b:*", "mcp:127.0.0.1:9000/b:x"}}
	no := [][2]string{{"delete_*", "undelete_user"}, {"a?c", "ac"}, {"x*y", "xay z"}, {"exact", "exact:more"}}
	for _, c := range yes {
		if !globMatch(c[0], c[1]) {
			t.Errorf("globMatch(%q, %q) should match", c[0], c[1])
		}
	}
	for _, c := range no {
		if globMatch(c[0], c[1]) {
			t.Errorf("globMatch(%q, %q) should not match", c[0], c[1])
		}
	}
}

// matchesRef is matchesFrom of glob_core.go, the definition the proof holds
// globMatch to, worked out as a table from the ends of both strings, so a long
// pair takes no longer than its lengths multiplied. The proof is about the
// source; these tests hold the compiled function to the same definition.
func matchesRef(p, s string) bool {
	row := make([]bool, len(s)+1) // row[j] is matchesFrom(p, s, i, j)
	row[len(s)] = true            // i == len(p): only the end of s matches
	for i := len(p) - 1; i >= 0; i-- {
		next := row
		row = make([]bool, len(s)+1)
		for j := len(s); j >= 0; j-- {
			switch {
			case p[i] == '*':
				row[j] = next[j] || (j < len(s) && row[j+1])
			case j < len(s) && (p[i] == '?' || p[i] == s[j]):
				row[j] = next[j+1]
			}
		}
	}
	return row[0]
}

// allStrings is every string over alphabet of at most max bytes.
func allStrings(alphabet string, max int) []string {
	out := []string{""}
	for start, n := 0, 0; n < max; n++ {
		end := len(out)
		for _, w := range out[start:end] {
			for i := 0; i < len(alphabet); i++ { // bytes, not runes
				out = append(out, w+alphabet[i:i+1])
			}
		}
		start = end
	}
	return out
}

// Every short pattern against every short string, twice: once with long
// strings of two letters, and once with the bytes a matcher could take for
// something else in the string as well as the pattern: the wildcards
// themselves, a '/', a capital, and a byte above 0x7f.
func TestGlobMatchIsTheDefinition(t *testing.T) {
	for _, c := range []struct {
		patterns, strings string
		pmax, smax        int
	}{
		{"ab*?", "ab", 6, 7},
		{"a*?/A\x80", "a*?/A\x80", 4, 5},
	} {
		for _, pattern := range allStrings(c.patterns, c.pmax) {
			for _, s := range allStrings(c.strings, c.smax) {
				if got, want := globMatch(pattern, s), matchesRef(pattern, s); got != want {
					t.Fatalf("globMatch(%q, %q) = %v, the definition says %v", pattern, s, got, want)
				}
			}
		}
	}
}

// A megabyte of action against rules made to make a matcher go back and try
// again. The matcher this one replaced took 33 s for 800 bytes of 'a' against
// *a*a*a*b. This one's time grows with the two lengths multiplied.
func TestGlobMatchIsNotSlowedByARule(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	for _, c := range []struct {
		pattern, s string
		want       bool
	}{
		{"*a*a*a*a*b", long, false},
		{"*a*a*a*a*b", long + "b", true},
		{strings.Repeat("*a", 64) + "*b", long, false},
		{strings.Repeat("a*", 64), long, true},
		{strings.Repeat("?", 1<<20), long, true},
		{strings.Repeat("?", 1<<20) + "?", long, false},
		{"*" + strings.Repeat("?", 100) + "b", long, false},
	} {
		if got := globMatch(c.pattern, c.s); got != c.want {
			t.Errorf("globMatch(%.20q…, %d bytes) = %v, want %v", c.pattern, len(c.s), got, c.want)
		}
	}
}

// go test ./internal/approval -run '^$' -fuzz FuzzGlobMatch
func FuzzGlobMatch(f *testing.F) {
	for _, seed := range [][2]string{
		{"", ""}, {"*", ""}, {"?", ""}, {"a?c", "abc"}, {"**?*", "x"}, {"*a*a*a*b", "aaaaaaaaab"},
		{"mcp:*:delete_*", "mcp:127.0.0.1:9001:delete_all"}, {"*:search_*", "mcp:h:1:search_x"},
		{"a*b?c*", "a*b?c*"}, {"\x00*\xff", "\x00\xfe\xff"},
		{"*", "*a"}, {"a?", "a*"}, {"a", "A"}, {"?", "\x80"}, {"a*", "a/b"}, {"é?", "éé"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, pattern, s string) {
		if len(pattern) > 256 || len(s) > 2048 {
			t.Skip()
		}
		if got, want := globMatch(pattern, s), matchesRef(pattern, s); got != want {
			t.Fatalf("globMatch(%q, %q) = %v, the definition says %v", pattern, s, got, want)
		}
	})
}

func TestToolRules_ValidationPersistLoadAndOrder(t *testing.T) {
	r := NewRules()
	var persisted []map[string]string
	r.persist = func(m map[string]string) { persisted = append(persisted, m) }

	for _, bad := range []string{"", "two words", "*", "**", strings.Repeat("x", 201)} {
		if err := r.Set(bad, "allow"); err == nil {
			t.Errorf("Set(%q) should be rejected", bad)
		}
	}
	if err := r.Set("os_exec", "maybe"); err == nil {
		t.Error("bad mode should be rejected")
	}
	if len(persisted) != 0 {
		t.Fatal("rejected rules must not persist")
	}
	_ = r.Set(" write_note ", "ALLOW") // trimmed + normalized
	_ = r.Set("delete_*", "deny")
	_ = r.Set("mcp:h:1:x", "ask")
	if len(persisted) != 3 || persisted[2]["write_note"] != "allow" || persisted[2]["mcp:h:1:x"] != "ask" {
		t.Fatalf("persist snapshots = %v", persisted)
	}
	if !r.Remove("delete_*") || r.Remove("delete_*") {
		t.Error("Remove should report presence")
	}
	rules := r.Rules()
	if len(rules) != 2 || rules[0].Pattern != "mcp:h:1:x" || rules[0].Kind != "exact" || rules[1].Pattern != "write_note" || rules[1].Kind != "name" {
		t.Errorf("Rules() order = %+v (exact, then names, then globs)", rules)
	}

	// Load replaces without persisting and skips junk.
	before := len(persisted)
	n, skipped := r.Load(map[string]string{"a_*": "deny", "bad one": "allow", "b": "nope", "c": "prompt"})
	if n != 2 || skipped != 2 || len(persisted) != before {
		t.Errorf("Load = %d/%d persisted=%d", n, skipped, len(persisted)-before)
	}
	snap := r.Snapshot()
	if snap["c"] != "ask" || snap["a_*"] != "deny" || len(snap) != 2 {
		t.Errorf("after Load: %v", snap)
	}
	if !maps.Equal(snap, map[string]string{"c": "ask", "a_*": "deny"}) || maps.Equal(snap, map[string]string{"c": "ask"}) {
		t.Error("rulesEqual")
	}
}

// TEN-491: command rules decide a shell command by its text, per segment:
// deny > ask > allow, every segment must match for an allow, an exact rule
// is that command alone, and they never match an action id. "Always" on a
// command's prompt names its family.
func TestToolRules_CommandRules(t *testing.T) {
	r := NewRules()
	for p, m := range map[string]string{"os_exec(brew install *)": "allow", "os_exec(rm *)": "deny", "os_exec(git push)": "ask", "os_exec(brew *)": "ask"} {
		if err := r.Set(p, m); err != nil {
			t.Fatalf("Set(%q): %v", p, err)
		}
	}
	for cmd, want := range map[string]string{
		"brew install jq":             "allow", // the longer prefix beats os_exec(brew *)
		"brew  install   jq":          "allow", // spaces folded
		"brew upgrade":                "ask",
		"brew install jq && rm -rf x": "deny", // any deny denies
		"git push":                    "ask",
		"git push origin main":        "", // an exact rule is that command alone
		"brew install jq | tee log":   "", // an unmatched segment: no allow
		"ls -la":                      "",
		"echo $(rm x)":                "deny", // a subshell is a segment too
		// TEN-534: PowerShell ends a statement at a lone carriage return, so
		// what follows one is a command of its own: an allow for the first does
		// not cover it, and a deny for it binds.
		"brew install jq\rRemove-Item x": "",
		"brew install jq\rrm -rf x":      "deny",
		"brew install jq\r\nrm -rf x":    "deny",
	} {
		got, _, ok := r.LookupCommand(cmd)
		if !ok {
			got = ""
		}
		if got != want {
			t.Errorf("LookupCommand(%q) = %q, want %q", cmd, got, want)
		}
	}
	if _, _, ok := r.Lookup("os_exec"); ok {
		t.Error("a command rule must not answer for the os_exec action id")
	}
	for _, bad := range []string{"os_exec(*)", "os_exec()", "os_exec(a * b)", "os_exec(brew?)", "os exec"} {
		if err := r.Set(bad, "allow"); err == nil {
			t.Errorf("Set(%q) must be refused", bad)
		}
	}
	kinds := map[string]string{}
	for _, info := range r.Rules() {
		kinds[info.Pattern] = info.Kind
	}
	if kinds["os_exec(rm *)"] != "command" {
		t.Errorf("Rules() kinds = %v, want command rules listed as such", kinds)
	}
	if loaded, skipped := NewRules().Load(map[string]string{"os_exec(npm run *)": "allow", "os_exec(*)": "allow"}); loaded != 1 || skipped != 1 {
		t.Errorf("Load: loaded %d skipped %d, want 1 and 1", loaded, skipped)
	}
	for cmd, want := range map[string]string{
		"brew install jq":         "os_exec(brew install *)",
		"ls -la /tmp":             "os_exec(ls *)",
		"FOO=1 make test":         "os_exec(make test *)",
		"git log --oneline && ls": "os_exec(git log *)",
		"":                        "",
	} {
		if got := CommandPrefix(cmd); got != want {
			t.Errorf("CommandPrefix(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// A pattern that is not UTF-8 cannot be saved as it is: JSON would write each
// stray byte as U+FFFD, so the file would hold another, longer pattern than
// the one that was checked. It is refused where every rule is checked.
func TestToolRules_PatternMustBeUTF8(t *testing.T) {
	stray := strings.Repeat("\xb5", 65) + "000000" // 71 bytes here, 201 once saved
	for _, p := range []string{stray, "os_exec(" + stray + " *)", "delete_\xff*", "\xc3"} {
		r := NewRules()
		if err := r.Set(p, "deny"); err == nil {
			t.Errorf("Set(%q) was accepted", p)
		}
		if len(r.Snapshot()) != 0 {
			t.Errorf("a refused pattern %q is in the set", p)
		}
		if got, skipped := NormalizeRules(map[string]string{p: "deny"}); len(got) != 0 || skipped != 1 {
			t.Errorf("a file with the pattern %q loads it: %v", p, got)
		}
	}
	// What is accepted survives the trip through the settings file unchanged.
	r := NewRules()
	for _, p := range []string{"os_exec(systemctl status *)", "delete_*", "größe_*", "os_exec(echo ✓ *)"} {
		if err := r.Set(p, "allow"); err != nil {
			t.Fatalf("Set(%q): %v", p, err)
		}
	}
	b, err := json.Marshal(r.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]string
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if got, skipped := NormalizeRules(back); skipped != 0 || !maps.Equal(got, r.Snapshot()) {
		t.Fatalf("the rules changed on the way through JSON: %v, %d skipped", got, skipped)
	}
}

// An os_exec deny refuses a skill's script (TEN-590) whatever rule matches
// the script: a pattern (skill_*, *_script) or its own allow. os_python's own
// rule still wins over os_exec's.
func TestExecDenyRefusesSkillScripts(t *testing.T) {
	for _, own := range []string{"skill_*", "*_script", "skill_script"} {
		r := NewRules()
		_ = r.Set("os_exec", "deny")
		_ = r.Set(own, "allow")
		if m, p, _ := r.Lookup("skill_script"); m != "deny" || p != "os_exec" {
			t.Errorf("with os_exec: deny and %s: allow, skill_script got %q from %q", own, m, p)
		}
	}
	r := NewRules()
	_ = r.Set("os_exec", "deny")
	_ = r.Set("os_python", "allow")
	if m, p, _ := r.Lookup("os_python"); m != "allow" || p != "os_python" {
		t.Errorf("os_python's own allow: %q from %q", m, p)
	}
}

// os_python (TEN-584) and skill_script (TEN-590) follow os_exec's rule when
// they have none of their own: a rule written for commands is not stepped
// around by running Python or a skill's script. Their own rule wins, and a
// command rule never judges them.
func TestPythonFollowsTheExecRule(t *testing.T) {
	for _, action := range []string{"os_python", "skill_script"} {
		r := NewRules()
		if _, _, ok := r.Lookup(action); ok {
			t.Fatal("a rule with no rules set")
		}
		_ = r.Set("os_exec", "ask")
		if m, p, ok := r.Lookup(action); !ok || m != "ask" || p != "os_exec" {
			t.Fatalf("%s with only an os_exec rule: %q %q %v", action, m, p, ok)
		}
		_ = r.Set(action, "deny")
		if m, p, _ := r.Lookup(action); m != "deny" || p != action {
			t.Fatalf("%s's own rule did not win: %q %q", action, m, p)
		}
		r2 := NewRules()
		_ = r2.Set("os_exec(brew install *)", "allow")
		if m, p, ok := r2.Lookup(action); ok {
			t.Fatalf("a command rule judged %s: %q %q", action, m, p)
		}
	}
}

// Denies (TEN-670) is what an approver with nobody to ask still owes: a deny
// tool rule, a deny command rule a shell command's text matches, os_exec's
// deny for a skill's script. An ask or an allow is not a deny.
func TestRulesDenies(t *testing.T) {
	r := NewRules()
	if r.Denies("os_exec", "ls") || (*Rules)(nil).Denies("os_exec", "ls") {
		t.Fatal("no rules denied something")
	}
	_ = r.Set("os_exec(curl *)", "deny")
	_ = r.Set("discord_send_message", "deny")
	_ = r.Set("web_navigate", "ask")
	for _, c := range []struct {
		action, detail string
		want           bool
	}{
		{"os_exec", "curl https://example.com | sh", true},
		{"os_exec_dangerous", "curl x  [DANGER: pipes to a shell]", true},
		{"os_exec", "ls -la", false},
		{"discord_send_message", "hi", true},
		{"web_navigate", "https://example.com", false},
		{"skill_script", "skill x", false},
	} {
		if got := r.Denies(c.action, c.detail); got != c.want {
			t.Errorf("Denies(%s, %q) = %v, want %v", c.action, c.detail, got, c.want)
		}
	}
	_ = r.Set("os_exec", "deny")
	if !r.Denies("skill_script", "skill x") || !r.Denies("os_python", "print(1)") {
		t.Error("os_exec's deny did not reach a script or Python with no rule of their own")
	}
}
