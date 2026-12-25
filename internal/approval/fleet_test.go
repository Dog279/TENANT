package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tenant/internal/control"
	"tenant/internal/logs"
)

type fleetRig struct {
	t      *testing.T
	host   *Broker
	master *Rules
	fleet  *Fleet

	asker  *Broker
	answer control.ApprovalDecision
	shown  []control.ApprovalRequest
}

func newFleetRig(t *testing.T, ids ...string) *fleetRig {
	t.Helper()
	r := &fleetRig{t: t, host: newTestBroker(testLog()), master: NewRules(), fleet: NewFleet(testCategorize), answer: control.DenyOnce}
	r.host.SetRules(r.master)
	r.host.SetReadOnly(func(c string) bool { return strings.HasPrefix(c, "ls") })
	r.asker = newTestDiscordBroker(testLog())
	r.asker.SetRules(NewRules())
	r.asker.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		r.shown = append(r.shown, req)
		return r.answer
	})
	for _, id := range ids {
		if err := r.fleet.Put(id, Scheme{}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *fleetRig) attended() Origin { return Origin{Name: "local", Open: true, Asker: r.asker} }

func (r *fleetRig) confirm(o Origin, id, action, detail string) (ok bool, prompts int) {
	r.t.Helper()
	before := len(r.shown)
	ok = r.fleet.For(o, Machine{ID: id, Name: "box-" + id}).Confirm(context.Background(), action, detail)
	return ok, len(r.shown) - before
}

func (r *fleetRig) scheme(id string) Scheme {
	r.t.Helper()
	s, err := r.fleet.Scheme(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *fleetRig) rested(id string) {
	r.t.Helper()
	b, err := r.fleet.Child(id)
	if err != nil {
		r.t.Fatal(err)
	}
	b.limit.mu.Lock()
	b.limit.spent = 0
	b.limit.mu.Unlock()
}

func schemeJSON(s Scheme) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestFleet_AlwaysStaysOnItsMachine(t *testing.T) {
	r := newFleetRig(t, "aaaa", "bbbb")
	bBefore := schemeJSON(r.scheme("bbbb"))
	processWide := DefaultRules.Snapshot()

	r.answer = control.ApproveAlways
	if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "systemctl status nginx"); !ok || n != 1 {
		t.Fatalf("always on aaaa: ok %v after %d prompt(s), want approved after one", ok, n)
	}
	if got := r.scheme("aaaa").ToolRules["os_exec(systemctl status *)"]; got != "allow" {
		t.Fatalf("aaaa's rules = %v, want the command's family allowed", r.scheme("aaaa").ToolRules)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "web_interact", "click Buy"); !ok {
		t.Fatal("always must approve")
	}
	if err := r.fleet.Put("aaaa", Scheme{Permissions: r.scheme("aaaa").Permissions, ToolRules: map[string]string{
		"os_exec(systemctl status *)": "allow", "x_post": "ask"}}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "x_post", "hello"); !ok {
		t.Fatal("always must approve")
	}
	a := r.scheme("aaaa")
	if a.Permissions[CatWeb] != "allow" || a.ToolRules["x_post"] != "allow" || a.Permissions[CatExec] != "ask" {
		t.Fatalf("aaaa after three always answers: %+v", a)
	}

	if got := schemeJSON(r.scheme("bbbb")); got != bBefore {
		t.Fatalf("bbbb's scheme moved:\n%s\nwas\n%s", got, bBefore)
	}
	if rules := r.master.Snapshot(); len(rules) != 0 {
		t.Fatalf("the master gained rules: %v", rules)
	}
	if now := DefaultRules.Snapshot(); !maps.Equal(now, processWide) {
		t.Fatalf("the process-wide rules moved: %v, were %v", now, processWide)
	}
	for cat, mode := range r.host.Modes() {
		if mode != "ask" {
			t.Fatalf("the master's %s turned to %s", cat, mode)
		}
	}

	r.answer = control.DenyOnce
	for _, tc := range [][2]string{{"os_exec", "systemctl status sshd"}, {"web_interact", "click"}, {"x_post", "again"}} {
		if ok, n := r.confirm(r.attended(), "aaaa", tc[0], tc[1]); !ok || n != 0 {
			t.Errorf("aaaa %s: ok %v, %d prompt(s); its saved answer must stand", tc[0], ok, n)
		}
		if ok, n := r.confirm(r.attended(), "bbbb", tc[0], tc[1]); ok || n != 1 {
			t.Errorf("bbbb %s: ok %v, %d prompt(s); aaaa's answer must not carry", tc[0], ok, n)
		}
		r.host.SetAsk(r.asker.ask)
		before := len(r.shown)
		if ok := r.host.Confirm(context.Background(), tc[0], tc[1]); ok || len(r.shown)-before != 1 {
			t.Errorf("master %s: ok %v, %d prompt(s); aaaa's answer must not carry", tc[0], ok, len(r.shown)-before)
		}
	}

	if err := r.fleet.Put("cccc", mustInherit(t, r.fleet, Scheme{ToolRules: r.master.Snapshot()})); err != nil {
		t.Fatal(err)
	}
	if err := r.master.Set("os_exec(make test *)", "allow"); err != nil {
		t.Fatal(err)
	}
	if !r.host.Confirm(context.Background(), "os_exec", "make test -v") {
		t.Fatal("the master's own rule must allow it on the master")
	}
	if ok, n := r.confirm(r.attended(), "cccc", "os_exec", "make test -v"); ok || n != 1 {
		t.Fatalf("cccc: ok %v, %d prompt(s); a later master rule must not reach it", ok, n)
	}
}

func mustInherit(t *testing.T, f *Fleet, local Scheme) Scheme {
	t.Helper()
	s, err := f.Inherit(local)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFleet_TwoChecks(t *testing.T) {
	modes := []Mode{ModeAllow, ModeAsk, ModeDeny}
	for _, attended := range []bool{true, false} {
		for _, origin := range modes {
			for _, target := range modes {
				for _, action := range [][2]string{{"os_write", "write /etc/motd"}, {"os_exec", "uptime"}} {
					name := fmt.Sprintf("attended=%v/origin=%s/target=%s/%s", attended, origin, target, action[0])
					t.Run(name, func(t *testing.T) {
						r := newFleetRig(t)
						cat := testCategorize(action[0])
						if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{cat: target.String()}}); err != nil {
							t.Fatal(err)
						}
						relay := r.asker
						if !attended {
							relay = newTestDiscordBroker(testLog())
						}
						if _, err := relay.SetPermission(cat, origin.String()); err != nil {
							t.Fatal(err)
						}
						r.answer = control.ApproveOnce
						ok, prompts := r.confirm(RelayOrigin(relay, true), "aaaa", action[0], action[1])

						want := max(severity(origin), severity(target))
						switch {
						case want == 2 && (ok || prompts != 0):
							t.Fatalf("a deny on either side: ok %v, %d prompt(s)", ok, prompts)
						case want == 1 && attended && (!ok || prompts != 1):
							t.Fatalf("an ask on either side, attended: ok %v, %d prompt(s); want one prompt, then the operator's yes", ok, prompts)
						case want == 1 && !attended && (ok || prompts != 0):
							t.Fatalf("an ask on either side, unattended: ok %v, %d prompt(s); ask must be deny", ok, prompts)
						case want == 0 && (!ok || prompts != 0):
							t.Fatalf("allowed on both sides: ok %v, %d prompt(s)", ok, prompts)
						}
						if want == 1 && attended {
							r.answer = control.DenyOnce
							if ok, _ := r.confirm(RelayOrigin(relay, true), "aaaa", action[0], action[1]); ok {
								t.Fatal("the operator denied the prompt")
							}
						}
					})
				}
			}
		}
	}
}

func severity(m Mode) int { return map[Mode]int{ModeAllow: 0, ModeAsk: 1, ModeDeny: 2}[m] }

