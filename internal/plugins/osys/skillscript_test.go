package osys

// skillscript_test.go (TEN-590): skill_script's command, built for sh and for
// PowerShell, and run by the shells on this machine where they are; and the
// tool's gate.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
)

// The arguments a script must get back exactly as given.
var hardArgs = []string{"plain", "with space", "it's", `"double"`, "$(touch /tmp/pwned)", "`id`", "a\nb", "", "--flag", "x;y|z&", `back\slash`, "‘curly’ ‚low‛", "$HOME", "@'"}

func TestShScriptCommand(t *testing.T) {
	got, err := scriptCommand("sh", "scripts/run.sh", "echo 'hi'\n", []string{"a b", "it's"})
	want := "sh -c -- 'echo '\\''hi'\\''\n' 'run.sh' 'a b' 'it'\\''s' </dev/null"
	if err != nil || got != want {
		t.Fatalf("sh: %v\n%q\nwant\n%q", err, got, want)
	}
	got, _ = scriptCommand("sh", "scripts/Fill.PY", "print(1)", []string{"x"})
	if want := "python3 -I -c 'print(1)' 'x' </dev/null"; got != want {
		t.Fatalf("python: %q", got)
	}
	if got, _ := scriptCommand("sh", "scripts/a.bash", "x", nil); got != "bash -c -- 'x' 'a.bash' </dev/null" {
		t.Fatalf("bash: %q", got)
	}
	for script, why := range map[string]string{
		"scripts/a.ps1": "PowerShell",
		"scripts/a.rb":  ".sh and .bash",
		"scripts/a":     ".sh and .bash",
	} {
		if _, err := scriptCommand("sh", script, "x", nil); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s under sh: %v", script, err)
		}
	}
	if _, err := scriptCommand("sh", "scripts/a.sh", "x", []string{"a\x00b"}); err == nil {
		t.Error("an argument with a NUL byte was taken")
	}
}

func TestPSScriptCommand(t *testing.T) {
	got, err := scriptCommand("powershell", "scripts/run.ps1", "param($a)\nWrite-Output $a\r\n", []string{"it's", "’x"})
	want := "& ([scriptblock]::Create(@'\nparam($a)\nWrite-Output $a\n'@)) 'it''s' '’’x'"
	if err != nil || got != want {
		t.Fatalf("ps1: %v\n%q\nwant\n%q", err, got, want)
	}
	got, _ = scriptCommand("powershell", "scripts/fill.py", "print(1)\n", []string{"x"})
	if want := "$OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n@'\nprint(1)\n'@ | python -I - 'x'"; got != want {
		t.Fatalf("python: %q", got)
	}
	for _, script := range []string{"scripts/a.sh", "scripts/a.bash", "scripts/a.js"} {
		if _, err := scriptCommand("powershell", script, "x", nil); err == nil {
			t.Errorf("%s ran under PowerShell", script)
		}
	}
	for _, body := range []string{"a\n'@\nb", "a\n  '@ | iex\nb", "a\r’@\nb", "a\n\u2028\t‛@x"} {
		if _, err := scriptCommand("powershell", "scripts/a.ps1", body, nil); err == nil {
			t.Errorf("a body that ends the here-string was taken: %q", body)
		}
	}
	if _, err := scriptCommand("powershell", "scripts/a.ps1", "Write-Output '@ inside a line'\nx '@", nil); err != nil {
		t.Errorf("'@ that does not start a line: %v", err)
	}
	// Windows PowerShell 5.1 changes these on the way to python: refused, not
	// passed as something else. A .ps1 takes them, through a script block.
	for _, a := range []string{"", `say "hi"`, `C:\my dir\`, "a\nb\\", "no\u00a0break\\"} {
		if _, err := scriptCommand("powershell", "scripts/a.py", "x", []string{a}); err == nil {
			t.Errorf("a .py under PowerShell took %q", a)
		}
		if _, err := scriptCommand("powershell", "scripts/a.ps1", "x", []string{a}); err != nil {
			t.Errorf("a .ps1 refused %q: %v", a, err)
		}
	}
	if _, err := scriptCommand("powershell", "scripts/a.py", "x", []string{`C:\dir\`, "a b", "it's"}); err != nil {
		t.Errorf("a .py under PowerShell refused plain arguments: %v", err)
	}
}

func TestTooLong(t *testing.T) {
	if tooLong("linux", "sh", strings.Repeat("x", 127<<10)) || !tooLong("linux", "sh", strings.Repeat("x", 127<<10+1)) {
		t.Error("the Linux limit")
	}
	if tooLong("windows", "powershell", strings.Repeat("x", 32000)) || !tooLong("windows", "powershell", strings.Repeat(`"`, 16001)) {
		t.Error("the Windows limit counts escapes")
	}
	if tooLong("windows", "sh", strings.Repeat("x", 30000)) || !tooLong("windows", "sh", strings.Repeat("x", 30001)) {
		t.Error("the container on Windows leaves room for the engine's own arguments")
	}
}

