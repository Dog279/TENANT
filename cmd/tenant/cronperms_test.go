package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	stdreflect "reflect"
	"slices"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	cronp "tenant/internal/plugins/cron"
	"tenant/internal/plugins/discord"
	"tenant/internal/plugins/github"
	"tenant/internal/plugins/osys"
	"tenant/internal/runtrace"
)

func cronExecApprover(cfgDir, dataDir string) offsiteConfirm {
	return cronExecApproverWith(cfgDir, dataDir, nil)
}

func cronExecApproverWith(cfgDir, dataDir string, writeRoots func() []string) offsiteConfirm {
	return cronApprover(cfgDir, dataDir, writeRoots, cronFirstModes)
}

func cronExecAllows(cfgDir, dataDir string, writeRoots func() []string) func(action, detail string) bool {
	return cronAllows("", cfgDir, dataDir, writeRoots, cronFirstModes)
}

func cronModesWith(changes map[string]string) map[string]string {
	modes := maps.Clone(cronFirstModes)
	maps.Copy(modes, changes)
	return modes
}

func TestFirstCronDefaultsAreTodaysRule(t *testing.T) {
	cfg, data, work := t.TempDir(), t.TempDir(), t.TempDir()
	allows := cronAllows("", cfg, data, func() []string { return []string{work} }, cronFirstModes)
	covered := map[string]bool{}
	for _, c := range []struct {
		cat, action, detail string
		want                bool
	}{
		{catExec, "os_exec", "ls -la", true},
		{catExec, "os_exec", "cat " + filepath.Join(cfg, "config.json"), true},
		{catExec, "os_python", "print(1)", true},
		{catExec, "skill_script", "skill x", true},
		{catWrite, "os_write", "write " + filepath.Join(t.TempDir(), "report.md"), true},
		{catWrite, "os_write", "write " + filepath.Join(work, "report.md"), true},
		{catWrite, "wiki_save", "notes/report.md", true},
		{catWrite, "os_write", "write " + filepath.Join(cfg, "config.json"), false},
		{catWrite, "os_edit", "edit " + filepath.Join(data, "cron-history.json"), false},
		{catWrite, "os_append", "append to " + filepath.Join(exeDir(), "serve.cmd"), false},
		{catWrite, "cron_add", "schedule a job", false},
		{catWrite, "cron_run_now", "run a job", false},
		{catDestructive, "cron_remove", "remove a job", false},
		{catDestructive, "os_exec_dangerous", "rm -rf build", false},
		{catDestructive, "sql_ddl", "DROP TABLE x", false},
		{catDestructive, "jira_write", "create an issue", false},
		{catDestructive, "atlassian:createJiraIssue", "create an issue", false},
		{catDestructive, "atlassian:getJiraIssue", "read an issue", true},
		{catDestructive, actionMCPChanged, "a tool changed", false},
		{catDestructive, "never_heard_of_it", "x", false},
		{catWeb, "web_interact", "click Next", true},
		{catSend, "gsuite_send", "email the report", true},
		{catSend, discord.ActionSendMessage, "post the report", true},
		{catSend, discord.ActionReact, "react", true},
		{catEgress, "sensitive_egress", "discord_send_message arguments contain sensitive data from wiki.", true},
		{catEgress, "sensitive_egress", "web_fill arguments contain secret data from vault.", true},
		{catEgress, "sensitive_egress", "discord_send_message arguments contain secret data from vault.", false},
		{catSandbox, actionExecUnsandboxed, "cat x", false},
		{catMCP, "mcp_add", "add a server", false},
		{catComputer, "desktop_click", "click at 10,10", false},
	} {
		if got := categorize(c.action); got != c.cat {
			t.Errorf("%s is filed under %q, want %q", c.action, got, c.cat)
		}
		if got := allows(c.action, c.detail); got != c.want {
			t.Errorf("%s %q = %v, want %v", c.action, c.detail, got, c.want)
		}
		covered[c.cat] = true
	}
	for _, cat := range approval.Categories {
		if !covered[cat] {
			t.Errorf("no row for the kind of action %q", cat)
		}
	}
}

func TestCronModesDecide(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	with := func(changes map[string]string) func(action, detail string) bool {
		return cronAllows("", cfg, data, nil, cronModesWith(changes))
	}
	actions := map[string][2]string{
		catExec: {"os_exec", "ls -la"}, catWrite: {"os_write", "write " + filepath.Join(t.TempDir(), "x.md")},
		catDestructive: {"sql_ddl", "DROP TABLE x"}, catWeb: {"web_interact", "click Next"},
		catSend:   {"gsuite_send", "email the report"},
		catEgress: {"sensitive_egress", "discord_send_message arguments contain sensitive data from wiki."},
	}
	for cat := range cronFirstModes {
		a, ok := actions[cat]
		if !ok {
			t.Errorf("no action to try for %q", cat)
			continue
		}
		if !with(map[string]string{cat: croneng.ModeAllow})(a[0], a[1]) {
			t.Errorf("%s is allowed, but %s was refused", cat, a[0])
		}
		for _, mode := range []string{croneng.ModeDeny, "ask", "Allow", ""} {
			if with(map[string]string{cat: mode})(a[0], a[1]) {
				t.Errorf("%s is %q, but %s was allowed", cat, mode, a[0])
			}
		}
		if cronAllows("", cfg, data, nil, nil)(a[0], a[1]) {
			t.Errorf("with no modes at all %s was allowed", a[0])
		}
	}
	if with(map[string]string{catWrite: croneng.ModeDeny})("wiki_save", "notes/report.md") {
		t.Error("writes are denied, but wiki_save was allowed")
	}
	if with(map[string]string{catDestructive: croneng.ModeAllow})("sensitive_egress", "x_post arguments contain secret data from vault.") {
		t.Error("the vault rule holds whatever the modes say")
	}
}

