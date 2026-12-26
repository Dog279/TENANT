package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	stdreflect "reflect"
	"slices"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/model"
	cronp "tenant/internal/plugins/cron"
)

type cronSetLab struct {
	t   *testing.T
	dir string
	lc  *launchConfig
	m   *cronManager
	ev  *channelEvents
}

func newCronSetLab(t *testing.T, jobs ...croneng.JobDef) *cronSetLab {
	t.Helper()
	l := &cronSetLab{t: t, dir: t.TempDir(), lc: &launchConfig{}}
	for _, j := range jobs {
		j.Spec, j.Prompt, j.Enabled = "@daily", "write the report", true
		l.lc.Cron.Jobs = append(l.lc.Cron.Jobs, cronJobConfig(j))
	}
	if err := l.lc.Save(l.dir); err != nil {
		t.Fatal(err)
	}
	l.m = cronManagerOn(t, l.dir, l.lc)
	l.ev = captureChannelEvents(t)
	return l
}

func cronManagerOn(t *testing.T, dir string, lc *launchConfig) *cronManager {
	t.Helper()
	engine := croneng.NewEngine(cronJobDefs(lc), nil, cronSaveJobs(dir, lc))
	engine.SetDefaults(cronDefaultsFrom(lc))
	m := &cronManager{base: context.Background(), engine: engine}
	m.usePerms(dir, lc)
	return m
}

func (l *cronSetLab) set(id, setting string, values ...string) {
	l.t.Helper()
	if err := l.m.setPerm(id, setting, values, surfaceTUI); err != nil {
		l.t.Fatalf("%q %s %v: %v", id, setting, values, err)
	}
}

func (l *cronSetLab) shown(id string) string {
	for _, j := range (dashCron{l.m}).Jobs() {
		if j.ID == id {
			return j.Seen
		}
	}
	return ""
}

func (l *cronSetLab) refused(id, setting, want string, values ...string) {
	l.t.Helper()
	if err := l.m.setPerm(id, setting, values, surfaceTUI); err == nil || err.Error() != want {
		l.t.Errorf("%q %s %.80q: %v, want %q", id, setting, values, err, want)
	}
}

func (l *cronSetLab) row(id, setting string) cronPermRow {
	l.t.Helper()
	v, err := l.m.perms(id)
	if err != nil {
		l.t.Fatal(err)
	}
	for _, r := range slices.Concat(v.Rows, v.May) {
		if r.Setting == setting {
			return r
		}
	}
	return cronPermRow{}
}

func (l *cronSetLab) records(want ...string) {
	l.t.Helper()
	var got []string
	for _, line := range l.ev.audited() {
		if strings.HasPrefix(line, "security/47") {
			got = append(got, line)
		}
	}
	wantLines(l.t, got, want...)
	l.ev.clear()
}

func (l *cronSetLab) seen(id string) cronp.JobView {
	l.t.Helper()
	j, err := l.m.job(id)
	if err != nil {
		l.t.Fatal(err)
	}
	return cronView(j)
}

func (c *channelEvents) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = nil
}

func (l *cronSetLab) file() config.Cron {
	l.t.Helper()
	lc, err := loadLaunchConfig(l.dir)
	if err != nil {
		l.t.Fatal(err)
	}
	return lc.Cron
}