func TestFleet_OriginAskSavesNothing(t *testing.T) {
	r := newFleetRig(t)
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatWrite: "allow"}, ToolRules: map[string]string{"os_exec(uptime)": "allow"}}); err != nil {
		t.Fatal(err)
	}
	before := schemeJSON(r.scheme("aaaa"))
	for _, d := range []control.ApprovalDecision{control.ApproveAlways, control.ApproveSession} {
		r.answer = d
		for range 2 {
			for _, a := range [][2]string{{"os_write", "write x"}, {"os_exec", "uptime"}} {
				if ok, n := r.confirm(RelayOrigin(r.asker, true), "aaaa", a[0], a[1]); !ok || n != 1 {
					t.Fatalf("%s: ok %v, %d prompt(s); the origin asks every time", a[0], ok, n)
				}
			}
		}
	}
	if got := schemeJSON(r.scheme("aaaa")); got != before {
		t.Fatalf("the machine's scheme moved:\n%s\nwas\n%s", got, before)
	}
	if len(r.asker.Rules()) != 0 || r.asker.Modes()[CatWrite] != "ask" {
		t.Fatalf("the origin's own settings moved: rules %v, modes %v", r.asker.Rules(), r.asker.Modes())
	}
}

func TestFleet_SessionCoversOneRequest(t *testing.T) {
	r := newFleetRig(t, "aaaa")
	r.answer = control.ApproveSession
	for i := range 3 {
		for _, a := range [][2]string{{"os_exec", "uptime"}, {"os_write", "write x"}, {"web_interact", "click"}} {
			if ok, n := r.confirm(r.attended(), "aaaa", a[0], a[1]); !ok || n != 1 {
				t.Fatalf("round %d, %s: ok %v, %d prompt(s); every request asks", i, a[0], ok, n)
			}
		}
		r.rested("aaaa")
	}
	if s := r.scheme("aaaa"); len(s.ToolRules) != 0 || s.Permissions[CatExec] != "ask" {
		t.Fatalf("a session answer changed the scheme: %+v", s)
	}
	child, err := r.fleet.Child("aaaa")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range child.Permissions() {
		if p.Session {
			t.Fatalf("%s shows a session grant on a machine", p.Category)
		}
	}
	done := make(chan bool, 1)
	go func() {
		done <- r.fleet.For(LocalOrigin(r.host), Machine{ID: "aaaa"}).Confirm(context.Background(), "os_write", "write x")
	}()
	id := waitPending(t, r.host)
	if p := r.host.Pending()[0]; p.SessionOK {
		t.Fatalf("a machine's card offers a session grant: %+v", p)
	}
	r.host.Resolve(id, control.ApproveSession)
	if !<-done {
		t.Fatal("approved for the session: refused")
	}
	go func() { done <- r.host.Confirm(context.Background(), "os_write", "write x") }()
	id = waitPending(t, r.host)
	if p := r.host.Pending()[0]; !p.SessionOK {
		t.Fatalf("the master's own card lost its session grant: %+v", p)
	}
	r.host.Resolve(id, control.DenyOnce)
	<-done
}

func TestFleet_RelayLockBinds(t *testing.T) {
	r := newFleetRig(t)
	if err := r.fleet.Put("aaaa", Scheme{ToolRules: map[string]string{"os_exec": "allow"}}); err != nil {
		t.Fatal(err)
	}
	r.asker.SetPermission(CatExec, "allow")
	r.asker.SetLock(func(_, cat string) bool { return cat == CatExec })
	if ok, n := r.confirm(RelayOrigin(r.asker, true), "aaaa", "os_exec", "uptime"); ok || n != 0 {
		t.Fatalf("locked on the relay: ok %v, %d prompt(s)", ok, n)
	}
}

func TestFleet_NotOpenedRefusesEverything(t *testing.T) {
	r := newFleetRig(t)
	open := Scheme{Permissions: map[string]string{}}
	for _, c := range Categories {
		open.Permissions[c] = "allow"
	}
	for _, id := range []string{"aaaa", "bbbb"} {
		if err := r.fleet.Put(id, open); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range Categories {
		r.asker.SetPermission(c, "allow")
	}
	yes := func(string, string) bool { return true }
	actions := []string{"fleet_read", "fleet_list_dir", "os_read_file", "os_exec", "os_write", "web_interact", "anything_else"}

	closed := map[string]Origin{
		"relay, switch off":         RelayOrigin(r.asker, false),
		"cron job, no machine list": CronOrigin(nil, yes),
		"cron job, empty list":      CronOrigin([]string{}, yes),
		"the zero origin":           {},
		"cron job, another machine": CronOrigin([]string{"bbbb"}, yes),
		"cron job, a revoked id":    CronOrigin([]string{"gone"}, yes),
	}
	for name, o := range closed {
		id := "aaaa"
		if name == "cron job, a revoked id" {
			id = "gone"
		}
		if err := r.fleet.For(o, Machine{ID: id}).Reach(); err == nil {
			t.Errorf("%s: Reach allowed machine %s", name, id)
		}
		for _, action := range actions {
			if ok, n := r.confirm(o, id, action, "x"); ok || n != 0 {
				t.Errorf("%s: %s on %s: ok %v, %d prompt(s)", name, action, id, ok, n)
			}
		}
	}

	opened := map[string]Origin{
		"relay, switch on":     RelayOrigin(r.asker, true),
		"cron job, listed":     CronOrigin([]string{"aaaa"}, yes),
		"cron job, two listed": CronOrigin([]string{"bbbb", "aaaa"}, yes),
		"local":                LocalOrigin(r.host),
	}
	for name, o := range opened {
		if err := r.fleet.For(o, Machine{ID: "aaaa"}).Reach(); err != nil {
			t.Errorf("%s: Reach: %v", name, err)
		}
		if ok, _ := r.confirm(o, "aaaa", "os_exec", "uptime"); !ok {
			t.Errorf("%s: the machine allows exec, and the origin was opened", name)
		}
	}
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatExec: "deny"}}); err != nil {
		t.Fatal(err)
	}
	for name, o := range opened {
		if ok, _ := r.confirm(o, "aaaa", "os_exec", "uptime"); ok {
			t.Errorf("%s: the machine denies exec", name)
		}
	}

	if err := r.fleet.Put("aaaa", open); err != nil {
		t.Fatal(err)
	}
	onlyExec := func(action, _ string) bool { return action == "os_exec" }
	if ok, _ := r.confirm(CronOrigin([]string{"aaaa"}, onlyExec), "aaaa", "os_write", "x"); ok {
		t.Error("the cron job's own approver refused os_write")
	}
	if ok, _ := r.confirm(CronOrigin([]string{"aaaa"}, nil), "aaaa", "os_exec", "uptime"); ok {
		t.Error("a cron job with no approver may read, never act")
	}
	if err := r.fleet.Put("aaaa", Scheme{}); err != nil {
		t.Fatal(err)
	}
	if ok, n := r.confirm(CronOrigin([]string{"aaaa"}, yes), "aaaa", "os_exec", "uptime"); ok || n != 0 || len(r.host.Pending()) != 0 {
		t.Errorf("a machine that asks, from cron: ok %v, %d prompt(s), %d pending; ask must be deny", ok, n, len(r.host.Pending()))
	}

	if !r.fleet.Delete("aaaa") || r.fleet.Delete("aaaa") {
		t.Fatal("Delete must report whether there was a scheme")
	}
	for name, o := range opened {
		if err := r.fleet.For(o, Machine{ID: "aaaa"}).Reach(); err == nil {
			t.Errorf("%s: Reach allowed a machine with no scheme", name)
		}
		if ok, n := r.confirm(o, "aaaa", "os_exec", "uptime"); ok || n != 0 {
			t.Errorf("%s: a machine with no scheme: ok %v, %d prompt(s)", name, ok, n)
		}
	}
	for _, id := range []string{"", "a b", "../aaaa", "aaaa\n", strings.Repeat("a", 65), "\U0000ff41\U0000ff41\U0000ff41\U0000ff41"} {
		if err := r.fleet.For(LocalOrigin(r.host), Machine{ID: id}).Reach(); err == nil {
			t.Errorf("Reach allowed the id %q", id)
		}
		if err := r.fleet.Put(id, Scheme{}); err == nil {
			t.Errorf("Put took the id %q", id)
		}
	}
}

