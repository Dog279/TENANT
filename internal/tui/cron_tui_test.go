package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type fakeCron struct {
	jobs        []CronJobView
	addCalls    int
	addSpec     string
	addPrompt   string
	addKind     string
	addExec     bool
	addTZ       string
	addMachine  string
	addErr      error
	removeCalls []string
	enableCalls []string
	runCalls    []string
	execOn      bool
	execCalls   []bool
}

func (f *fakeCron) Jobs() []CronJobView { return f.jobs }
func (f *fakeCron) Add(s CronAddSpec) (CronJobView, error) {
	f.addCalls++
	f.addSpec, f.addPrompt, f.addKind, f.addExec, f.addTZ = s.Spec, s.Prompt, s.Kind, s.Exec, s.TZ
	f.addMachine = s.Machine
	if f.addErr != nil {
		return CronJobView{}, f.addErr
	}
	v := CronJobView{ID: "job1", Name: s.Name, Spec: s.Spec, Prompt: s.Prompt, Enabled: true, Kind: s.Kind, Exec: s.Exec, TZ: s.TZ, Machine: s.Machine, NextRun: "2026-06-08 09:00"}
	f.jobs = append(f.jobs, v)
	return v, nil
}
func (f *fakeCron) Remove(id string) (bool, error) {
	f.removeCalls = append(f.removeCalls, id)
	return id == "job1", nil
}
func (f *fakeCron) SetEnabled(id string, on bool) (CronJobView, bool, error) {
	state := "off"
	if on {
		state = "on"
	}
	f.enableCalls = append(f.enableCalls, id+":"+state)
	return CronJobView{ID: id, Enabled: on, NextRun: "2026-06-08 09:00"}, true, nil
}
func (f *fakeCron) RunNow(id string) error {
	f.runCalls = append(f.runCalls, id)
	return nil
}
func (f *fakeCron) ExecEnabled() bool { return f.execOn }
func (f *fakeCron) SetExec(on bool) error {
	f.execCalls = append(f.execCalls, on)
	f.execOn = on
	return nil
}

func newCronModel(c CronControl) *model {
	m := newModel(context.Background(), Config{Cron: c})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m
}

func lastMsg(m *model) string { return m.msgs[len(m.msgs)-1].content }

func TestSlash_CronListEmpty(t *testing.T) {
	m := newCronModel(&fakeCron{})
	m.handleSlash("/cron")
	if got := strings.ToLower(lastMsg(m)); !strings.Contains(got, "no jobs") {
		t.Errorf("empty /cron should show a no-jobs notice; got:\n%s", lastMsg(m))
	}
}

func TestSlash_CronListShowsJobs(t *testing.T) {
	fc := &fakeCron{jobs: []CronJobView{
		{ID: "abc", Name: "nightly", Spec: "0 9 * * *", Prompt: "run the tests", Enabled: true, NextRun: "2026-06-08 09:00", LastStatus: "ok", LastRun: "2026-06-07 09:00"},
	}}
	m := newCronModel(fc)
	m.handleSlash("/cron list")
	out := lastMsg(m)
	for _, want := range []string{"nightly", "0 9 * * *", "run the tests", "abc"} {
		if !strings.Contains(out, want) {
			t.Errorf("/cron list missing %q in:\n%s", want, out)
		}
	}
}

func TestSlash_CronAddParsesPipe(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)
	m.handleSlash("/cron add 0 9 * * 1-5 | run the test suite and summarize")
	if fc.addCalls != 1 {
		t.Fatalf("addCalls=%d, want 1", fc.addCalls)
	}
	if fc.addSpec != "0 9 * * 1-5" {
		t.Errorf("spec=%q, want %q", fc.addSpec, "0 9 * * 1-5")
	}
	if fc.addPrompt != "run the test suite and summarize" {
		t.Errorf("prompt=%q", fc.addPrompt)
	}
}

func TestSlash_CronAddParsesLeadingFlags(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)
	m.handleSlash("/cron add shell exec tz=America/New_York 0 9 * * * | go test ./...")
	if fc.addCalls != 1 {
		t.Fatalf("addCalls=%d, want 1", fc.addCalls)
	}
	if fc.addKind != "shell" || !fc.addExec || fc.addTZ != "America/New_York" {
		t.Errorf("flags not parsed: kind=%q exec=%v tz=%q", fc.addKind, fc.addExec, fc.addTZ)
	}
	if fc.addSpec != "0 9 * * *" || fc.addPrompt != "go test ./..." {
		t.Errorf("spec/prompt wrong: spec=%q prompt=%q", fc.addSpec, fc.addPrompt)
	}
}