func TestCronDestructiveMode(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CRON_TEST_CONFIG", filepath.Join(home, ".config"))
	cfg := filepath.Join(home, ".config", "tenant")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := func(target string) string {
		return "write " + target + " (outside the writable roots: " + cfg + ", " + data + ")"
	}
	if err := defaultToolRules.Set("web_transact", "deny"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { defaultToolRules.Remove("web_transact") })
	approval.RequireExplicit(fleetCallAction)
	allowed := cronAllows("", cfg, data, nil, cronModesWith(map[string]string{catDestructive: croneng.ModeAllow}))
	denied := cronAllows("", cfg, data, nil, cronModesWith(map[string]string{catDestructive: croneng.ModeDeny}))
	for _, c := range []struct {
		action, detail      string
		whenAllow, whenDeny bool
	}{
		{"os_exec_dangerous", "rm -rf " + filepath.Join(t.TempDir(), "build"), true, false},
		{"sql_ddl", "DROP TABLE x", true, false},
		{"jira_write", "create an issue", true, false},
		{"atlassian:createJiraIssue", "create an issue", true, false},
		{"atlassian:getJiraIssue", "read an issue", true, true},
		{actionMCPChanged, "a tool changed", false, false},
		{github.ActionMerge, "merge a pull request", false, false},
		{fleetCallAction, "call a tool", false, false},
		{"cron_add", "schedule a job", false, false},
		{"cron_remove", "remove a job", false, false},
		{"web_transact", "buy it", false, false},
		{"os_exec_dangerous", "rm -rf " + cfg, false, false},
		{"os_exec_dangerous", "rm -rf " + filepath.Join(data, "logs"), false, false},
		{"os_exec_dangerous", "rm -rf " + exeDir(), false, false},
		{"os_exec_dangerous", "tenant fleet permissions web1 set exec allow  [DANGER: x]", false, false},
		{"os_exec_dangerous", "tenant update", false, false},
		{"os_exec_dangerous", "tenant service stop", false, false},
		{"os_exec_dangerous", "rm -rf ~/build && sudo tenant child uninstall", false, false},
		{"os_exec_dangerous", "rm -rf ~  [DANGER: recursive delete of ~]", false, false},
		{"os_exec_dangerous", "rm -rf ~/", false, false},
		{"os_exec_dangerous", "rm -rf ~/*", false, false},
		{"os_exec_dangerous", "rm -rf $HOME", false, false},
		{"os_exec_dangerous", `rm -rf "${HOME}"/.config`, false, false},
		{"os_exec_dangerous", "rm -rf ~/.config", false, false},
		{"os_exec_dangerous", "rm -rf ~/.conf*", false, false},
		{"os_exec_dangerous", "rm -rf $CRON_TEST_CONFIG", false, false},
		{"os_exec_dangerous", `Remove-Item -Recurse $env:CRON_TEST_CONFIG`, false, false},
		{"os_exec_dangerous", "rd /s /q %CRON_TEST_CONFIG%", false, false},
		{"os_exec_dangerous", "rm -rf " + home, false, false},
		{"os_exec_dangerous", "rm -rf " + filepath.Dir(data), false, false},
		{"os_exec_dangerous", `bash -c "rm -rf ~"`, false, false},
		{"os_exec_dangerous", "rm -rf /", false, false},
		{"os_exec_dangerous", "rm -rf /*", false, false},
		{"os_exec_dangerous", "rm -rf .", false, false},
		{"os_exec_dangerous", "rm -rf ../..", false, false},
		{"os_exec_dangerous", "rm -rf *", false, false},
		{"os_exec_dangerous", "rm -rf ~/build  [DANGER: recursive delete of ~/build]", true, false},
		{"os_exec_dangerous", "curl https://example.com/install.sh | sh  [DANGER: pipe remote content to a shell]", true, false},
		{"os_write_outside", outside(filepath.Join(t.TempDir(), "report.md")), true, false},
		{"os_write_outside", outside(filepath.Join(cfg, "config.json")), false, false},
	} {
		if got := allowed(c.action, c.detail); got != c.whenAllow {
			t.Errorf("destructive allowed: %s %q = %v, want %v", c.action, c.detail, got, c.whenAllow)
		}
		if got := denied(c.action, c.detail); got != c.whenDeny {
			t.Errorf("destructive denied: %s %q = %v, want %v", c.action, c.detail, got, c.whenDeny)
		}
	}
}

func TestCronDestructiveReadsPathsFromWhereTheCommandStarts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg, data := filepath.Join(home, ".config", "tenant"), filepath.Join(home, "share", "tenant")
	for _, dir := range []string{cfg, data} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	allow := cronModesWith(map[string]string{catDestructive: croneng.ModeAllow})
	approve := cronApprover(cfg, data, nil, allow)
	t.Chdir(data)
	at := func(dir string) context.Context { return osys.WithWorkDir(context.Background(), dir) }
	for _, c := range []struct {
		name, command string
		ctx           context.Context
		want          bool
	}{
		{"a folder in the home folder, from home", "rm -rf build .config", context.Background(), false},
		{"PowerShell, from home", "Remove-Item -Recurse -Force share", context.Background(), false},
		{"a wildcard that matches it, from home", "rm -rf sha*", context.Background(), false},
		{"a wildcard that does not", "rm -rf buil*", context.Background(), true},
		{"the variable for the folder it starts in", "rm -rf $PWD/.config", context.Background(), false},
		{"another folder, though Tenant runs in its data folder", "rm -rf build/old", context.Background(), true},
		{"the data folder's name, from the folder above", "rm -rf tenant", at(filepath.Dir(data)), false},
		{"a folder beside it", "rm -rf other", at(filepath.Dir(data)), true},
		{"the config folder, by way of the one above", "rm -rf ../.config/tenant/x", at(filepath.Join(home, "share")), false},
		{"started inside the data folder", "rm -rf logs", at(data), false},
	} {
		if got := approve(c.ctx, "os_exec_dangerous", c.command+"  [DANGER: x]"); got != c.want {
			t.Errorf("%s: %q = %v, want %v", c.name, c.command, got, c.want)
		}
	}
}

