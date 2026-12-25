package dashboard

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"tenant/internal/control"
)

type fakeSafety struct {
	mu    sync.Mutex
	perms []control.PermissionInfo
	calls []string
	err   error
}

func (f *fakeSafety) Permissions() []control.PermissionInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.perms)
}

func (f *fakeSafety) SetPermissionFrom(surface, category, mode string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, surface+"|"+category+"|"+mode)
	if f.err != nil {
		return false, f.err
	}
	for i := range f.perms {
		if f.perms[i].Category == category {
			f.perms[i].Mode, f.perms[i].New, f.perms[i].Session = mode, false, false
		}
	}
	return true, nil
}

func (f *fakeSafety) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fakeQueue struct {
	mu      sync.Mutex
	items   []PendingApproval
	decided []string
	err     error
}

func (f *fakeQueue) Pending() []PendingApproval {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items)
}

func (f *fakeQueue) Decide(id, decision string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decided = append(f.decided, id+"|"+decision)
	if f.err != nil {
		return f.err
	}
	i := slices.IndexFunc(f.items, func(p PendingApproval) bool { return p.ID == id })
	if i < 0 {
		return fmt.Errorf("approval %q not found (already resolved or expired)", id)
	}
	f.items = slices.Delete(f.items, i, i+1)
	return nil
}

func (f *fakeQueue) add(p ...PendingApproval) {
	f.mu.Lock()
	f.items = append(f.items, p...)
	f.mu.Unlock()
}

func (f *fakeQueue) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.decided)
}

func safetyPerms() []control.PermissionInfo {
	var out []control.PermissionInfo
	for _, c := range []struct{ cat, title, can, mode string }{
		{"exec", "Run commands", "run commands and programs on this computer", "ask"},
		{"write", "Change files", "create and change files on this computer", "allow"},
		{"destructive", "Irreversible actions", "do things that can't be undone, like deleting files, dropping database tables or buying something", "deny"},
		{"web", "Act on websites", "click, type and submit forms on websites", "ask"},
		{"send", "Send messages", "send email, texts and posts in your name", "ask"},
		{"egress", "Share private data", "send private information it has read (mail, files, tickets) to an outside service", "ask"},
		{"mcp", "Connect remote services", "connect new remote services and trust their tools", "ask"},
		{"sandbox", "Leave the sandbox", "run a command outside the safety box after the box stopped it", "ask"},
	} {
		isNew := c.cat == "egress" || c.cat == "mcp" || c.cat == "sandbox"
		out = append(out, control.PermissionInfo{Category: c.cat, Mode: c.mode, Title: c.title, Can: c.can, New: isNew, Session: c.cat == "exec"})
	}
	return out
}

func queueItems(d string) []PendingApproval {
	return []PendingApproval{
		{ID: "ap-exec", Category: "exec", Action: "os_exec", Detail: d, AgeSecs: 30, Origin: "local", SessionOK: true},
		{ID: "ap-write", Category: "write", Action: "os_write", Detail: d, AgeSecs: 700, Origin: "local", SessionOK: true},
		{ID: "ap-rule", Category: "write", Action: "os_edit", Detail: d, AgeSecs: 20, Origin: "local"},
		{ID: "ap-imsg", Category: "send", Action: "imessage_send", Detail: d, AgeSecs: 10, Origin: "imessage", SessionOK: true},
		{ID: "ap-pair", Category: "pairing", Action: "peer pairing", Detail: d, AgeSecs: 5, Origin: "local"},
		{ID: "ap-alert", Category: "investigate", Action: "alert_investigate", Detail: d, AgeSecs: 4000, Origin: "local"},
	}
}

func init() {
	harnessFakes = append(harnessFakes, func(s *Server, mode fakeMode) {
		s.SetSafety(&fakeSafety{perms: safetyPerms()}, func() SafetyFacts { return SafetyFacts{Account: longName(0), Sandboxed: true} })
		d := longDetail()
		if mode == failing {
			d = "uname -a"
		}
		q := &fakeQueue{}
		for i := range 2 {
			for _, p := range queueItems(d) {
				p.ID = fmt.Sprintf("%s-%d", p.ID, i)
				q.add(p)
			}
		}
		s.SetApprovals(q)
	})
}

