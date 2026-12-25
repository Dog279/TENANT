package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/plugins/osys"
)

const (
	aroundWeb1Blocked = "blocked: this command opens ssh to web1, one of this Tenant's fleet machines, and that was not approved. A command sent that way goes around the fleet. Work on web1 with the fleet_* tools instead (fleet_exec, fleet_read, fleet_write, fleet_edit, fleet_copy); if you have none, say so in your answer. This is a safety boundary, not a bug: do not look for another way onto the machine."
	aroundNasBlocked  = `blocked: this command opens ssh to "nas" while the fleet's machine list cannot be read, so it may be one of this Tenant's fleet machines, and that was not approved. Work on a fleet machine with the fleet_* tools; if you have none, say so in your answer. This is a safety boundary, not a bug: do not look for another way onto the machine.`
	aroundWeb1Card    = "  [AROUND THE FLEET: ssh to web1 (%s), one of your fleet machines. Sent this way the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply.]"
	aroundNasCard     = `  [AROUND THE FLEET: ssh to "nas". The fleet's machine list (fleet.json) cannot be read right now, so Tenant cannot tell whether this is one of your fleet machines. If it is, the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply.]`
)

func aroundExec(t *testing.T, confirm confirmFunc) (func(ctx context.Context, command string) (string, bool), *[]string) {
	t.Helper()
	ran := &[]string{}
	svc, err := osys.Open(osys.Config{ProcDir: t.TempDir(), Runner: func(_ context.Context, command string, _ time.Duration) (string, error) {
		*ran = append(*ran, command)
		return "ran", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	d := osys.NewDispatcher(svc, osys.Policy{Confirm: confirm, Before: aroundFleet(confirm)})
	return func(ctx context.Context, command string) (string, bool) {
		t.Helper()
		out, isErr, err := d.Dispatch(ctx, fleetCall("c", "os_exec", map[string]any{"command": command}))
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}, ran
}

func aroundEvents(ev *channelEvents) []string {
	var out []string
	for _, e := range ev.matching(fleet.ReachedAround, "") {
		var parts []string
		for _, k := range []string{"host", "name", "program", "what", "origin", "agent", "outcome"} {
			parts = append(parts, eventField(e, k).Text())
		}
		out = append(out, strings.Join(parts, "|"))
	}
	return out
}

func TestSSHTargets(t *testing.T) {
	for _, tc := range []struct{ command, want string }{
		{"ssh web1 uptime", "web1"},
		{"ssh web1 -J j1 id", "web1 j1"},
		{"ssh -o| HostName=web1|alias", "web1 alias"},
		{`ssh -o|"HostName" web1|alias`, "web1 alias"},
		{"ssh -p 2222 -i key op@web1", "op@web1"},
		{"ssh -vp2222 web1", "web1"},
		{"ssh -J j1,j2 web1", "j1 j2 web1"},
		{"ssh -oHostName=web1 alias", "web1 alias"},
		{"ssh -o|HostName web1|alias", "web1 alias"},
		{"ssh -o ProxyJump=j1,j2 web1", "j1 j2 web1"},
		{"ssh -o User=op web1", "web1"},
		{"ssh -- web1", "web1"},
		{"scp -r dir op@web1:/tmp/x", "op@web1:/tmp/x"},
		{"scp web1:a web2:b", "web1:a web2:b"},
		{"scp -P 22 a b", ""},
		{"sftp -P 22 op@web1:dir", "op@web1:dir"},
		{"ssh -V", ""},
		{"ssh", ""},
		{"ssh -p", ""},
	} {
		words := strings.Fields(tc.command)
		if strings.Contains(tc.command, "|") {
			p := strings.Split(tc.command, "|")
			words = append(strings.Fields(p[0]), p[1:]...)
		}
		if got, _ := sshTargets(words[0], words[1:]); strings.Join(got, " ") != tc.want {
			t.Errorf("%s: targets %q, want %q", tc.command, got, tc.want)
		}
	}
	for _, tc := range []struct {
		command, want string
		own           bool
	}{
		{"ssh -F cfg web1", "web1", true},
		{"ssh -Fcfg web1", "web1", true},
		{"ssh web1 -F cfg id", "web1", true},
		{"ssh web1 id -F cfg", "web1", false},
		{"ssh -F none web1", "web1", false},
		{"ssh -oProxyCommand=x web1", "web1", true},
		{"ssh -oProxyCommand=none web1", "web1", false},
		{"scp -F cfg f web1:", "web1:", true},
		{"sftp -F cfg web1", "web1", true},
		{"ssh web1", "web1", false},
	} {
		words := strings.Fields(tc.command)
		if got, own := sshTargets(words[0], words[1:]); strings.Join(got, " ") != tc.want || own != tc.own {
			t.Errorf("%s: targets %q and settings of its own %v, want %q and %v", tc.command, got, own, tc.want, tc.own)
		}
	}
}

func TestSSHHost(t *testing.T) {
	for word, want := range map[string]string{
		"op@WEB1":                  "web1",
		"ssh://op@web1:2222/x":     "web1",
		"SFTP://web1/dir":          "web1",
		"[2001:db8::7]:22":         "2001:db8::7",
		"op@[2001:DB8::7]:/tmp/x":  "2001:db8::7",
		"web1.":                    "web1",
		"web1:path":                "web1",
		"op@203.0.113.7:/tmp/a@b/": "203.0.113.7",
		"op@corp.example@web1":     "web1",
		"op@corp.example@web1:/x":  "web1",
		"":                         "",
	} {
		if got := sshHost(word); got != want {
			t.Errorf("sshHost(%q) = %q, want %q", word, got, want)
		}
	}
}

func TestAFleetMachineIsFoundByItsNameAndItsLinksAddress(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	db := r.child("db", &kidTools{})
	if err := r.store.Pause(db.id); err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]string{
		"ssh web1 id":                                      "web1",
		"ssh op@WEB1.local id":                             "web1",
		"ssh db id":                                        "db",
		"ssh -J web1 nas id":                               "web1",
		"ssh -o HostName=db alias id":                      "db",
		`ssh -o "HostName db" alias id`:                    "db",
		`ssh -o " HostName=db" alias id`:                   "db",
		"scp f op@web1:/tmp/":                              "web1",
		"sftp op@web1:dir":                                 "web1",
		"sudo ssh web1 id":                                 "web1",
		"env A=1 ssh web1 id":                              "web1",
		"timeout 5 ssh web1 id":                            "web1",
		"sshpass -p x ssh web1 id":                         "web1",
		`sh -c "ssh web1 id"`:                              "web1",
		`powershell -Command "ssh web1 id"`:                "web1",
		"cd /tmp && ssh web1 id":                           "web1",
		"ssh nas id; ssh web1 id":                          "web1",
		"tenant fleet list; ssh web1 id":                   "web1",
		"echo ssh web1":                                    "web1",
		`C:\Windows\System32\OpenSSH\ssh.exe db`:           "db",
		"ssh \\\n  web1 uptime":                            "web1",
		"ssh -t `\r\n  op@db 'df -h'":                      "db",
		"ssh nas ssh web1 id":                              "web1",
		`ssh nas "cd /tmp; ssh web1; ls"`:                  "web1",
		"ssh op@corp.example@web1":                         "web1",
		"ssh web1 id; ssh web1 df":                         "web1",
		"ssh web1 id; ssh db id":                           "web1 db",
		"scp web1:a db:b":                                  "web1 db",
		"Start-Process ssh -ArgumentList '-p','22','web1'": "web1",
		"Start-Process ssh -ArgumentList '-t op@web1'":     "web1",
		"ssh nas id":                                       "",
		"ssh web10 id":                                     "",
		`echo "ssh web1"`:                                  "",
		"ssh-keygen -R web1":                               "",
		"cat ~/.ssh/config":                                "",
		"grep web1 notes.txt":                              "",
		"git push ssh://git@example.com/r.git":             "",
		"ssh -V":                                           "",
		"ls -l /usr/bin/ssh":                               "",
		"tenant fleet list":                                "",
		"tenant service install":                           "",
	} {
		var got []string
		for _, h := range fleetReachedAround(context.Background(), command) {
			got = append(got, h.m.Name)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: found %q, want %q", command, got, want)
		}
	}
	if hits := fleetReachedAround(context.Background(), "ssh 127.0.0.1 id"); len(hits) != 1 || !hits.known() {
		t.Errorf("by the address of a link: %+v", hits)
	}
	fleetDeps = nil
	if len(fleetReachedAround(context.Background(), "ssh web1 id")) != 0 {
		t.Error("a process with no fleet found a machine")
	}
}

func TestSSHToAFleetMachineAsksFirst(t *testing.T) {
	r := newFleetToolRig(t)
	web1 := r.child("web1", &kidTools{})
	ev := captureChannelEvents(t)
	var asked []string
	answer := false
	exec, ran := aroundExec(t, func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+": "+detail)
		return answer
	})
	ctx := agent.WithCaller(context.Background(), "main-programmer-2")
	card := actionAroundFleet + ": ssh web1 uptime" + fmt.Sprintf(aroundWeb1Card, web1.id)

	if out, isErr := exec(ctx, "ssh web1 uptime"); !isErr || out != aroundWeb1Blocked {
		t.Errorf("not approved: isErr=%v %q", isErr, out)
	}
	if !slices.Equal(asked, []string{card}) || len(*ran) != 0 {
		t.Errorf("not approved: asked %q, ran %q", asked, *ran)
	}
	asked, answer = nil, true
	if out, isErr := exec(ctx, "ssh web1 uptime"); isErr || !strings.Contains(out, "ran") {
		t.Errorf("approved: isErr=%v %q", isErr, out)
	}
	if !slices.Equal(asked, []string{card, "os_exec: ssh web1 uptime"}) || !slices.Equal(*ran, []string{"ssh web1 uptime"}) {
		t.Errorf("approved: asked %q, ran %q", asked, *ran)
	}
	line := web1.id + "|web1|ssh|ssh web1 uptime|local|main-programmer-2|"
	if got, want := aroundEvents(ev), []string{line + "not approved", line + "approved"}; !slices.Equal(got, want) {
		t.Errorf("fleet/2204: %q, want %q", got, want)
	}
	if err := aroundFleet(nil)(ctx, "ssh web1 uptime"); err == nil || err.Error() != aroundWeb1Blocked {
		t.Errorf("with nobody to ask: %v", err)
	}
}