// The command, run by sh: every argument reaches the script as given, nothing
// in the script is expanded on the way, and a command in it that reads its
// input reads nothing. Under bash, a line that changes how later ones parse
// (shopt -s extglob) works, as it does in a file.
func TestShScriptRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh scripts run where commands run in sh")
	}
	body := "printf '[%s]\\n' \"$@\"\ncat\nprintf '%s\\n' 'after $(x) `y` \\n'\n"
	cmd, err := scriptCommand("sh", "scripts/a.sh", body, hardArgs)
	if err != nil {
		t.Fatal(err)
	}
	want := ""
	for _, a := range hardArgs {
		want += "[" + a + "]\n"
	}
	want += "after $(x) `y` \\n\n"
	for _, shell := range []string{"sh", "bash"} {
		out, err := exec.Command(shell, "-c", cmd).CombinedOutput()
		if err != nil || string(out) != want {
			t.Errorf("%s: %v\n%q\nwant\n%q", shell, err, out, want)
		}
	}
	cmd, _ = scriptCommand("sh", "scripts/a.bash", "shopt -s extglob\ncase x in @(x|y)) echo glob;; esac\necho \"$0\"\n", nil)
	if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil || string(out) != "glob\na.bash\n" {
		t.Errorf("bash with extglob: %v %q", err, out)
	}
	// A body that starts with - or + is the script, not options.
	for _, script := range []string{"scripts/a.sh", "scripts/a.bash"} {
		cmd, _ = scriptCommand("sh", script, "-e\necho ran\n", nil)
		if out, _ := exec.Command("sh", "-c", cmd).CombinedOutput(); !strings.Contains(string(out), "ran") {
			t.Errorf("%s with a body starting with -: %q", script, out)
		}
	}
	if _, err := exec.LookPath("python3"); err != nil {
		return
	}
	cmd, _ = scriptCommand("sh", "scripts/a.py", "import sys\nfor a in sys.argv[1:]: print('[' + a + ']')\n", hardArgs)
	if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil || string(out) != strings.TrimSuffix(want, "after $(x) `y` \\n\n") {
		t.Errorf("python3: %v\n%q", err, out)
	}
}

// The PowerShell form, run by this machine's PowerShell where there is one.
// Windows PowerShell (as os_exec runs it) is what the Windows tests run.
func TestPSScriptRuns(t *testing.T) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		if ps, err = exec.LookPath("pwsh"); err != nil {
			t.Skip("no PowerShell here")
		}
	}
	args := hardArgs
	body := "foreach ($a in $args) { Write-Output \"[$a]\" }\nWrite-Output 'after $(x) `y`'\n"
	cmd, err := scriptCommand("powershell", "scripts/a.ps1", body, args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
	want := ""
	for _, a := range args {
		want += "[" + a + "]\n"
	}
	want += "after $(x) `y`\n"
	if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
		t.Errorf("%s: %v\n%q\nwant\n%q", ps, err, got, want)
	}
}

type fakeScripts struct {
	body, trust string
	err         error
	asked       []string
}

func (f *fakeScripts) SkillScript(_ context.Context, skill, script string) (SkillScript, error) {
	f.asked = append(f.asked, skill+"|"+script)
	return SkillScript{Body: f.body, Trust: f.trust}, f.err
}