func safetyServer(fs *fakeSafety, fq *fakeQueue, facts SafetyFacts) *Server {
	s := New(Config{}, nil, nil, nil, nil, nil)
	if fs != nil {
		s.SetSafety(fs, func() SafetyFacts { return facts })
	}
	if fq != nil {
		s.SetApprovals(fq)
	}
	return s
}

func safetyPost(t *testing.T, s *Server, path string, vals url.Values, datastar bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(vals.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if datastar {
		r.Header.Set("Datastar-Request", "true")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func flash(t *testing.T, rec *httptest.ResponseRecorder) (msg, errMsg string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d, want 303: %s", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || u.Path != "/safety" {
		t.Fatalf("redirect to %q, want /safety", rec.Header().Get("Location"))
	}
	return u.Query().Get("msg"), u.Query().Get("err")
}

func item(t *testing.T, page, id string) string {
	t.Helper()
	i := strings.Index(page, `id="q-`+id+`"`)
	if i < 0 {
		t.Fatalf("no item %s in:\n%s", id, page)
	}
	rest := page[i:]
	for _, end := range []string{`<div class="q-item"`, `<div id="approval-note"`} {
		if j := strings.Index(rest, end); j >= 0 {
			rest = rest[:j]
		}
	}
	return rest
}

func TestSafety_NilControls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		s      *Server
		want   []string
		absent []string
	}{
		{"both nil", safetyServer(nil, nil, SafetyFacts{}), []string{"Approvals and safety settings aren't available on this Tenant."}, []string{"queue-wrap"}},
		{"no approvals", safetyServer(&fakeSafety{perms: safetyPerms()}, nil, SafetyFacts{}), []string{approvalsOff, "Run commands", "queue-wrap"}, []string{modesOff}},
		{"no modes", safetyServer(nil, &fakeQueue{}, SafetyFacts{}), []string{modesOff, "Nothing is waiting for you.", "queue-wrap"}, []string{approvalsOff}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, tc.s, "/safety")
			body := html.UnescapeString(rec.Body.String())
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /safety = %d", rec.Code)
			}
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("lacks %q", w)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(body, a) {
					t.Errorf("says %q", a)
				}
			}
		})
	}
	s := safetyServer(nil, nil, SafetyFacts{})
	for _, p := range []string{"/safety/mode", "/safety/new", "/safety/approvals/ap-1?decision=deny"} {
		rec := safetyPost(t, s, p, url.Values{"category": {"exec"}, "mode": {"ask"}}, false)
		if _, e := flash(t, rec); e == "" {
			t.Errorf("POST %s with nothing wired: no error flash", p)
		}
	}
	if rec := safetyPost(t, s, "/safety/approvals/ap-1?decision=deny", nil, true); !strings.Contains(html.UnescapeString(rec.Body.String()), `role="alert">`+approvalsOff) {
		t.Errorf("a Datastar decision with no approvals: %s", rec.Body.String())
	}
}