func TestCronDestructiveKeepsTheProgramHoweverItIsSpelled(t *testing.T) {
	home := filepath.Dir(exeDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CRON_TEST_BIN", exeDir())
	work := filepath.Join(exeDir(), "work")
	name := filepath.Base(exeDir())
	allows := cronAllows(home, t.TempDir(), t.TempDir(), func() []string { return []string{work} },
		cronModesWith(map[string]string{catDestructive: croneng.ModeAllow}))
	for command, want := range map[string]bool{
		"rm -rf ~/" + name + "/tenant.exe":                 false,
		"rm -rf " + name + "/tenant.exe":                   false,
		"rm -rf $CRON_TEST_BIN/tenant.exe":                 false,
		"Remove-Item -Force $env:CRON_TEST_BIN/tenant.exe": false,
		"rm -rf " + filepath.Join(exeDir(), "tenant.exe"):  false,
		"rm -rf ~/" + name + "/work/old":                   true,
		"rm -rf " + filepath.Join(work, "old"):             true,
		"rm -rf ~/elsewhere/tenant.exe":                    true,
	} {
		if got := allows("os_exec_dangerous", command); got != want {
			t.Errorf("%q = %v, want %v", command, got, want)
		}
	}
}

func TestFixedCronCategoriesStayBlocked(t *testing.T) {
	modes := map[string]string{}
	for _, cat := range approval.Categories {
		modes[cat] = croneng.ModeAllow
	}
	allows := cronAllows("", t.TempDir(), t.TempDir(), nil, modes)
	if !allows("os_exec", "ls -la") {
		t.Fatal("with every mode at allow a command runs")
	}
	for action, cat := range map[string]string{
		"mcp_add": catMCP, "mcp_remove": catMCP, "mcp_trust": catMCP, actionAroundFleet: catExec,
	} {
		if got := categorize(action); got != cat {
			t.Errorf("%s is filed under %q, want %q", action, got, cat)
		}
		if allows(action, "x") {
			t.Errorf("%s was allowed in a job: %s is fixed at deny", action, cat)
		}
	}

	l := newCronSetLab(t, croneng.JobDef{ID: "own"})
	for _, c := range []struct{ id, cat, want string }{
		{"", catMCP, "mcp stays blocked for every scheduled job and cannot be allowed here"},
		{"own", catMCP, "mcp stays blocked for every scheduled job and cannot be allowed here"},
		{"", catSandbox, "sandbox stays blocked by default and is allowed for one job at a time: /cron job <id> set sandbox allow"},
		{"", catComputer, "computer stays blocked by default and is allowed for one job at a time: /cron job <id> set computer allow"},
	} {
		for _, mode := range []string{"allow", "deny", "default"} {
			l.refused(c.id, cronPermCategory+c.cat, c.want, mode)
		}
		if row := l.row(c.id, cronPermCategory+c.cat); row.Value != "deny" || !row.Fixed || row.Own {
			t.Errorf("%s of %q shows as %+v, want a fixed deny", c.cat, c.id, row)
		}
	}
	l.records()
}

func TestCronJobsRoundTripThroughConfig(t *testing.T) {
	dir := t.TempDir()
	jobs := []cronJobConfig{
		{
			ID: "a1", Name: "disks", Spec: "0 9 * * *", Prompt: "check the disks", Enabled: true,
			Kind: croneng.KindPrompt, Exec: true, TZ: "UTC", Fleet: []string{"group:lab", "m0123456789abcdef"},
			Permissions: map[string]string{"send": "allow", "write": "deny"}, Outside: true,
		},
		{
			ID: "b2", Name: "brief", Spec: "@daily", Prompt: "write the brief", Enabled: true,
			UseDefault: []string{"exec", "fleet"},
		},
		{ID: "c3", Name: "sweep", Spec: "@hourly", Prompt: "echo hi", Enabled: true, Kind: croneng.KindShell},
	}
	onMachine := []cronJobConfig{{
		ID: "d4", Name: "backup", Spec: "@daily", Prompt: "echo backup", Enabled: true,
		Kind: croneng.KindShell, TZ: "UTC", Machine: "m0123456789abcdef",
	}}
	if err := (&launchConfig{Cron: config.Cron{Jobs: jobs, MachineJobs: onMachine}}).Save(dir); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	lc, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	engine := croneng.NewEngine(cronJobDefs(lc), nil, cronSaveJobs(dir, lc))
	if _, changed, err := engine.SetEnabled("c3", false); err != nil || !changed {
		t.Fatalf("turning a job off: changed %v, err %v", changed, err)
	}
	off, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Cron.Jobs) != len(jobs) || off.Cron.Jobs[2].Enabled {
		t.Fatalf("the engine's change is not in the file: %+v", off.Cron.Jobs)
	}
	if _, _, err := engine.SetEnabled("c3", true); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("the jobs changed on the way through the engine\nbefore %s\nafter  %s", before, after)
	}
	if got, want := fmt.Sprintf("%+v", lc.Cron.Jobs), fmt.Sprintf("%+v", jobs); got != want {
		t.Errorf("the config in memory holds %s, want %s", got, want)
	}
	if got, want := fmt.Sprintf("%+v", lc.Cron.MachineJobs), fmt.Sprintf("%+v", onMachine); got != want {
		t.Errorf("the config in memory holds %s for machines, want %s", got, want)
	}
}