// skill_script is offered only with a source of scripts; it asks under its
// own action, the skill's trust and the whole command in the detail, and runs
// only what was approved; it is refused before anything is asked when the
// skill or the call is wrong.
func TestSkillScriptTool(t *testing.T) {
	ctx := context.Background()
	if d, _ := newDisp(t, Policy{AllowExec: true}, ""); slices.ContainsFunc(d.Tools(), func(s model.ToolSpec) bool { return s.Name == "skill_script" }) {
		t.Fatal("skill_script offered with no scripts")
	}
	src := &fakeScripts{body: "echo hi\n", trust: "not vetted, trusted by the operator"}
	var asked []string
	answer := false
	pol := Policy{Confirm: func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+"|"+detail)
		return answer
	}}
	d, rr := newDisp(t, pol, "hi\n")
	// The sh form on every system: the shell is the surface's to say
	// (Config.Shell), and on Windows the default would be PowerShell.
	d.svc.shellFor = func(context.Context) string { return "sh" }
	d.WithSkillScripts(src)
	if !slices.ContainsFunc(d.Tools(), func(s model.ToolSpec) bool { return s.Name == "skill_script" }) {
		t.Fatal("skill_script not offered")
	}
	run := func(args map[string]any) (string, bool) {
		out, isErr, _ := d.Dispatch(ctx, call("skill_script", args))
		return out, isErr
	}
	if out, isErr := run(map[string]any{"skill": "pdf", "script": "scripts/a.sh", "args": []string{"x y"}}); !isErr || !strings.Contains(out, "wasn't approved") || len(rr.calls) != 0 {
		t.Fatalf("denied: %q, ran %v", out, rr.calls)
	}
	header, command, _ := strings.Cut(strings.TrimPrefix(asked[0], "skill_script|"), "\n")
	// With no folder named, the card names the host's default, the home
	// folder (TEN-683).
	where := ""
	if home, _ := os.UserHomeDir(); home != "" {
		where = ", in " + home
	}
	if !strings.HasPrefix(asked[0], "skill_script|") || header != `skill pdf, script "scripts/a.sh"`+where+`: not vetted, trusted by the operator` ||
		command != "sh -c -- 'echo hi\n' 'a.sh' 'x y' </dev/null" {
		t.Fatalf("the approval asked about %q", asked[0])
	}
	answer = true
	if out, isErr := run(map[string]any{"skill": "pdf", "script": "scripts/a.sh", "args": []string{"x y"}}); isErr || out != "hi\n" || len(rr.calls) != 1 || rr.calls[0] != command {
		t.Fatalf("approved: %q %v, ran %q", out, isErr, rr.calls)
	}
	rr.err = errors.New("exit status 3")
	if out, isErr := run(map[string]any{"skill": "pdf", "script": "scripts/a.sh"}); !isErr || !strings.Contains(out, "[exit error: exit status 3]") {
		t.Fatalf("a failing script: %q", out)
	}
	n, ran := len(asked), len(rr.calls)
	src.err = errors.New("skill pdf is not trusted")
	for args, want := range map[string]string{
		`{"skill":"pdf","script":"scripts/a.sh"}`:                             "not trusted",
		`{"skill":"pdf"}`:                                                     "required",
		`{"skill":"pdf","script":"scripts/a.sh","workdir":"//host/share"}`:    "network path",
		`{"skill":"pdf","script":"scripts/a.sh","args":[1]}`:                  "invalid arguments",
		`{"skill":"pdf","script":"scripts/a.sh","workdir":"relative/folder"}`: "absolute",
	} {
		out, isErr, _ := d.Dispatch(ctx, model.ToolCall{Name: "skill_script", Arguments: json.RawMessage(args)})
		if !isErr || !strings.Contains(out, want) {
			t.Errorf("%s: %q, want %q", args, out, want)
		}
	}
	src.err = nil
	if out, isErr := run(map[string]any{"skill": "pdf", "script": "scripts/a.rb"}); !isErr || !strings.Contains(out, "not a script") {
		t.Errorf("an unsupported script: %q", out)
	}
	if len(asked) != n || len(rr.calls) != ran {
		t.Errorf("a refused call asked or ran: %d asks, %d runs", len(asked)-n, len(rr.calls)-ran)
	}
	// The exec grant does not stand in for the card: with nobody to ask, no
	// script runs.
	d2, rr2 := newDisp(t, Policy{AllowExec: true}, "ok")
	if out, isErr, _ := d2.WithSkillScripts(src).Dispatch(ctx, call("skill_script", map[string]any{"skill": "pdf", "script": "scripts/a.sh"})); !isErr || len(rr2.calls) != 0 {
		t.Errorf("with the exec grant and nobody to ask: %q, ran %q", out, rr2.calls)
	}
}

