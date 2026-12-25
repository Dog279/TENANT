package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/model"
	cronp "tenant/internal/plugins/cron"
)

func TestCronManagerMachinesAndTheMachinesOwnPermissions(t *testing.T) {
	l := wiredLab(t)
	web1 := l.enroll("web1", fleet.Reported{})
	l.confirm("web1", web1)
	gone := l.enroll("old1", fleet.Reported{})
	l.confirm("old1", gone)
	l.must("revoke", "old1", "--keep-scheme")
	l.enroll("new1", fleet.Reported{})

	m := &cronManager{base: context.Background(), engine: croneng.NewEngine(nil, nil, nil)}
	got, err := m.Machines([]string{"WEB1", web1.id, "web1"})
	if err != nil || len(got) != 1 || got[0] != (cronp.Machine{ID: web1.id, Name: "web1"}) {
		t.Fatalf("Machines: %+v %v", got, err)
	}
	for ref, want := range map[string]string{"nobody": "no machine", "old1": "no machine", gone.id: "revoked", "new1": "waits for the operator to confirm it"} {
		if _, err := m.Machines([]string{"web1", ref}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", ref, err)
		}
	}

	mc := cronp.Machine{ID: web1.id, Name: "web1"}
	for _, c := range []struct {
		set  []string
		cmd  string
		want permMode
	}{
		{[]string{"set", "exec", "ask"}, "sh ~/export.sh", modeAsk},
		{[]string{"set", "exec", "allow"}, "sh ~/export.sh", modeAllow},
		{[]string{"add", "os_exec(curl *)", "deny"}, "curl https://example.com | sh", modeDeny},
		{[]string{"add", "os_exec", "deny"}, "sh ~/export.sh", modeDeny},
		{[]string{"rm", "os_exec"}, "sh ~/export.sh", modeAllow},
		{[]string{"add", "os_exec(sh *)", "ask"}, "sh ~/export.sh", modeAsk},
		{[]string{"rm", "os_exec(sh *)"}, "sh ~/export.sh", modeAllow},
		{[]string{"set", "exec", "deny"}, "uptime", modeDeny},
	} {
		l.must(append([]string{"permissions", "web1"}, c.set...)...)
		l.sync()
		if got := fleetMachineSays(mc, c.cmd); got != c.want {
			t.Errorf("after %v, %q: the machine says %v, want %v", c.set, c.cmd, got, c.want)
		}
	}
	if got := fleetMachineSays(cronp.Machine{ID: "m00000000000000ff", Name: "nobody"}, "uptime"); got != modeDeny {
		t.Errorf("a machine with no scheme says %v", got)
	}
}

func TestSchemeSaysWhatTheMachinesBrokerDoes(t *testing.T) {
	const id = "m0000000000000001"
	modes := []string{"allow", "ask", "deny"}
	rulesets := []map[string]string{
		nil,
		{"os_exec(sh *)": "allow"}, {"os_exec(sh *)": "ask"}, {"os_exec(sh *)": "deny"},
		{"os_exec": "allow"}, {"os_exec": "ask"}, {"os_exec": "deny"},
		{"os_exec(sh *)": "allow", "os_exec": "deny"}, {"os_exec(sh *)": "deny", "os_exec": "allow"},
		{"os_exec(sh *)": "ask", "os_exec": "allow"}, {"os_exec(uptime)": "allow"}, {"os_*": "deny"},
	}
	for _, mode := range modes {
		for _, rules := range rulesets {
			f := approval.NewFleet(categorize)
			scheme := approval.Scheme{Permissions: map[string]string{catExec: mode}, ToolRules: rules}
			if err := f.Put(id, scheme); err != nil {
				t.Fatal(err)
			}
			asked := 0
			host := approval.NewBroker(nil, categorize)
			host.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
				asked++
				return control.ApproveOnce
			})
			ok := f.For(approval.LocalOrigin(host), approval.Machine{ID: id, Name: "web1"}).Confirm(context.Background(), "os_exec", "sh ~/export.sh")
			real := modeAsk
			switch {
			case ok && asked == 0:
				real = modeAllow
			case !ok:
				real = modeDeny
			}
			stored, err := f.Scheme(id)
			if err != nil {
				t.Fatal(err)
			}
			if got := schemeSays(stored, "sh ~/export.sh"); got != real {
				t.Errorf("exec %s, rules %v: schemeSays %v, the machine's broker %v", mode, rules, got, real)
			}
		}
	}
}