func TestCronSettingsAreAudited(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly"}, croneng.JobDef{ID: "s1", Kind: croneng.KindShell})
	const by = " actor=operator surface=tui"
	for _, c := range []struct{ id, setting, value, want string }{
		{"", "execute", "ON", "security/4706 setting=execute value=on was=off" + by},
		{"", "category.send", "block", "security/4706 setting=send value=deny was=allow" + by},
		{"", "category.destructive", "allow", "security/4706 setting=destructive value=allow was=deny" + by},
		{"", "agent.host-exec", "Ask", "security/4706 setting=agent.host_exec value=ask was=deny" + by},
		{"", "agent.host", "allow", "security/4706 setting=agent.host value=allow was=ask" + by},
		{"j1", "execute", "on", "security/4702 job=nightly id=j1 state=execute on" + by},
		{"j1", "execute", "off", "security/4702 job=nightly id=j1 state=execute off" + by},
		{"j1", "execute", "default", "security/4702 job=nightly id=j1 state=execute follows the default" + by},
		{"j1", "category.write", "deny", "security/4702 job=nightly id=j1 state=write deny" + by},
		{"j1", "category.write", "allow", "security/4702 job=nightly id=j1 state=write allow" + by},
		{"j1", "category.write", "default", "security/4702 job=nightly id=j1 state=write follows the default" + by},
		{"j1", "fleet", "default", "security/4702 job=nightly id=j1 state=fleet machines follow the default" + by},
		{"s1", "category.exec", "deny", "security/4702 job=s1 id=s1 state=exec deny" + by},
		{"s1", "category.sandbox", "allow", "security/4702 job=s1 id=s1 state=sandbox allow" + by},
		{"j1", "category.computer", "Allow", "security/4702 job=nightly id=j1 state=computer allow" + by},
		{"j1", "category.computer", "deny", "security/4702 job=nightly id=j1 state=computer deny" + by},
		{"j1", "category.sandbox", "allow", "security/4702 job=nightly id=j1 state=sandbox allow" + by},
		{"s1", "starts", "outside", "security/4702 job=s1 id=s1 state=starts outside" + by},
		{"j1", "starts", "outside", "security/4702 job=nightly id=j1 state=starts outside" + by},
		{"j1", "starts", "default", "security/4702 job=nightly id=j1 state=starts inside" + by},
		{"j1", "category.sandbox", "default", "security/4702 job=nightly id=j1 state=sandbox deny" + by},
	} {
		l.set(c.id, c.setting, c.value)
		l.records(c.want)
		before := l.file()
		l.set(c.id, c.setting, c.value)
		l.records()
		if after := l.file(); !stdreflect.DeepEqual(after, before) {
			t.Errorf("%s set to %s again changed config.json: %+v, was %+v", c.setting, c.value, after, before)
		}
	}
	l.set("j1", "category.web", "deny")
	l.records("security/4702 job=nightly id=j1 state=web deny" + by)
	for _, want := range [][]string{{"security/4702 job=nightly id=j1 state=back on the defaults actor=operator surface=dashboard"}, nil} {
		if err := l.m.resetPerms("j1", surfaceDashboard); err != nil {
			t.Fatal(err)
		}
		l.records(want...)
	}
	for _, r := range []string{"execute", "fleet", "category.web"} {
		if l.row("j1", r).Own {
			t.Errorf("after a reset %s is still the job's own", r)
		}
	}
	if err := l.m.resetPerms("s1", surfaceTUI); err != nil {
		t.Fatal(err)
	}
	if v, err := l.m.perms("s1"); err != nil || !v.Shell || !stdreflect.DeepEqual(v.Rows, []cronPermRow{{Setting: "category.exec", Value: "allow"},
		{Setting: "category.sandbox", Value: "deny"}, {Setting: "category.computer", Value: "deny", Fixed: true}, {Setting: "starts", Value: "inside"}}) {
		t.Errorf("a shell job on the defaults shows as %+v (%v), want exec, sandbox, a fixed computer and a start inside", v, err)
	}
	l.records("security/4702 job=s1 id=s1 state=back on the defaults" + by)
}

