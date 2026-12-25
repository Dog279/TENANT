package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

const downWhy = "the sandbox could not start: the temp folder is broken"

func sandboxIsDown(t *testing.T) {
	t.Helper()
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "the temp folder is broken")
}

func TestASandboxThatIsDownAsks(t *testing.T) {
	sandboxIsDown(t)
	for _, named := range []bool{false, true} {
		if named {
			defaultExecProfiles.Load(map[string]execProfileSetting{"default": {Backend: "restricted"}})
		}
		for _, allow := range []bool{false, true} {
			target := filepath.Join(t.TempDir(), "ran")
			var asked []string
			confirm := func(_ context.Context, action, detail string) bool {
				asked = append(asked, action+" "+detail)
				return allow
			}
			_, err := sandboxRunner("", "", confirm)(context.Background(), "echo hi > '"+target+"'", 30*time.Second)
			if len(asked) != 1 || !strings.HasPrefix(asked[0], actionExecUnsandboxed+" ") || !strings.Contains(asked[0], downWhy) ||
				!strings.Contains(asked[0], "with no file and no network boundary") {
				t.Errorf("asked %q", asked)
			}
			if (err == nil) != allow || exists(target) != allow || (err != nil && !strings.Contains(err.Error(), downWhy)) {
				t.Errorf("approved=%v: ran=%v %v", allow, exists(target), err)
			}
		}
	}
}

func TestASandboxThatIsDownFailsWithNobodyToAsk(t *testing.T) {
	sandboxIsDown(t)
	em := eventtest.Capture(t)
	target := filepath.Join(t.TempDir(), "ran")
	if _, err := runCronShell(context.Background(), "echo hi > '"+target+"'", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), downWhy) {
		t.Errorf("a scheduled shell job: %v", err)
	}
	if !slices.ContainsFunc(em.Events(), func(e *event.Event) bool { return e.Provider == "sandbox" && e.ID == 2001 }) {
		t.Error("no sandbox/2001, so sandbox-unattended does not fire")
	}
	ctx := withExecSurface(context.Background(), surfaceCronExec)
	unattended := cronApprover("", "", func() []string { return nil }, cronFirstModes)
	if _, err := sandboxRunner("", "", unattended)(ctx, "echo hi > '"+target+"'", 30*time.Second); err == nil || !strings.Contains(err.Error(), downWhy) {
		t.Errorf("a scheduled prompt job: %v", err)
	}
	var log strings.Builder
	start := sandboxStarter("", "")
	if _, err := start(osys.AsBackground(context.Background()), "echo hi > '"+target+"'", &log); err == nil || !strings.Contains(err.Error(), downWhy) {
		t.Errorf("a background command: %v", err)
	}
	if _, err := profilePython(surfaceProfile("", ""))(context.Background(), &log); err == nil || !strings.Contains(err.Error(), downWhy) {
		t.Errorf("os_python: %v", err)
	}
	if _, _, err := sshGoes(context.Background(), "build"); err == nil || (!strings.Contains(err.Error(), downWhy) && !strings.Contains(err.Error(), "executable file not found")) {
		t.Errorf("the ssh lookup: %v", err)
	}
	if exists(target) {
		t.Error("a command ran on the host")
	}
}

func TestASandboxThatIsDownKeepsTheOperatorsChoice(t *testing.T) {
	sandboxIsDown(t)
	off := false
	for name, p := range map[string]execProfileSetting{"host": {Backend: "host"}, "dry run": {Enforce: &off}} {
		defaultExecProfiles.Load(map[string]execProfileSetting{"default": p})
		if out, err := sandboxRunner("", "", nil)(context.Background(), "echo ran", 30*time.Second); err != nil || !strings.Contains(out, "ran") {
			t.Errorf("%s: %v %q", name, err, out)
		}
	}
}

