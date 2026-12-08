package dashboard

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type fakeRules struct {
	rows    []ToolRuleRow
	sets    []string
	removes []string
	setErr  error
}

func (f *fakeRules) Rules() []ToolRuleRow { return f.rows }
func (f *fakeRules) SetRule(p, m string) error {
	f.sets = append(f.sets, p+"="+m)
	return f.setErr
}
func (f *fakeRules) RemoveRule(p string) (bool, error) {
	f.removes = append(f.removes, p)
	return p != "nothing", nil
}

func TestTools_RulesCard(t *testing.T) {
	s, _ := ssrServer()
	if body := get(t, s, "/tools").Body.String(); strings.Contains(body, "Tool rules") {
		t.Fatal("no rule control → no card")
	}
	fr := &fakeRules{rows: []ToolRuleRow{{Pattern: "delete_*", Mode: "deny", Kind: "glob"}, {Pattern: "write_note", Mode: "allow", Kind: "name"}}}
	s.SetRules(fr)
	body := get(t, s, "/tools").Body.String()
	for _, want := range []string{"Tool rules", "delete_*", "write_note", `action="/tools/rules/add"`, `action="/tools/rules/remove"`} {
		if !strings.Contains(body, want) {
			t.Errorf("tools page should contain %q", want)
		}
	}

	rec := ssrPost(t, s, "/tools/rules/add", url.Values{"pattern": {"mcp:127.0.0.1:9000:*"}, "mode": {"allow"}, "confirm": {"yes"}})
	if rec.Code != http.StatusSeeOther || len(fr.sets) != 1 || fr.sets[0] != "mcp:127.0.0.1:9000:*=allow" || !strings.Contains(rec.Header().Get("Location"), "msg=") {
		t.Errorf("add: code=%d sets=%v loc=%s", rec.Code, fr.sets, rec.Header().Get("Location"))
	}
	rec = ssrPost(t, s, "/tools/rules/add", url.Values{"pattern": {"x"}, "mode": {"maybe"}, "confirm": {"yes"}})
	if len(fr.sets) != 1 || !strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("bad mode must be rejected before the control: sets=%v loc=%s", fr.sets, rec.Header().Get("Location"))
	}
	fr.setErr = errors.New("pattern must be one word")
	rec = ssrPost(t, s, "/tools/rules/add", url.Values{"pattern": {"bad"}, "mode": {"deny"}})
	// A plain message; the control's own words stay in the log (D21).
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=Couldn%27t+add+that+rule") || strings.Contains(loc, "one+word") {
		t.Errorf("control error should surface plainly: %s", loc)
	}

	rec = ssrPost(t, s, "/tools/rules/remove", url.Values{"pattern": {"delete_*"}, "mode": {"deny"}, "confirm": {"yes"}})
	if len(fr.removes) != 1 || fr.removes[0] != "delete_*" || !strings.Contains(rec.Header().Get("Location"), "msg=") {
		t.Errorf("remove: removes=%v loc=%s", fr.removes, rec.Header().Get("Location"))
	}
	rec = ssrPost(t, s, "/tools/rules/remove", url.Values{"pattern": {"nothing"}, "confirm": {"yes"}})
	if !strings.Contains(rec.Header().Get("Location"), "err=There%27s+no+rule") {
		t.Errorf("unknown rule: %s", rec.Header().Get("Location"))
	}
}

// REVSEC-1: whether removing a rule asks first is decided from the rule
// itself, not from a mode the request claims: a Block rule posted as
// mode=allow (in the body or the address) still meets the confirm step,
// and removing an allow rule, which only tightens, doesn't.
func TestRules_RemoveConfirmFollowsTheRule(t *testing.T) {
	s, _ := ssrServer()
	fr := &fakeRules{rows: []ToolRuleRow{{Pattern: "os_exec", Mode: "deny", Kind: "exact"}, {Pattern: "web_read", Mode: "allow", Kind: "exact"}}}
	s.SetRules(fr)
	for _, target := range []string{"/tools/rules/remove", "/tools/rules/remove?mode=allow"} {
		for _, form := range []url.Values{{"pattern": {"os_exec"}}, {"pattern": {"os_exec"}, "mode": {"allow"}}} {
			if rec := ssrPost(t, s, target, form); rec.Code != http.StatusPreconditionRequired || len(fr.removes) != 0 {
				t.Errorf("POST %s %v: %d, removes %v; want 428 and nothing removed", target, form, rec.Code, fr.removes)
			}
		}
	}
	if rec := ssrPost(t, s, "/tools/rules/remove", url.Values{"pattern": {"web_read"}, "mode": {"deny"}}); rec.Code != http.StatusSeeOther || len(fr.removes) != 1 {
		t.Errorf("removing an allow rule: %d, removes %v; want it done in one tap", rec.Code, fr.removes)
	}
	if rec := ssrPost(t, s, "/tools/rules/remove", url.Values{"pattern": {"os_exec"}, "confirm": {"yes"}}); rec.Code != http.StatusSeeOther || len(fr.removes) != 2 {
		t.Errorf("removing the Block rule, confirmed: %d, removes %v", rec.Code, fr.removes)
	}
}