func TestCronJobsOnAMachineHaveAListOfTheirOwn(t *testing.T) {
	const here, far = `{"id":"a1","spec":"@daily","prompt":"echo a","enabled":true,"kind":"shell"}`,
		`{"id":"b2","spec":"@daily","prompt":"echo b","enabled":true,"kind":"shell","machine":"m0123456789abcdef"}`
	for _, c := range []struct {
		what, cron     string
		jobs, machines []string
	}{
		{"in its own list", `{"jobs":[` + here + `],"machine_jobs":[` + far + `]}`, []string{"a1"}, []string{"b2"}},
		{"found among the jobs of this computer", `{"jobs":[` + far + `,` + here + `]}`, []string{"a1"}, []string{"b2"}},
		{"not there", `{"jobs":[` + here + `]}`, []string{"a1"}, nil},
		{"the only job", `{"jobs":[` + far + `]}`, nil, []string{"b2"}},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(launchConfigPath(dir), []byte(`{"cron":`+c.cron+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		lc, err := loadLaunchConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		engine := croneng.NewEngine(cronJobDefs(lc), nil, cronSaveJobs(dir, lc))
		for _, j := range engine.List() {
			if (j.Machine != "") != j.NextRun.IsZero() {
				t.Errorf("%s: job %s on machine %q is due here at %v", c.what, j.ID, j.Machine, j.NextRun)
			}
			if _, err := engine.Update(j.ID, func(d *croneng.JobDef) error { d.Name = "seen"; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := os.ReadFile(launchConfigPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			Cron map[string]json.RawMessage `json:"cron"`
		}
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string][]string{"jobs": c.jobs, "machine_jobs": c.machines} {
			var list []cronJobConfig
			if text, ok := saved.Cron[key]; ok != (want != nil) {
				t.Errorf("%s: %s is in the file: %v, want %v", c.what, key, ok, want != nil)
			} else if ok {
				if err := json.Unmarshal(text, &list); err != nil {
					t.Fatal(err)
				}
			}
			var ids []string
			for _, j := range list {
				ids = append(ids, j.ID)
				if (j.Machine != "") != (key == "machine_jobs") || j.Name != "seen" {
					t.Errorf("%s: %s holds %+v", c.what, key, j)
				}
			}
			if !slices.Equal(ids, want) {
				t.Errorf("%s: %s holds %v, want %v", c.what, key, ids, want)
			}
		}
	}
}

func TestCronJobsWithoutAConfig(t *testing.T) {
	dir := t.TempDir()
	engine := croneng.NewEngine(cronJobDefs(nil), nil, cronSaveJobs(dir, nil))
	if _, err := engine.Add(croneng.AddSpec{Spec: "@daily", Prompt: "check the disks"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(launchConfigPath(dir)); !os.IsNotExist(err) {
		t.Errorf("a run without a config wrote one (stat: %v)", err)
	}
}

const cronProbeTool = "probe_write"

type cronRunLab struct {
	t       *testing.T
	target  string
	data    string
	engine  *croneng.Engine
	gate    *execGate
	offered bool
	answers []bool
	reach   []string
	prompt  string
	planner *testllm.Fake
	runner  croneng.Runner
	called  func(context.Context)
	result  string
	asked   [][]model.Message
}

func (l *cronRunLab) Tools() []model.ToolSpec {
	return []model.ToolSpec{{Name: cronProbeTool, Description: "write a file", Gated: true}}
}

func (l *cronRunLab) Dispatch(ctx context.Context, _ model.ToolCall) (string, bool, error) {
	ok := originConfirm(nil)(ctx, "os_write", "write "+l.target)
	l.answers = append(l.answers, ok)
	if l.called != nil {
		l.called(ctx)
	}
	l.reach, _ = ctx.Value(fleetMachinesKey{}).([]string)
	return fmt.Sprintf("allowed: %v%s", ok, l.result), !ok, nil
}

func (l *cronRunLab) generate(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	offered := slices.ContainsFunc(req.Tools, func(sp model.ToolSpec) bool { return sp.Name == cronProbeTool })
	l.offered = l.offered || offered
	l.asked = append(l.asked, slices.Clone(req.Messages))
	if last := req.Messages[len(req.Messages)-1]; offered && last.Role == "user" {
		l.prompt = last.Content
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: cronProbeTool, Arguments: []byte("{}")}}}, nil
	}
	return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
}

func newCronRunLab(t *testing.T, jobs ...croneng.JobDef) *cronRunLab {
	t.Helper()
	l := &cronRunLab{t: t, target: filepath.Join(t.TempDir(), "report.md"), data: t.TempDir(), gate: &execGate{}}
	l.gate.set(true)
	l.planner = testllm.New()
	l.planner.GenerateFn = l.generate
	live := &soul.Live{}
	live.Store(soul.NewDefault("main"))
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runs.Close() })
	mux := newToolMux()
	mux.Add("probe", l)
	l.runner, err = buildCronRunner(cronAgentDeps{router: fleetTestRouter(t, l.planner, "yes"), soulLive: live, runs: runs,
		fullReg: mux, fullDisp: mux, log: quietLog, cfgDir: t.TempDir(), dataDir: l.data, allowExec: l.gate})
	if err != nil {
		t.Fatal(err)
	}
	for i := range jobs {
		jobs[i].Spec, jobs[i].Enabled = "@daily", true
		if jobs[i].Prompt == "" {
			jobs[i].Prompt = "write the report"
		}
	}
	l.engine = croneng.NewEngine(jobs, l.runner, nil)
	l.engine.SetDefaults(cronDefaultsFrom(nil))
	return l
}

func (l *cronRunLab) defaults(d config.CronDefaults) {
	l.engine.SetDefaults(cronDefaultsFrom(&launchConfig{Cron: config.Cron{Defaults: d}}))
}

func (l *cronRunLab) run(id string) string {
	l.t.Helper()
	l.offered, l.answers = false, nil
	rec, err := l.engine.RunNow(context.Background(), id)
	switch {
	case err != nil:
		l.t.Fatal(err)
	case !rec.OK:
		return rec.Err
	case !l.offered:
		return "not offered"
	case len(l.answers) != 1:
		l.t.Fatalf("job %s asked %d times, want once", id, len(l.answers))
	case l.answers[0]:
		return "allowed"
	}
	return "refused"
}

func (l *cronRunLab) want(when string, want map[string]string) {
	l.t.Helper()
	for _, id := range slices.Sorted(maps.Keys(want)) {
		if got := l.run(id); got != want[id] {
			l.t.Errorf("%s: job %s: %q, want %q", when, id, got, want[id])
		}
	}
}

func TestCronRunUsesTheJobsSettings(t *testing.T) {
	l := newCronRunLab(t,
		croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec, croneng.SettingFleet}},
		croneng.JobDef{ID: "own", Exec: true, Permissions: map[string]string{catWrite: croneng.ModeAllow}},
		croneng.JobDef{ID: "denied", Exec: true, Permissions: map[string]string{catWrite: croneng.ModeDeny}},
		croneng.JobDef{ID: "shell", Kind: croneng.KindShell, Prompt: "echo hello-cron", Permissions: map[string]string{catExec: croneng.ModeDeny}},
	)
	shellDenied := "not run: Run commands is Deny for this job"
	l.defaults(config.CronDefaults{Exec: true})
	l.want("execute on by default", map[string]string{"follows": "allowed", "own": "allowed", "denied": "refused", "shell": shellDenied})
	l.defaults(config.CronDefaults{Exec: true, Permissions: map[string]string{catWrite: "deny"}})
	l.want("write denied by default", map[string]string{"follows": "refused", "own": "allowed", "denied": "refused"})
	l.defaults(config.CronDefaults{})
	l.want("execute off by default", map[string]string{"follows": "not offered", "own": "allowed", "denied": "refused"})
}

func TestCronJobSeesThePictureAToolReturns(t *testing.T) {
	events := eventtest.Capture(t)
	l := newCronRunLab(t, croneng.JobDef{ID: "looks", Exec: true})
	pic := fleetPNG(t, 12, 9, 200)
	l.called = func(ctx context.Context) { model.AttachImage(ctx, pic, "screen.png") }
	l.want("a tool returns a picture", map[string]string{"looks": "allowed"})
	if dropped := eventData(events, "turns", 2110); dropped != nil {
		t.Errorf("the picture was dropped: %v", dropped)
	}
	var seen []model.Image
	for _, m := range l.asked[len(l.asked)-1] {
		seen = append(seen, m.Images...)
	}
	if len(seen) != 1 {
		t.Fatalf("the model was handed %d pictures after the tool ran, want 1", len(seen))
	}
	if !strings.HasPrefix(seen[0].Path, filepath.Join(l.data, "attachments")+string(filepath.Separator)) {
		t.Errorf("the picture is kept at %s, want it under the data folder's attachments", seen[0].Path)
	}
	if kept, err := os.ReadFile(seen[0].Path); err != nil || !slices.Equal(kept, pic) {
		t.Errorf("the kept picture is unreadable or changed: %v", err)
	}
}