func TestCronSettingsRefuseWhatTheyCannotRead(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1"}, croneng.JobDef{ID: "s1", Kind: croneng.KindShell})
	before := l.file()
	const (
		ask   = "a scheduled job runs with nobody to ask, so ask would mean deny: choose allow or deny"
		shell = "a shell job runs one command, so it has no execute or fleet setting: deny exec for it, or turn it off"
		cells = "what your agent may schedule is set for host, host-exec, fleet or fleet-exec"
	)
	for _, c := range []struct {
		id, setting string
		values      []string
		want        string
	}{
		{"nope", "execute", []string{"on"}, `no job with id "nope"`},
		{"", "colour", []string{"on"}, `unknown setting "colour"`},
		{"j1", "", []string{"on"}, `unknown setting ""`},
		{"", "execute", []string{"default"}, "execute is on or off"},
		{"", "execute", []string{"allow"}, "execute is on or off"},
		{"", "execute", nil, "execute is on or off"},
		{"j1", "execute", []string{"on", "off"}, "execute is on, off or default"},
		{"", "category.moon", []string{"allow"}, `no kind of action "moon" (one of exec, write, destructive, web, send, egress)`},
		{"", "category.write", []string{"default"}, "write is allow or deny"},
		{"j1", "category.write", []string{"perhaps"}, "write is allow, deny or default"},
		{"", "category.write", []string{"ask"}, ask},
		{"j1", "category.write", []string{"Ask"}, ask},
		{"", "starts", []string{"outside"}, `unknown setting "starts"`},
		{"", "agent.moon", []string{"allow"}, cells},
		{"", "agent.host-exec", []string{"default"}, "host-exec is allow, ask or deny"},
		{"j1", "agent.host", []string{"allow"}, "what your agent may schedule is one setting for every job: /cron defaults agent"},
		{"s1", "execute", []string{"on"}, shell},
		{"s1", "fleet", []string{"none"}, shell},
		{"s1", "category.write", []string{"allow"}, shell},
		{"s1", "category.computer", []string{"allow"}, "a job that runs a command never uses the screen: only a job for your agent can use the computer"},
		{"j1", "category.sandbox", []string{"ask"}, ask},
		{"j1", "category.computer", []string{"perhaps"}, "computer is allow or deny"},
		{"", "fleet", slices.Repeat([]string{"web1"}, 65), "at most 64 machines and groups"},
		{"", "fleet", []string{strings.Repeat("w", 129)}, "that value is too long"},
		{"", "fleet", []string{"web1"}, "this Tenant has no fleet: tenant fleet init"},
	} {
		l.refused(c.id, c.setting, c.want, c.values...)
	}
	if err := l.m.resetPerms("nope", surfaceTUI); err == nil || err.Error() != `no job with id "nope"` {
		t.Errorf("a reset of a job that is not there: %v", err)
	}
	l.records()
	if after := l.file(); !stdreflect.DeepEqual(after, before) {
		t.Errorf("refused changes left %+v, was %+v", after, before)
	}
}

func TestCronSettingsSaveThenApply(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec, croneng.SettingFleet}}, croneng.JobDef{ID: "own"})
	for _, c := range []struct{ setting, value, first string }{
		{"execute", "on", "off"}, {"category.write", "deny", "allow"}, {"category.destructive", "allow", "deny"},
	} {
		l.set("", c.setting, c.value)
		if got := l.row("follows", c.setting); got.Value != c.value || got.Own {
			t.Errorf("%s: the follower shows %+v at once, want the default %s", c.setting, got, c.value)
		}
		if got := cronEngineDefaults(l.file().Defaults); !stdreflect.DeepEqual(got, l.m.engine.Defaults()) {
			t.Errorf("%s: config.json gives %+v, the engine runs by %+v", c.setting, got, l.m.engine.Defaults())
		}
		l.set("", c.setting, c.first)
		if got := l.file().Defaults; !stdreflect.DeepEqual(got, config.CronDefaults{}) {
			t.Errorf("%s back at its first value is stored: %+v", c.setting, got)
		}
	}
	l.set("", "agent.fleet", "ask")
	if got := l.file().AgentMay; len(got) != 1 || got["fleet"] != "ask" || l.m.AgentMay(true, false) != approval.ModeAsk {
		t.Errorf("agent.fleet set to ask: the file holds %v, AgentMay says %v", got, l.m.AgentMay(true, false))
	}
	l.set("", "agent.fleet", "deny")
	if got := l.file().AgentMay; got != nil {
		t.Errorf("agent.fleet back at its first value is stored: %v", got)
	}
	l.set("own", "category.send", "deny")
	if got := l.row("own", "category.send"); got.Value != "deny" || !got.Own {
		t.Errorf("a job's own setting shows as %+v", got)
	}
	if got := l.file().Jobs[1].Permissions; len(got) != 1 || got["send"] != "deny" {
		t.Errorf("the job is stored with %v", got)
	}

	l.ev.clear()
	if err := os.RemoveAll(l.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][3]string{{"", "execute", "on"}, {"", "category.write", "deny"}, {"", "agent.host", "allow"}, {"own", "execute", "on"}, {"own", "category.web", "deny"}} {
		was := l.row(c[0], c[1])
		if err := l.m.setPerm(c[0], c[1], []string{c[2]}, surfaceTUI); err == nil {
			t.Errorf("%v: a save that failed was not reported", c)
		}
		if now := l.row(c[0], c[1]); !stdreflect.DeepEqual(now, was) {
			t.Errorf("%v: a save that failed changed %+v to %+v", c, was, now)
		}
	}
	if !stdreflect.DeepEqual(l.lc.Cron.Defaults, config.CronDefaults{}) || len(l.lc.Cron.AgentMay) != 0 {
		t.Errorf("a save that failed stays in the config held in memory: %+v %v", l.lc.Cron.Defaults, l.lc.Cron.AgentMay)
	}
	l.records()
}