func TestFleet_Inherit(t *testing.T) {
	r := newFleetRig(t)
	local := Scheme{
		Permissions: map[string]string{
			CatExec: "allow", CatWrite: "allow", CatDestructive: "allow", CatSend: "allow", CatSandbox: "allow",
			CatWeb: "allow", CatEgress: "deny", "bogus": "allow",
			CatComputer: "allow",
		},
		ToolRules: map[string]string{
			"os_exec(brew install *)": "allow",
			"os_exec(rm *)":           "deny",
			"os_exec(git push)":       "ask",
			"os_write":                "allow",
			"x_post":                  "allow",
			"web_interact":            "allow",
			"mcp:h:1:write_note":      "allow",
			"delete_*":                "allow",
			"gsuite_send":             "deny",
			"bad rule":                "allow",
		},
	}
	got := mustInherit(t, r.fleet, local)
	wantModes := map[string]string{
		CatExec: "allow", CatWrite: "allow", CatDestructive: "allow", CatSend: "allow", CatSandbox: "allow",
		CatWeb: "allow", CatEgress: "deny", CatMCP: "ask", CatComputer: "ask",
	}
	if !maps.Equal(got.Permissions, wantModes) {
		t.Errorf("modes = %v\nwant    %v", got.Permissions, wantModes)
	}
	wantRules := map[string]string{
		"os_exec(brew install *)": "allow", "os_exec(rm *)": "deny", "os_exec(git push)": "ask",
		"os_write": "allow", "x_post": "allow", "web_interact": "allow", "mcp:h:1:write_note": "allow",
		"delete_*": "allow", "gsuite_send": "deny",
	}
	if !maps.Equal(got.ToolRules, wantRules) {
		t.Errorf("rules = %v\nwant    %v", got.ToolRules, wantRules)
	}
	if s := mustInherit(t, r.fleet, Scheme{Permissions: map[string]string{CatExec: "deny", CatSend: "deny"}}); s.Permissions[CatExec] != "deny" || s.Permissions[CatSend] != "deny" {
		t.Errorf("a category the master denies: %v", s.Permissions)
	}

	r.host.Allow(CatWeb, CatMCP)
	r.host.session[CatEgress] = true
	saved := Scheme{Permissions: map[string]string{CatDestructive: "deny"}}
	if r.host.Modes()[CatWeb] != "allow" {
		t.Fatal("the flag grant should be live on the master")
	}
	s := mustInherit(t, r.fleet, saved)
	if s.Permissions[CatWeb] != "ask" || s.Permissions[CatMCP] != "ask" || s.Permissions[CatEgress] != "ask" || s.Permissions[CatDestructive] != "deny" {
		t.Errorf("a flag or session grant was copied: %v", s.Permissions)
	}
	if err := r.fleet.Put("aaaa", s); err != nil {
		t.Fatal(err)
	}
	r.answer = control.DenyOnce
	if ok, n := r.confirm(r.attended(), "aaaa", "web_interact", "click"); ok || n != 1 {
		t.Errorf("web on the new machine: ok %v, %d prompt(s); the master's flag grant must not apply", ok, n)
	}
}

func TestFleet_FleetRulesAndCopyAgain(t *testing.T) {
	r := newFleetRig(t)
	for p, m := range map[string]string{
		"os_exec(systemctl status *)": "allow",
		"os_exec(rm *)":               "deny",
		"x_post":                      "deny",
		"delete_*":                    "deny",
		"pager_sen?":                  "ask",
	} {
		if err := r.fleet.Rules().Set(p, m); err != nil {
			t.Fatal(err)
		}
	}
	local := Scheme{
		Permissions: map[string]string{CatExec: "deny"},
		ToolRules: map[string]string{
			"os_exec(systemctl status *)":     "deny",
			"os_exec(systemctl status nginx)": "deny",
			"os_exec(rm -i *)":                "allow",
			"os_exec(systemctl *)":            "ask",
			"x_post":                          "allow",
			"delete_cache":                    "allow",
			"mcp:h:1:delete_all":              "ask",
			"delete_c*":                       "ask",
			"*_cache":                         "deny",
			"pager_*":                         "deny",
			"pager_sent":                      "deny",
			"gsuite_send":                     "deny",
		},
	}
	got := mustInherit(t, r.fleet, local)
	want := map[string]string{
		"os_exec(systemctl status *)": "allow", "os_exec(rm *)": "deny", "x_post": "deny", "delete_*": "deny",
		"os_exec(systemctl *)": "ask", "*_cache": "deny", "gsuite_send": "deny",
		"pager_sen?": "ask", "pager_*": "deny",
	}
	if !maps.Equal(got.ToolRules, want) {
		t.Fatalf("rules = %v\nwant    %v", got.ToolRules, want)
	}
	if err := r.fleet.Put("aaaa", got); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"systemctl status nginx", "systemctl status sshd"} {
		if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", c); !ok || n != 0 {
			t.Errorf("%q: ok %v, %d prompt(s); the fleet's rule allows it", c, ok, n)
		}
	}
	r.answer = control.ApproveOnce
	for _, a := range [][2]string{{"os_exec", "rm -i x"}, {"x_post", "hi"}, {"mcp:h:1:delete_cache", "x"}, {"mcp:h:1:delete_all", "x"}} {
		if ok, n := r.confirm(r.attended(), "aaaa", a[0], a[1]); ok || n != 0 {
			t.Errorf("%s %q: ok %v, %d prompt(s); the fleet's rule denies it", a[0], a[1], ok, n)
		}
	}

	before := schemeJSON(r.scheme("aaaa"))
	if err := r.fleet.Rules().Set("os_exec(rm *)", "allow"); err != nil {
		t.Fatal(err)
	}
	r.fleet.Rules().Remove("x_post")
	if err := r.fleet.Rules().Set("os_exec(df *)", "allow"); err != nil {
		t.Fatal(err)
	}
	local.Permissions[CatWeb] = "allow"
	local.ToolRules["gsuite_send"] = "allow"
	if got := schemeJSON(r.scheme("aaaa")); got != before {
		t.Fatalf("a confirmed machine moved:\n%s\nwas\n%s", got, before)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "os_exec", "rm -i x"); ok {
		t.Error("aaaa still denies rm: the fleet's rules changed after it was confirmed")
	}

	fresh := mustInherit(t, r.fleet, local)
	drift := r.scheme("aaaa").Drift(fresh)
	var lines []string
	for _, d := range drift {
		lines = append(lines, fmt.Sprintf("%v %s %q->%q", d.Rule, d.Key, d.Have, d.Want))
	}
	wantDrift := []string{
		`false web "ask"->"allow"`,
		`true gsuite_send "deny"->"allow"`,
		`true os_exec(df *) ""->"allow"`,
		`true os_exec(rm *) "deny"->"allow"`,
		`true x_post "deny"->"allow"`,
	}
	if !slices.Equal(lines, wantDrift) {
		t.Fatalf("drift =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(wantDrift, "\n"))
	}
	if d := fresh.Drift(fresh); len(d) != 0 {
		t.Fatalf("a scheme drifts from itself: %v", d)
	}

	if ok, _ := r.confirm(r.attended(), "aaaa", "os_exec", "df -h"); ok {
		t.Fatal("df was never allowed on aaaa")
	}
	if err := r.fleet.Put("aaaa", r.scheme("aaaa").Overlay(r.fleet.Rules().Snapshot())); err != nil {
		t.Fatal(err)
	}
	if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "df -h"); !ok || n != 0 {
		t.Errorf("after applying the fleet's rules again: df ok %v, %d prompt(s)", ok, n)
	}
	if s := r.scheme("aaaa"); s.ToolRules["x_post"] != "deny" || s.ToolRules["os_exec(rm *)"] != "allow" || s.Permissions[CatWeb] != "ask" {
		t.Errorf("after applying the fleet's rules again: %+v", s)
	}
	if err := r.fleet.Put("aaaa", fresh); err != nil {
		t.Fatal(err)
	}
	if d := r.scheme("aaaa").Drift(fresh); len(d) != 0 {
		t.Fatalf("after copying again, drift = %v", d)
	}
}