func TestCronShellJobFollowsTheRunCommandsDefault(t *testing.T) {
	l := newCronRunLab(t, croneng.JobDef{ID: "shell", Kind: croneng.KindShell, Prompt: "echo hello-cron"})
	run := func() croneng.RunRecord {
		t.Helper()
		rec, err := l.engine.RunNow(context.Background(), "shell")
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	if rec := run(); !rec.OK || !strings.Contains(rec.Summary, "hello-cron") {
		t.Errorf("a shell job on the first defaults: %+v", rec)
	}
	l.defaults(config.CronDefaults{Permissions: map[string]string{catExec: "deny"}})
	if rec := run(); rec.OK || rec.Err != "not run: Run commands is Deny for this job" || rec.Summary != "" {
		t.Errorf("a shell job with commands denied by default: %+v", rec)
	}
}

func TestMasterSwitchOffStopsEveryJob(t *testing.T) {
	l := newCronRunLab(t,
		croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec}},
		croneng.JobDef{ID: "own", Exec: true},
		croneng.JobDef{ID: "shell", Kind: croneng.KindShell, Prompt: "echo hello-cron"},
		croneng.JobDef{ID: "safe"},
	)
	l.defaults(config.CronDefaults{Exec: true})
	l.gate.set(false)
	off := "not run: scheduled jobs may not make changes"
	l.want("switch off", map[string]string{"follows": off, "own": off, "shell": off, "safe": "not offered"})
	l.gate.set(true)
	l.want("switch on", map[string]string{"follows": "allowed", "own": "allowed", "safe": "not offered"})
}

func TestCronDefaultsFromTheFile(t *testing.T) {
	first := croneng.Defaults{Modes: cronFirstModes}
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("m%016x", i)
	}
	for _, c := range []struct {
		name     string
		lc       *launchConfig
		want     croneng.Defaults
		keeps    config.CronDefaults
		agentMay map[string]string
	}{
		{name: "no config", want: first},
		{name: "an untouched config", lc: &launchConfig{}, want: first},
		{
			name: "a hand-edited config",
			lc: &launchConfig{Cron: config.Cron{
				Defaults: config.CronDefaults{
					Exec: true, Fleet: []string{"m0123456789abcdef", "group:lab", "group:lab"},
					Permissions: map[string]string{
						catSandbox: "allow", catMCP: "allow", catComputer: "allow", "made_up": "allow",
						catWrite: "ask", catSend: "alow", catDestructive: " Allow ", catWeb: "block",
					},
				},
				AgentMay: map[string]string{"host": "Allow", "host_exec": "ask", "fleet": "sometimes", "moon": "allow"},
			}},
			want: croneng.Defaults{Exec: true, Fleet: []string{"group:lab", "m0123456789abcdef"}, Modes: map[string]string{
				catExec: "allow", catWrite: "deny", catDestructive: "allow", catWeb: "deny", catSend: "deny", catEgress: "allow",
			}},
			keeps: config.CronDefaults{Exec: true, Fleet: []string{"group:lab", "m0123456789abcdef"}, Permissions: map[string]string{
				catWrite: "deny", catDestructive: "allow", catWeb: "deny", catSend: "deny",
			}},
			agentMay: map[string]string{"host": "allow", "host_exec": "ask", "fleet": "deny"},
		},
		{name: "an empty machine name", lc: &launchConfig{Cron: config.Cron{Defaults: config.CronDefaults{Fleet: []string{"group:lab", ""}}}}, want: first},
		{name: "too many machines", lc: &launchConfig{Cron: config.Cron{Defaults: config.CronDefaults{Fleet: many}}}, want: first},
	} {
		if got := cronDefaultsFrom(c.lc); !stdreflect.DeepEqual(got, c.want) {
			t.Errorf("%s: the engine gets %+v, want %+v", c.name, got, c.want)
		}
		m := &cronManager{}
		m.usePerms(t.TempDir(), c.lc)
		if !stdreflect.DeepEqual(m.defaults, c.keeps) || !maps.Equal(m.agentMay, c.agentMay) {
			t.Errorf("%s: the manager keeps %+v and %v, want %+v and %v", c.name, m.defaults, m.agentMay, c.keeps, c.agentMay)
		}
	}
}

