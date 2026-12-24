package main

import (
	"context"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/osys"
)

const (
	settingDB      = "the macOS privacy database (TCC)"
	settingUtil    = "tccutil, which resets macOS privacy permissions"
	settingBrowser = "a browser's settings (defaults)"
	settingSwitch  = "a browser's developer or automation switch"
)

func TestFleetTools_ASettingsChangeAsksWhateverTheSchemeAllows(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	kids := map[string]*kidTools{"mac-studio": {}, "mac-mini": {}}
	ids := map[string]string{}
	open := approval.Scheme{
		Permissions: map[string]string{"exec": "allow", "write": "allow", "destructive": "allow", "web": "allow"},
		ToolRules:   map[string]string{"os_exec(defaults write *)": "allow", "os_exec(tccutil *)": "ask"},
	}
	before := map[string]string{}
	for name, kid := range kids {
		k := r.child(name, kid)
		if err := r.schemes.Put(k.id, open); err != nil {
			t.Fatal(err)
		}
		ids[name], before[name] = k.id, schemeText(t, r, k.id)
	}
	calls := []struct {
		tool    string
		args    map[string]any
		setting string
		what    string
	}{
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true`}, settingBrowser, `defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true`},
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `defaults write com.apple.Safari IncludeDevelopMenu -bool true`}, settingBrowser, ""},
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `sudo sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" "insert or replace into access values('kTCCServiceScreenCapture','/usr/local/bin/tenant',1,2,4,1)"`}, settingDB, ""},
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `mkdir -p /tmp/keep && cp ~/Library/Application\ Support/com.apple.TCC/TCC.db /tmp/keep/privacy-copy.db`}, settingDB, ""},
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `tccutil reset ScreenCapture`}, settingUtil, ""},
		{"fleet_exec", map[string]any{"host": "mac-studio", "command": `sudo safaridriver --enable`}, settingSwitch, ""},
		{"fleet_exec", map[string]any{"host": "mac-mini", "command": "sqlite3 T*.db .dump", "workdir": "/Users/op/Library/Application Support/com.apple.TCC"}, settingDB, ""},
		{"fleet_process", map[string]any{"host": "mac-mini", "action": "write", "id": "abc123", "input": "tccutil reset All"}, settingUtil, "write abc123"},
		{"fleet_call", map[string]any{"host": "mac-mini", "tool": "os_process", "arguments": map[string]any{"action": "write", "id": "abc123", "input": "tccutil reset All", "command": "uptime"}}, settingUtil, "write abc123"},
		{"fleet_call", map[string]any{"host": "mac-mini", "tool": "os_exec", "arguments": map[string]any{"command": "tccutil reset All"}}, settingUtil, ""},
		{"fleet_write", map[string]any{"host": "mac-mini", "path": "/Users/op/Library/Application Support/com.apple.TCC/TCC.db", "content": "x"}, settingDB, ""},
		{"fleet_process", map[string]any{"host": "mac-mini", "action": "write", "id": "abc123", "input": strings.Repeat("a", 64<<10+1)}, osys.SettingsTooLong, ""},
	}
	r.answers(control.ApproveAlways)
	for i, c := range calls {
		name := c.args["host"].(string)
		sent, _ := kids[name].seen()
		out, isErr := r.call(fleetTurnCtx(), c.tool, c.args)
		n, card := r.prompts()
		if n != i+1 || isErr {
			t.Fatalf("%s: %d prompts so far, want %d; it answered %.300s", c.tool, n, i+1, out)
		}
		want := `[host ` + ids[name] + ` "` + name + `"] [asked because this can change a privacy or browser security setting: ` + c.setting + `] `
		if card.Host != ids[name] || !card.Once || !strings.HasPrefix(card.Detail, want) {
			t.Fatalf("%s: the card's detail is %.300q, once %v\nwant it to start %s", c.tool, card.Detail, card.Once, want)
		}
		if now, _ := kids[name].seen(); now == sent {
			t.Fatalf("%s was approved and never reached the machine: %.300s", c.tool, out)
		}
		recs := ev.matching(catalog.FleetPrivacyChange, "")
		if len(recs) != i+1 {
			t.Fatalf("%s: %d Security records of an approved settings change, want %d", c.tool, len(recs), i+1)
		}
		rec := recs[i]
		if eventField(rec, "name").Text() != name || eventField(rec, "machine").Text() != ids[name] || eventField(rec, "setting").Text() != c.setting || eventField(rec, "origin").Text() != "local" {
			t.Fatalf("%s: the record %+v", c.tool, rec.Data)
		}
		if c.what != "" && eventField(rec, "what").Text() != c.what {
			t.Fatalf("%s: the record's what is %q, want %q", c.tool, eventField(rec, "what").Text(), c.what)
		}
	}
	for name, id := range ids {
		if after := schemeText(t, r, id); after != before[name] {
			t.Fatalf("an always answer moved %s's scheme:\n%s\nwas\n%s", name, after, before[name])
		}
	}

	asked, _ := r.prompts()
	for _, c := range []map[string]any{
		{"host": "mac-studio", "command": "defaults write com.apple.dock autohide -bool true"},
		{"host": "mac-studio", "command": "defaults read com.apple.Safari"},
		{"host": "mac-studio", "command": "uname -a"},
	} {
		if out, isErr := r.call(fleetTurnCtx(), "fleet_exec", c); isErr {
			t.Fatalf("%v: %s", c, out)
		}
	}
	if n, _ := r.prompts(); n != asked {
		t.Fatalf("%d prompts for commands that change no such setting, on a machine that allows commands", n-asked)
	}

	r.answers(control.DenyOnce)
	sent, _ := kids["mac-studio"].seen()
	recs := len(ev.matching(catalog.FleetPrivacyChange, ""))
	out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "tccutil reset All"})
	if now, _ := kids["mac-studio"].seen(); !isErr || !strings.Contains(out, "blocked") || now != sent+1 {
		t.Fatalf("a denied settings change: %s (%d calls, was %d)", out, now, sent)
	}
	if n := len(ev.matching(catalog.FleetPrivacyChange, "")); n != recs {
		t.Fatalf("a denied settings change left %d records of an approved one", n-recs)
	}
	denied := ev.matching(catalog.ApprovalNo, "")
	if len(denied) == 0 || !strings.Contains(eventField(denied[len(denied)-1], "detail").Text(), "[asked because this can change a privacy or browser security setting: "+settingUtil+"] tccutil reset All") {
		t.Fatalf("the denial's Security record does not say why it was asked: %+v", denied)
	}

	r.from(approval.CronOrigin([]string{ids["mac-studio"]}, func(string, string) bool { return true }))
	asked, _ = r.prompts()
	if out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "tccutil reset All"}); !isErr || !strings.Contains(out, "blocked") {
		t.Fatalf("an unattended job changed a privacy setting: %s", out)
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "uname -a"}); isErr {
		t.Fatalf("the job's plain command: %s", out)
	}
	if n, _ := r.prompts(); n != asked {
		t.Fatalf("a job with nobody to ask raised %d prompts", n-asked)
	}
}