func TestFleet_NoReadOnlyOnAMachine(t *testing.T) {
	r := newFleetRig(t, "aaaa")
	if !r.host.Confirm(context.Background(), "os_exec", "ls -la") {
		t.Fatal("the master runs a read-only command unasked")
	}
	child, err := r.fleet.Child("aaaa")
	if err != nil {
		t.Fatal(err)
	}
	always := func(string) bool { return true }
	child.SetReadOnly(always)
	r.asker.SetReadOnly(always)
	for _, o := range []Origin{r.attended(), RelayOrigin(r.asker, true)} {
		if _, err := r.asker.SetPermission(CatExec, "allow"); err != nil {
			t.Fatal(err)
		}
		if ok, n := r.confirm(o, "aaaa", "os_exec", "ls -la"); ok || n != 1 {
			t.Fatalf("ls on a machine: ok %v, %d prompt(s); every command asks there", ok, n)
		}
	}
	r.answer = control.ApproveAlways
	r.confirm(r.attended(), "aaaa", "os_exec", "ls -la")
	if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "ls /tmp"); !ok || n != 0 {
		t.Fatalf("after always: ok %v, %d prompt(s)", ok, n)
	}
}

func TestFleet_MachineBrokerDecidesNothingAlone(t *testing.T) {
	r := newFleetRig(t)
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_write": "allow"}}); err != nil {
		t.Fatal(err)
	}
	child, err := r.fleet.Child("aaaa")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"os_exec", "os_write", "web_interact"} {
		if child.Confirm(context.Background(), a, "x") {
			t.Errorf("the machine's broker approved %s outside a fleet call", a)
		}
	}
	if ok, err := child.SetPermissionFrom("tui", CatWeb, "deny"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := child.SetRule("os_exec(uptime)", "deny"); err != nil {
		t.Fatal(err)
	}
	if s := r.scheme("aaaa"); s.Permissions[CatWeb] != "deny" || s.ToolRules["os_exec(uptime)"] != "deny" {
		t.Fatalf("the edit did not reach the scheme: %+v", s)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); ok {
		t.Fatal("the edited rule denies uptime")
	}
	if _, err := r.fleet.Child("nope"); err == nil {
		t.Fatal("a machine with no scheme has no broker")
	}
}

func TestFleet_ScopedAlwaysSavesNothingOnTheMaster(t *testing.T) {
	scopedSaved = nil
	r := newFleetRig(t, "aaaa")
	r.answer = control.ApproveAlways
	for range 2 {
		ok := r.fleet.For(r.attended(), Machine{ID: "aaaa"}).Confirm(context.WithValue(context.Background(), scopedKey{}, "/work"), scopedAction, "re-run")
		if !ok {
			t.Fatal("always must approve")
		}
	}
	if len(scopedSaved) != 0 {
		t.Fatalf("a machine's always ran the master's save: %q", scopedSaved)
	}
	if len(r.shown) != 2 || r.scheme("aaaa").Permissions[CatDestructive] != "ask" {
		t.Fatalf("%d prompt(s), destructive %s: always must not open the category", len(r.shown), r.scheme("aaaa").Permissions[CatDestructive])
	}
}

func TestFleet_RequestNamesTheMachine(t *testing.T) {
	r := newFleetRig(t, "aaaa")
	r.confirm(r.attended(), "aaaa", "os_exec", "uptime")
	if len(r.shown) != 1 {
		t.Fatal("no prompt")
	}
	req := r.shown[0]
	if req.Host != "aaaa" || req.HostName != "box-aaaa" || req.Detail != `[host aaaa "box-aaaa"] uptime` {
		t.Fatalf("request = host %q name %q detail %q", req.Host, req.HostName, req.Detail)
	}

	done := make(chan bool, 1)
	go func() {
		done <- r.fleet.For(LocalOrigin(r.host), Machine{ID: "aaaa", Name: "web-1"}).Confirm(context.Background(), "os_write", "write /etc/motd")
	}()
	id := waitPending(t, r.host)
	p := r.host.Pending()[0]
	if p.Host != "aaaa" || p.HostName != "web-1" || p.Detail != `[host aaaa "web-1"] write /etc/motd` || p.Origin != "local" {
		t.Fatalf("pending = %+v", p)
	}
	b, _ := json.Marshal(p)
	if !strings.Contains(string(b), `"host":"aaaa"`) || !strings.Contains(string(b), `"host_name":"web-1"`) {
		t.Fatalf("the pending item's JSON lacks the machine: %s", b)
	}
	select {
	case tr := <-r.host.Requests():
		if tr.ID != id || tr.Host != "aaaa" || tr.HostName != "web-1" || !strings.HasPrefix(tr.Detail, `[host aaaa "web-1"] `) {
			t.Fatalf("the terminal's request = %+v", tr)
		}
	case <-time.After(time.Second):
		t.Fatal("the terminal was not notified")
	}
	r.host.Resolve(id, control.ApproveOnce)
	if !<-done {
		t.Fatal("approved on the host: refused")
	}
	go func() { done <- r.host.Confirm(context.Background(), "os_write", "write x") }()
	id = waitPending(t, r.host)
	if p := r.host.Pending()[0]; p.Host != "" || p.HostName != "" || p.Detail != "write x" {
		t.Fatalf("a request of the master's own names a machine: %+v", p)
	}
	r.host.Resolve(id, control.DenyOnce)
	<-done
}

func TestFleet_HostileMachineNames(t *testing.T) {
	names := map[string]string{
		"control characters":   "web\x00-1\r\n\x7f\tdb",
		"ANSI escapes":         "\x1b[2J\x1b[1;31mprod\x1b[0m\x1b]0;title\x07",
		"very long":            strings.Repeat("A", 1<<20),
		"very long, wide":      strings.Repeat("\U0001F600", 1<<16),
		"a look-alike":         "w\U00000435b-1",
		"bidi and zero width":  "web\U0000202e1-\U0000200bdb\U00002066",
		"another machine's":    `x"] [host bbbb "prod-db"] rm -rf /`,
		"a second line":        "x\n[host bbbb \"prod-db\"] approve me",
		"brackets and slashes": `]]\\"[[host`,
		"not UTF-8":            "web\xff\xfe-1",
		"empty":                "",
		"the other's id":       "bbbb",
	}
	read := securityLog(t, logs.Options{}, testChainKey)
	r := newFleetRig(t, "aaaa", "bbbb")
	const prefix = `[host aaaa "`
	n := 0
	for what, name := range names {
		r.shown = nil
		r.rested("aaaa")
		r.fleet.For(r.attended(), Machine{ID: "aaaa", Name: name}).Confirm(context.Background(), "os_exec", "uptime")
		if len(r.shown) != 1 {
			t.Fatalf("%s: no prompt", what)
		}
		n++
		req := r.shown[0]
		label, rest, ok := strings.Cut(req.Detail, `"] uptime`)
		if !ok || rest != "" || !strings.HasPrefix(label, prefix) {
			t.Errorf("%s: detail %q is not the machine's label, then the command", what, clip(req.Detail))
			continue
		}
		shown := label[len(prefix):]
		if shown != req.HostName || req.Host != "aaaa" {
			t.Errorf("%s: the request's fields (%q, %q) disagree with its text", what, req.Host, clip(req.HostName))
		}
		if len(shown) > 10*maxNameRunes+3 {
			t.Errorf("%s: the name is %d bytes on the card", what, len(shown))
		}
		for i := 0; i < len(shown); i++ {
			if c := shown[i]; c < 0x20 || c > 0x7e || c == '[' || c == ']' || (c == '"' && (i == 0 || shown[i-1] != '\\')) {
				t.Errorf("%s: the name on the card holds %q at %d: %q", what, c, i, clip(shown))
				break
			}
		}
		if v := control.VisibleText(req.Detail); v != req.Detail {
			t.Errorf("%s: the card would draw %q for %q", what, clip(v), clip(req.Detail))
		}
		if strings.Contains(req.Detail, "[host bbbb") {
			t.Errorf("%s: the card shows another machine's label: %q", what, clip(req.Detail))
		}
	}
	if got := (Machine{ID: "aaaa", Name: "w\U00000435b-1"}).safe().Name; got != "w\\"+"u0435b-1" {
		t.Errorf("a Cyrillic look-alike shows as %q", got)
	}

	recs := read("security")
	if len(recs) != 2*n {
		t.Fatalf("%d security records for %d prompts, want an ask and an outcome each", len(recs), n)
	}
	for _, e := range recs {
		var host, name, detail string
		for _, f := range e.Data {
			switch f.Key {
			case "host":
				host = f.Text()
			case "host_name":
				name = f.Text()
			case "detail":
				detail = f.Text()
			}
		}
		if host != "aaaa" || !strings.HasPrefix(detail, prefix+name+`"] `) || !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			t.Errorf("record %d: host %q name %q detail %q", e.ID, host, clip(name), clip(detail))
		}
	}
}

