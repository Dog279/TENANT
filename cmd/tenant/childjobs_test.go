package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tenant/internal/config"
	"tenant/internal/fleet"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

func childJobSpec(command string, timeout int64) fleet.JobSpec {
	return fleet.JobSpec{ID: "nightly", Spec: "0 3 * * *", TZ: "UTC", Command: command, TimeoutS: timeout}
}

func (m *fleetMaster) jobs(id string, req fleet.JobsRequest) fleet.JobsResult {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), childWait)
	defer cancel()
	res, err := m.mgr.Jobs(ctx, id, req)
	if err != nil {
		m.t.Fatalf("fleet/jobs: %v", err)
	}
	return res
}

func (m *fleetMaster) startJob(id string, job fleet.JobSpec) {
	m.t.Helper()
	m.jobs(id, fleet.JobsRequest{Jobs: []fleet.JobSpec{job}, Run: []string{job.ID}})
}

func (m *fleetMaster) awaitJobRun(id string, job fleet.JobSpec) fleet.JobRun {
	m.t.Helper()
	for deadline := time.Now().Add(childWait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		res := m.jobs(id, fleet.JobsRequest{Jobs: []fleet.JobSpec{job}})
		if len(res.Runs) > 1 {
			m.t.Fatalf("one run gave %+v", res.Runs)
		}
		if len(res.Runs) == 1 {
			if err := res.Runs[0].Check(); err != nil {
				m.t.Fatal(err)
			}
			return res.Runs[0]
		}
	}
	m.t.Fatalf("job %s never reported a result", job.ID)
	return fleet.JobRun{}
}

func jobAudit(t *testing.T, dir string) (call, done fleet.AuditRecord) {
	t.Helper()
	var calls, dones []fleet.AuditRecord
	lines := bufio.NewScanner(bytes.NewReader(mustRead(t, filepath.Join(fleet.AuditDir(dir), "audit.jsonl"))))
	for lines.Scan() {
		var rec fleet.AuditRecord
		if err := json.Unmarshal(lines.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		switch {
		case !strings.HasPrefix(rec.Call, "job-nightly-"):
		case rec.Event == fleet.AuditCall:
			calls = append(calls, rec)
		case rec.Event == fleet.AuditDone:
			dones = append(dones, rec)
		}
	}
	if len(calls) != 1 || len(dones) != 1 || calls[0].Call != dones[0].Call || calls[0].Seq >= dones[0].Seq {
		t.Fatalf("the audit log has %+v and %+v for the job, want one call and its end", calls, dones)
	}
	return calls[0], dones[0]
}

func TestChildRunsAScheduledCommand(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	job := childJobSpec(say("hello-from-the-job"), 60)
	m.startJob(mach.ID, job)
	run := m.awaitJobRun(mach.ID, job)
	if run.End != fleet.JobEnded || run.Exit != 0 || run.Tail != "hello-from-the-job" || run.Clipped || !run.Manual {
		t.Errorf("the run is %+v", run)
	}
	if m.askedCount() != 0 {
		t.Errorf("the master was asked %q about a job it had ordered", m.lastAsked())
	}
	call, done := jobAudit(t, dir)
	if call.Tool != "os_exec" || !strings.Contains(call.Args, "hello-from-the-job") {
		t.Errorf("the audit record of the call: %+v", call)
	}
	if done.Outcome != fleet.AuditOK || len(done.Asked) != 1 || done.Asked[0].Answer != fleet.AskAllowed {
		t.Errorf("the audit record of the end: %+v", done)
	}
	if _, err := fleet.VerifyAudit(dir); err != nil {
		t.Errorf("the audit log's chain: %v", err)
	}
}

func TestChildJobReportsItsExitCode(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	job := childJobSpec(say("before-the-end")+"; exit 3", 60)
	m.startJob(mach.ID, job)
	if run := m.awaitJobRun(mach.ID, job); run.End != fleet.JobEnded || run.Exit != 3 || run.Tail != "before-the-end" {
		t.Errorf("the run is %+v", run)
	}
	if _, done := jobAudit(t, dir); done.Outcome != fleet.AuditError {
		t.Errorf("the audit record of the end: %+v", done)
	}
}

func TestChildJobIsEndedAtItsTimeLimit(t *testing.T) {
	m, _, mach := upChild(t, childInstallOpts{})
	sleep := "sleep 30"
	if runtime.GOOS == "windows" {
		sleep = "Start-Sleep 30"
	}
	job := childJobSpec(sleep, 1)
	m.startJob(mach.ID, job)
	if run := m.awaitJobRun(mach.ID, job); run.End != fleet.JobTimedOut || run.Exit != 0 || run.TookMS < 900 || run.TookMS > 25_000 {
		t.Errorf("the run is %+v", run)
	}
}

func TestChildJobRefusedByTheCeiling(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{ceiling: "no-exec"})
	marker := filepath.Join(realTemp(t), "ran.txt")
	job := childJobSpec(beat(marker), 60)
	m.startJob(mach.ID, job)
	run := m.awaitJobRun(mach.ID, job)
	if run.End != fleet.JobRefused || run.Exit != 0 || !strings.Contains(run.Tail, "blocked: this machine does not let its master run this command") ||
		!strings.Contains(run.Tail, fleet.RefusedByItself+"os_exec (ceiling no-exec)]") {
		t.Errorf("the run is %+v", run)
	}
	if exists(marker) {
		t.Error("the command ran")
	}
	if _, done := jobAudit(t, dir); done.Outcome != fleet.AuditError || len(done.Asked) != 1 || done.Asked[0].Answer != fleet.AskRefused {
		t.Errorf("the audit record of the end: %+v", done)
	}
}