func TestTwoProcessesKeepEachOthersCronSettings(t *testing.T) {
	l := newCronSetLab(t)
	lc, err := loadLaunchConfig(l.dir)
	if err != nil {
		t.Fatal(err)
	}
	other := cronManagerOn(t, l.dir, lc)
	l.set("", "category.send", "deny")
	if err := other.setPerm("", "agent.host", []string{"allow"}, surfaceDashboard); err != nil {
		t.Fatal(err)
	}
	if err := other.setPerm("", "category.web", []string{"deny"}, surfaceDashboard); err != nil {
		t.Fatal(err)
	}
	want := config.Cron{
		Defaults: config.CronDefaults{Permissions: map[string]string{"send": "deny", "web": "deny"}},
		AgentMay: map[string]string{"host": "allow"},
	}
	if got := l.file(); !stdreflect.DeepEqual(got, want) {
		t.Errorf("config.json holds %+v, want both processes' changes %+v", got, want)
	}
}

func TestSavesAtTheSameMomentKeepEachOther(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j"})
	for i := range 30 {
		mode, on := croneng.ModeDeny, i%2 == 0
		if !on {
			mode = croneng.ModeAllow
		}
		done := make(chan error, 1)
		go func() {
			_, _, err := l.m.engine.SetEnabled("j", !on)
			done <- err
		}()
		l.set("", "category.write", mode)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := l.file(); (got.Defaults.Permissions[catWrite] == croneng.ModeDeny) != on || got.Jobs[0].Enabled == on {
			t.Fatalf("round %d: config.json holds %+v, want write %s and the job enabled=%v", i, got, mode, !on)
		}
	}
}

func TestCronFleetRefs(t *testing.T) {
	f := newFleetLab(t)
	f.master()
	ids := map[string]string{}
	for _, name := range []string{"web1", "old1", "new1"} {
		ch := f.enroll(name, fleet.Reported{})
		ids[name] = ch.id
		if name != "new1" {
			f.confirm(name, ch)
		}
	}
	f.must("revoke", "old1", "--keep-scheme")
	prev := defaultFleet
	t.Cleanup(func() { defaultFleet = prev })
	defaultFleet = approval.NewFleet(categorize)
	for _, name := range []string{"Lab", "web1"} {
		if _, err := defaultFleet.CreateGroup(name); err != nil {
			t.Fatal(err)
		}
	}
	unknown := func(ref string) string {
		return `no machine or group "` + ref + `" in this fleet (tenant fleet list, tenant fleet group)`
	}
	for _, c := range []struct {
		refs []string
		want []string
		err  string
	}{
		{refs: []string{"None"}},
		{refs: []string{"WEB1"}, want: []string{ids["web1"]}},
		{refs: []string{ids["web1"], "web1"}, want: []string{ids["web1"]}},
		{refs: []string{"group:web1"}, want: []string{"group:web1"}},
		{refs: []string{"lab"}, want: []string{"group:Lab"}},
		{refs: []string{"new1"}, want: []string{ids["new1"]}},
		{refs: []string{"nobody"}, err: unknown("nobody")},
		{refs: []string{"group:nobody"}, err: unknown("group:nobody")},
		{refs: []string{"web1", "none"}, err: unknown("none")},
		{refs: []string{ids["old1"]}, err: "old1 is revoked"},
	} {
		got, err := cronFleetEntries(c.refs)
		if said := errText(err); !slices.Equal(got, c.want) || said != cmp.Or(c.err, "<nil>") {
			t.Errorf("%v: %v %q, want %v %q", c.refs, got, said, c.want, c.err)
		}
	}
	if m, err := cronMachine("new1", false); err != nil || m.ID != ids["new1"] {
		t.Errorf("a pending machine for an operator's list: %v %v", m.ID, err)
	}
	if _, err := cronMachine("new1", true); errText(err) != "new1 waits for the operator to confirm it on the master" {
		t.Errorf("a pending machine where a confirmed one is needed: %v", err)
	}
	if m, err := cronMachine("web1", true); err != nil || m.ID != ids["web1"] {
		t.Errorf("a confirmed machine: %v %v", m.ID, err)
	}
	if _, err := cronMachine("lab", false); errText(err) != `no machine "lab" in this fleet (tenant fleet list)` {
		t.Errorf("a group where a machine is needed: %v", err)
	}

	l := newCronSetLab(t, croneng.JobDef{ID: "j1", UseDefault: []string{croneng.SettingFleet}})
	l.set("", "fleet", "web1", "lab")
	held := slices.Sorted(slices.Values([]string{"group:Lab", ids["web1"]}))
	l.records("security/4706 setting=fleet value=" + strings.Join(held, ", ") + " was=none actor=operator surface=tui")
	targets := []cronFleetTarget{{Entry: "group:Lab", Name: "Lab", Group: true}, {Entry: ids["web1"], Name: "web1"}}
	if row := l.row("j1", "fleet"); row.Own || row.Value != "group Lab, web1" || !slices.Equal(row.Targets, targets) {
		t.Errorf("a follower's reach shows as %+v, want %+v", row, targets)
	}
	if view, err := (tuiCron{l.m}).SetFleet("j1", []string{"group:lab"}); err != nil || !slices.Equal(view.Fleet, []string{"group Lab"}) {
		t.Errorf("/cron fleet with a group: %+v %v", view, err)
	}
	l.records("security/4702 job=j1 id=j1 state=fleet machines: group:Lab actor=operator surface=tui")
	if row := l.row("j1", "fleet"); !row.Own {
		t.Errorf("a list of its own shows as %+v", row)
	}
	gone := []cronFleetTarget{
		{Entry: ids["old1"], Name: "old1", Gone: true},
		{Entry: "m0123456789abcdef", Name: "m0123456789abcdef", Gone: true},
		{Entry: "group:moon", Name: "moon", Group: true, Gone: true},
	}
	if got := cronFleetTargets([]string{ids["old1"], "m0123456789abcdef", "group:moon"}); !slices.Equal(got, gone) {
		t.Errorf("what is gone shows as %+v, want %+v", got, gone)
	}

	defaultFleet = approval.NewFleet(categorize)
	defaultFleet.LoadLayers(nil, []byte(`"not groups"`))
	if _, err := cronFleetEntries([]string{"lab"}); err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Errorf("groups that cannot be read: %v", err)
	}
	fleetNone := theFleet.Swap(nil)
	t.Cleanup(func() { theFleet.Store(fleetNone) })
	for _, ref := range []string{"web1", "group:lab"} {
		if _, err := cronFleetEntries([]string{ref}); !errors.Is(err, errNoFleetHere) {
			t.Errorf("%s with no fleet: %v", ref, err)
		}
	}
}

