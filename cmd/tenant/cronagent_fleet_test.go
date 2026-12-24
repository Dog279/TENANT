package main

import (
	"context"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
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