func TestOneCommandToSeveralMachinesNamesThemAll(t *testing.T) {
	r := newFleetToolRig(t)
	web1, db := r.child("web1", &kidTools{}), r.child("db", &kidTools{})
	ev := captureChannelEvents(t)
	var asked []string
	before := aroundFleet(func(_ context.Context, _, detail string) bool {
		asked = append(asked, detail)
		return false
	})
	err := before(context.Background(), "ssh web1 id; scp f db:")
	if err == nil || !strings.HasPrefix(err.Error(), "blocked: this command opens ssh to web1 and scp to db, all of them this Tenant's fleet machines,") {
		t.Errorf("blocked: %v", err)
	}
	want := "ssh web1 id; scp f db:  [AROUND THE FLEET: ssh to web1 (" + web1.id + ") and scp to db (" + db.id + "), all of them your fleet machines."
	if len(asked) != 1 || !strings.HasPrefix(asked[0], want) {
		t.Errorf("asked %q, want one card that starts %q", asked, want)
	}
	if got := aroundEvents(ev); len(got) != 2 || !strings.HasPrefix(got[0], web1.id+"|web1|ssh|") || !strings.HasPrefix(got[1], db.id+"|db|scp|") {
		t.Errorf("fleet/2204: %q", got)
	}
	many := make(aroundHits, aroundMaxNamed+2)
	for i := range many {
		many[i] = aroundHit{program: "ssh", host: fmt.Sprint("h", i)}
	}
	if got := many.card(); !strings.Contains(got, `"h15" and 2 more. The fleet's machine list`) || strings.Contains(got, "h16") {
		t.Errorf("a long list: %q", got)
	}
}