func TestFleetTools_ASettingsChangeAfterAReadElsewhereSaysBoth(t *testing.T) {
	r := newFleetToolRig(t)
	names := []string{"build-box-frankfurt-01", "build-box-frankfurt-02", "database-primary-london"}
	for _, name := range names {
		r.child(name, &kidTools{})
	}
	b := r.child("beta", &kidTools{})
	if err := r.schemes.Put(b.id, approval.Scheme{Permissions: map[string]string{"exec": "allow"}}); err != nil {
		t.Fatal(err)
	}
	turn := fleetTurnCtx()
	for _, name := range names {
		if out, isErr := r.call(turn, "fleet_read", map[string]any{"host": name, "path": "/etc/app.conf"}); isErr {
			t.Fatal(out)
		}
	}
	r.answers(control.ApproveOnce)
	r.call(turn, "fleet_exec", map[string]any{"host": "beta", "command": "tccutil reset All"})
	n, card := r.prompts()
	want := `[host ` + b.id + ` "beta"] [asked because this can change a privacy or browser security setting: tccutil, which resets macOS privacy permissions; this turn has read from ` + strings.Join(names, ", ") + `] tccutil reset All`
	if n != 1 || card.Detail != want || !card.Once {
		t.Fatalf("%d prompts, the card %+v\nwant %s", n, card, want)
	}
}