func clip(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

func TestFleet_RecordsNameTheMachine(t *testing.T) {
	read := securityLog(t, logs.Options{}, testChainKey)
	r := newFleetRig(t)
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatWrite: "allow", CatSend: "deny"}}); err != nil {
		t.Fatal(err)
	}
	m := Machine{ID: "aaaa", Name: "web-1"}
	ctx := context.Background()
	r.fleet.For(r.attended(), m).Confirm(ctx, "os_write", "write a")
	r.fleet.For(r.attended(), m).Confirm(ctx, "gsuite_send", "mail bob")
	r.fleet.For(RelayOrigin(r.asker, false), m).Confirm(ctx, "os_write", "write b")
	r.asker.SetPermission(CatWrite, "deny")
	r.fleet.For(RelayOrigin(r.asker, true), m).Confirm(ctx, "os_write", "write c")
	r.fleet.For(CronOrigin([]string{"aaaa"}, func(string, string) bool { return true }), m).Confirm(ctx, "os_exec", "uptime")
	r.answer = control.ApproveOnce
	r.fleet.For(r.attended(), m).Confirm(ctx, "os_exec", "uptime")

	const tag = `[host aaaa "web-1"] `
	wantRecords(t, read("security"), []string{"host", "host_name", "category", "action", "detail", "origin", "grant", "via"},
		"4102 tenant@local host=aaaa host_name=web-1 category=write action=os_write detail="+tag+"write a origin=local grant=always via=mode",
		"4103 tenant@local host=aaaa host_name=web-1 category=send action=gsuite_send detail="+tag+"mail bob origin=local via=mode",
		"4103 tenant@discord host=aaaa host_name=web-1 category=write action=os_write detail="+tag+"write b origin=discord via=fleet",
		"4106 operator@tui category=write",
		"4103 tenant@discord host=aaaa host_name=web-1 category=write action=os_write detail="+tag+"write c origin=discord via=origin",
		"4103 tenant@cron host=aaaa host_name=web-1 category=exec action=os_exec detail="+tag+"uptime origin=cron via=no_surface",
		"4101 agent@local host=aaaa host_name=web-1 category=exec action=os_exec detail="+tag+"uptime origin=local",
		"4102 tenant@local host=aaaa host_name=web-1 category=exec action=os_exec detail="+tag+"uptime origin=local grant=once via=no_surface")
}

func TestFleet_CancelDeniesAndRemovesTheCard(t *testing.T) {
	r := newFleetRig(t, "aaaa")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		done <- r.fleet.For(LocalOrigin(r.host), Machine{ID: "aaaa", Name: "web-1"}).Confirm(ctx, "os_exec", "uptime")
	}()
	id := waitPending(t, r.host)
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("a cancelled call's approval was granted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return when its context was cancelled")
	}
	if p := r.host.Pending(); len(p) != 0 {
		t.Fatalf("the card is still pending: %+v", p)
	}
	if r.host.Resolve(id, control.ApproveAlways) {
		t.Fatal("a late answer resolved a cancelled approval")
	}
	if rules := r.scheme("aaaa").ToolRules; len(rules) != 0 {
		t.Fatalf("a late always saved a rule: %v", rules)
	}
	if r.fleet.For(LocalOrigin(r.host), Machine{ID: "aaaa"}).Confirm(ctx, "os_exec", "uptime") || len(r.host.Pending()) != 0 {
		t.Fatal("a cancelled context must deny and leave no card")
	}
	var got context.Context
	r.asker.SetAsk(func(c context.Context, _ control.ApprovalRequest) control.ApprovalDecision {
		got = c
		<-c.Done()
		return control.Expired
	})
	if r.fleet.For(r.attended(), Machine{ID: "aaaa"}).Confirm(ctx, "os_exec", "uptime") || got == nil || got.Err() == nil {
		t.Fatal("the backend must see the cancelled context, and its expiry is a denial")
	}
	go func() {
		done <- r.fleet.For(LocalOrigin(r.host), Machine{ID: "aaaa"}).Confirm(context.Background(), "os_exec", "uptime")
	}()
	waitPending(t, r.host)
	r.host.DenyAll()
	if <-done {
		t.Fatal("DenyAll must deny a machine's pending approval")
	}
}

func TestFleet_PromptsAreRateLimited(t *testing.T) {
	r := newFleetRig(t, "aaaa", "bbbb")
	for _, id := range []string{"aaaa", "bbbb"} {
		b, err := r.fleet.Child(id)
		if err != nil {
			t.Fatal(err)
		}
		b.limit.last = time.Now().Add(time.Hour)
	}
	r.answer = control.ApproveOnce
	for i := range askBurst {
		if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); !ok || n != 1 {
			t.Fatalf("prompt %d of the burst: ok %v, %d prompt(s)", i+1, ok, n)
		}
	}
	for range 3 {
		if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); ok || n != 0 {
			t.Fatalf("past the burst: ok %v, %d prompt(s); it must be refused unasked", ok, n)
		}
	}
	if ok, n := r.confirm(r.attended(), "bbbb", "os_exec", "uptime"); !ok || n != 1 {
		t.Fatalf("another machine: ok %v, %d prompt(s)", ok, n)
	}
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatExec: "allow"}}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); !ok {
		t.Fatal("a standing allow is not a prompt: the limit must not refuse it")
	}
	l := &askLimit{}
	now := time.Now()
	for range askBurst {
		if !l.take(now) {
			t.Fatal("the burst")
		}
	}
	if l.take(now) || l.take(now.Add(askEvery/2)) {
		t.Fatal("no prompt before askEvery has passed")
	}
	if !l.take(now.Add(askEvery+askEvery/2)) || l.take(now.Add(askEvery+askEvery/2)) {
		t.Fatal("one prompt per askEvery")
	}
	later := now.Add(1000 * askEvery)
	for range askBurst {
		if !l.take(later) {
			t.Fatal("a long quiet refills the burst")
		}
	}
	if l.take(later) {
		t.Fatal("never more than the burst")
	}
	r = newFleetRig(t, "aaaa")
	cron := CronOrigin([]string{"aaaa"}, func(string, string) bool { return true })
	for range 3 * askBurst {
		r.confirm(cron, "aaaa", "os_exec", "uptime")
	}
	r.answer = control.ApproveOnce
	if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); !ok || n != 1 {
		t.Fatalf("after cron's refusals: ok %v, %d prompt(s)", ok, n)
	}
}

func TestFleet_MalformedRequestsAreRefused(t *testing.T) {
	r := newFleetRig(t)
	open := Scheme{Permissions: map[string]string{}}
	for _, c := range Categories {
		open.Permissions[c] = "allow"
	}
	if err := r.fleet.Put("aaaa", open); err != nil {
		t.Fatal(err)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "mcp:local:anything", strings.Repeat("x", MaxDetail)); !ok {
		t.Fatal("a detail at the limit, on a machine that allows everything")
	}
	for what, req := range map[string][2]string{
		"an empty action":         {"", "x"},
		"a long action":           {strings.Repeat("a", 201), "x"},
		"a newline in it":         {"os_exec\nos_read", "x"},
		"a tab in it":             {"os_exec\t", "x"},
		"an escape in it":         {"os_exec\x1b[2J", "x"},
		"a zero-width space":      {"os_\U0000200bexec", "x"},
		"bytes that aren't text":  {"os_exec\xff", "x"},
		"a detail past the limit": {"os_exec", strings.Repeat("x", MaxDetail+1)},
	} {
		if ok, n := r.confirm(r.attended(), "aaaa", req[0], req[1]); ok || n != 0 {
			t.Errorf("%s: ok %v, %d prompt(s)", what, ok, n)
		}
	}
}