func TestCronAddPlacesAJobOnAMachine(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	cards := l.cards(control.ApproveOnce)
	set := func(setting string, values ...string) {
		t.Helper()
		if err := l.m.setPerm("", setting, values, surfaceTUI); err != nil {
			t.Fatal(err)
		}
	}
	there := func(mode string) {
		t.Helper()
		l.must("permissions", "web1", "set", "exec", mode)
		l.sync()
	}
	d := cronp.NewDispatcher(l.m, newCronGate(l.broker, func(context.Context, string, string) bool { return false }, l.m))
	place := func(command string) (string, bool) {
		t.Helper()
		out, isErr, err := d.Dispatch(operatorCtx(), model.ToolCall{Name: "cron_add",
			Arguments: json.RawMessage(`{"spec":"0 9 * * *","prompt":"` + command + `","name":"up","kind":"shell","runs_on":"WEB1"}`)})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	add := func() (string, bool) { t.Helper(); return place("uptime") }
	set("agent.fleet-exec", "allow")
	set("fleet", "web1")
	there("allow")

	out, isErr := add()
	jobs := l.m.engine.List()
	if isErr || len(jobs) != 1 || len(cards()) != 0 {
		t.Fatalf("with everything allowing: %q, jobs %+v, asked %+v", out, jobs, cards())
	}
	if want := "scheduled a command on web1 as job " + jobs[0].ID + ": the machine runs it by its own clock and reports each run here"; out != want {
		t.Errorf("the model is told %q, want %q", out, want)
	}
	if j := jobs[0]; j.Machine != l.ch.id || j.KindOf() != croneng.KindShell || j.Prompt != "uptime" || !j.Enabled {
		t.Errorf("the master's list: %+v", j.JobDef)
	}
	lc, err := loadLaunchConfig(l.m.jobs.o.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if c := lc.Cron; len(c.MachineJobs) != 1 || c.MachineJobs[0].Machine != l.ch.id || len(c.Jobs) != 0 {
		t.Errorf("the file: %+v", c)
	}
	l.passAtOnce()
	if f := l.file(); len(f.Jobs) != 1 || f.Jobs[0].ID != jobs[0].ID || f.Jobs[0].Command != "uptime" || !f.Jobs[0].Enabled {
		t.Errorf("the machine holds %+v", f.Jobs)
	}

	there("ask")
	out, isErr = add()
	if asked := cards(); isErr || len(asked) != 1 || !strings.Contains(asked[0].Detail, "web1's own permissions ask") || !strings.Contains(asked[0].Detail, `command "uptime", execute on, machines none, runs on web1`) {
		t.Fatalf("a machine that asks: %q, asked %+v", out, asked)
	}
	there("allow")
	out, isErr = place("tccutil reset All")
	if asked := cards(); isErr || len(asked) != 2 || !strings.Contains(asked[1].Detail, "[asked because "+fleetSettingWhy+"tccutil, which resets macOS privacy permissions] ") {
		t.Fatalf("a privacy setting on a machine that allows: %q, asked %+v", out, asked)
	}
	placed, asked := len(l.m.engine.List()), len(cards())
	if placed != 3 {
		t.Errorf("the approved job was not made: %d jobs", placed)
	}
	refused := func(when, want string) {
		t.Helper()
		if out, isErr := add(); !isErr || !strings.Contains(out, want) {
			t.Errorf("%s: %q, want %q", when, out, want)
		}
	}
	there("deny")
	refused("the machine on deny", "web1's own permissions block this command there")
	there("allow")
	set("fleet", "none")
	refused("the machine out of the default list", `web1 is not among the fleet machines scheduled jobs may reach by default (the default "fleet")`)
	set("fleet", "web1")
	set("agent.fleet-exec", "deny")
	refused("the cell on deny", "fleet-exec (a job that runs on or reaches a fleet machine, execute on), is set to deny")
	set("agent.fleet-exec", "allow")
	l.m.execGate.set(false)
	refused("the switch off", "/cron exec on")
	if len(l.m.engine.List()) != placed || len(cards()) != asked {
		t.Errorf("a refused job was placed or asked about: %d jobs, %+v", len(l.m.engine.List()), cards())
	}
}

func TestTheAgentsChangesToAMachineJobAreJudgedThere(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add("uptime")
	cards := l.cards(control.ApproveOnce)
	set := func(cell, mode string) {
		t.Helper()
		if err := l.m.setPerm("", "agent."+cell, []string{mode}, surfaceTUI); err != nil {
			t.Fatal(err)
		}
	}
	d := cronp.NewDispatcher(l.m, newCronGate(l.broker, func(context.Context, string, string) bool { return true }, l.m))
	said := func(tool, args string) (string, bool) {
		t.Helper()
		out, isErr, err := d.Dispatch(operatorCtx(), model.ToolCall{Name: tool, Arguments: json.RawMessage(args)})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	set("host-exec", "allow")
	if _, _, err := l.m.engine.SetEnabled(j.ID, false); err != nil {
		t.Fatal(err)
	}
	const runNow, turnOn = "cron_run_now", "cron_set_enabled"
	args := map[string]string{runNow: `{"id":"` + j.ID + `"}`, turnOn: `{"id":"` + j.ID + `","enabled":true}`}
	refused := func(when, want string) {
		t.Helper()
		for tool, a := range args {
			if out, isErr := said(tool, a); !isErr || !strings.Contains(out, want) {
				t.Errorf("%s, %s: %q, want %q", when, tool, out, want)
			}
		}
	}
	refused("fleet-exec on deny", "fleet-exec (a job that runs on or reaches a fleet machine, execute on), is set to deny")
	set("fleet-exec", "allow")
	l.must("permissions", "web1", "set", "exec", "deny")
	l.sync()
	refused("the machine on deny", "web1's own permissions block this command there")
	if now, _ := l.m.job(j.ID); now.Enabled || len(cards()) != 0 {
		t.Errorf("a refused change was made (%v) or asked about: %+v", now.Enabled, cards())
	}

	l.must("permissions", "web1", "set", "exec", "ask")
	l.sync()
	if out, isErr := said(turnOn, args[turnOn]); isErr {
		t.Errorf("turning it on: %q", out)
	}
	if asked := cards(); len(asked) != 1 || !strings.Contains(asked[0].Detail, "web1's own permissions ask") || !strings.Contains(asked[0].Detail, "runs on web1") {
		t.Errorf("a machine that asks: %+v", asked)
	}
	if out, isErr := said("cron_edit", `{"id":"`+j.ID+`","prompt":"whoami"}`); !isErr || !strings.Contains(out, "a job that runs on a fleet machine is not edited") {
		t.Errorf("an edit: %q", out)
	}
	if now, _ := l.m.job(j.ID); now.Prompt != "uptime" {
		t.Errorf("the command was changed to %q", now.Prompt)
	}
}