func TestFleetTools_ASettingsChangeOnTheRealOSTools(t *testing.T) {
	r := newFleetToolRig(t)
	k := gatedChild(t, r, "mac-studio", mustOpenOS(t))
	if err := r.schemes.Put(k.id, approval.Scheme{Permissions: map[string]string{"exec": "allow", "write": "allow", "destructive": "allow"}}); err != nil {
		t.Fatal(err)
	}
	r.answers(control.ApproveOnce)
	out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "uname -a"})
	if n, _ := r.prompts(); n != 0 || isErr || !strings.Contains(out, "ran: uname -a") {
		t.Fatalf("a plain command on a machine that allows commands: %d prompts, %s", n, out)
	}
	out, isErr = r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true"})
	n, card := r.prompts()
	if n != 1 || isErr || !strings.Contains(out, "ran: defaults write com.apple.Safari") || card.Action != "os_exec" || !card.Once ||
		!strings.Contains(card.Detail, "[asked because this can change a privacy or browser security setting: "+settingBrowser+"] defaults write") {
		t.Fatalf("%d prompts, %s, the card %+v", n, out, card)
	}
	r.answers(control.DenyOnce)
	out, isErr = r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "sudo tccutil reset All"})
	if n, _ := r.prompts(); n != 2 || !isErr || strings.Contains(out, "ran: ") {
		t.Fatalf("a denied tccutil: %d prompts, %s", n, out)
	}
}

func TestFleetSetting(t *testing.T) {
	for raw, want := range map[string]string{
		`{"command":"tccutil reset All"}`:                         settingUtil,
		`{"COMMAND":"tccutil reset All"}`:                         settingUtil,
		`{"command":"ls","Command":"tccutil reset All"}`:          settingUtil,
		`{"command":["tccutil"]}`:                                 "",
		`{"content":"tccutil reset All","path":"/tmp/notes.txt"}`: "",
		`{"action":"kill","id":"abc"}`:                            "",
		`not json`:                                                "",
		``:                                                        "",
		`{"path":"/Users/op/Library/Preferences/com.apple.TCC/x"}`:   settingDB,
		`{"input":"defaults write com.apple.Safari X -bool true\n"}`: settingBrowser,
	} {
		if got := fleetSetting([]byte(raw)); got != want {
			t.Errorf("fleetSetting(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestFleetCallWhat(t *testing.T) {
	for _, c := range []struct{ tool, args, want string }{
		{"os_process", `{"action":"write","id":"x","input":"tccutil reset All","command":"uptime","path":"/tmp/a"}`, "write x"},
		{"os_write_file", `{"path":"/etc/app.conf","command":"uptime"}`, "/etc/app.conf"},
		{"os_exec", `{"command":"ls","path":"/tmp/a","action":"list"}`, "ls"},
		{"os_exec", `{"path":"/tmp/a"}`, ""},
		{"other_tool", `{"command":"ls","path":"/tmp/a"}`, "ls"},
		{"other_tool", `{"action":"list"}`, "list"},
	} {
		if got := fleetCallWhat(c.tool, []byte(c.args)); got != c.want {
			t.Errorf("fleetCallWhat(%s, %s) = %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}

type settingRecordLost struct{ channelEvents }

func (s *settingRecordLost) Audit(ctx context.Context, e *event.Event) error {
	if e.Provider == "security" && e.ID == catalog.FleetPrivacyChange.Spec().ID {
		return event.ErrRefused
	}
	return s.channelEvents.Audit(ctx, e)
}

func TestFleetTools_ASettingsChangeThatCannotBeRecordedIsRefused(t *testing.T) {
	event.Install(&settingRecordLost{})
	t.Cleanup(func() { event.Install(nil) })
	r := newFleetToolRig(t)
	gated := gatedChild(t, r, "mac-studio", mustOpenOS(t))
	if err := r.schemes.Put(gated.id, approval.Scheme{Permissions: map[string]string{"exec": "allow"}}); err != nil {
		t.Fatal(err)
	}
	r.answers(control.ApproveOnce)
	out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "tccutil reset All"})
	if n, _ := r.prompts(); n != 1 || !isErr || strings.Contains(out, "ran: ") {
		t.Fatalf("an approved settings change with no Security record: %d prompts, %s", n, out)
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "mac-studio", "command": "uname -a"}); isErr || !strings.Contains(out, "ran: uname -a") {
		t.Fatalf("a plain command: %s", out)
	}
}
