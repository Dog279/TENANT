package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/plugins/discord"
	"tenant/internal/plugins/github"
)

func cronExecApprover(cfgDir, dataDir string) offsiteConfirm {
	return cronExecApproverWith(cfgDir, dataDir, nil)
}

func cronExecApproverWith(cfgDir, dataDir string, writeRoots func() []string) offsiteConfirm {
	return cronApprover(cronExecAllows(cfgDir, dataDir, writeRoots))
}

func cronExecAllows(cfgDir, dataDir string, writeRoots func() []string) func(action, detail string) bool {
	return cronAllows(cfgDir, dataDir, writeRoots, cronFirstModes)
}

func cronModesWith(changes map[string]string) map[string]string {
	modes := maps.Clone(cronFirstModes)
	maps.Copy(modes, changes)
	return modes
}

func TestFirstCronDefaultsAreTodaysRule(t *testing.T) {
	cfg, data, work := t.TempDir(), t.TempDir(), t.TempDir()
	allows := cronAllows(cfg, data, func() []string { return []string{work} }, cronFirstModes)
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
		return cronAllows(cfg, data, nil, cronModesWith(changes))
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
		if cronAllows(cfg, data, nil, nil)(a[0], a[1]) {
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
	cfg, data := t.TempDir(), t.TempDir()
	if err := defaultToolRules.Set("web_transact", "deny"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { defaultToolRules.Remove("web_transact") })
	approval.RequireExplicit(fleetCallAction)
	allowed := cronAllows(cfg, data, nil, cronModesWith(map[string]string{catDestructive: croneng.ModeAllow}))
	denied := cronAllows(cfg, data, nil, cronModesWith(map[string]string{catDestructive: croneng.ModeDeny}))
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
	} {
		if got := allowed(c.action, c.detail); got != c.whenAllow {
			t.Errorf("destructive allowed: %s %q = %v, want %v", c.action, c.detail, got, c.whenAllow)
		}
		if got := denied(c.action, c.detail); got != c.whenDeny {
			t.Errorf("destructive denied: %s %q = %v, want %v", c.action, c.detail, got, c.whenDeny)
		}
	}
}

func TestFixedCronCategoriesStayBlocked(t *testing.T) {
	modes := map[string]string{}
	for _, cat := range approval.Categories {
		modes[cat] = croneng.ModeAllow
	}
	allows := cronAllows(t.TempDir(), t.TempDir(), nil, modes)
	if !allows("os_exec", "ls -la") {
		t.Fatal("with every mode at allow a command runs")
	}
	for action, cat := range map[string]string{
		actionExecUnsandboxed: catSandbox, "mcp_add": catMCP, "mcp_remove": catMCP, "mcp_trust": catMCP, "desktop_click": catComputer,
	} {
		if got := categorize(action); got != cat {
			t.Errorf("%s is filed under %q, want %q", action, got, cat)
		}
		if allows(action, "x") {
			t.Errorf("%s was allowed in a job: %s is fixed at deny", action, cat)
		}
	}
}

func TestCronJobsRoundTripThroughConfig(t *testing.T) {
	dir := t.TempDir()
	jobs := []cronJobConfig{
		{
			ID: "a1", Name: "disks", Spec: "0 9 * * *", Prompt: "check the disks", Enabled: true,
			Kind: croneng.KindPrompt, Exec: true, TZ: "UTC", Fleet: []string{"group:lab", "m0123456789abcdef"},
			Permissions: map[string]string{"send": "allow", "write": "deny"},
		},
		{
			ID: "b2", Name: "brief", Spec: "@daily", Prompt: "write the brief", Enabled: true,
			UseDefault: []string{"exec", "fleet"},
		},
		{ID: "c3", Name: "sweep", Spec: "@hourly", Prompt: "echo hi", Enabled: true, Kind: croneng.KindShell},
	}
	if err := (&launchConfig{Cron: config.Cron{Jobs: jobs}}).Save(dir); err != nil {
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
