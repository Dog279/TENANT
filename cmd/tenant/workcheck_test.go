package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
)

type workRig struct {
	workRuns
	t    *testing.T
	tmp  string
	seen string
	task *eval.Task
}

func newWorkRig(t *testing.T, script string, args ...string) *workRig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for the run is a shell script")
	}
	r := &workRig{t: t, tmp: t.TempDir(), seen: t.TempDir()}
	t.Setenv("TMPDIR", r.tmp)
	r.exe = filepath.Join(t.TempDir(), "fake-tenant")
	writeTestFile(t, r.exe, "#!/bin/sh\nSEEN='"+r.seen+"'\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > \"$SEEN/argv\"\npwd > \"$SEEN/pwd\"\n"+script)
	if err := os.Chmod(r.exe, 0o700); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	r.c = bindCommon(fs)
	if err := fs.Parse(append([]string{"--data", t.TempDir(), "--config", t.TempDir()}, args...)); err != nil {
		t.Fatal(err)
	}
	checks := checksDir(r.c.dataDir, checksOwn)
	for name, body := range map[string]string{"ledger.csv": "a,1\n", "sub/keep.md": "keep", "outputs/old.md": "old"} {
		writeTestFile(t, filepath.Join(checks, "own-w.files", name), body)
	}
	r.task = &eval.Task{ID: "own-w", FilePath: filepath.Join(checks, "own-w.yaml"), Prompt: "read {work}/ledger.csv, write to {work}/outputs", Work: &eval.Work{Files: "own-w.files"}}
	return r
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *workRig) read(name string) string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.seen, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func (r *workRig) kept() string {
	r.t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(r.c.dataDir, "eval-artifacts", "work", r.task.ID, "*"))
	if len(dirs) != 1 {
		r.t.Fatalf("kept runs = %v", dirs)
	}
	return dirs[0]
}

func deliveredNames(out eval.WorkOutcome) string {
	var names []string
	for _, f := range out.Files {
		names = append(names, f.Name)
	}
	return strings.Join(names, " ")
}

const workScript = `echo helper > scratch.py
echo changed > sub/keep.md
echo new > outputs/memo.md
mkdir .cache __pycache__ && echo x > .cache/x && echo x > __pycache__/x
ln -s /etc/passwd outputs/link.txt
echo progress
printf '\n=== FINAL ANSWER ===\nnot this\n'
printf '\n=== FINAL ANSWER ===\nThe memo\nis done.\n'
echo note >&2
`