func TestTheAgentCannotChangeCronSettings(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec}})
	disp := cronp.NewDispatcher(l.m, cronp.Legacy(func(context.Context, string, string) bool { return true }))
	for _, tool := range disp.Tools() {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
		for _, name := range []string{"use_default", "permissions", "defaults", "agent_may"} {
			if _, ok := schema.Properties[name]; ok {
				t.Errorf("%s takes %s", tool.Name, name)
			}
		}
	}
	before := l.file()
	args := `{"spec":"@daily","prompt":"tidy up","name":"mine","use_default":["exec","fleet"],"permissions":{"destructive":"allow"},` +
		`"defaults":{"exec":true},"agent_may":{"host_exec":"allow"}}`
	if out, isErr, err := disp.Dispatch(context.Background(), model.ToolCall{Name: "cron_add", Arguments: json.RawMessage(args)}); isErr || err != nil {
		t.Fatalf("cron_add: %q %v", out, err)
	}
	after := l.file()
	i := slices.IndexFunc(after.Jobs, func(j config.CronJob) bool { return j.Name == "mine" })
	if i < 0 {
		t.Fatalf("the job was not made: %+v", after.Jobs)
	}
	if j := after.Jobs[i]; j.UseDefault != nil || j.Permissions != nil || j.Exec || j.Fleet != nil {
		t.Errorf("the agent's job carries settings: %+v", j)
	}
	if !stdreflect.DeepEqual(after.Defaults, before.Defaults) || !stdreflect.DeepEqual(after.AgentMay, before.AgentMay) {
		t.Errorf("cron_add changed the settings: %+v %v", after.Defaults, after.AgentMay)
	}
	l.set("", "execute", "on")
	for _, j := range l.m.ListJobs() {
		if want := j.ID == "follows"; j.Exec != want {
			t.Errorf("job %s (%s) is listed with exec %v, want %v", j.ID, j.Name, j.Exec, want)
		}
	}
}