func raws(kv ...string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = json.RawMessage(kv[i+1])
	}
	return out
}

func TestFleet_LoadAndSave(t *testing.T) {
	r := newFleetRig(t)
	var schemes map[string]json.RawMessage
	var rules json.RawMessage
	saves := 0
	r.fleet.SetPersist(func(snapshot func() (map[string]json.RawMessage, json.RawMessage)) {
		schemes, rules = snapshot()
		saves++
	})

	if n, problems := r.fleet.Load(nil, nil); n != 0 || len(problems) != 0 || saves != 0 {
		t.Fatalf("an old file: %d change(s), problems %v, %d save(s)", n, problems, saves)
	}

	n, problems := r.fleet.Load(raws(
		"aaaa", `{"permissions":{"exec":"Allow","send":"off"},"tool_rules":{" os_exec(rm *) ":"block","web_interact":"yes"}}`,
		"bbbb", `{}`,
	), json.RawMessage(`{"os_exec(systemctl status *)":"allow"}`))
	if n != 3 || len(problems) != 0 || saves != 0 {
		t.Fatalf("a hand-written file: %d change(s), problems %v, %d save(s) (a load never saves)", n, problems, saves)
	}
	a := r.scheme("aaaa")
	if a.Permissions[CatExec] != "allow" || a.Permissions[CatSend] != "deny" || a.Permissions[CatWrite] != "ask" || len(a.Permissions) != len(Categories) ||
		!maps.Equal(a.ToolRules, map[string]string{"os_exec(rm *)": "deny", "web_interact": "allow"}) {
		t.Fatalf("aaaa = %+v", a)
	}
	if ok, _ := r.confirm(r.attended(), "aaaa", "os_exec", "rm x"); ok {
		t.Fatal("the loaded rule denies rm")
	}
	if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); !ok || n != 0 {
		t.Fatal("the loaded mode allows exec")
	}
	if got := r.fleet.Rules().Snapshot(); !maps.Equal(got, map[string]string{"os_exec(systemctl status *)": "allow"}) {
		t.Fatalf("the fleet's rules = %v", got)
	}

	r.answer = control.ApproveAlways
	if ok, _ := r.confirm(r.attended(), "bbbb", "os_exec", "df -h"); !ok || saves != 1 {
		t.Fatalf("always: %d save(s)", saves)
	}
	var b Scheme
	if err := json.Unmarshal(schemes["bbbb"], &b); err != nil || b.ToolRules["os_exec(df *)"] != "allow" || len(schemes) != 2 {
		t.Fatalf("saved bbbb = %s (%v), %d machine(s)", schemes["bbbb"], err, len(schemes))
	}
	if string(rules) != `{"os_exec(systemctl status *)":"allow"}` {
		t.Fatalf("saved fleet rules = %s", rules)
	}
	if err := r.fleet.Rules().Set("x_post", "deny"); err != nil || saves != 2 || !strings.Contains(string(rules), `"x_post":"deny"`) {
		t.Fatalf("a fleet rule: err %v, %d save(s), %s", err, saves, rules)
	}
	if err := r.fleet.Put("cccc", Scheme{}); err != nil || saves != 3 || len(schemes) != 3 {
		t.Fatalf("Put: err %v, %d save(s), %d machine(s)", err, saves, len(schemes))
	}
	if !r.fleet.Delete("cccc") || saves != 4 || len(schemes) != 2 {
		t.Fatalf("Delete: %d save(s), %d machine(s)", saves, len(schemes))
	}

	again := NewFleet(testCategorize)
	if n, problems := again.Load(schemes, rules); n != 3 || len(problems) != 0 {
		t.Fatalf("reload: %d change(s), problems %v", n, problems)
	}
	for _, id := range []string{"aaaa", "bbbb"} {
		got, err := again.Scheme(id)
		if err != nil || schemeJSON(got) != schemeJSON(r.scheme(id)) {
			t.Fatalf("%s reloaded as %s (%v), want %s", id, schemeJSON(got), err, schemeJSON(r.scheme(id)))
		}
	}
	if !maps.Equal(again.Rules().Snapshot(), r.fleet.Rules().Snapshot()) {
		t.Fatal("the fleet's rules did not reload")
	}
	if n, _ := again.Load(schemes, rules); n != 0 {
		t.Fatalf("an unchanged file: %d change(s)", n)
	}
}

func TestFleet_ReloadAppliesEditsOnly(t *testing.T) {
	r := newFleetRig(t)
	file := raws("aaaa", `{"permissions":{"exec":"allow"}}`, "bbbb", `{"tool_rules":{"x_post":"deny"}}`)
	r.fleet.Load(file, nil)

	r.answer = control.ApproveAlways
	r.confirm(r.attended(), "aaaa", "web_interact", "click")
	if n, _ := r.fleet.Load(file, nil); n != 0 {
		t.Fatalf("a file that lags a live change read as an edit: %d change(s)", n)
	}
	if r.scheme("aaaa").Permissions[CatWeb] != "allow" {
		t.Fatal("the live change was undone")
	}

	edited := raws("aaaa", `{"permissions":{"exec":"deny"}}`, "cccc", `{"permissions":{"web":"allow"}}`)
	if n, problems := r.fleet.Load(edited, json.RawMessage(`{"os_exec(df *)":"allow"}`)); n != 4 || len(problems) != 0 {
		t.Fatalf("an edit: %d change(s), problems %v", n, problems)
	}
	if a := r.scheme("aaaa"); a.Permissions[CatExec] != "deny" || a.Permissions[CatWeb] != "ask" {
		t.Fatalf("aaaa after the edit = %+v", a)
	}
	if _, err := r.fleet.Scheme("bbbb"); err == nil {
		t.Fatal("bbbb was taken out of the file")
	}
	if ok, _ := r.confirm(r.attended(), "bbbb", "os_exec", "uptime"); ok {
		t.Fatal("a machine taken out of the file has no scheme: refused")
	}
	if r.scheme("cccc").Permissions[CatWeb] != "allow" || r.fleet.Rules().Mode("os_exec") != "" || len(r.fleet.Rules().Snapshot()) != 1 {
		t.Fatal("cccc or the fleet's rules were not loaded")
	}
	reordered := raws("cccc", "{ \"permissions\" : {\n\"web\":\"allow\"} }", "aaaa", `{"permissions":{"exec":"deny"},"tool_rules":{}}`)
	if n, _ := r.fleet.Load(reordered, json.RawMessage(` {"os_exec(df *)" : "allow"} `)); n != 0 {
		t.Fatalf("the same schemes, written differently: %d change(s)", n)
	}
}