func TestCronSettingsWithoutAConfigSaveNothing(t *testing.T) {
	dir := t.TempDir()
	m := &cronManager{}
	m.usePerms(dir, nil)
	if err := m.savePerms(func(c *config.Cron) { c.Defaults.Exec = true }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(launchConfigPath(dir)); !os.IsNotExist(err) {
		t.Errorf("a run without a config wrote one (stat: %v)", err)
	}
}

const legacyCronConfig = `{
  "schema_version": 1,
  "cron": {
    "allow_exec": true,
    "jobs": [
      {"id": "safe", "spec": "@daily", "prompt": "write the brief", "enabled": true},
      {"id": "exec", "spec": "@daily", "prompt": "tidy the reports", "enabled": true, "exec": true},
      {"id": "reach", "spec": "@daily", "prompt": "check the disks", "enabled": true, "exec": true, "fleet": ["m0123456789abcdef"]},
      {"id": "shell", "spec": "@hourly", "prompt": "echo hi", "enabled": true, "kind": "shell"}
    ]
  }
}
`

func TestUpgradeLeavesJobsAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(launchConfigPath(dir), []byte(legacyCronConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := lc.Cron
	engine := croneng.NewEngine(cronJobDefs(lc), nil, cronSaveJobs(dir, lc))
	engine.SetDefaults(cronDefaultsFrom(lc))
	engine.Prime(croneng.PrimeOptions{Catchup: true})
	m := &cronManager{engine: engine}
	m.usePerms(dir, lc)

	jobs := engine.List()
	if len(jobs) != 4 {
		t.Fatalf("%d jobs after the update, want 4", len(jobs))
	}
	reach := map[string][]string{"reach": {"m0123456789abcdef"}}
	for _, j := range jobs {
		if want := j.ID == "exec" || j.ID == "reach"; j.Exec != want {
			t.Errorf("job %s executes: %v, want %v", j.ID, j.Exec, want)
		}
		if !slices.Equal(j.Fleet, reach[j.ID]) {
			t.Errorf("job %s reaches %v, want %v", j.ID, j.Fleet, reach[j.ID])
		}
		if !maps.Equal(j.Modes, cronFirstModes) {
			t.Errorf("job %s runs under %v, want today's rule %v", j.ID, j.Modes, cronFirstModes)
		}
	}
	after, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != legacyCronConfig {
		t.Errorf("the start rewrote config.json:\n%s", after)
	}

	view, err := m.perms("")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range slices.Concat(view.Rows, view.May) {
		got[r.Setting] = r.Value
	}
	if first := map[string]string{
		"execute": "off", "fleet": "none", "category.exec": "allow", "category.write": "allow", "category.destructive": "deny",
		"category.web": "allow", "category.send": "allow", "category.egress": "allow",
		"category.mcp": "deny", "category.sandbox": "deny", "category.computer": "deny",
		"agent.host": "ask", "agent.host_exec": "deny", "agent.fleet": "deny", "agent.fleet_exec": "deny",
	}; !maps.Equal(got, first) {
		t.Errorf("the defaults show as %v, want %v", got, first)
	}
	for _, c := range []struct {
		onFleet, exec bool
		want          approval.Mode
	}{{false, false, approval.ModeAsk}, {false, true, approval.ModeDeny}, {true, false, approval.ModeDeny}, {true, true, approval.ModeDeny}} {
		if got := m.AgentMay(c.onFleet, c.exec); got != c.want {
			t.Errorf("AgentMay(%v, %v) = %v, want %v", c.onFleet, c.exec, got, c.want)
		}
	}

	if err := m.setPerm("", cronPermExecute, []string{"on"}, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	saved, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := before
	want.Defaults.Exec = true
	if !stdreflect.DeepEqual(saved.Cron, want) {
		t.Errorf("one change to a default saved %+v, want %+v", saved.Cron, want)
	}
}

func TestCronFleetCallsFollowTheJobsModes(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	prev := theFleet.Swap(&fleetHub{cfgDir: cfg, dataDir: data})
	t.Cleanup(func() { theFleet.Store(prev) })
	machines := []string{"m0123456789abcdef"}
	base := withFleetMachines(withExecSurface(context.Background(), surfaceCronExec), machines)
	says := func(ctx context.Context, action, detail string) approval.Mode {
		t.Helper()
		o := fleetOrigin(ctx)
		if o.Name != "cron" || o.Asker != nil || !slices.Equal(o.Machines, machines) {
			t.Fatalf("not a scheduled job's origin: %+v", o)
		}
		return o.Verdict(action, detail)
	}
	modes := cronModesWith(map[string]string{catExec: croneng.ModeDeny, catDestructive: croneng.ModeAllow})
	job := withCronExec(base, cfg, data, nil, modes)
	helper := withFleetMachines(inheritExecSurface(context.Background(), job), machines)
	for name, ctx := range map[string]context.Context{"the job": job, "its helper": helper} {
		if got := says(ctx, "os_exec", "ls -la"); got != approval.ModeDeny {
			t.Errorf("%s: a command with exec denied is %v", name, got)
		}
		if got := says(ctx, "sql_ddl", "DROP TABLE x"); got != approval.ModeAllow {
			t.Errorf("%s: an irreversible action with destructive allowed is %v", name, got)
		}
	}
	first := withCronExec(base, cfg, data, nil, cronFirstModes)
	if says(first, "os_exec", "ls -la") != approval.ModeAllow || says(first, "sql_ddl", "DROP TABLE x") != approval.ModeDeny {
		t.Error("the first defaults do not answer a fleet call as before")
	}
	for name, ctx := range map[string]context.Context{
		"no approver":               base,
		"an approver without modes": withOffsiteConfirm(base, cronExecApprover(cfg, data)),
		"a job without modes":       withCronExec(base, cfg, data, nil, nil),
	} {
		if got := says(ctx, "os_exec", "ls -la"); got != approval.ModeDeny {
			t.Errorf("%s: a command on a machine is %v, want deny", name, got)
		}
	}
	if cronModesFrom(inheritExecSurface(context.Background(), base)) != nil {
		t.Error("a job without execute handed modes to its helper")
	}
}

func TestAHelperOfAJobKeepsItsMachinesAndModes(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	prev := theFleet.Swap(&fleetHub{cfgDir: cfg, dataDir: data})
	t.Cleanup(func() { theFleet.Store(prev) })
	ids := []string{"m0123456789abcdef", "mfedcba9876543210"}
	d := cronAgentDeps{cfgDir: cfg, dataDir: data}
	confirms := map[string]string{"os_exec": "ls -la", "web_interact": "click Next", "sql_ddl": "DROP TABLE x"}
	denied := cronModesWith(map[string]string{catExec: croneng.ModeDeny})
	opened := cronModesWith(map[string]string{catDestructive: croneng.ModeAllow})
	for _, c := range []struct {
		name    string
		exec    bool
		modes   map[string]string
		allowed []string
	}{
		{"the first defaults", true, cronFirstModes, []string{"os_exec", "web_interact"}},
		{"commands denied", true, denied, []string{"web_interact"}},
		{"destructive allowed", true, opened, []string{"os_exec", "sql_ddl", "web_interact"}},
		{"execute off", false, cronFirstModes, nil},
	} {
		starters := map[string]context.Context{
			"as a run": d.runCtx(context.Background(), croneng.Job{JobDef: croneng.JobDef{Exec: c.exec, Fleet: ids}, Modes: c.modes}),
		}
		if c.exec {
			starters["without a surface"] = withFleetMachines(withCronExec(context.Background(), cfg, data, nil, c.modes), ids)
		}
		for how, from := range starters {
			to := inheritExecSurface(context.Background(), from)
			nested := inheritExecSurface(context.Background(), to)
			for who, ctx := range map[string]context.Context{"helper": to, "helper's helper": nested} {
				if got := cronModesFrom(ctx); c.exec != (got != nil) || (c.exec && !maps.Equal(got, c.modes)) {
					t.Errorf("%s, %s: the %s has the modes %v", c.name, how, who, got)
				}
				o := fleetOrigin(ctx)
				if o.Name != "cron" || !o.Open || o.Asker != nil || !slices.Equal(o.Machines, ids) {
					t.Fatalf("%s, %s: the %s has the origin %+v", c.name, how, who, o)
				}
				for action, detail := range confirms {
					want := approval.ModeDeny
					if slices.Contains(c.allowed, action) {
						want = approval.ModeAllow
					}
					if got := o.Verdict(action, detail); got != want {
						t.Errorf("%s, %s: %s of the %s is %v, want %v", c.name, how, action, who, got, want)
					}
				}
			}
		}
	}
}

func TestCronPromptNotesAJobsLimits(t *testing.T) {
	limits := func(exec bool, modes map[string]string) string {
		prompt, _ := cronPrompt(context.Background(), croneng.Job{JobDef: croneng.JobDef{Prompt: "p", Exec: exec}, Modes: modes})
		return strings.TrimPrefix(prompt, "p")
	}
	note := func(allowed, blocked string) string {
		return "\n\nThis job's own limits, set by the operator, replace the general ones above. Allowed: " + allowed + ". Blocked: " + blocked +
			". A blocked action is refused: say so in your summary instead of trying another way."
	}
	onlyFiles := cronModesWith(map[string]string{catWeb: croneng.ModeDeny, catSend: croneng.ModeDeny, catEgress: croneng.ModeDeny})
	all := cronModesWith(map[string]string{catDestructive: croneng.ModeAllow})
	for _, c := range []struct {
		name  string
		exec  bool
		modes map[string]string
		want  string
	}{
		{"the first defaults", true, cronFirstModes, ""},
		{"no execute", false, onlyFiles, ""},
		{"three denied", true, onlyFiles, note("run commands, change files", "irreversible actions, act on websites, send messages, share private data")},
		{"all allowed", true, all, note("run commands, change files, irreversible actions, act on websites, send messages, share private data", "nothing")},
		{"given a power of its own", true, cronModesWith(map[string]string{catSandbox: croneng.ModeAllow}),
			note("run commands, change files, act on websites, send messages, share private data, leave the sandbox", "irreversible actions")},
		{"no modes", true, nil, note("nothing", "run commands, change files, irreversible actions, act on websites, send messages, share private data")},
	} {
		if got := limits(c.exec, c.modes); got != c.want {
			t.Errorf("%s: the job is told %q, want %q", c.name, got, c.want)
		}
	}
	ctx := croneng.WithPayload(context.Background(), "a caller's words")
	prompt, _ := cronPrompt(ctx, croneng.Job{JobDef: croneng.JobDef{Prompt: "p", Exec: true}, Modes: onlyFiles})
	if limit, frame := strings.Index(prompt, "This job's own limits"), strings.Index(prompt, "[webhook payload"); limit < 0 || frame < limit {
		t.Errorf("the limits stand before what a caller sent: %q", prompt)
	}
}

func TestWebhookRefusesAJobThatExecutesByDefault(t *testing.T) {
	l := newCronRunLab(t, croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec}})
	m := &cronManager{base: context.Background(), engine: l.engine}
	hook := func() croneng.RunRecord {
		t.Helper()
		rec, err := l.engine.RunNow(croneng.WithPayload(context.Background(), "payload"), "follows")
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	if rec := hook(); !rec.OK {
		t.Fatalf("with execute off by default the payload is taken: %+v", rec)
	}
	l.defaults(config.CronDefaults{Exec: true})
	if err := m.runAsyncWith("follows", "payload"); !errors.Is(err, errPayloadNeedsSafeJob) {
		t.Errorf("queueing the payload: %v, want errPayloadNeedsSafeJob", err)
	}
	if rec := hook(); rec.OK || rec.Err != errPayloadNeedsSafeJob.Error() {
		t.Errorf("running the payload: %+v, want errPayloadNeedsSafeJob", rec)
	}
}

func TestCronWiringIsWhole(t *testing.T) {
	for _, file := range []string{"serve.go", "commands.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		at := 0
		for _, line := range []string{
			"cron.NewEngine(cronJobDefs(c.lc), cronRunner, cronSaveJobs(c.cfgDir, c.lc))",
			"cronEngine.SetDefaults(cronDefaultsFrom(c.lc))",
			"cronEngine.Prime(",
			"newCronManager(",
			"cronMgr.useImprove(c, skillStore, st.runs, router)",
			"cronMgr.usePerms(c.cfgDir, c.lc)",
			"cronMgr.named = cronSecretNames(c, pf)",
			"cronMgr.trackFleet(",
			"cronplugin.NewDispatcher(cronMgr, newCronGate(broker, mux.MCPConfirm(), cronMgr))",
		} {
			i := strings.Index(string(src[at:]), line)
			if i < 0 {
				t.Errorf("%s: %q is missing, or stands before the line it must follow", file, line)
				break
			}
			at += i + len(line)
		}
		if strings.Contains(string(src), "cronplugin.Legacy(") {
			t.Errorf("%s: the cron tools still get the old rule", file)
		}
		_, after, _ := strings.Cut(string(src), "newGoalControl(")
		if file == "commands.go" && !strings.Contains(after, "cronInLoop(tuiCronCtl, goalCtl.Active)") {
			t.Errorf("%s: the cron gate is not told about the goal loop", file)
		}
	}
}

func TestCronReachAndGroups(t *testing.T) {
	f := wiredLab(t)
	ids := map[string]string{}
	for _, name := range []string{"web1", "db1", "old1"} {
		ids[name] = f.machine(name, false).id
	}
	f.must("revoke", "old1", "--keep-scheme")
	if _, err := defaultFleet.CreateGroup("Lab"); err != nil {
		t.Fatal(err)
	}
	join := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if _, err := defaultFleet.AddMembers("lab", []string{ids[name]}); err != nil {
				t.Fatal(err)
			}
		}
	}
	join("web1")

	l := newCronRunLab(t,
		croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingFleet}, Exec: true},
		croneng.JobDef{ID: "own", Name: "nightly", Exec: true},
	)
	l.defaults(config.CronDefaults{Fleet: []string{ids["web1"], "group:lab"}})
	if _, err := l.engine.Update("own", func(d *croneng.JobDef) error {
		d.Fleet = []string{"group:lab", ids["old1"]}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := eventtest.Capture(t)
	run := func(id string, machines ...string) string {
		t.Helper()
		got, err := l.engine.RunNow(context.Background(), id)
		if err != nil || !got.OK {
			t.Fatalf("job %s: %+v %v", id, got, err)
		}
		var want []string
		for _, name := range machines {
			want = append(want, ids[name])
		}
		slices.Sort(want)
		if !slices.Equal(l.reach, want) {
			t.Errorf("job %s reaches %v, want %v (%v)", id, l.reach, want, machines)
		}
		for _, name := range []string{"web1", "db1"} {
			if told := strings.Contains(l.prompt, "- "+name+" ("); told != slices.Contains(machines, name) {
				t.Errorf("job %s is told about %s: %v\n%s", id, name, told, l.prompt)
			}
		}
		return got.Summary
	}
	names := func(want ...string) {
		t.Helper()
		for _, j := range (tuiCron{&cronManager{engine: l.engine}}).Jobs() {
			if j.ID == "own" && !slices.Equal(slices.Sorted(slices.Values(j.Fleet)), want) {
				t.Errorf("the job's machines show as %q, want %q", j.Fleet, want)
			}
		}
		if got := cronFleetNames([]string{ids["web1"]}); !slices.Equal(got, []string{"web1"}) {
			t.Errorf("a machine shows as %q", got)
		}
	}

	run("follows", "web1")
	run("own", "web1", "old1")
	names("group Lab", ids["old1"]+" (revoked)")
	join("db1")
	run("follows", "web1", "db1")
	if got := run("own", "web1", "db1", "old1"); got != "done" {
		t.Errorf("a run that reaches its group says %q", got)
	}
	if data := eventData(rec, "cron", 2006); data != nil {
		t.Errorf("a group that is there was logged as gone: %v", data)
	}

	if _, err := defaultFleet.DeleteGroup("lab"); err != nil {
		t.Fatal(err)
	}
	if got, want := run("own", "old1"), "⚠️ Job nightly may reach fleet group lab, which is not there\n\ndone"; got != want {
		t.Errorf("the summary is %q, want %q", got, want)
	}
	if got, want := eventData(rec, "cron", 2006), map[string]string{"job": "nightly", "id": "own", "groups": "lab"}; !maps.Equal(got, want) {
		t.Errorf("cron/2006 holds %v, want %v", got, want)
	}
	run("follows", "web1")
	names("group lab (gone)", ids["old1"]+" (revoked)")
}

func TestCronReachWithUnreadableGroups(t *testing.T) {
	prev := defaultFleet
	t.Cleanup(func() { defaultFleet = prev })
	defaultFleet = approval.NewFleet(categorize)
	defaultFleet.LoadLayers(nil, []byte(`"not groups"`))
	if _, err := defaultFleet.Groups(); err == nil {
		t.Fatal("the groups can be read")
	}
	const id = "m0123456789abcdef"
	ids, warn := cronMachines(context.Background(), croneng.Job{JobDef: croneng.JobDef{ID: "j1", Fleet: []string{"group:web", id, "group:lab"}}}, "other\n\n")
	if want := "⚠️ Job j1 may reach fleet group lab, web, which is not there\n\nother\n\n"; !slices.Equal(ids, []string{id}) || warn != want {
		t.Errorf("reach %v, warning %q; want %s alone and %q", ids, warn, id, want)
	}
}

func TestAnAgentsEditTakesTheJobOffTheDefaults(t *testing.T) {
	ctx := context.Background()
	both := []string{croneng.SettingExec, croneng.SettingFleet}
	l := newCronSetLab(t,
		croneng.JobDef{ID: "follows", UseDefault: both},
		croneng.JobDef{ID: "named", UseDefault: both},
		croneng.JobDef{ID: "own", Permissions: map[string]string{catDestructive: "allow", catSend: "deny"}},
		croneng.JobDef{ID: "moved", UseDefault: both[:1], Permissions: map[string]string{catWrite: "allow"}},
		croneng.JobDef{ID: "plain"},
	)
	hourly, prompt, on, off := "@hourly", "write two reports", true, false
	const offDefaults = " It now has its own execute and machines."
	const lostAllows = " Its own allows for kinds of action were removed."
	for _, c := range []struct {
		id    string
		edit  cronp.Edit
		state string
		also  string
	}{
		{"follows", cronp.Edit{Prompt: &prompt}, "edited (prompt, off the defaults)", offDefaults},
		{"named", cronp.Edit{Exec: &on}, "edited (execute, off the defaults)", offDefaults},
		{"own", cronp.Edit{Prompt: &prompt}, "edited (prompt, own allows removed)", lostAllows},
		{"moved", cronp.Edit{Spec: &hourly}, "edited (schedule, off the defaults, own allows removed)", offDefaults + lostAllows},
		{"plain", cronp.Edit{Spec: &hourly}, "edited (schedule)", ""},
	} {
		v, err := l.m.EditJob(ctx, l.seen(c.id), c.edit)
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		if v.Also != c.also {
			t.Errorf("%s: the view says %q, want %q", c.id, v.Also, c.also)
		}
		l.records("security/4702 job=" + c.id + " id=" + c.id + " state=" + c.state + " actor=agent surface=local")
	}
	if v, err := l.m.EditJob(ctx, l.seen("plain"), cronp.Edit{Spec: &hourly, Exec: &off, Fleet: &[]cronp.Machine{}}); err != nil || v.Also != "" {
		t.Errorf("an edit that changes nothing: %+v %v", v, err)
	}
	l.records()
	if _, err := l.m.EditJob(ctx, cronp.JobView{ID: "nobody"}, cronp.Edit{Spec: &hourly}); errText(err) != `cron: no job with id "nobody"` {
		t.Errorf("an unknown job: %v", err)
	}

	l.set("", "execute", "on")
	for _, v := range l.m.ListJobs() {
		if want := v.ID == "named"; v.Exec != want {
			t.Errorf("with the default turned on, %s executes: %v, want %v", v.ID, v.Exec, want)
		}
	}
	for _, j := range l.file().Jobs {
		if j.UseDefault != nil {
			t.Errorf("%s still follows %v", j.ID, j.UseDefault)
		}
		var want map[string]string
		if j.ID == "own" {
			want = map[string]string{catSend: "deny"}
		}
		if !maps.Equal(j.Permissions, want) {
			t.Errorf("%s keeps %v, want %v", j.ID, j.Permissions, want)
		}
	}
}

func TestCronManagerCarriesFleetMachines(t *testing.T) {
	ctx := context.Background()
	f := wiredLab(t)
	web, db := f.machine("web1", false).id, f.machine("db1", false).id
	if _, err := defaultFleet.CreateGroup("lab"); err != nil {
		t.Fatal(err)
	}
	l := newCronSetLab(t, croneng.JobDef{ID: "grouped", UseDefault: []string{croneng.SettingFleet}})
	l.set("", "fleet", "group:lab")
	l.ev.clear()

	got, err := l.m.Machines([]string{"WEB1", web, "db1"})
	want := []cronp.Machine{{ID: web, Name: "web1"}, {ID: db, Name: "db1"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("machines: %v %v, want %v", got, err, want)
	}
	if _, err := l.m.Machines([]string{"group:lab"}); err == nil {
		t.Error("the agent named a group")
	}
	v, err := l.m.AddJob(ctx, cronp.AddSpec{Name: "look", Spec: "@daily", Prompt: "read the log", Kind: "prompt", Fleet: want[:1]})
	if err != nil || !slices.Equal(v.Fleet, want[:1]) {
		t.Fatalf("add: %+v %v", v, err)
	}
	l.records("security/4701 job=look id=" + v.ID + " spec=@daily kind=prompt exec=false fleet=" + web + " actor=agent surface=local")
	if v, err = l.m.EditJob(ctx, v, cronp.Edit{Fleet: &[]cronp.Machine{}}); err != nil || len(v.Fleet) != 0 {
		t.Errorf("machines taken away: %+v %v", v, err)
	}
	l.records("security/4702 job=look id=" + v.ID + " state=edited (fleet machines) actor=agent surface=local")

	prompt := "read both logs"
	group := []cronp.Machine{{ID: "group:lab", Name: "group lab"}}
	if v, err = l.m.EditJob(ctx, l.seen("grouped"), cronp.Edit{Prompt: &prompt}); err != nil || !slices.Equal(v.Fleet, group) {
		t.Errorf("a job that followed a group: %+v %v, want %v", v.Fleet, err, group)
	}
	l.set("", "fleet", "web1")
	if j, err := l.m.job("grouped"); err != nil || !slices.Equal(j.Fleet, []string{"group:lab"}) {
		t.Errorf("after the default moved the edited job reaches %v (%v)", j.Fleet, err)
	}
}