func TestSafety_RendersModes(t *testing.T) {
	s := safetyServer(&fakeSafety{perms: safetyPerms()}, nil, SafetyFacts{Account: "dylan"})
	page := get(t, s, "/safety").Body.String()
	body := html.UnescapeString(page)
	for _, want := range []string{
		`<p class="dim">Discord and iMessage conversations have their own settings on the <a href="/access">Access</a> page.</p>`,
		"Allowed without asking until Tenant restarts.",
		"Can create and change files on this computer without asking you.",
		"Can't do things that can't be undone, like deleting files, dropping database tables or buying something. It won't ask.",
		"Asks you before it can click, type and submit forms on websites.",
		"An update added 3 new safety checks. Your agent asks you first until you choose.",
		"<b>Share private data</b>: asks before it can send private information it has read (mail, files, tickets) to an outside service.",
		`<form method="POST" action="/safety/new" data-on:submit__prevent__throttle.1s="@post('/safety/new', {contentType:'form', retryMaxCount:0})"><button type="submit" class="btn on">Keep them at Ask</button></form>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, gone := range []string{"These settings cover", "Each check is its own question", "If nobody answers", "add a rule on the"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still says %q", gone)
		}
	}
	if n := strings.Count(page, `<span class="tag-new">New</span>`); n != 3 {
		t.Errorf("%d New tags, want 3", n)
	}
	exec := page[strings.Index(page, `id="perm-exec"`):strings.Index(page, `id="perm-write"`)]
	if !strings.Contains(exec, `<input type="hidden" name="mode" value="ask"><button type="submit" class="btn sm">Ask me again</button>`) {
		t.Errorf("the session grant has no Ask me again:\n%s", exec)
	}
	if n := strings.Count(page, `<details class="confirm-step go">`); n != 7 {
		t.Errorf("%d Allow confirm steps, want 7 (not on write, already allowed)", n)
	}
	write := page[strings.Index(page, `id="perm-write"`):strings.Index(page, `id="perm-destructive"`)]
	if strings.Contains(write, "confirm-step") || !strings.Contains(write, `<button type="button" class="btn sm on" disabled aria-pressed="true">Allow</button>`) {
		t.Errorf("an allowed row still offers Allow:\n%s", write)
	}
	if strings.Contains(body, "Discord conversations:") {
		t.Error("a Discord line with no relay running")
	}
}

func TestSafety_AllowConsequenceFromFacts(t *testing.T) {
	const self = "With this on, your agent could also change its own settings and answer its own requests on this page."
	for _, tc := range []struct {
		name        string
		facts       SafetyFacts
		exec, sbox  string
		execHasSelf bool
	}{
		{"SYSTEM", SafetyFacts{Account: `NT AUTHORITY\SYSTEM`, System: true},
			"Let your agent run commands and programs on this computer without asking you? Commands run as SYSTEM, which has full control of this Windows computer. " + self,
			"Commands run as SYSTEM, which has full control of this Windows computer. " + self, true},
		{"account", SafetyFacts{Account: "dylan"},
			"Commands run as dylan, with everything that account can do. " + self,
			"Commands run as dylan, with everything that account can do. " + self, true},
		{"sandboxed", SafetyFacts{Account: "dylan", Sandboxed: true},
			"Let your agent run commands and programs on this computer without asking you? Commands run inside the sandbox.",
			"Commands run as dylan, with everything that account can do. " + self, false},
		{"sandbox down", SafetyFacts{Account: "dylan", Sandboxed: true, SandboxDown: true},
			"Let your agent run commands and programs on this computer without asking you? The sandbox could not start: commands ask to run outside it, or fail.",
			"Commands run as dylan, with everything that account can do. " + self, false},
		{"scheduled jobs on the host", SafetyFacts{Account: "dylan", Sandboxed: true, Unconfined: []string{"Discord", "scheduled jobs"}},
			"Commands run inside the sandbox. Commands from Discord, scheduled jobs run outside the sandbox.",
			"Commands run as dylan, with everything that account can do. " + self, false},
		{"unknown", SafetyFacts{},
			"Commands run as the account Tenant runs under, with everything that account can do.", self, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := safetyServer(&fakeSafety{perms: safetyPerms()}, nil, tc.facts).modeRows()
			exec, sbox := rows[0].Allow, rows[7].Allow
			if !strings.Contains(exec, tc.exec) || strings.Contains(exec, self) != tc.execHasSelf {
				t.Errorf("Run commands: %q", exec)
			}
			if !strings.Contains(sbox, tc.sbox) {
				t.Errorf("Leave the sandbox: %q", sbox)
			}
			if web := rows[3].Allow; web != "Let your agent click, type and submit forms on websites without asking you?" {
				t.Errorf("Act on websites: %q", web)
			}
			if got := rows[0].Consequence; !strings.HasPrefix(got, "Allowed without asking until Tenant restarts.") || strings.Contains(got, self) != tc.execHasSelf {
				t.Errorf("Run commands, granted: %q", got)
			}
		})
	}
	perms := safetyPerms()
	perms[7].Mode = "allow"
	rows := safetyServer(&fakeSafety{perms: perms}, nil, SafetyFacts{Account: "dylan", Sandboxed: true}).modeRows()
	if exec := rows[0].Allow; strings.Contains(exec, "inside the sandbox") || !strings.Contains(exec, "Commands run as dylan") {
		t.Errorf("Run commands, the sandbox allowed: %q", exec)
	}
	if sbox := rows[7].Consequence; !strings.HasSuffix(sbox, "without asking you. Commands run as dylan, with everything that account can do. "+self) {
		t.Errorf("Leave the sandbox, allowed: %q", sbox)
	}
	page := html.UnescapeString(get(t, safetyServer(&fakeSafety{perms: safetyPerms()}, nil, SafetyFacts{System: true}), "/safety").Body.String())
	if !strings.Contains(page, "<p>Let your agent run commands and programs on this computer without asking you? Commands run as SYSTEM") {
		t.Error("the confirm step doesn't show the facts-built consequence")
	}
}

func TestSafety_DiscordLine(t *testing.T) {
	for _, running := range []bool{true, false} {
		s := safetyServer(&fakeSafety{perms: safetyPerms()}, &fakeQueue{}, SafetyFacts{})
		s.SetAccess(&fakeAccess{view: AccessView{RelayRunning: running, DiscordPerms: []PermissionRow{
			{Category: "exec", Mode: "deny"}, {Category: "write", Mode: "allow"}, {Category: "web", Mode: "ask"},
		}}})
		body := get(t, s, "/safety").Body.String()
		for _, want := range []string{
			`<div class="perm-other">Discord conversations: not allowed. <a href="/access">Change on Access</a></div>`,
			"Discord conversations: allowed without asking.", "Discord conversations: asks first.",
		} {
			if strings.Contains(body, want) != running {
				t.Errorf("relay running %v: %q shown %v", running, want, !running)
			}
		}
	}
}

func TestSafety_ModeForm(t *testing.T) {
	fs := &fakeSafety{perms: safetyPerms()}
	s := safetyServer(fs, nil, SafetyFacts{})
	msg, e := flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"exec"}, "mode": {"deny"}}, false))
	if e != "" || msg != "Run commands: your agent can't do this now." || !slices.Equal(fs.called(), []string{"dashboard|exec|deny"}) {
		t.Errorf("deny: msg %q err %q calls %q", msg, e, fs.called())
	}
	for _, m := range []string{"allow", "ALLOW", " allow", "on", "always", "yes", ""} {
		rec := safetyPost(t, s, "/safety/mode", url.Values{"category": {"web"}, "mode": {m}}, false)
		if rec.Code != http.StatusPreconditionRequired {
			t.Errorf("mode %q without confirm = %d, want 428", m, rec.Code)
		}
	}
	fs.calls = nil
	_, e = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"web"}, "mode": {"on"}, "confirm": {"yes"}}, false))
	if e != "Choose Ask, Allow or Deny. Nothing changed." || len(fs.called()) != 0 {
		t.Errorf("mode=on confirmed: err %q calls %q", e, fs.called())
	}
	msg, _ = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"web"}, "mode": {"ALLOW"}, "confirm": {"yes"}}, false))
	if msg != "Act on websites: your agent goes ahead without asking." || !slices.Equal(fs.called(), []string{"dashboard|web|allow"}) {
		t.Errorf("ALLOW confirmed: msg %q calls %q", msg, fs.called())
	}
	_, e = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"nope"}, "mode": {"ask"}}, false))
	if e != "That safety check doesn't exist. Nothing changed." {
		t.Errorf("unknown category: %q", e)
	}
	fs = &fakeSafety{perms: safetyPerms()}
	s = safetyServer(fs, nil, SafetyFacts{})
	msg, _ = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"exec"}, "mode": {"ask"}}, false))
	if msg != "Run commands: your agent asks you again from now on." || !slices.Equal(fs.called(), []string{"dashboard|exec|ask"}) {
		t.Errorf("Ask me again: msg %q calls %q", msg, fs.called())
	}
	c := installCapture(t)
	fs.err = errors.New("settings.main.json: permission denied")
	_, e = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"exec"}, "mode": {"deny"}}, false))
	if e != "Couldn't change Run commands. Nothing changed." || !c.has("2201", "action=safety mode", "permission denied") {
		t.Errorf("raw error: flash %q, logged %v", e, c.lines())
	}
	fs.err = PlainError("Settings are read-only on this computer.")
	if _, e = flash(t, safetyPost(t, s, "/safety/mode", url.Values{"category": {"exec"}, "mode": {"deny"}}, false)); e != "Settings are read-only on this computer." {
		t.Errorf("plain error: flash %q", e)
	}
}

func TestSafety_KeepNew(t *testing.T) {
	fs := &fakeSafety{perms: safetyPerms()}
	s := safetyServer(fs, nil, SafetyFacts{})
	msg, e := flash(t, safetyPost(t, s, "/safety/new", nil, false))
	want := []string{"dashboard|egress|ask", "dashboard|mcp|ask", "dashboard|sandbox|ask"}
	if e != "" || msg != "Kept at Ask: Share private data, Connect remote services, Leave the sandbox. Your agent asks you first." || !slices.Equal(fs.called(), want) {
		t.Errorf("msg %q err %q calls %q", msg, e, fs.called())
	}
	if body := get(t, s, "/safety").Body.String(); strings.Contains(body, "/safety/new") || strings.Contains(body, "tag-new") {
		t.Error("the New banner or tags outlived the choice")
	}
	if msg, _ = flash(t, safetyPost(t, s, "/safety/new", nil, false)); msg != "There are no new safety checks to review." {
		t.Errorf("again: %q", msg)
	}
}

func TestSafety_QueueNamesTheFleetMachine(t *testing.T) {
	fq := &fakeQueue{}
	fq.add(PendingApproval{ID: "ap-fleet", Category: "exec", Action: "os_exec_dangerous", AgeSecs: 1, Origin: "local",
		Detail: `[host m0123456789abcdef "web1"] rm -rf /srv/old`, Host: "m0123456789abcdef", HostName: "web1"},
		PendingApproval{ID: "ap-odd", Category: "write", Action: "os_write", AgeSecs: 2, Origin: "local", SessionOK: true,
			Detail: `[host m0123456789abcdee "<b>"] /etc/motd`, Host: "m0123456789abcdee", HostName: "<b>"})
	s := safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{Account: "dylan"})
	page := get(t, s, "/safety").Body.String()
	it := item(t, page, "ap-fleet")
	if !strings.Contains(it, "<b>On the machine &#34;web1&#34;: your agent wants to run commands and programs</b>") || strings.Contains(it, "on this computer") {
		t.Errorf("the card for a fleet machine:\n%s", it)
	}
	if !strings.Contains(it, `[host m0123456789abcdef &#34;web1&#34;] rm -rf /srv/old`) {
		t.Errorf("the card's detail does not name the machine:\n%s", it)
	}
	odd := item(t, page, "ap-odd")
	if !strings.Contains(odd, "On the machine &#34;&lt;b&gt;&#34;: your agent wants to create and change files</b>") || strings.Contains(odd, "Allow for the rest of this session") {
		t.Errorf("a machine's name is escaped and its card has no session step:\n%s", odd)
	}
}

func TestSafety_QueueRender(t *testing.T) {
	fq := &fakeQueue{}
	fq.add(queueItems("line\n<script>alert(1)</script>")...)
	fq.add(PendingApproval{ID: `ap-"x`, Category: "exec", Action: "os_exec", Detail: "quoted", AgeSecs: 1, Origin: "local", SessionOK: true},
		PendingApproval{ID: "ap-long", Category: "web", Action: "web_click", Detail: strings.Repeat("x\n", 9), AgeSecs: 2, Origin: "local"},
		PendingApproval{ID: "ap-wide", Category: "exec", Action: "os_exec", Detail: "curl " + strings.Repeat("q", 500) + "; rm -rf ~/Documents", AgeSecs: 3, Origin: "local"})
	s := safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{Account: "dylan"})
	page := get(t, s, "/safety").Body.String()

	var order []string
	for _, m := range regexp.MustCompile(`id="q-([^"]+)"`).FindAllStringSubmatch(page, -1) {
		order = append(order, html.UnescapeString(m[1]))
	}
	if want := []string{"ap-alert", "ap-write", "ap-exec", "ap-rule", "ap-imsg", "ap-pair", "ap-wide", "ap-long", `ap-"x`}; !slices.Equal(order, want) {
		t.Errorf("order %q, want oldest first %q", order, want)
	}
	for id, want := range map[string]string{
		"ap-exec":  "<b>Your agent wants to run commands and programs on this computer</b>",
		"ap-pair":  "<b>Another computer wants to pair with this one</b>",
		"ap-alert": "<b>Tenant wants to look into an alert</b>",
		"ap-imsg":  `<div class="dim">imessage_send · from iMessage · waiting less than a minute</div>`,
	} {
		if it := item(t, page, id); !strings.Contains(it, want) {
			t.Errorf("%s lacks %q:\n%s", id, want, it)
		}
	}
	if strings.Contains(page, "<script>alert") || !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("the detail isn't escaped")
	}
	if it := item(t, page, "ap-alert"); !strings.Contains(it, "alert_investigate · waiting 1 h") {
		t.Errorf("the dim line:\n%s", it)
	}
	if it := item(t, page, "ap-&#34;x"); strings.Contains(it, "<button") {
		t.Errorf("an ID with a quote got buttons:\n%s", it)
	}
	if it := item(t, page, "ap-long"); !strings.Contains(it, "This request is 10 lines long. Read all of it before you allow it.") {
		t.Errorf("no long-request note:\n%s", it)
	}
	if it := item(t, page, "ap-wide"); !strings.Contains(it, "This request is long. Read all of it before you allow it.") {
		t.Errorf("no note on a long one-line request:\n%s", it)
	}
	if strings.Contains(item(t, page, "ap-exec"), "q-long") {
		t.Error("a short request has the long-request note")
	}
	for _, id := range []string{"ap-exec", "ap-write", "ap-rule", "ap-imsg", "ap-pair", "ap-alert"} {
		if got := strings.Contains(item(t, page, id), "Allow for the rest of this session"); got != (id == "ap-write") {
			t.Errorf("%s offers the session step: %v", id, got)
		}
	}
	w := item(t, page, "ap-write")
	for _, want := range []string{
		`<details class="confirm-step go q-session" data-preserve-attr="open">`,
		"Your agent can create and change files on this computer without asking again until you turn it off on this page or Tenant restarts.",
		`data-indicator:_sending data-attr:disabled="$_sending"`,
		`<button type="button" class="btn" data-indicator:_sending`,
	} {
		if !strings.Contains(w, want) {
			t.Errorf("ap-write lacks %q:\n%s", want, w)
		}
	}
	if p := item(t, page, "ap-pair"); !strings.Contains(p, `<details class="confirm-step go" data-preserve-attr="open"><summary class="btn on"><span class="c-open">Allow once</span>`) ||
		!strings.Contains(html.UnescapeString(p), "Only allow if the person pairing told you the same PIN") {
		t.Errorf("pairing's Allow once isn't a confirm step:\n%s", p)
	}
	fq.add(PendingApproval{ID: "ap-sbox", Category: "sandbox", Action: "os_exec_unsandboxed", Detail: "cat ~/.ssh/id_ed25519", AgeSecs: 1, Origin: "local", SessionOK: true})
	s = safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{Sandboxed: true})
	page = get(t, s, "/safety").Body.String()
	if !strings.Contains(item(t, page, "ap-exec"), "Allow for the rest of this session") {
		t.Error("sandboxed exec has no session step")
	}
	if strings.Contains(item(t, page, "ap-sbox"), "Allow for the rest of this session") {
		t.Error("Leave the sandbox offers the session step")
	}
	if _, e := flash(t, safetyPost(t, s, "/safety/approvals/ap-sbox?confirm=yes&decision=approve_session", nil, false)); e != notAvailable || len(fq.calls()) != 0 {
		t.Errorf("a session grant for Leave the sandbox: err %q calls %q", e, fq.calls())
	}
	perms := safetyPerms()
	perms[7].Mode = "allow"
	page = get(t, safetyServer(&fakeSafety{perms: perms}, fq, SafetyFacts{Sandboxed: true}), "/safety").Body.String()
	if strings.Contains(item(t, page, "ap-exec"), "Allow for the rest of this session") {
		t.Error("exec offers the session step with Leave the sandbox allowed")
	}
	page = get(t, safetyServer(nil, fq, SafetyFacts{Sandboxed: true}), "/safety").Body.String()
	if strings.Contains(page, "Allow for the rest of this session") {
		t.Error("a session step with no modes card to end it")
	}
}