// The posture and rule forms answer a Datastar post in place, with controls
// or without; the Tools page shows the change; a failure is an alert that
// leaves the page alone; a plain post still gets its 303; Don't ask is still
// a 428 without its step. "Turn on all" is still a plain post.
func TestTools_InlinePostureAndRules(t *testing.T) {
	forms := []struct {
		path string
		form url.Values
	}{
		{"/posture", url.Values{"allow_send": {"true"}, "confirm": {"yes"}}},
		{"/tools/rules/add", url.Values{"pattern": {"delete_*"}, "mode": {"deny"}}},
		{"/tools/rules/remove", url.Values{"pattern": {"write_note"}, "confirm": {"yes"}}},
	}
	bare := New(Config{}, nil, nil, nil, nil, nil)
	for _, f := range forms {
		body := inlineAnswer(t, bare, f.path, f.form, "tools-body")
		if !strings.Contains(body, "No tools yet.") {
			t.Errorf("%s with no controls: the region doesn't say so:\n%s", f.path, body)
		}
	}

	s, _ := ssrServer()
	fr := &fakeRules{rows: []ToolRuleRow{{Pattern: "write_note", Mode: "allow", Kind: "name"}}}
	s.SetRules(fr)
	for i, want := range [][2]string{
		{`<span class="toast-text">Tools that change things are on. Your safety settings still decide which of them ask you first.</span>`, `<span class="btn on">All on</span>`},
		{`<span class="toast-text">Rule added: delete_* is blocked.</span>`, "Tool rules"},
		{`<span class="toast-text">Rule removed: write_note.</span>`, "Tool rules"},
	} {
		body := inlineAnswer(t, s, forms[i].path, forms[i].form, "tools-body")
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: the answer is missing %q:\n%s", forms[i].path, w, body)
			}
		}
	}
	body := inlineAnswer(t, s, "/posture", url.Values{"allow_send": {"false"}}, "tools-body")
	if !strings.Contains(body, `<span class="toast-text">Tools that change things are off.</span>`) || !strings.Contains(body, `class="btn on">All off</button>`) {
		t.Errorf("All off:\n%s", body)
	}

	fr.setErr = errors.New("pattern must be one word")
	inlineError(t, s, "/tools/rules/add", url.Values{"pattern": {"bad"}, "mode": {"deny"}}, "tools-body", "Couldn't add that rule. Check the tool name or pattern.")
	inlineError(t, s, "/tools/rules/add", url.Values{"pattern": {""}, "mode": {"deny"}}, "tools-body", "A rule needs a tool name or pattern, and Ask first, Don't ask or Block.")
	fr.setErr = nil

	if rec := sendForm(s.Handler(), http.MethodPost, "/tools/rules/add", url.Values{"pattern": {"x"}, "mode": {"ask"}}, nil); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/tools?msg=") {
		t.Errorf("a plain post: %d to %q, want 303 to /tools with its flash", rec.Code, rec.Header().Get("Location"))
	}
	sets := len(fr.sets)
	if rec := sendForm(s.Handler(), http.MethodPost, "/tools/rules/add", url.Values{"pattern": {"x"}, "mode": {"allow"}}, datastar); rec.Code != http.StatusPreconditionRequired || len(fr.sets) != sets {
		t.Errorf("Don't ask without its confirm step over Datastar: %d, sets %v; want 428 and nothing added", rec.Code, fr.sets)
	}
	// "Turn on all" posts through Datastar to a fixed route, the plugin a field.
	if page := get(t, s, "/tools").Body.String(); !strings.Contains(page, `action="/plugins/toggle" class="inline" data-on:submit__prevent`) || !strings.Contains(page, `<input type="hidden" name="plugin" value="web">`) {
		t.Errorf("Turn on all isn't an in-place post to /plugins/toggle with the plugin in a field:\n%s", page)
	}
}