func TestChildJobRefusesADestructiveCommand(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	marker := filepath.Join(realTemp(t), "ran.txt")
	command := destructive() + "; " + beat(marker)
	if bad, _ := osys.Classify(command); !bad {
		t.Fatalf("%q is not flagged destructive", command)
	}
	job := childJobSpec(command, 60)
	m.startJob(mach.ID, job)
	run := m.awaitJobRun(mach.ID, job)
	if run.End != fleet.JobRefused || !strings.HasPrefix(run.Tail, "refused: the command looks destructive (") ||
		!strings.HasSuffix(run.Tail, "): a scheduled job does not run it") {
		t.Errorf("the run is %+v", run)
	}
	if exists(marker) {
		t.Error("the command ran")
	}
	jobAudit(t, dir)
}

func TestChildJobRefusesACommandThatNamesASecret(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	marker := filepath.Join(realTemp(t), "ran.txt")
	job := childJobSpec(printFile(fleet.ChildPath(dir))+"; "+beat(marker), 60)
	m.startJob(mach.ID, job)
	run := m.awaitJobRun(mach.ID, job)
	if run.End != fleet.JobRefused || run.Exit != 0 || !strings.HasPrefix(run.Tail, "refused: ") ||
		!strings.Contains(run.Tail, "holds secrets") || !strings.Contains(run.Tail, "this command names it") {
		t.Errorf("the run is %+v", run)
	}
	if exists(marker) {
		t.Error("the command ran")
	}
	call, done := jobAudit(t, dir)
	if call.Tool != "os_exec" || !strings.Contains(call.Args, "child.json") || done.Outcome != fleet.AuditError || len(done.Asked) != 0 {
		t.Errorf("the audit record of the call: %+v, and of its end: %+v", call, done)
	}

	vault := filepath.Join(realTemp(t), "vault.txt")
	for _, c := range []struct{ id, command, end, tail string }{
		{"plain", say("hi"), fleet.JobEnded, "hi"},
		{"listed", printFile(vault), fleet.JobRefused, "holds secrets"},
	} {
		if c.id == "listed" {
			if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error { c.SecretPaths = []string{vault}; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		job := childJobSpec(c.command, 60)
		job.ID = c.id
		m.jobs(mach.ID, fleet.JobsRequest{Epoch: m.jobs(mach.ID, fleet.JobsRequest{}).Epoch, Ack: run.Seq, Jobs: []fleet.JobSpec{job}, Run: []string{job.ID}})
		run = m.awaitJobRun(mach.ID, job)
		if run.Job != c.id || run.End != c.end || !strings.Contains(run.Tail, c.tail) {
			t.Errorf("%s: the run is %+v", c.id, run)
		}
	}
}

func TestChildPauseStopsARunningJob(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	marker := filepath.Join(realTemp(t), "beat.txt")
	job := childJobSpec(beat(marker), 600)
	m.startJob(mach.ID, job)
	awaitBeating(t, marker)
	if err := fleet.SetPaused(dir, true); err != nil {
		t.Fatal(err)
	}
	awaitStill(t, marker)
	m.awaitOnline(mach.ID, false)
	if err := fleet.SetPaused(dir, false); err != nil {
		t.Fatal(err)
	}
	m.awaitOnline(mach.ID, true)
	if run := m.awaitJobRun(mach.ID, job); run.End != fleet.JobStopped {
		t.Errorf("the run is %+v", run)
	}
}

func TestChildJobEndsWithTheChild(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	marker := filepath.Join(realTemp(t), "beat.txt")
	job := childJobSpec(beat(marker), 600)
	m.startJob(mach.ID, job)
	awaitBeating(t, marker)
	stop()
	awaitStill(t, marker)
	jobAudit(t, dir)
	if saved := string(mustRead(t, fleet.ChildJobsPath(dir))); !strings.Contains(saved, `"end":"stopped"`) {
		t.Errorf("the stopped child kept %s", saved)
	}
}

func TestJobTailIsCutAndMasked(t *testing.T) {
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	tail, clipped := clipTail("head\n"+strings.Repeat("é", 3000)+" "+token+"\x1b[31m\x00 done\tok\n", childJobTail)
	if !clipped || len(tail) > childJobTail || len(tail) < childJobTail-utf8.UTFMax || !utf8.ValidString(tail) {
		t.Errorf("%d bytes, clipped %v, valid %v", len(tail), clipped, utf8.ValidString(tail))
	}
	if strings.Contains(tail, token) || strings.Contains(tail, "head") || strings.ContainsAny(tail, "\x1b\x00") || !strings.HasSuffix(tail, " [31m  done\tok") {
		t.Errorf("the tail ends %q", tail[len(tail)-60:])
	}
	if tail, clipped = clipTail("one\ntwo\n", childJobTail); tail != "one\ntwo" || clipped {
		t.Errorf("a short text became %q, clipped %v", tail, clipped)
	}
	if tail, clipped = clipTail(strings.Repeat("\x80", 5000), 512); !clipped || len(tail) > 512 || !utf8.ValidString(tail) {
		t.Errorf("text that is not UTF-8 became %d bytes, clipped %v", len(tail), clipped)
	}
	if got := outputTail(strings.Repeat("a", 600)); got != "…"+strings.Repeat("a", 512) {
		t.Errorf("the log's tail is %q", got)
	}
}

func TestChildJobToolIsNotServedToTheMaster(t *testing.T) {
	m, _, mach := upChild(t, childInstallOpts{})
	before := m.tools(mach.ID)
	job := childJobSpec(say("hello-from-the-job"), 60)
	m.jobs(mach.ID, fleet.JobsRequest{Jobs: []fleet.JobSpec{job}})
	after := m.tools(mach.ID)
	if !slices.Equal(before, after) || slices.ContainsFunc(after, func(name string) bool { return strings.Contains(name, "job") }) {
		t.Errorf("the machine serves %v, and with a job %v", before, after)
	}
	if specs := (childJobTool{}).All(); len(specs) != 0 {
		t.Errorf("the job tool offers %+v", specs)
	}
	m.allow.Store(false)
	m.refused(mach.ID, "os_exec", map[string]any{"command": job.Command, "timeout": 60}, "wasn't approved")
	if m.lastAsked() != "os_exec|"+job.Command {
		t.Errorf("a call with a job's command asked the master %q", m.lastAsked())
	}
	m.refused(mach.ID, "fleet/jobs", nil, "unknown tool")
}

func TestChildJobFailsClosed(t *testing.T) {
	marker := filepath.Join(realTemp(t), "ran.txt")
	child := fleet.Child{Sandbox: "no-such-backend", Ceiling: fleet.CeilingFull}
	current := func() (fleet.Child, error) { return child, nil }
	dir := filepath.Join(realTemp(t), "child")
	run := childJobRun(childJobTool{
		profile: childExecProfile(dir, childDataDir(dir), current, func() osys.Roots { return osys.Roots{} }),
		confirm: func(context.Context, string, string) bool { return true },
	})
	out := run(context.Background(), "job-nightly-1", childJobSpec(beat(marker), 60))
	if out.End != fleet.JobRefused || !strings.Contains(out.Tail, `backend "no-such-backend" is unavailable, so the job was not run (fail closed)`) {
		t.Errorf("on a backend this machine has not: %+v", out)
	}
	child.Sandbox = "host"
	ctx := osys.WithWorkDir(context.Background(), filepath.Join(dir, "no-such-folder"))
	out = run(ctx, "job-nightly-2", childJobSpec(beat(marker), 60))
	if out.End != fleet.JobNotStarted || out.Exit != 0 || !strings.Contains(out.Tail, "the host backend could not start the command") {
		t.Errorf("a command that cannot start: %+v", out)
	}
	if exists(marker) {
		t.Error("the command ran")
	}
}

func TestSandboxDenyListCoversTheChildSecretList(t *testing.T) {
	resetExecProfiles(t)
	home, _, _ := fakeHome(t)
	accounts := accountDatabase
	accountDatabase = func() string { return "" }
	t.Cleanup(func() { accountDatabase = accounts })
	dir := filepath.Join(realTemp(t), "child")
	pointed := filepath.Join(t.TempDir(), "app.env")
	child := fleet.Child{Sandbox: "restricted", Ceiling: fleet.CeilingFull, SecretPaths: []string{pointed, filepath.Join(filepath.Dir(pointed), "*.pem")}}
	current := func() (fleet.Child, error) { return child, nil }
	roots := childRootsNow(dir, nil, current)
	childExecConfig(dir, childDataDir(dir), nil, current, roots)
	files := secretListFiles(t, roots().Secret, home, filepath.Dir(pointed))
	p, _, err := childExecProfile(dir, childDataDir(dir), current, roots)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planMCPServer(config.MCPServer{Name: "files", Command: []string{"server"}}, dir, childDataDir(dir))
	if err != nil {
		t.Fatal(err)
	}
	for what, deny := range map[string][]string{"a command": p.Policy.DenyRoots, "an MCP server": plan.Policy.DenyRoots} {
		for _, f := range files {
			if (osys.Roots{Deny: deny}).Check(f, false) == nil {
				t.Errorf("%s of a sandboxed machine can read %s", what, f)
			}
		}
	}
	child.Sandbox = "host"
	if p, _, _ := childExecProfile(dir, childDataDir(dir), current, roots)(context.Background()); p.Backend != "host" || p.Policy.Enforce || slices.Contains(p.Policy.DenyRoots, pointed) {
		t.Errorf("a machine that runs commands on the host changed: %+v", p)
	}
}

func TestChildJobOutputLimit(t *testing.T) {
	if got := childJobOutputLimit("host"); got != 16<<10 {
		t.Errorf("on the host: %d", got)
	}
	if got := childJobOutputLimit("container"); got != 8<<20 {
		t.Errorf("in a container, where the limit ends the command: %d", got)
	}
}

func TestChildJobsFileIsAManagedSecret(t *testing.T) {
	cfg := t.TempDir()
	managed, err := managedSecrets(cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	want := fleet.ChildJobsPath(filepath.Join(cfg, "child"))
	if !slices.ContainsFunc(managed, func(m managedSecret) bool { return m.path == want }) {
		t.Errorf("%s is not a managed secret", want)
	}
}

func TestChildJobSaysWhatTheSandboxDid(t *testing.T) {
	for name, c := range map[string]struct {
		res  sandbox.Result
		want string
	}{
		"ended at a limit": {sandbox.Result{Output: "partial", ExitCode: 137, Violations: []sandbox.Violation{{Kind: "limit", Detail: "output exceeded the cap"}}},
			"partial\n[sandbox: limit: output exceeded the cap]"},
		"denied": {sandbox.Result{Output: "no", ExitCode: 1, Violations: []sandbox.Violation{{Kind: "filesystem", Detail: "wrote outside the writable roots"}}},
			"no\n[sandbox: filesystem: wrote outside the writable roots]"},
		"nothing to say": {sandbox.Result{Output: "no", ExitCode: 1}, "no"},
	} {
		var o jobOutcome
		ctx := context.WithValue(context.Background(), jobOutcomeKey{}, &o)
		text, isErr, err := childJobExec(ctx, fakeBackend{res: c.res}, sandbox.Command{Shell: "x", Surface: "fleet"}, sandbox.Policy{Enforce: true})
		if text != c.want || !isErr || err != nil || o.exit != c.res.ExitCode || !o.ran {
			t.Errorf("%s: %q, %v, %v, %+v, want %q", name, text, isErr, err, o, c.want)
		}
	}
	if got := childJobSandboxNote(sandbox.Result{Escalated: true}, false); !strings.Contains(got, "it ran outside the sandbox") {
		t.Errorf("a run outside the sandbox says %q", got)
	}
}

func TestATrialRunStartsNoJob(t *testing.T) {
	poll := childPoll
	childPoll = time.Second
	t.Cleanup(func() { childPoll = poll })
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	job := childJobSpec(say("hello-from-the-job"), 60)
	job.Spec, job.Enabled = "@every 1h", true
	set := fleet.JobsRequest{Jobs: []fleet.JobSpec{job}}
	m.jobs(mach.ID, set)
	stop()
	m.awaitOnline(mach.ID, false)

	var file map[string]any
	if err := json.Unmarshal(mustRead(t, fleet.ChildJobsPath(dir)), &file); err != nil {
		t.Fatal(err)
	}
	cursor := time.Now().UTC().Add(-time.Hour - time.Second).Truncate(time.Second)
	file["jobs"].([]any)[0].(map[string]any)["cursor"] = cursor
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fleet.ChildJobsPath(dir), b, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, end := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := childServe(ctx, dir, quietLog, func() *fleet.UpdateReport { return nil }, nil)
		done <- err
	}()
	t.Cleanup(end)
	m.awaitOnline(mach.ID, true)
	due := cursor.Add(time.Hour)
	if res := m.jobs(mach.ID, set); len(res.Runs) != 0 || len(res.Jobs) != 1 || res.Jobs[0].Running || !res.Jobs[0].Next.Equal(due) {
		t.Errorf("the trial answers %+v", res)
	}
	now := set
	now.Run = []string{job.ID}
	if _, err := m.mgr.Jobs(ctx, mach.ID, now); err == nil || !strings.Contains(err.Error(), "taking an update") {
		t.Errorf("run now during the trial: %v", err)
	}
	end()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(childWait):
		t.Fatal("the trial did not stop")
	}
	m.awaitOnline(mach.ID, false)

	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	if run := m.awaitJobRun(mach.ID, job); run.End != fleet.JobEnded || run.Tail != "hello-from-the-job" || run.Manual || !run.Due.Equal(due) {
		t.Errorf("after the trial the run is %+v", run)
	}
	jobAudit(t, dir)
}

func TestAnUpdateThatWaitsForAJobStartsNoOther(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	upd := &childUpdater{dir: dir, log: quietLog, ready: make(chan childStaged, 1)}
	ctx, end := context.WithCancel(context.Background())
	done := make(chan *childStaged, 1)
	go func() {
		staged, _ := childServe(ctx, dir, quietLog, func() *fleet.UpdateReport { return nil }, upd)
		done <- staged
	}()
	t.Cleanup(end)
	m.awaitOnline(mach.ID, true)
	marker := filepath.Join(realTemp(t), "beat.txt")
	long, other := childJobSpec(beat(marker), 600), childJobSpec(say("hi"), 60)
	other.ID = "other"
	m.jobs(mach.ID, fleet.JobsRequest{Jobs: []fleet.JobSpec{long, other}, Run: []string{long.ID}})
	awaitBeating(t, marker)
	upd.ready <- childStaged{to: "9.9.9"}
	var err error
	for deadline := time.Now().Add(childWait); err == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		_, err = m.mgr.Jobs(ctx, mach.ID, fleet.JobsRequest{Jobs: []fleet.JobSpec{long, other}, Run: []string{other.ID}})
	}
	if err == nil || !strings.Contains(err.Error(), "taking an update") {
		t.Errorf("run now while the update waits for a job: %v", err)
	}
	end()
	select {
	case staged := <-done:
		if staged == nil || staged.to != "9.9.9" {
			t.Errorf("the child ended with the update %+v", staged)
		}
	case <-time.After(childWait):
		t.Fatal("the child did not stop")
	}
}