func TestWorkRun_DeliversNewAndChangedFiles(t *testing.T) {
	r := newWorkRig(t, workScript)
	for deliver, want := range map[string]string{"": "outputs/memo.md scratch.py sub/keep.md", "outputs": "outputs/memo.md"} {
		r.task.Work.Deliver = deliver
		out, err := r.run(context.Background(), r.task)
		if err != nil || deliveredNames(out) != want || out.Response != "The memo\nis done." || out.Files[0].Text != "new\n" {
			t.Errorf("deliver %q: %v, %+v", deliver, err, out)
		}
		kept := r.kept()
		for name, body := range map[string]string{"files/outputs/memo.md": "new\n", "stderr.txt": "note\n"} {
			if data, err := os.ReadFile(filepath.Join(kept, name)); err != nil || string(data) != body {
				t.Errorf("kept %s = %q, %v", name, data, err)
			}
		}
		if data, _ := os.ReadFile(filepath.Join(kept, "stdout.txt")); !strings.HasPrefix(string(data), "progress\n") {
			t.Errorf("kept stdout = %q", data)
		}
		if err := os.RemoveAll(kept); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(r.tmp); len(left) != 0 {
		t.Errorf("the private folder is still there: %v", left)
	}
}

func TestWorkRun_MakesTheDeliverFolderAndNeedsNoSource(t *testing.T) {
	r := newWorkRig(t, "echo x > out/a.txt\n")
	r.task.Work = &eval.Work{Deliver: "out"}
	if out, err := r.run(context.Background(), r.task); err != nil || deliveredNames(out) != "out/a.txt" || out.Response != "" {
		t.Fatalf("%+v, %v", out, err)
	}
}

func TestWorkRun_CommandLine(t *testing.T) {
	r := newWorkRig(t, "", "--backend", "vllm", "--vllm-endpoint", "http://x:8000", "--agent", "main", "--log-dir", "/elsewhere")
	if _, err := r.run(context.Background(), r.task); err != nil {
		t.Fatal(err)
	}
	work := r.read("pwd")
	data := filepath.Join(filepath.Dir(work), "data")
	want := []string{"orchestrate", "--config", r.c.cfgDir, "--data", data, "--log-dir", filepath.Join(data, "logs"), "--agent", "main",
		"--backend=vllm", "--vllm-endpoint=http://x:8000",
		"--os", "--os-allow-exec", "--os-allow-write", "--os-write-roots", work,
		"--os-deny-roots", filepath.Join(r.c.dataDir, "eval-checks") + "," + filepath.Join(r.c.dataDir, "eval-artifacts"),
		"--", "read " + work + "/ledger.csv, write to " + work + "/outputs"}
	if got := strings.Split(r.read("argv"), "\n"); !slices.Equal(got, want) {
		t.Errorf("argv = %q\nwant   %q", got, want)
	}
	if filepath.Base(work) != "work" || !strings.Contains(r.task.Prompt, "{work}") {
		t.Errorf("ran in %s, prompt now %q", work, r.task.Prompt)
	}
	child := flag.NewFlagSet("orchestrate", flag.ContinueOnError)
	bindCommon(child)
	bindPluginFlags(child)
	if err := child.Parse(want[1:]); err != nil || child.NArg() != 1 {
		t.Errorf("orchestrate does not take these flags: %v, %d arguments", err, child.NArg())
	}
	for _, name := range workModelFlags {
		if child.Lookup(name) == nil {
			t.Errorf("--%s is forwarded but is not a flag", name)
		}
	}
}

func TestWorkRun_SkillsReachTheFreshHome(t *testing.T) {
	r := newWorkRig(t, `cp "$5"/skills.db* "$SEEN"/`+"\n")
	r.c.agent = "worker"
	ctx := context.Background()
	inStore := func() string {
		st, err := skills.OpenExisting(filepath.Join(r.seen, "skills.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		all, err := st.List(ctx, skills.ListFilter{AgentID: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, sk := range all {
			if sk.Status == skills.StatusLive && sk.Enabled && sk.Trust == skills.TrustTrusted {
				names = append(names, sk.Name)
			}
		}
		slices.Sort(names)
		return strings.Join(names, " ")
	}
	add := func(st *skills.Store, sk skills.Skill) {
		sk.Description, sk.Recipe, sk.EmbedderID, sk.Embedding = "d", "r", "x", []float32{1}
		if _, err := st.Upsert(ctx, &sk); err != nil {
			t.Fatal(err)
		}
	}
	own, err := skills.Open(filepath.Join(r.c.dataDir, "skills.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	live := func(agentID, name string) skills.Skill {
		return skills.Skill{AgentID: agentID, Name: name, Status: skills.StatusLive, Enabled: true, Trust: skills.TrustTrusted}
	}
	off, waiting, untrusted := live("worker", "off"), live("worker", "waiting"), live("worker", "untrusted")
	waiting.Status, untrusted.Trust = skills.StatusProposed, skills.TrustUntrusted
	for _, sk := range []skills.Skill{live("worker", "mine"), live("other", "theirs"), off, waiting, untrusted} {
		add(own, sk)
	}
	if _, err := own.SetEnabledByName(ctx, "worker", "off", false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(ctx, r.task); err != nil || inStore() != "mine" {
		t.Fatalf("without a set: %q, %v", inStore(), err)
	}
	set, err := skills.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	add(set, live(evalSkillAgent, "measured"))
	r.set = set
	if _, err := r.run(ctx, r.task); err != nil || inStore() != "measured" {
		t.Fatalf("with a set: %q, %v", inStore(), err)
	}
}

func TestWorkRun_AFailedRunCarriesTheEndOfStderr(t *testing.T) {
	r := newWorkRig(t, "for i in $(seq 1 30); do echo \"line $i.\" >&2; done\nexit 3\n")
	_, err := r.run(context.Background(), r.task)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "line 11.") || !strings.Contains(err.Error(), "line 30.") || strings.Contains(err.Error(), "line 10.") {
		t.Fatalf("err = %v", err)
	}
	r.kept()
}

func TestWorkRun_TheTimeLimitKillsTheGroup(t *testing.T) {
	r := newWorkRig(t, "sleep 300 &\necho $! > \"$SEEN/child.tmp\"; mv \"$SEEN/child.tmp\" \"$SEEN/child\"\nwait\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(r.seen, "child")); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	began := time.Now()
	if _, err := r.run(ctx, r.task); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	pid, err := strconv.Atoi(r.read("child"))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); processRuns(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the run's own child %d is still alive %s after the end", pid, time.Since(began))
		}
	}
}

func processRuns(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if runtime.GOOS == "linux" {
		return err == nil && !strings.Contains(string(stat), ") Z ")
	}
	return exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil
}

func TestWorkRun_ALinkInTheSourceIsRefused(t *testing.T) {
	r := newWorkRig(t, "")
	if err := os.Symlink("/etc/passwd", filepath.Join(r.task.WorkDir(), "sub", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(context.Background(), r.task); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.seen, "argv")); err == nil {
		t.Error("the run started all the same")
	}
}

func TestCopyRegularTree_StopsAtTheLimit(t *testing.T) {
	src := t.TempDir()
	writeTestFile(t, filepath.Join(src, "a"), "12345")
	writeTestFile(t, filepath.Join(src, "b"), "12345")
	if marks, err := copyRegularTree(src, filepath.Join(t.TempDir(), "x"), 10); err != nil || len(marks) != 2 {
		t.Fatalf("at the limit: %v, %v", marks, err)
	}
	if _, err := copyRegularTree(src, filepath.Join(t.TempDir(), "x"), 9); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestDeliveredFiles_KeepsTheLargestSixty(t *testing.T) {
	work := t.TempDir()
	for i := range 63 {
		writeTestFile(t, filepath.Join(work, fmt.Sprintf("f%02d.md", i)), strings.Repeat("x", i+1))
	}
	files, left, err := deliveredFiles(work, "", nil)
	if err != nil || len(files) != workFilesMax || left != 3 || files[0].name != "f03.md" {
		t.Fatalf("%d files, %d left out, first %+v, %v", len(files), left, files[0], err)
	}
	out, err := renderDelivered(work, files, left)
	if err != nil || out[59].Note != "3 smaller files were delivered too and are not listed" || out[58].Note != "" {
		t.Fatalf("note = %q, %v", out[59].Note, err)
	}
}

func TestPruneWorkRuns_KeepsTheNewestTwenty(t *testing.T) {
	runs := t.TempDir()
	for i := range 23 {
		writeTestFile(t, filepath.Join(runs, fmt.Sprintf("20261225T0000%02d.000Z", i), "stdout.txt"), "x")
	}
	if err := pruneWorkRuns(runs); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(runs); len(left) != workRunsKept || left[0].Name() != "20261225T000003.000Z" {
		t.Fatalf("%d left, the oldest %v", len(left), left[0])
	}
}

func TestWorkRunnerFor_OnlyWhenSwitchedOn(t *testing.T) {
	on := &launchConfig{Improve: config.Improve{WorkChecks: true}}
	for name, tc := range map[string]struct {
		lc   *launchConfig
		opts qualityOpts
		soul *soul.Soul
		want bool
	}{
		"on":               {lc: on, want: true},
		"off":              {lc: &launchConfig{}},
		"no config":        {},
		"a candidate soul": {lc: on, soul: &soul.Soul{}, want: true},
		"no grader":        {lc: on, opts: qualityOpts{gateOnly: true}},
	} {
		if got := workRunnerFor(&commonFlags{}, tc.lc, tc.opts, tc.soul) != nil; got != tc.want {
			t.Errorf("%s: a runner is set = %v, want %v", name, got, tc.want)
		}
	}
}

func writeCheckFolder(t *testing.T, id, work string, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "check.yaml"), "id: "+id+"\ncategory: own\nsubset: own\nmode: live\nprompt: Close March.\nwork: {"+work+"}\nexpected:\n  points: [The memo gives the total]\n")
	for _, name := range files {
		writeTestFile(t, filepath.Join(dir, "files", name), "body of "+name)
	}
	return dir
}

func TestImproveCheckImport_ThenAcceptAndDismiss(t *testing.T) {
	dataDir, cfgDir := t.TempDir(), t.TempDir()
	run := func(args ...string) (string, error) {
		return captureTenantStdout(t, func() error {
			return cmdImprove(context.Background(), append(append([]string{"check"}, args...), "--data", dataDir, "--config", cfgDir))
		})
	}
	in := func(folder string) bool {
		_, yamlErr := os.Stat(checkFile(dataDir, folder, "own-w"))
		data, err := os.ReadFile(filepath.Join(checksDir(dataDir, folder), "own-w.files", "sub", "a.csv"))
		return yamlErr == nil && err == nil && string(data) == "body of sub/a.csv"
	}
	good := writeCheckFolder(t, "own-w", "files: own-w.files", "sub/a.csv")
	if out, err := run("import", good); err != nil || !in(checksProposed) || !strings.Contains(out, "imported own-w, 1 points") {
		t.Fatalf("import: %v\n%s", err, out)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "work, source files: "+filepath.Join(checksDir(dataDir, checksProposed), "own-w.files")) {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if out, err := run("accept", "own-w"); err != nil || !in(checksOwn) || in(checksProposed) {
		t.Fatalf("accept: %v\n%s", err, out)
	}
	if out, err := run("show", "own-w"); err != nil || !strings.Contains(out, "work, source files: "+filepath.Join(checksDir(dataDir, checksOwn), "own-w.files")) {
		t.Fatalf("show: %v\n%s", err, out)
	}
	out, err := captureTenantStdout(t, func() error {
		return cmdEval(context.Background(), []string{"--list", "--subset", "own", "--data", dataDir, "--config", cfgDir})
	})
	if err != nil || !strings.Contains(out, "own  work") {
		t.Fatalf("eval --list: %v\n%s", err, out)
	}
	if _, err := run("import", good); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Fatalf("a second import: %v", err)
	}
	d := dashEval{checks: &ownChecks{drafter: checkDrafter{dataDir: dataDir}}}
	if rows := d.OwnChecks().Checks; len(rows) != 1 || !rows[0].Work {
		t.Fatalf("rows = %+v", rows)
	}
	if err := d.DismissCheck("own-w"); err != nil || !in(checksDismissed) || in(checksOwn) {
		t.Fatalf("dismiss: %v", err)
	}
	if left, _ := os.ReadDir(checksDir(dataDir, checksProposed)); len(left) != 0 {
		t.Errorf("proposed still holds %v", left)
	}
}

func TestImproveCheckImport_Refuses(t *testing.T) {
	linked := writeCheckFolder(t, "own-w", "files: own-w.files", "a.csv")
	if err := os.Symlink(filepath.Join(linked, "check.yaml"), filepath.Join(linked, "files", "link")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	for name, tc := range map[string]struct{ folder, want string }{
		"no check.yaml":      {t.TempDir(), "check.yaml"},
		"another folder":     {writeCheckFolder(t, "own-w", "files: src", "a.csv"), `must be "own-w.files"`},
		"no files folder":    {writeCheckFolder(t, "own-w", "files: own-w.files"), "files"},
		"files not named":    {writeCheckFolder(t, "own-w", "", "a.csv"), "does not name it"},
		"an id from outside": {writeCheckFolder(t, "../own-w", ""), "starts with own-"},
		"a link":             {linked, "is a link"},
	} {
		dataDir := t.TempDir()
		if err := importCheck(io.Discard, dataDir, tc.folder); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if left, _ := os.ReadDir(checksDir(dataDir, checksProposed)); len(left) != 0 {
			t.Errorf("%s: left behind %v", name, left)
		}
	}
}

func TestMoveCheckFiles_PutsTheFolderBackWhenTheFileCannotMove(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	task := &eval.Task{ID: "own-w", FilePath: filepath.Join(from, "own-w.yaml"), Work: &eval.Work{Files: "own-w.files"}}
	source := filepath.Join(from, "own-w.files", "a.csv")
	writeTestFile(t, source, "x")
	if err := moveCheckFiles(task, filepath.Join(to, "own-w.yaml")); err == nil {
		t.Fatal("the check has no file, so the move should fail")
	}
	if _, err := os.Stat(source); err != nil {
		t.Errorf("the source folder was not put back: %v", err)
	}
	if left, _ := os.ReadDir(to); len(left) != 0 {
		t.Errorf("the destination holds %v", left)
	}
	writeTestFile(t, task.FilePath, "x")
	writeTestFile(t, filepath.Join(to, "own-w.files", "b"), "x")
	if err := moveCheckFiles(task, filepath.Join(to, "own-w.yaml")); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Errorf("over another folder: %v", err)
	}
}

func TestCheckDraft_NeverMakesAWorkCheck(t *testing.T) {
	r := newDraftRig(t)
	r.turn(t, "write the memo to outputs/memo.md", "run-1", "")
	if err := r.fromRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	if tasks, bad := eval.LoadOwnTasks(checksDir(r.dataDir, checksProposed)); len(tasks) != 1 || len(bad) != 0 || tasks[0].Work != nil {
		t.Fatalf("tasks = %+v, %v", tasks, bad)
	}
}

func TestWorkRun_AChildThatFailsIsLeftOutOfTheTally(t *testing.T) {
	r := newWorkRig(t, "echo half > outputs/memo.md\nexit 3\n")
	r.task.Mode, r.task.Subset, r.task.Expected.Points = eval.ModeLive, eval.SubsetOwn, []string{"a", "b"}
	h := &eval.Harness{Tasks: []*eval.Task{r.task}, WorkRunner: r.run}
	for name, exe := range map[string]string{"exits 3": r.exe, "cannot start": filepath.Join(t.TempDir(), "gone")} {
		r.exe = exe
		h.WorkRunner = r.run
		rep, err := h.Run(context.Background(), eval.SubsetOwn)
		if err != nil || len(rep.Results) != 1 {
			t.Fatalf("%s: %+v, %v", name, rep, err)
		}
		if res := rep.Results[0]; !res.Ungraded || res.ErrorClass != "run" || len(res.Points) != 0 {
			t.Errorf("%s = %+v", name, res)
		}
		if got := tallyChecks([]*eval.Report{rep}); len(got) != 0 {
			t.Errorf("%s: tallied %+v", name, got)
		}
	}
}

func TestWorkRun_StandingInstructionsAndSkillFiles(t *testing.T) {
	r := newWorkRig(t, `cp -R skills "$SEEN"/ 2>/dev/null
while [ $# -gt 0 ]; do if [ "$1" = --soul-instructions ]; then cp "$2" "$SEEN/soul"; dirname "$2" > "$SEEN/soul-dir"; fi; shift; done
echo x > outputs/memo.md
`)
	if out, err := r.run(context.Background(), r.task); err != nil || strings.Contains(r.read("argv"), "--soul-instructions") || out.Kept != r.kept() {
		t.Fatalf("without a soul: %v, kept %q", err, out.Kept)
	}
	if _, err := os.Stat(filepath.Join(r.seen, "skills")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no skills, yet there is a folder: %v", err)
	}
	set := memSkills(t)
	putSkill(t, set, evalSkillAgent, "read-first", skills.StatusLive, skills.TrustTrusted, true)
	putSkill(t, set, evalSkillAgent, "Read First!", skills.StatusLive, skills.TrustTrusted, true)
	r.set, r.soul = set, &soul.Soul{Instructions: soul.Instructions{Items: []string{"State the\nfinding.", "Check the sums."}}}
	out, err := r.run(context.Background(), r.task)
	if err != nil || deliveredNames(out) != "outputs/memo.md" {
		t.Fatalf("delivered %q, %v", deliveredNames(out), err)
	}
	if got := r.read("soul"); got != "State the finding.\nCheck the sums." {
		t.Errorf("instructions = %q", got)
	}
	if dir := r.read("soul-dir"); dir != filepath.Dir(r.read("pwd")) {
		t.Errorf("the instructions are in %s, want the private folder beside work", dir)
	}
	if got := r.read("skills/README.md"); got != "# Skills\n\n- read-first: when Read First! fits\n- read-first-2: when read-first fits" {
		t.Errorf("index = %q", got)
	}
	if got := r.read("skills/read-first-2/SKILL.md"); got != "---\nname: read-first-2\ndescription: when read-first fits\n---\n\n1. Do read-first." {
		t.Errorf("SKILL.md = %q", got)
	}
	writeTestFile(t, filepath.Join(r.task.WorkDir(), "skills", "notes.md"), "mine")
	if _, err := r.run(context.Background(), r.task); err == nil || !strings.Contains(err.Error(), "already hold") {
		t.Errorf("a source folder named skills: %v", err)
	}
}

func TestSoulInstructions_ReplaceTheOnesInTheSoul(t *testing.T) {
	base := soul.NewDefault("main")
	path := filepath.Join(t.TempDir(), "i.txt")
	writeTestFile(t, path, "One.\r\n\n  Two.  \n")
	got, err := withSoulInstructions(base, path)
	if err != nil || !slices.Equal(got.Instructions.Items, []string{"One.", "Two."}) || got.Agent != base.Agent || len(base.Instructions.Items) != 5 {
		t.Fatalf("%+v, %v; the base has %d", got, err, len(base.Instructions.Items))
	}
	if same, err := withSoulInstructions(base, ""); err != nil || same != base {
		t.Errorf("without a file: %v, %v", same, err)
	}
	writeTestFile(t, path, "\xff")
	if _, err := withSoulInstructions(base, path); err == nil {
		t.Error("a file that is not UTF-8 was taken")
	}
	if _, err := withSoulInstructions(base, path+".gone"); err == nil {
		t.Error("a missing file was taken")
	}
	writeTestFile(t, path, "One standing rule.\n")
	out, err := captureTenantStdout(t, func() error {
		return cmdOrchestrate(context.Background(), []string{"--backend", "echo", "--config", t.TempDir(), "--data", t.TempDir(), "--soul-instructions", path, "hello"})
	})
	if err != nil {
		t.Errorf("orchestrate with the flag: %v\n%s", err, out)
	}
}