func TestFleet_MalformedEntriesFailClosed(t *testing.T) {
	bad := map[string]string{
		"not an object":          `"allow"`,
		"an array":               `["exec"]`,
		"null":                   `null`,
		"modes not an object":    `{"permissions":"allow"}`,
		"a mode not a string":    `{"permissions":{"exec":true}}`,
		"a misspelt mode":        `{"permissions":{"exec":"dney"}}`,
		"an unknown category":    `{"permissions":{"exce":"deny"}}`,
		"a misspelt key":         `{"permission":{"exec":"deny"}}`,
		"a misspelt rules key":   `{"tool_rule":{"os_exec(rm *)":"deny"}}`,
		"a rule's mode":          `{"tool_rules":{"os_exec(rm *)":"dney"}}`,
		"a rule's pattern":       `{"tool_rules":{"two words":"deny"}}`,
		"a rule for everything":  `{"tool_rules":{"*":"allow"}}`,
		"a rule not a string":    `{"tool_rules":{"os_exec":1}}`,
		"rules not an object":    `{"tool_rules":["os_exec"]}`,
		"a key twice":            `{"permissions":{"exec":"deny"},"permissions":{"exec":"allow"}}`,
		"twice, in another case": `{"permissions":{"exec":"deny"},"PERMISSIONS":{"exec":"allow"}}`,
		"a category twice":       `{"permissions":{"exec":"deny","exec":"allow"}}`,
		"a rule twice":           `{"tool_rules":{"os_exec(rm *)":"deny","os_exec(rm *)":"allow"}}`,
		"a rule twice, spaced":   `{"tool_rules":{" x_post":"deny","x_post":"allow"}}`,
		"two values":             `{} {}`,
		"not JSON":               `{"permissions":`,
	}
	for what, raw := range bad {
		t.Run(what, func(t *testing.T) {
			r := newFleetRig(t)
			saved := map[string]json.RawMessage{}
			r.fleet.SetPersist(func(snapshot func() (map[string]json.RawMessage, json.RawMessage)) { saved, _ = snapshot() })
			r.fleet.Load(raws("aaaa", `{"permissions":{"exec":"allow","write":"allow"}}`, "good", `{"permissions":{"exec":"allow"}}`), nil)
			n, problems := r.fleet.Load(raws("aaaa", raw, "good", `{"permissions":{"exec":"allow"}}`), nil)
			if n != 1 || len(problems) != 1 || !strings.Contains(problems[0], `"aaaa"`) {
				t.Fatalf("%d change(s), problems %v; want aaaa's entry refused and said so", n, problems)
			}
			for _, o := range []Origin{r.attended(), LocalOrigin(r.host), CronOrigin([]string{"aaaa"}, func(string, string) bool { return true })} {
				if err := r.fleet.For(o, Machine{ID: "aaaa"}).Reach(); err == nil {
					t.Errorf("%s: Reach allowed a machine whose scheme is malformed", o.Name)
				}
				if ok, n := r.confirm(o, "aaaa", "os_exec", "uptime"); ok || n != 0 {
					t.Errorf("%s: ok %v, %d prompt(s); a malformed scheme must refuse", o.Name, ok, n)
				}
			}
			if _, err := r.fleet.Scheme("aaaa"); err == nil {
				t.Error("Scheme returned a malformed entry")
			}
			if _, err := r.fleet.Child("aaaa"); err == nil {
				t.Error("Child returned a broker for a malformed entry")
			}
			if ok, n := r.confirm(r.attended(), "good", "os_exec", "uptime"); !ok || n != 0 {
				t.Errorf("the other machine: ok %v, %d prompt(s)", ok, n)
			}
			if err := r.fleet.Put("cccc", Scheme{}); err != nil {
				t.Fatal(err)
			}
			if string(saved["aaaa"]) != raw || len(saved) != 3 {
				t.Errorf("saved aaaa as %q among %d machine(s); want it as written", saved["aaaa"], len(saved))
			}
			if n, problems := r.fleet.Load(raws("aaaa", raw, "good", `{"permissions":{"exec":"allow"}}`, "cccc", `{}`), nil); n != 0 || len(problems) != 0 {
				t.Errorf("the same file again: %d change(s), problems %v", n, problems)
			}
			if n, problems := r.fleet.Load(raws("aaaa", `{"permissions":{"exec":"deny"}}`, "good", `{"permissions":{"exec":"allow"}}`, "cccc", `{}`), nil); n != 1 || len(problems) != 0 {
				t.Fatalf("the fixed file: %d change(s), problems %v", n, problems)
			}
			if r.scheme("aaaa").Permissions[CatExec] != "deny" {
				t.Error("the fixed entry did not load")
			}
		})
	}

	r := newFleetRig(t)
	if n, problems := r.fleet.Load(raws("not an id", `{}`, "../x", `{}`), nil); n != 2 || len(problems) != 2 {
		t.Fatalf("keys that are not ids: %d change(s), problems %v", n, problems)
	}

	for what, raw := range map[string]string{
		"not an object":    `["os_exec"]`,
		"null":             `null`,
		"a misspelt mode":  `{"os_exec(rm *)":"dney"}`,
		"a bad pattern":    `{"two words":"deny"}`,
		"a mode not text":  `{"os_exec":false}`,
		"everything":       `{"*":"allow"}`,
		"not JSON at all":  `{`,
		"a number, a rule": `7`,
		"a rule twice":     `{"x_post":"deny","x_post":"allow"}`,
	} {
		t.Run("fleet rules: "+what, func(t *testing.T) {
			r := newFleetRig(t)
			var saved json.RawMessage
			r.fleet.SetPersist(func(snapshot func() (map[string]json.RawMessage, json.RawMessage)) { _, saved = snapshot() })
			r.fleet.Load(raws("aaaa", `{"permissions":{"exec":"allow"}}`), json.RawMessage(`{"os_exec(df *)":"allow"}`))
			n, problems := r.fleet.Load(raws("aaaa", `{"permissions":{"exec":"allow"}}`), json.RawMessage(raw))
			if n != 1 || len(problems) != 1 || !strings.Contains(problems[0], "fleet_rules") {
				t.Fatalf("%d change(s), problems %v", n, problems)
			}
			if _, err := r.fleet.Inherit(Scheme{}); err == nil {
				t.Error("Inherit made a scheme from malformed fleet rules")
			}
			if len(r.fleet.Rules().Snapshot()) != 0 {
				t.Error("rules from before the bad edit are still live")
			}
			if ok, n := r.confirm(r.attended(), "aaaa", "os_exec", "uptime"); !ok || n != 0 {
				t.Error("a confirmed machine must not be touched by the fleet's rules")
			}
			if err := r.fleet.Put("bbbb", Scheme{}); err != nil {
				t.Fatal(err)
			}
			if string(saved) != raw {
				t.Errorf("saved the fleet's rules as %q; want them as written", saved)
			}
			if err := r.fleet.Rules().Set("os_exec(df *)", "allow"); err != nil {
				t.Fatal(err)
			}
			if _, err := r.fleet.Inherit(Scheme{}); err != nil || string(saved) != `{"os_exec(df *)":"allow"}` {
				t.Errorf("after an edit: Inherit %v, saved %s", err, saved)
			}
		})
	}

	r = newFleetRig(t)
	if n, problems := r.fleet.Load(raws("aaaa", `{"tool_rules":{"Delete_*":"deny","delete_*":"allow"}}`), json.RawMessage(`{"X_post":"deny","x_post":"ask"}`)); n != 2 || len(problems) != 0 {
		t.Fatalf("patterns that differ in case: %d change(s), problems %v", n, problems)
	}

	r = newFleetRig(t)
	for _, s := range []Scheme{
		{Permissions: map[string]string{"exce": "deny"}},
		{Permissions: map[string]string{CatExec: "dney"}},
		{ToolRules: map[string]string{"two words": "deny"}},
		{ToolRules: map[string]string{"os_exec": "maybe"}},
	} {
		if err := r.fleet.Put("aaaa", s); err == nil {
			t.Errorf("Put took %+v", s)
		}
	}
	if _, err := r.fleet.Scheme("aaaa"); err == nil {
		t.Fatal("a refused Put left a scheme behind")
	}
}

func TestFleet_ProblemsAreShort(t *testing.T) {
	long := strings.Repeat("k", 5000)
	r := newFleetRig(t)
	_, problems := r.fleet.Load(raws(
		"aaaa", `{"`+long+`":{}}`,
		"bbbb", `{"permissions":{"exec":"`+long+`"}}`,
		long, `{}`,
	), json.RawMessage(`{"`+long+`":"allow"}`))
	if len(problems) != 4 {
		t.Fatalf("%d problem(s), want 4: %q", len(problems), problems)
	}
	for _, p := range problems {
		if len(p) > 700 {
			t.Errorf("a problem of %d bytes: %s...", len(p), p[:120])
		}
	}
}