func TestSSHAroundTheFleetIsAskedByTheOSTools(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	var asked []string
	mux, _, _, _ := secretFilesMux(t, func(_ context.Context, action, _ string) bool {
		asked = append(asked, action)
		return false
	})
	out, isErr, err := mux.Dispatch(context.Background(), fleetCall("c", "os_exec", map[string]any{"command": "ssh web1 uptime"}))
	if err != nil || !isErr || out != aroundWeb1Blocked || !slices.Equal(asked, []string{actionAroundFleet}) {
		t.Errorf("os_exec as Tenant builds it: isErr=%v err=%v %q, asked %q", isErr, err, out, asked)
	}
}

func TestSSHAroundTheFleetIsAskedWhateverExecAllows(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	b := newApprovalBroker(slog.New(slog.DiscardHandler))
	b.SetRules(newToolRules())
	b.Allow(catExec)
	if err := b.SetRule("os_exec(ssh web1 *)", "allow"); err != nil {
		t.Fatal(err)
	}
	var asked []control.ApprovalRequest
	b.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		asked = append(asked, req)
		return control.ApproveAlways
	})
	exec, ran := aroundExec(t, b.Confirm)
	run := func(step string, wantAsked, wantRan int) {
		t.Helper()
		out, isErr := exec(context.Background(), "ssh web1 uptime")
		if len(asked) != wantAsked || len(*ran) != wantRan || isErr != (out == aroundWeb1Blocked) {
			t.Errorf("%s: asked %d times and ran %d, want %d and %d: %q", step, len(asked), len(*ran), wantAsked, wantRan, out)
		}
	}
	run("exec on allow", 1, 1)
	run("answered always before", 2, 2)
	for _, req := range asked {
		if req.Action != actionAroundFleet || req.Category != catExec || !req.Once {
			t.Errorf("the request: %+v", req)
		}
	}
	if _, err := b.SetPermission(catExec, "deny"); err != nil {
		t.Fatal(err)
	}
	run("exec on deny", 2, 2)
	if _, err := b.SetPermission(catExec, "allow"); err != nil {
		t.Fatal(err)
	}
	if err := b.SetRule(actionAroundFleet, "allow"); err != nil {
		t.Fatal(err)
	}
	run("the action's own rule on allow", 2, 3)
}