func TestSafety_DecideURL(t *testing.T) {
	for _, tc := range []struct {
		it       ApprovalItem
		decision string
		want     string
	}{
		{ApprovalItem{ID: "ap-1"}, "approve", "/safety/approvals/ap-1?decision=approve"},
		{ApprovalItem{ID: "ap-1"}, "deny", "/safety/approvals/ap-1?decision=deny"},
		{ApprovalItem{ID: "ap-1"}, "approve_session", "/safety/approvals/ap-1?confirm=yes&decision=approve_session"},
		{ApprovalItem{ID: "ap-1", Pairing: true}, "approve", "/safety/approvals/ap-1?confirm=yes&decision=approve"},
		{ApprovalItem{ID: "ap-1", Pairing: true}, "deny", "/safety/approvals/ap-1?decision=deny"},
		{ApprovalItem{ID: "a/'b"}, "deny", "/safety/approvals/a%2F%27b?decision=deny"},
	} {
		if got := tc.it.DecideURL(tc.decision); got != tc.want {
			t.Errorf("%+v %s = %q, want %q", tc.it, tc.decision, got, tc.want)
		}
	}
}

func TestSafety_Decide(t *testing.T) {
	newQ := func() (*Server, *fakeQueue) {
		fq := &fakeQueue{}
		fq.add(queueItems("x")...)
		return safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{Account: "dylan"}), fq
	}
	decide := func(s *Server, id, decision string, confirm, datastar bool) *httptest.ResponseRecorder {
		q := url.Values{"decision": {decision}}
		if confirm {
			q.Set("confirm", "yes")
		}
		return safetyPost(t, s, "/safety/approvals/"+url.PathEscape(id)+"?"+q.Encode(), nil, datastar)
	}

	s, fq := newQ()
	rec := decide(s, "ap-exec", "approve", false, true)
	body := rec.Body.String()
	if !strings.Contains(body, "event: datastar-patch-elements") || !strings.Contains(body, `id="approval-queue"`) ||
		!strings.Contains(body, `<div id="approval-note"><div class="banner ok" role="status">Allowed once. Your agent is carrying on.</div></div>`) ||
		strings.Contains(body, `id="q-ap-exec"`) || !slices.Equal(fq.calls(), []string{"ap-exec|approve"}) {
		t.Errorf("approve: calls %q\n%s", fq.calls(), body)
	}
	if msg, _ := flash(t, decide(s, "ap-write", "deny", false, false)); msg != "Denied. Your agent was told no." {
		t.Errorf("deny without Datastar: %q", msg)
	}

	s, fq = newQ()
	for _, tc := range []struct{ id, decision string }{
		{"ap-write", "approve_always"}, {"ap-write", "bogus"}, {"ap-write", "APPROVE"},
		{"ap-exec", "approve_session"},
		{"ap-imsg", "approve_session"},
		{"ap-rule", "approve_session"},
		{"ap-pair", "approve_session"},
	} {
		if _, e := flash(t, decide(s, tc.id, tc.decision, true, false)); e != notAvailable {
			t.Errorf("%s %s: err %q", tc.id, tc.decision, e)
		}
	}
	if len(fq.calls()) != 0 {
		t.Errorf("Decide called for a refused choice: %q", fq.calls())
	}

	for _, tc := range []struct {
		id, decision string
		code         int
	}{
		{"ap-write", "approve_session", http.StatusPreconditionRequired},
		{"ap-pair", "approve", http.StatusPreconditionRequired},
		{"ap-write", "bogus", http.StatusPreconditionRequired},
		{"ap-pair", "deny", http.StatusSeeOther},
	} {
		if rec := decide(s, tc.id, tc.decision, false, false); rec.Code != tc.code {
			t.Errorf("%s %s without confirm = %d, want %d", tc.id, tc.decision, rec.Code, tc.code)
		}
	}
	if msg, _ := flash(t, decide(s, "ap-write", "approve_session", true, false)); msg != "Allowed for this session." {
		t.Errorf("session: %q", msg)
	}
	if msg, _ := flash(t, decide(s, "ap-alert", "approve", false, false)); msg != "Allowed once. Your agent is carrying on." {
		t.Errorf("an alert's Allow once: %q", msg)
	}
	if want := []string{"ap-pair|deny", "ap-write|approve_session", "ap-alert|approve"}; !slices.Equal(fq.calls(), want) {
		t.Errorf("calls %q, want %q", fq.calls(), want)
	}

	if _, e := flash(t, decide(s, "ap-write", "approve", false, false)); e != alreadyAnswered {
		t.Errorf("already gone: %q", e)
	}
	c := installCapture(t)
	s, fq = newQ()
	fq.err = errors.New(`approval "ap-exec" not found (already resolved or expired)`)
	body = decide(s, "ap-exec", "deny", false, true).Body.String()
	if !strings.Contains(html.UnescapeString(body), `<div class="banner err" role="alert">`+alreadyAnswered) || strings.Contains(body, "not found") ||
		!c.has("2201", "action=approval decide") {
		t.Errorf("a lost race:\n%s", body)
	}
}