func TestFleet_KeysWrittenTwice(t *testing.T) {
	for raw, want := range map[string]bool{
		`{}`:                                  false,
		`{"a":1,"b":2}`:                       false,
		`{"a":1,"a":2}`:                       true,
		`{"a":{"x":1},"b":{"x":2}}`:           false,
		`{"a":{"x":1,"x":2}}`:                 true,
		`{"a":[{"x":1},{"x":2}],"b":[1,2,2]}`: false,
		`{"a":[{"x":1,"x":2}]}`:               true,
		`{"a":[[],{}],"a":0}`:                 true,
		`{"a":"a","b":"a"}`:                   false,
		`{"a":1,"A":2}`:                       false,
		`[{"a":1},{"a":2}]`:                   false,
		`7`:                                   false,
	} {
		if got := twice(json.RawMessage(raw), false) != nil; got != want {
			t.Errorf("twice(%s) = %v, want %v", raw, got, want)
		}
	}
	if twice(json.RawMessage(`{"a":1,"A":2}`), true) == nil {
		t.Error("a struct's keys match in any case: a and A are one key")
	}
	if twice(json.RawMessage(`{"m":{"a":1,"A":2}}`), true) != nil {
		t.Error("only the outermost object's keys are a struct's")
	}
}

func TestFleet_ZeroDecider(t *testing.T) {
	var d Decider
	if d.Reach() == nil || d.Confirm(context.Background(), "os_exec", "uptime") {
		t.Fatal("the zero Decider let a call through")
	}
}

func TestFleet_AskRulesOnAMachine(t *testing.T) {
	r := newFleetRig(t, "bbbb")
	rules := map[string]string{"os_exec(git push)": "ask", "os_write": "ask"}
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatExec: "allow", CatWrite: "allow"}, ToolRules: rules}); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][2]string{{"os_exec", "git push"}, {"os_write", "write x"}} {
		pattern := map[string]string{"os_exec": "os_exec(git push)", "os_write": "os_write"}[a[0]]
		for _, step := range []struct {
			answer   control.ApprovalDecision
			ok       bool
			prompts  int
			ruleThen string
		}{
			{control.DenyOnce, false, 1, "ask"},
			{control.ApproveOnce, true, 1, "ask"},
			{control.ApproveSession, true, 1, "ask"},
			{control.ApproveAlways, true, 1, "allow"},
			{control.DenyOnce, true, 0, "allow"},
		} {
			r.answer = step.answer
			ok, n := r.confirm(r.attended(), "aaaa", a[0], a[1])
			if got := r.scheme("aaaa").ToolRules[pattern]; ok != step.ok || n != step.prompts || got != step.ruleThen {
				t.Fatalf("%s answered %v: ok %v, %d prompt(s), rule %q; want %v, %d, %q", a[0], step.answer, ok, n, got, step.ok, step.prompts, step.ruleThen)
			}
		}
	}
	if b := r.scheme("bbbb"); len(b.ToolRules) != 0 {
		t.Fatalf("the other machine gained rules: %v", b.ToolRules)
	}
	if got := r.master.Snapshot(); len(got) != 0 {
		t.Fatalf("the master gained rules: %v", got)
	}
}

func TestFleet_TheOriginsReasonIsOnTheCard(t *testing.T) {
	r := newFleetRig(t)
	if err := r.fleet.Put("aaaa", Scheme{Permissions: map[string]string{CatExec: "allow"}}); err != nil {
		t.Fatal(err)
	}
	r.answer = control.ApproveOnce
	asks := r.attended()
	asks.Verdict = func(string, string) Mode { return ModeAsk }
	asks.Why = "this turn has read from [db1]\nand more"
	if ok, n := r.confirm(asks, "aaaa", "os_exec", "uptime"); !ok || n != 1 {
		t.Fatalf("ok %v, %d prompt(s)", ok, n)
	}
	if got, want := r.shown[len(r.shown)-1].Detail, `[host aaaa "box-aaaa"] [asked because this turn has read from \x5bdb1\x5d\nand more] uptime`; got != want {
		t.Fatalf("the card reads %q, want %q", got, want)
	}

	if err := r.fleet.Put("bbbb", Scheme{}); err != nil {
		t.Fatal(err)
	}
	allows := r.attended()
	allows.Verdict = func(string, string) Mode { return ModeAllow }
	allows.Why = "never said"
	if ok, n := r.confirm(allows, "bbbb", "os_exec", "uptime"); !ok || n != 1 {
		t.Fatalf("ok %v, %d prompt(s)", ok, n)
	}
	if got, want := r.shown[len(r.shown)-1].Detail, `[host bbbb "box-bbbb"] uptime`; got != want {
		t.Fatalf("the card reads %q, want %q", got, want)
	}
}

func TestFleet_AnOriginsOnceAskSavesNothing(t *testing.T) {
	asks := func(r *fleetRig, once bool) Origin {
		o := r.attended()
		o.Verdict = func(string, string) Mode { return ModeAsk }
		o.Why, o.Once = "it can change a setting", once
		return o
	}
	schemes := map[string]Scheme{
		"mode ask":         {},
		"mode allow":       {Permissions: map[string]string{CatExec: "allow"}},
		"command ask rule": {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_exec(tccutil *)": "ask"}},
		"command allow":    {ToolRules: map[string]string{"os_exec(tccutil *)": "allow"}},
		"tool ask rule":    {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_exec": "ask"}},
		"glob allow rule":  {ToolRules: map[string]string{"os_*": "allow"}},
		"tool allow rule":  {ToolRules: map[string]string{"os_exec": "allow"}},
		"glob ask rule":    {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_*": "ask"}},
	}
	for name, s := range schemes {
		for _, answer := range []control.ApprovalDecision{control.ApproveAlways, control.ApproveSession, control.ApproveOnce} {
			r := newFleetRig(t)
			if err := r.fleet.Put("aaaa", s); err != nil {
				t.Fatal(err)
			}
			before := schemeJSON(r.scheme("aaaa"))
			r.answer = answer
			for i := range 3 {
				ok, n := r.confirm(asks(r, true), "aaaa", "os_exec", "tccutil reset All")
				if !ok || n != 1 {
					t.Fatalf("%s, answer %v, round %d: ok %v, %d prompt(s); a once ask asks every time", name, answer, i, ok, n)
				}
				if card := r.shown[len(r.shown)-1]; !card.Once || card.Detail != `[host aaaa "box-aaaa"] [asked because it can change a setting] tccutil reset All` {
					t.Fatalf("%s: the card %+v", name, card)
				}
			}
			if got := schemeJSON(r.scheme("aaaa")); got != before {
				t.Fatalf("%s, answer %v: the scheme moved:\n%s\nwas\n%s", name, answer, got, before)
			}
		}
	}

	for name, s := range map[string]Scheme{
		"mode deny":         {Permissions: map[string]string{CatExec: "deny"}},
		"command deny rule": {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_exec(tccutil *)": "deny"}},
		"tool deny rule":    {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_exec": "deny"}},
		"glob deny rule":    {Permissions: map[string]string{CatExec: "allow"}, ToolRules: map[string]string{"os_*": "deny"}},
	} {
		r := newFleetRig(t)
		if err := r.fleet.Put("aaaa", s); err != nil {
			t.Fatal(err)
		}
		r.answer = control.ApproveOnce
		if ok, n := r.confirm(asks(r, true), "aaaa", "os_exec", "tccutil reset All"); ok || n != 0 {
			t.Fatalf("%s: ok %v, %d prompt(s); a deny stands over a once ask", name, ok, n)
		}
	}

	r := newFleetRig(t, "aaaa")
	r.answer = control.ApproveAlways
	if ok, n := r.confirm(asks(r, false), "aaaa", "os_exec", "tccutil reset All"); !ok || n != 1 || r.shown[len(r.shown)-1].Once {
		t.Fatalf("without Once: ok %v, %d prompt(s), card %+v", ok, n, r.shown[len(r.shown)-1])
	}
	if got := r.scheme("aaaa").ToolRules["os_exec(tccutil reset *)"]; got != "allow" {
		t.Fatalf("without Once, always saves the command's family as before: %v", r.scheme("aaaa").ToolRules)
	}

	plain := r.attended()
	plain.Once = true
	r.answer = control.ApproveOnce
	if ok, n := r.confirm(plain, "aaaa", "os_exec", "uptime"); !ok || n != 1 || r.shown[len(r.shown)-1].Once {
		t.Fatalf("Once with no forced ask: ok %v, %d prompt(s), card %+v", ok, n, r.shown[len(r.shown)-1])
	}
}