func TestADeniedCommandIsNotAskedAboutAsAroundTheFleet(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	for _, c := range []struct {
		name, rule, mode string
		own              bool
		asked, ran       int
	}{
		{"a command rule denies it", "os_exec(ssh *)", "deny", false, 0, 0},
		{"a command rule denies it, the action's own rule allows", "os_exec(ssh *)", "deny", true, 0, 0},
		{"a command rule denies the other half", "os_exec(date)", "deny", false, 0, 0},
		{"a tool rule denies os_exec", "os_exec", "deny", false, 0, 0},
		{"a tool rule denies os_exec, the action's own rule allows", "os_exec", "deny", true, 0, 0},
		{"a command rule denies another command", "os_exec(scp *)", "deny", false, 1, 1},
		{"a command rule allows it", "os_exec(ssh *)", "allow", false, 1, 1},
		{"a tool rule allows os_exec", "os_exec", "allow", false, 1, 1},
		{"a tool rule asks for os_exec", "os_exec", "ask", false, 2, 1},
	} {
		b := newApprovalBroker(slog.New(slog.DiscardHandler))
		b.SetRules(newToolRules())
		b.Allow(catExec)
		if err := b.SetRule(c.rule, c.mode); err != nil {
			t.Fatal(err)
		}
		if c.own {
			if err := b.SetRule(actionAroundFleet, "allow"); err != nil {
				t.Fatal(err)
			}
		}
		asked := 0
		b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
			asked++
			return control.ApproveOnce
		})
		exec, ran := aroundExec(t, b.Confirm)
		out, isErr := exec(context.Background(), "ssh web1 uptime; date")
		if asked != c.asked || len(*ran) != c.ran || isErr != (c.ran == 0) {
			t.Errorf("%s: asked %d times and ran %d, want %d and %d: %q", c.name, asked, len(*ran), c.asked, c.ran, out)
		}
	}
}

func TestAScheduledJobCannotGoAroundTheFleet(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	ev := captureChannelEvents(t)
	cfg, data := t.TempDir(), t.TempDir()
	allows := cronExecAllows(cfg, data, nil)
	if allows(actionAroundFleet, "ssh web1 uptime") || !allows("os_exec", "ssh nas uptime") {
		t.Error("a scheduled job is refused the way around the fleet, and only that")
	}
	ctx := withOffsiteConfirm(withExecSurface(context.Background(), surfaceCronExec), cronExecApprover(cfg, data))
	before := aroundFleet(originConfirm(func(context.Context, string, string) bool {
		t.Error("a scheduled job asked the operator")
		return true
	}))
	if err := before(ctx, "ssh web1 uptime"); err == nil || err.Error() != aroundWeb1Blocked {
		t.Errorf("a job's ssh to web1: %v", err)
	}
	if got := aroundEvents(ev); len(got) != 1 || !strings.HasSuffix(got[0], "|not approved") {
		t.Errorf("fleet/2204: %q", got)
	}
	if err := before(ctx, "ssh nas uptime"); err != nil {
		t.Errorf("a job's ssh to a machine that is not the fleet's: %v", err)
	}
}

func TestAnUnreadableMachineListAsksAboutEverySSH(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	if err := os.WriteFile(fleet.StorePath(r.dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := captureChannelEvents(t)
	var asked []string
	before := aroundFleet(func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+": "+detail)
		return false
	})
	if err := before(context.Background(), "ssh nas id"); err == nil || err.Error() != aroundNasBlocked {
		t.Errorf("ssh with the list unreadable: %v", err)
	}
	if want := []string{actionAroundFleet + ": ssh nas id" + aroundNasCard}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
	if got := aroundEvents(ev); len(got) != 1 || !strings.HasPrefix(got[0], `|"nas"|ssh|ssh nas id|`) {
		t.Errorf("fleet/2204: %q", got)
	}
	if err := before(context.Background(), "ls"); err != nil || len(asked) != 1 {
		t.Errorf("ls: %v, asked %q", err, asked)
	}
}