func TestSafety_ChatHasQueue(t *testing.T) {
	body := get(t, New(Config{}, nil, nil, nil, nil, nil), "/chat").Body.String()
	q := strings.Index(body, `<div class="chat-q"><div id="approval-queue"></div><div id="approval-note"></div></div>`)
	if q < 0 || q < strings.Index(body, `id="chat-log"`) || q > strings.Index(body, `class="composer"`) {
		t.Errorf("no queue between the transcript and the composer:\n%s", body)
	}
}

func TestSafety_States(t *testing.T) {
	fq := &fakeQueue{}
	withQ := safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{})
	for _, tc := range []struct {
		state, path string
		s           *Server
		want        string
	}{
		{"off", "/safety", safetyServer(nil, nil, SafetyFacts{}), `<div class="card state-off">Approvals and safety settings aren&#39;t available on this Tenant.</div>`},
		{"empty", "/safety", withQ, `<div class="q-empty"><div class="empty">Nothing is waiting for you.</div></div>`},
		{"error", "/safety?err=Nope.", withQ, `<div class="banner err" role="alert">Nope.</div>`},
		{"success", "/safety?msg=Saved.", withQ, `<div class="banner ok" role="status">Saved.</div>`},
	} {
		if body := get(t, tc.s, issued(tc.path)).Body.String(); !strings.Contains(body, tc.want) {
			t.Errorf("%s: lacks %s", tc.state, tc.want)
		}
	}
	fq.add(PendingApproval{ID: "ap-1", Category: "exec"})
	if got := uiStatus(t, withQ); !strings.Contains(got, `1 action is waiting for your OK. <a href="/safety">Answer it</a>`) {
		t.Errorf("busy: the strip says %s", got)
	}
}

func TestSafety_SessionGrantNamesWhatEndsIt(t *testing.T) {
	fq := &fakeQueue{}
	fq.add(PendingApproval{ID: "ap-write", Category: "write", Action: "os_write", Detail: "x", Origin: "local", SessionOK: true})
	s := safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{})
	const row, card = "Allowed without asking until you open an earlier conversation or Tenant restarts.",
		"until you turn it off on this page, open an earlier conversation, or Tenant restarts."
	if body := get(t, s, "/safety").Body.String(); strings.Contains(body, "open an earlier conversation") {
		t.Error("a Tenant without Conversations says that opening one ends the grant")
	}
	s.SetChatSessions(&pastChat{})
	body := get(t, s, "/safety").Body.String()
	for _, want := range []string{row, card} {
		if !strings.Contains(body, want) {
			t.Errorf("with Conversations, the page lacks %q", want)
		}
	}
}