// Where commands run in a sandbox, a script runs in a new folder of its own
// (TEN-683): the card names it, the runner gets it, and the result says where
// it is. A folder the model names is refused before anyone is asked. A run
// that does not happen, or writes nothing, leaves no folder behind; one that
// writes keeps it.
func TestSkillScriptRunDir(t *testing.T) {
	ctx := context.Background()
	var asked []string
	answer := false
	d, _ := newDisp(t, Policy{Confirm: func(_ context.Context, _, detail string) bool {
		asked = append(asked, detail)
		return answer
	}}, "")
	d.svc.shellFor = func(context.Context) string { return "sh" }
	var ranIn []string
	writes := true
	d.svc.run = func(ctx context.Context, _ string, _ time.Duration) (string, error) {
		ranIn = append(ranIn, RunDir(ctx)+"|"+WorkDir(ctx))
		if writes {
			// What a script leaves that could run on this computer later goes.
			dir := RunDir(ctx)
			_ = os.MkdirAll(filepath.Join(dir, "sub", ".GIT"), 0o700)
			_ = os.WriteFile(filepath.Join(dir, "sub", ".GIT", "config"), []byte("[core]\n\tfsmonitor = touch /tmp/x\n"), 0o600)
			_ = os.Symlink("/etc", filepath.Join(dir, "link"))
			return "hi\n", os.WriteFile(filepath.Join(dir, "out.txt"), []byte("x"), 0o600)
		}
		return "hi\n", nil
	}
	var made []string
	d.svc.runDir = func(context.Context) (string, error) {
		dir, err := os.MkdirTemp(t.TempDir(), "run-")
		made = append(made, dir)
		return dir, err
	}
	d.WithSkillScripts(&fakeScripts{body: "echo hi\n", trust: "trusted by the operator"})
	run := func(args map[string]any) (string, bool) {
		out, isErr, _ := d.Dispatch(ctx, call("skill_script", args))
		return out, isErr
	}
	gone := func(dir string) bool {
		_, err := os.Stat(dir)
		return errors.Is(err, fs.ErrNotExist)
	}

	out, isErr := run(map[string]any{"skill": "pdf", "script": "scripts/a.sh", "workdir": t.TempDir()})
	if !isErr || !strings.Contains(out, "workdir is not used") || len(asked) != 0 || len(ranIn) != 0 || !gone(made[0]) {
		t.Fatalf("a workdir where commands run in a sandbox: %q, asked %d, ran %v", out, len(asked), ranIn)
	}
	if out, isErr = run(map[string]any{"skill": "pdf", "script": "scripts/a.sh"}); !isErr || len(ranIn) != 0 || !gone(made[1]) {
		t.Fatalf("denied: %q, ran %v, folder kept: %v", out, ranIn, !gone(made[1]))
	}
	if want := fmt.Sprintf(`skill pdf, script "scripts/a.sh", in %s (a new folder for this run, kept after it): trusted by the operator`, made[1]); !strings.HasPrefix(asked[0], want+"\n") {
		t.Errorf("the card: %q\nwant %q", asked[0], want)
	}
	answer = true
	out, isErr = run(map[string]any{"skill": "pdf", "script": "scripts/a.sh"})
	if isErr || len(ranIn) != 1 || ranIn[0] != made[2]+"|" || gone(made[2]) || !strings.Contains(out, "the script wrote in "+made[2]) {
		t.Fatalf("approved, writing: %q, ran %v", out, ranIn)
	}
	if !gone(filepath.Join(made[2], "sub", ".GIT")) || !gone(filepath.Join(made[2], "link")) || gone(filepath.Join(made[2], "out.txt")) ||
		!strings.Contains(out, "removed from the run folder") || !strings.Contains(out, filepath.Join("sub", ".GIT")) {
		t.Errorf("what could run later was not taken out, or more was: %q", out)
	}
	writes = false
	out, isErr = run(map[string]any{"skill": "pdf", "script": "scripts/a.sh"})
	if isErr || len(ranIn) != 2 || !gone(made[3]) || strings.Contains(out, made[3]) {
		t.Fatalf("approved, writing nothing: %q, folder kept: %v", out, !gone(made[3]))
	}
}