func TestEveryReportSaysTheSandboxIsDown(t *testing.T) {
	sandboxIsDown(t)
	probes := probeExecSurfaces(context.Background(), "", "")
	const want = "restricted, " + downWhy + "; its commands ask to run outside the sandbox, or fail"
	if lines := execProfileLines(probes); len(lines) != 1 || !strings.HasSuffix(lines[0], want) {
		t.Errorf("the startup line: %q", lines)
	}
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir(), agent: "main"}}
	if r := checkExecSandbox(context.Background(), e); r.Status != statusFail || !strings.Contains(r.Detail, want) {
		t.Errorf("doctor: %s %q", r.Status.tag(), r.Detail)
	}
	var found []string
	executionFindings(probes, func(id, _ string, _ auditSeverity, summary, _ string) { found = append(found, id+" "+summary) })
	if len(found) != 1 || !strings.HasPrefix(found[0], "execution.sandbox-down "+downWhy) {
		t.Errorf("the audit: %q", found)
	}
	var out strings.Builder
	err := sandboxProbe(context.Background(), []string{"--config", e.c.cfgDir, "--data", e.c.dataDir}, &out)
	if err == nil || !strings.Contains(out.String(), downWhy) || !strings.Contains(out.String(), "ask to run outside the sandbox, or fail") || strings.Contains(out.String(), "unconfined, because") {
		t.Errorf("the probe: %v\n%s", err, out.String())
	}
	if f := newSafetyFacts()(); !f.Sandboxed || !f.SandboxDown {
		t.Errorf("the dashboard: %+v", f)
	}
}

func TestACommandCannotBreakTheSandboxCheck(t *testing.T) {
	home, _ := swappedHome(t)
	tmp := os.Getenv("TMPDIR")
	run := sandboxRunner("", "", func(context.Context, string, string) bool { return false })
	for _, cmd := range []string{"chmod 500 \"$TMPDIR\"", "chmod +a 'everyone deny add_subdirectory' \"$TMPDIR\"", "rm -rf ~/Documents \"$TMPDIR\""} {
		if out, err := run(context.Background(), cmd, 30*time.Second); err == nil && !strings.HasPrefix(cmd, "rm") {
			t.Errorf("%q was not refused: %q", cmd, out)
		}
	}
	if _, err := os.MkdirTemp(tmp, "x"); err != nil {
		t.Errorf("the temp folder is broken: %v", err)
	}
	if err := os.Chmod(tmp, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tmp, 0o700) })
	if be, why := chooseBuiltinExec(sandbox.Restricted); be != "restricted" || why != "" {
		t.Errorf("a temp folder that takes no folder stops the sandbox: %s %q (home %s)", be, why, home)
	}
	if out, err := run(context.Background(), "echo ok", 30*time.Second); err != nil || !strings.Contains(out, "ok") {
		t.Errorf("%v %q", err, out)
	}
}

func TestTheClaudeCallFolderIsClosedToCommands(t *testing.T) {
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	data := t.TempDir()
	dir, err := closedRunDir(data, "claude")()
	if err != nil {
		t.Fatal(err)
	}
	if (osys.Roots{Deny: resolveExecProfile(surfaceLocal, "", data, "").Policy.DenyRoots}).Check(dir, false) == nil {
		t.Errorf("a sandboxed command can open %s", dir)
	}
	defaultExecProfiles.SetDirs("", data)
	if dir, err = closedRunDir("", "claude")(); err != nil || !inside(dir, data) {
		t.Errorf("a model built without the data folder writes to %s: %v", dir, err)
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("%s: %v", dir, err)
	}
}

func TestTheReportsOfADryRunThatIsDown(t *testing.T) {
	sandboxIsDown(t)
	off := false
	defaultExecProfiles.Load(map[string]execProfileSetting{"default": {Enforce: &off}})
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir(), agent: "main"}}
	stg := &settings{ExecProfiles: map[string]execProfileSetting{"default": {Enforce: &off}}}
	if err := stg.Save(e.c.cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	if r := checkExecSandbox(context.Background(), e); r.Status != statusWarn || !strings.HasPrefix(r.Fix, "repair what the error names") || !strings.Contains(r.Detail, downWhy) {
		t.Errorf("doctor: %s %q %q", r.Status.tag(), r.Detail, r.Fix)
	}
	var found []string
	executionFindings(probeExecSurfaces(context.Background(), "", ""), func(id, _ string, _ auditSeverity, summary, remedy string) {
		found = append(found, id+" "+summary+" | "+remedy)
	})
	if len(found) != 1 || !strings.HasPrefix(found[0], "execution.host ") || !strings.Contains(found[0], downWhy) || !strings.Contains(found[0], "| repair what the error names") {
		t.Errorf("the audit: %q", found)
	}
}
