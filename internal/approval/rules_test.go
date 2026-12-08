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

// os_python follows os_exec's rule when it has none of its own (TEN-584): a
// rule written for commands is not stepped around by running Python. Its own
// rule wins, and a command rule never judges it.
func TestPythonFollowsTheExecRule(t *testing.T) {
	r := NewRules()
	if _, _, ok := r.Lookup("os_python"); ok {
		t.Fatal("a rule with no rules set")
	}
	_ = r.Set("os_exec", "ask")
	if m, p, ok := r.Lookup("os_python"); !ok || m != "ask" || p != "os_exec" {
		t.Fatalf("os_python with only an os_exec rule: %q %q %v", m, p, ok)
	}
	_ = r.Set("os_python", "deny")
	if m, p, _ := r.Lookup("os_python"); m != "deny" || p != "os_python" {
		t.Fatalf("os_python's own rule did not win: %q %q", m, p)
	}
	r2 := NewRules()
	_ = r2.Set("os_exec(brew install *)", "allow")
	if m, p, ok := r2.Lookup("os_python"); ok {
		t.Fatalf("a command rule judged Python: %q %q", m, p)
	}
}