func TestParseCronAdd(t *testing.T) {
	got, _ := parseCronAdd(" exec tz=UTC 0 9 * * 1-5 ")
	if !got.Exec || got.TZ != "UTC" || got.Spec != "0 9 * * 1-5" {
		t.Errorf("parseCronAdd = %+v", got)
	}
	plain, _ := parseCronAdd("@every 30m")
	if plain.Spec != "@every 30m" || plain.Exec || plain.Kind != "" {
		t.Errorf("plain parse = %+v", plain)
	}
	for _, c := range []struct {
		in   string
		want CronAddSpec
	}{
		{"on=web1 @daily", CronAddSpec{Machine: "web1", Kind: "shell", Spec: "@daily"}},
		{"ON=Web1 tz=UTC 0 9 * * *", CronAddSpec{Machine: "Web1", Kind: "shell", TZ: "UTC", Spec: "0 9 * * *"}},
		{"shell on=web1 @daily", CronAddSpec{Machine: "web1", Kind: "shell", Spec: "@daily"}},
		{"@daily on=web1", CronAddSpec{Spec: "@daily on=web1"}},
	} {
		if got, err := parseCronAdd(c.in); err != nil || got != c.want {
			t.Errorf("parseCronAdd(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	if got, err := parseCronAdd("on= @daily"); err == nil {
		t.Errorf("on= with no machine is read as %+v, a command on this computer", got)
	}
}

func TestSlash_CronAddOnAMachine(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)
	m.handleSlash("/cron add on= @daily | df -h /")
	if fc.addCalls != 0 || !strings.Contains(lastMsg(m), "usage: /cron add [shell|exec] [on=<machine>] [tz=<zone>] <schedule> | <payload>") {
		t.Errorf("on= with no machine added %d jobs and said %q", fc.addCalls, lastMsg(m))
	}
	m.handleSlash("/cron add on=web1 @daily | df -h /")
	if fc.addCalls != 1 || fc.addMachine != "web1" || fc.addKind != "shell" || fc.addSpec != "@daily" || fc.addPrompt != "df -h /" {
		t.Errorf("the control was given %+v", fc)
	}
	if want := "cron: scheduled job1 [shell on:web1] (@daily) — next run 2026-06-08 09:00"; lastMsg(m) != want {
		t.Errorf("said %q, want %q", lastMsg(m), want)
	}
}

func TestSlash_CronListShowsTheMachine(t *testing.T) {
	fc := &fakeCron{jobs: []CronJobView{
		{ID: "a", Spec: "@daily", Prompt: "df -h /", Kind: "shell", Enabled: true, Machine: "web1", State: "unknown", Note: "web1 is paused", LastStatus: "ok"},
		{ID: "b", Spec: "@daily", Prompt: "uptime", Kind: "shell", Enabled: true, Machine: "build-box", State: "waiting"},
		{ID: "c", Spec: "@daily", Prompt: "say hi", Enabled: true},
	}}
	m := newCronModel(fc)
	plain, styled := m.renderCronList()
	for _, want := range []string{
		"[shell on:web1]", "    df -h /\n    unknown: web1 is paused\n    last: ok",
		"[shell on:build-box]", "    uptime\n    waiting\n",
		"[prompt]", "    say hi\n  3 job(s)",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("/cron list lacks %q in:\n%s", want, plain)
		}
	}
	if !strings.Contains(styled, "unknown: web1 is paused") {
		t.Errorf("the drawn list lacks the state:\n%s", styled)
	}
}

func TestSlash_CronAddRequiresPipe(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)
	m.handleSlash("/cron add 0 9 * * *")
	if fc.addCalls != 0 {
		t.Errorf("add without a pipe must not reach the control (addCalls=%d)", fc.addCalls)
	}
	if !strings.Contains(strings.ToLower(lastMsg(m)), "usage") {
		t.Errorf("expected usage hint; got:\n%s", lastMsg(m))
	}
}

func TestSlash_CronAddError(t *testing.T) {
	fc := &fakeCron{addErr: errors.New("bad schedule")}
	m := newCronModel(fc)
	m.handleSlash("/cron add @every 10s | x")
	if !strings.Contains(lastMsg(m), "bad schedule") {
		t.Errorf("add error should surface; got:\n%s", lastMsg(m))
	}
}

func TestSlash_CronEnableDisableRunRemove(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)

	m.handleSlash("/cron disable job1")
	m.handleSlash("/cron enable job1")
	if len(fc.enableCalls) != 2 || fc.enableCalls[0] != "job1:off" || fc.enableCalls[1] != "job1:on" {
		t.Errorf("enable/disable calls = %v", fc.enableCalls)
	}

	run := m.handleSlash("/cron run job1")
	if len(fc.runCalls) != 0 || run == nil {
		t.Fatalf("a run is started on the screen's own goroutine, where a slow machine freezes it: %v", fc.runCalls)
	}
	m.Update(run())
	if len(fc.runCalls) != 1 || fc.runCalls[0] != "job1" || !strings.Contains(lastMsg(m), "running job1 now") {
		t.Errorf("run calls = %v, said %q", fc.runCalls, lastMsg(m))
	}

	m.handleSlash("/cron rm job1")
	if len(fc.removeCalls) != 1 || fc.removeCalls[0] != "job1" {
		t.Errorf("remove calls = %v", fc.removeCalls)
	}
}

func TestSlash_CronExecToggle(t *testing.T) {
	fc := &fakeCron{}
	m := newCronModel(fc)

	m.handleSlash("/cron exec")
	if !strings.Contains(strings.ToLower(lastMsg(m)), "off") {
		t.Errorf("exec status (off) wrong: %s", lastMsg(m))
	}
	m.handleSlash("/cron exec on")
	if len(fc.execCalls) != 1 || fc.execCalls[0] != true || !fc.execOn {
		t.Fatalf("exec on not wired: calls=%v on=%v", fc.execCalls, fc.execOn)
	}
	m.handleSlash("/cron exec off")
	if len(fc.execCalls) != 2 || fc.execCalls[1] != false || fc.execOn {
		t.Fatalf("exec off not wired: calls=%v on=%v", fc.execCalls, fc.execOn)
	}
	m.handleSlash("/cron exec maybe")
	if !strings.Contains(strings.ToLower(lastMsg(m)), "usage") {
		t.Errorf("bad exec arg should show usage: %s", lastMsg(m))
	}
}

func TestSlash_CronListShowsExecState(t *testing.T) {
	fc := &fakeCron{execOn: true}
	m := newCronModel(fc)
	m.handleSlash("/cron")
	if !strings.Contains(strings.ToLower(lastMsg(m)), "exec: on") {
		t.Errorf("list header should show exec state; got:\n%s", lastMsg(m))
	}
}

func TestSlash_CronUnavailable(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/cron")
	if !strings.Contains(strings.ToLower(lastMsg(m)), "not available") {
		t.Errorf("nil Cron control should say unavailable; got:\n%s", lastMsg(m))
	}
}

type permsCron struct {
	fakeCron
	args []string
	err  error
}

func (c *permsCron) CronPerms(args []string) (string, error) {
	c.args = args
	return "the settings", c.err
}

func TestSlashCronPerms(t *testing.T) {
	c := &permsCron{}
	m := newCronModel(c)
	for _, line := range []string{"defaults", "defaults set write deny", "job j1 fleet web1 lab"} {
		m.handleSlash("/cron " + line)
		if !slices.Equal(c.args, strings.Fields(line)) || lastMsg(m) != "the settings" {
			t.Errorf("/cron %s: the control got %q, the screen shows %q", line, c.args, lastMsg(m))
		}
	}
	c.err = errors.New("execute is on or off")
	m.handleSlash("/cron defaults execute maybe")
	if lastMsg(m) != "cron: execute is on or off" {
		t.Errorf("an error prints as %q", lastMsg(m))
	}
	plain := newCronModel(&fakeCron{})
	plain.handleSlash("/cron job j1")
	if lastMsg(plain) != "cron permissions are not available in this session" {
		t.Errorf("without the control: %q", lastMsg(plain))
	}
	plain.handleSlash("/cron moon")
	if got := lastMsg(plain); !strings.Contains(got, "| defaults | job <id>]") {
		t.Errorf("the usage does not name the new commands: %q", got)
	}
}

type editCron struct {
	permsCron
	got [3]string
}

func (c *editCron) CronEdit(id, field, text string) (string, error) {
	c.got = [3]string{id, field, text}
	return "changed", c.err
}

func TestSlashCronEdit(t *testing.T) {
	c := &editCron{}
	m := newCronModel(c)
	for line, want := range map[string][3]string{
		"job j1 prompt echo \"a  b\" | wc": {"j1", "prompt", "echo \"a  b\" | wc"},
		"job j1  Schedule 0 9 * * 1-5":     {"j1", "schedule", "0 9 * * 1-5"},
		"job j1 tz default":                {"j1", "tz", "default"},
		"JOB j1 name the mail":             {"j1", "name", "the mail"},
		"job j1 prompt":                    {"j1", "prompt", ""},
	} {
		m.handleSlash("/cron " + line)
		if c.got != want || lastMsg(m) != "changed" || c.args != nil {
			t.Errorf("/cron %s: the control got %q (settings %q), the screen shows %q", line, c.got, c.args, lastMsg(m))
		}
	}
	c.got = [3]string{}
	m.handleSlash("/cron job j1 set write deny")
	if c.got != [3]string{} || len(c.args) != 5 {
		t.Errorf("a setting went to the edit: %q, settings %q", c.got, c.args)
	}
	c.err = errors.New("no job with id \"j1\"")
	m.handleSlash("/cron job j1 name x")
	if lastMsg(m) != "cron: no job with id \"j1\"" {
		t.Errorf("an error prints as %q", lastMsg(m))
	}
}
