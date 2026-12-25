package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
	"tenant/internal/secrets"
	"tenant/internal/selfupdate"
)

var childOSLog = &lineRecorder{}

func init() {
	childSystemDir = func() string { return filepath.Join(os.TempDir(), "tenant-test-no-system-child") }
	openChildOSLog = func() (func(string) error, func(), error) { return childOSLog.write, func() {}, nil }
	registerChildOSLog = func() error { return nil }
	unregisterChildOSLog = func() error { return nil }
	childPoll = 20 * time.Millisecond
	childScreen = func() desktop.Driver { return noScreen{} }
}

type lineRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *lineRecorder) write(line string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
	return nil
}

func (r *lineRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.lines)
}

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

const childWait = 45 * time.Second

type fleetMaster struct {
	t     *testing.T
	store *fleet.Store
	id    fleet.Identity
	mgr   *fleet.Manager

	allow atomic.Bool
	mu    sync.Mutex
	asked []string
}

func newFleetMaster(t *testing.T) *fleetMaster {
	t.Helper()
	dir := t.TempDir()
	id, err := fleet.MintIdentity(fleet.MasterIdentityPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	m := &fleetMaster{t: t, store: fleet.Open(dir), id: id}
	m.allow.Store(true)
	if m.mgr, err = fleet.StartManager(fleet.ManagerConfig{Store: m.store, Identity: id, Addr: "127.0.0.1:0", Role: "test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.mgr.Close() })
	if err := m.store.SetAddresses([]string{m.mgr.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *fleetMaster) code(name string) string {
	m.t.Helper()
	code, err := m.store.CreateEnrollment(m.id.Fingerprint, name, 0, "")
	if err != nil {
		m.t.Fatal(err)
	}
	return code
}

func (m *fleetMaster) confirm(name, digits string) fleet.Machine {
	m.t.Helper()
	mach, err := m.store.ByName(name)
	if err != nil {
		m.t.Fatalf("the master has no machine %s: %v", name, err)
	}
	if mach, err = m.store.Confirm(m.id.Fingerprint, mach.ID, digits); err != nil {
		m.t.Fatalf("confirm %s with %s: %v", name, digits, err)
	}
	return mach
}

func (m *fleetMaster) awaitOnline(id string, online bool) {
	m.t.Helper()
	for deadline := time.Now().Add(childWait); ; time.Sleep(10 * time.Millisecond) {
		list, err := m.mgr.Machines()
		for _, mach := range list {
			if mach.ID == id && mach.Online == online {
				return
			}
		}
		if time.Now().After(deadline) {
			m.t.Fatalf("machine %s did not become online=%v (%v): %+v", id, online, err, list)
		}
	}
}

func (m *fleetMaster) call(id, tool string, args map[string]any) (fleet.Result, error) {
	m.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		m.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return m.mgr.Call(ctx, id, fleet.Call{Tool: tool, Arguments: raw, Confirm: func(_ context.Context, action, detail string) bool {
		m.mu.Lock()
		m.asked = append(m.asked, action+"|"+detail)
		m.mu.Unlock()
		return m.allow.Load()
	}})
}

func (m *fleetMaster) ok(id, tool string, args map[string]any) fleet.Result {
	m.t.Helper()
	res, err := m.call(id, tool, args)
	if err != nil || res.IsError {
		m.t.Fatalf("%s %v = %q (error %v), %v", tool, args, res.Text, res.IsError, err)
	}
	return res
}

func (m *fleetMaster) refused(id, tool string, args map[string]any, because string) fleet.Result {
	m.t.Helper()
	res, err := m.call(id, tool, args)
	if err != nil || !res.IsError || !strings.Contains(res.Text, because) {
		m.t.Fatalf("%s %v = %q (error %v), %v; want a refusal that says %q", tool, args, res.Text, res.IsError, err, because)
	}
	return res
}

func (m *fleetMaster) askedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.asked)
}

func (m *fleetMaster) lastAsked() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.asked) == 0 {
		return ""
	}
	return m.asked[len(m.asked)-1]
}

func (m *fleetMaster) tools(id string) []string {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), childWait)
	defer cancel()
	specs, err := m.mgr.Tools(ctx, id)
	if err != nil {
		m.t.Fatalf("tools of %s: %v", id, err)
	}
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names
}

var confirmationCode = regexp.MustCompile(`confirmation code: (\d{6})`)

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func enrollChild(t *testing.T, m *fleetMaster, name string, o childInstallOpts) (dir, digits, said string) {
	t.Helper()
	childServiceSeams(t)
	(&cmdRecorder{}).install(t)
	dir = filepath.Join(realTemp(t), "child")
	if o.ceiling == "" {
		o.ceiling = "full"
	}
	if o.sandbox == "" {
		o.sandbox = "host"
	}
	var out bytes.Buffer
	if err := childInstall(context.Background(), strings.NewReader(m.code(name)+"\n"), &out, dir, o); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	found := confirmationCode.FindStringSubmatch(out.String())
	if found == nil {
		t.Fatalf("install printed no confirmation code:\n%s", out.String())
	}
	return dir, found[1], out.String()
}

func startChild(t *testing.T, dir string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- childRun(ctx, dir, quietLog, childRunOpts{}) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("the child's run loop ended with %v", err)
				}
			case <-time.After(childWait):
				t.Error("the child's run loop did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func upChild(t *testing.T, o childInstallOpts) (m *fleetMaster, dir string, mach fleet.Machine) {
	t.Helper()
	m = newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", o)
	mach = m.confirm("box", digits)
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	return m, dir, mach
}

func status(dir string) (string, error) {
	var out bytes.Buffer
	err := childStatus(context.Background(), &out, dir)
	return out.String(), err
}

func exitCode(err error) int {
	var ex exitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ex):
		return ex.code
	}
	return 1
}

func say(word string) string {
	if runtime.GOOS == "windows" {
		return "Write-Output " + word
	}
	return "echo " + word
}

func destructive() string { return say("diskpart") }

func beat(file string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`while ($true) { Add-Content -LiteralPath '%s' -Value x; Start-Sleep -Milliseconds 100 }`, file)
	}
	return fmt.Sprintf(`while true; do echo x >> '%s'; sleep 0.1; done`, file)
}

func size(file string) int64 {
	fi, err := os.Stat(file)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func awaitBeating(t *testing.T, file string) {
	t.Helper()
	for deadline := time.Now().Add(childWait); size(file) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the command never wrote %s", file)
		}
	}
}

func awaitStill(t *testing.T, file string) {
	t.Helper()
	deadline := time.Now().Add(childWait)
	for last, since := size(file), time.Now(); time.Since(since) < time.Second; time.Sleep(50 * time.Millisecond) {
		if now := size(file); now != last {
			last, since = now, time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatalf("the command writing %s is still running", file)
		}
	}
}

func TestChildInstallRefusesTheCodeAsAnArgument(t *testing.T) {
	m := newFleetMaster(t)
	code := m.code("box")
	dir := filepath.Join(t.TempDir(), "child")
	for _, args := range [][]string{
		{"install", code},
		{"install", "--dir", dir, code},
		{"install", "--dir", dir, "--ceiling", "read-only", code, "--system"},
	} {
		err := cmdChild(context.Background(), args)
		if exitCode(err) != 2 || !strings.Contains(err.Error(), "never from an argument") {
			t.Errorf("tenant child %s = %v (exit %d); want the refusal, exit 2", strings.Join(args, " "), err, exitCode(err))
		}
	}
	if exists(dir) {
		t.Errorf("a refused install left %s behind", dir)
	}
	if _, digits, _ := enrollWith(t, code, childInstallOpts{}); digits == "" {
		t.Error("the code no longer enrolls")
	}
}

func enrollWith(t *testing.T, code string, o childInstallOpts) (dir, digits string, err error) {
	t.Helper()
	childServiceSeams(t)
	(&cmdRecorder{}).install(t)
	dir = filepath.Join(realTemp(t), "child")
	if o.ceiling == "" {
		o.ceiling = "full"
	}
	if o.sandbox == "" {
		o.sandbox = "host"
	}
	var out bytes.Buffer
	err = childInstall(context.Background(), strings.NewReader(code), &out, dir, o)
	if found := confirmationCode.FindStringSubmatch(out.String()); found != nil {
		digits = found[1]
	}
	return dir, digits, err
}

func TestChildInstallRefusals(t *testing.T) {
	m := newFleetMaster(t)
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"a ceiling that is none":       {[]string{"install", "--dir", filepath.Join(t.TempDir(), "c"), "--ceiling", "root"}, "full, no-exec or read-only"},
		"--system with a directory":    {[]string{"install", "--system", "--dir", filepath.Join(t.TempDir(), "c")}, "does not take --dir"},
		"--system without elevation":   {[]string{"install", "--system"}, "needs an elevated terminal"},
		"without elevation":            {[]string{"install"}, "tenant child install needs an elevated terminal"},
		"without elevation, the way":   {[]string{"install"}, "tenant child install --dir <directory>"},
		"a sandbox this build has not": {[]string{"install", "--dir", filepath.Join(t.TempDir(), "c"), "--sandbox", "chroot"}, `--sandbox "chroot"`},
		"an argument to another verb":  {[]string{"pause", "now"}, "unexpected argument"},
		"no verb":                      {nil, "usage: tenant child"},
		"an unknown verb":              {[]string{"reinstall"}, "unknown child command"},
	} {
		fakeElevated(t, false)
		err := cmdChild(context.Background(), tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if exists(childSystemDir()) {
		t.Errorf("a refused --system install made %s", childSystemDir())
	}

	if dir, _, err := enrollWith(t, "  \n\n", childInstallOpts{}); exitCode(err) != 2 || !strings.Contains(err.Error(), "no enrollment code") || exists(dir) {
		t.Errorf("an empty standard input: %v; directory made: %v", err, exists(dir))
	}
	for name, code := range map[string]string{"not a code": "hunter2", "a peer invite": "tntpeer1_abc", "a code the master never made": forgedCode(t, m)} {
		dir, _, err := enrollWith(t, code, childInstallOpts{})
		if err == nil {
			t.Errorf("%s enrolled", name)
		}
		if exists(fleet.ChildIdentityPath(dir)) || exists(fleet.ChildPath(dir)) {
			t.Errorf("%s: the failed enrollment left a key or a child.json in %s", name, dir)
		}
	}

	code := m.code("box")
	first, digits, err := enrollWith(t, code, childInstallOpts{})
	if err != nil || digits == "" {
		t.Fatalf("the first use of a code: %v", err)
	}
	if dir, _, err := enrollWith(t, code, childInstallOpts{}); err == nil || exists(fleet.ChildPath(dir)) {
		t.Errorf("the second use of a code: %v", err)
	}
	key := mustRead(t, fleet.ChildIdentityPath(first))
	var out bytes.Buffer
	err = childInstall(context.Background(), strings.NewReader(m.code("other")), &out, first, childInstallOpts{ceiling: "full", sandbox: "host"})
	if exitCode(err) != 2 || !strings.Contains(err.Error(), "already enrolled") || !bytes.Equal(key, mustRead(t, fleet.ChildIdentityPath(first))) {
		t.Errorf("install over an enrolled machine: %v", err)
	}
}

func forgedCode(t *testing.T, m *fleetMaster) string {
	t.Helper()
	other := fleet.Open(t.TempDir())
	if err := other.SetAddresses([]string{m.mgr.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	code, err := other.CreateEnrollment(m.id.Fingerprint, "box", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChildInstallReadsTheCodeFromTheEnvironment(t *testing.T) {
	m := newFleetMaster(t)
	t.Setenv(childCodeEnv, m.code("box"))
	dir, digits, err := enrollWith(t, "", childInstallOpts{ceiling: "no-exec"})
	if err != nil || digits == "" {
		t.Fatalf("install with the code in $%s: %v", childCodeEnv, err)
	}
	if v, set := os.LookupEnv(childCodeEnv); set {
		t.Errorf("$%s is still set to %q after the install read it", childCodeEnv, v)
	}
	child, err := fleet.LoadChild(fleet.ChildPath(dir))
	if err != nil || child.Ceiling != fleet.CeilingNoExec || child.Name != "box" || child.MasterFingerprint != m.id.Fingerprint {
		t.Errorf("child.json = %+v, %v", child, err)
	}
	for _, p := range []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir)} {
		if pr := secrets.Probe(p); !pr.Exists || !pr.Protected {
			t.Errorf("%s is not owner-only: %+v", p, pr)
		}
	}
	mach, err := m.store.ByName("box")
	if err != nil || mach.State != fleet.StatePending || mach.Reported.Ceiling != "no-exec" || mach.Reported.OS != runtime.GOOS {
		t.Errorf("on the master: %+v, %v", mach, err)
	}
}

func TestChildMuxAsksForEveryCommand(t *testing.T) {
	dir := filepath.Join(realTemp(t), "child")
	var asked []string
	allow := false
	confirm := func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+"|"+detail)
		return allow
	}
	current := func() (fleet.Child, error) { return fleet.Child{Sandbox: "host", Ceiling: fleet.CeilingFull}, nil }
	mux, _ := buildChildMux(context.Background(), dir, confirm, current, quietLog)
	defer mux.Close()

	var names []string
	for _, spec := range mux.All() {
		names = append(names, spec.Name)
	}
	for _, want := range []string{"os_sysinfo", "os_read_file", "os_list_dir", "os_processes", "os_write_file", "os_edit_file", "os_exec", "os_process", "web_navigate", "web_search"} {
		if !slices.Contains(names, want) {
			t.Errorf("a child does not serve %s", want)
		}
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "os_") && !strings.HasPrefix(name, "web_") {
			t.Errorf("a child with no config.json serves %s", name)
		}
	}

	for _, command := range []string{say("hello"), "ls", "git status", "cat /etc/hostname", "Get-ChildItem"} {
		if !osys.ReadOnly(command) {
			t.Fatalf("%q is not a command the classifier calls read-only; pick another", command)
		}
		asked = nil
		args, _ := json.Marshal(map[string]string{"command": command})
		out, failed, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_exec", Arguments: args})
		if err != nil || !failed || !strings.Contains(out, "wasn't approved") {
			t.Errorf("%q, denied: %q, failed %v, %v", command, out, failed, err)
		}
		if len(asked) != 1 || asked[0] != "os_exec|"+command {
			t.Errorf("%q: asked %q, want one approval for the command", command, asked)
		}
	}
	allow, asked = true, nil
	args, _ := json.Marshal(map[string]string{"command": say("hello-from-the-mux")})
	if out, failed, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_exec", Arguments: args}); err != nil || failed || !strings.Contains(out, "hello-from-the-mux") {
		t.Errorf("approved: %q, failed %v, %v", out, failed, err)
	}
	if len(asked) != 1 {
		t.Errorf("approved: asked %q", asked)
	}
	allow, asked = false, nil
	for _, command := range []string{"tenant child uninstall --dir " + filepath.Join(t.TempDir(), "no-child-here"), destructive()} {
		if d, _ := osys.Classify(command); !d {
			t.Fatalf("%q is not flagged destructive", command)
		}
		args, _ = json.Marshal(map[string]string{"command": command})
		if out, failed, _ := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_exec", Arguments: args}); !failed {
			t.Fatalf("a destructive command that was not approved: %q", out)
		}
	}
	args, _ = json.Marshal(map[string]string{"path": filepath.Join(realTemp(t), "new.txt"), "content": "x"})
	if out, failed, _ := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_write_file", Arguments: args}); !failed {
		t.Errorf("a write that was not approved: %q", out)
	}
	if len(asked) != 3 || !strings.HasPrefix(asked[0], "os_exec_dangerous|tenant child uninstall") ||
		!strings.HasPrefix(asked[1], "os_exec_dangerous|") || !strings.HasPrefix(asked[2], "os_write|") {
		t.Errorf("asked %q, want os_exec_dangerous twice and then os_write", asked)
	}
}

func TestChildRunsCommand(t *testing.T) {
	for action, runs := range map[string]bool{
		"os_exec": true, "os_exec_dangerous": true, actionExecUnsandboxed: true,
		"mcp:files:write_file": true, "something_new": true, "": true,
		"os_write": false, "os_append": false, "os_edit": false, "os_mkdir": false, "os_write_outside": false,
		"web_interact": false, "web_transact": false, "sql_ddl": false, "wiki_save": false, "imessage_send": false,
	} {
		if got := childRunsCommand(action); got != runs {
			t.Errorf("childRunsCommand(%q) = %v, want %v", action, got, runs)
		}
	}
}

func TestChildServesWhatItsConfigConfigures(t *testing.T) {
	dir := filepath.Join(realTemp(t), "child")
	notes := filepath.Join(realTemp(t), "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "a.md"), []byte("# A note\n\nabout the fleet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{
		"skills": map[string]any{
			"sql":      map[string]any{"enabled": true, "settings": map[string]string{"db": filepath.Join(realTemp(t), "data.db")}},
			"wiki":     map[string]any{"enabled": true, "settings": map[string]string{"dir": notes}},
			"github":   map[string]any{"enabled": true, "settings": map[string]string{"repo": "a/b"}},
			"imessage": map[string]any{"enabled": false},
		},
		"mcp_servers": []map[string]any{{"name": "broken", "command": []string{filepath.Join(dir, "no-such-server")}, "sandbox": "host"}},
		"mcp_remotes": []string{"https://mcp.example.invalid/sse"},
	})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launchConfigPath(dir), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	confirm := func(context.Context, string, string) bool { return false }
	current := func() (fleet.Child, error) { return fleet.Child{Sandbox: "host", Ceiling: fleet.CeilingFull}, nil }
	mux, _ := buildChildMux(context.Background(), dir, confirm, current, quietLog)
	defer mux.Close()
	var names []string
	for _, spec := range mux.All() {
		names = append(names, spec.Name)
	}
	for _, want := range []string{"sql_schema", "sql_query", "wiki_list", "wiki_read", "wiki_save", "os_exec"} {
		if !slices.Contains(names, want) {
			t.Errorf("configured, and not served: %s (serving %v)", want, names)
		}
	}
	for _, name := range names {
		for _, never := range []string{"github", "imessage", "mcp", "memory", "fleet", "ui_", "peer", "cron"} {
			if strings.HasPrefix(name, never) {
				t.Errorf("a child serves %s", name)
			}
		}
	}
	args, _ := json.Marshal(map[string]string{"sql": "CREATE TABLE t (x)"})
	if out, failed, _ := mux.Dispatch(context.Background(), model.ToolCall{Name: "sql_exec", Arguments: args}); !failed {
		t.Errorf("DDL that was not approved ran: %q", out)
	}
	if out, failed, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "wiki_list", Arguments: json.RawMessage(`{}`)}); err != nil || failed || !strings.Contains(out, "a.md") {
		t.Errorf("wiki_list = %q, failed %v, %v", out, failed, err)
	}
}

func TestChildFileBoundaryLists(t *testing.T) {
	none := func(string) string { return "" }
	if got := machineSecrets("windows", none); !slices.Contains(got, `C:\Windows\System32\config`) || !slices.Contains(got, `C:\ProgramData\ssh\ssh_host_*_key`) {
		t.Errorf("windows, default folders: %v", got)
	}
	moved := func(k string) string {
		return map[string]string{"SystemRoot": `D:\WinNT`, "ProgramData": `E:\PD`, "SystemDrive": "D:"}[k]
	}
	if got := machineSecrets("windows", moved); !slices.Contains(got, `D:\WinNT\System32\config`) || !slices.Contains(got, `E:\PD\Microsoft\Crypto`) || !slices.Contains(got, `D:\pagefile.sys`) {
		t.Errorf("windows, moved folders: %v", got)
	}
	if got := machineSecrets("linux", none); !slices.Contains(got, "/etc/shadow") || !slices.Contains(got, "/etc/ssh/ssh_host_*_key") {
		t.Errorf("linux: %v", got)
	}
	if got := machineSecrets("darwin", none); !slices.Contains(got, "/etc/master.passwd") {
		t.Errorf("darwin: %v", got)
	}
	child := childRoots(filepath.Join(t.TempDir(), "child"), nil, nil)
	for _, root := range sandbox.MachineSecretRoots() {
		if err := child.Check(filepath.Join(root, "x"), false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
			t.Errorf("a machine's file tools may read %s: %v", root, err)
		}
	}
	if err := child.Check("/.vol/1/2", false); runtime.GOOS != "windows" && (err == nil || !strings.Contains(err.Error(), "hard boundary")) {
		t.Errorf("a machine's file tools take a path by inode number: %v", err)
	}
	if got := childDenyRoots("linux"); !slices.Contains(got, "/proc") || !slices.Contains(got, "/dev") {
		t.Errorf("linux deny: %v", got)
	}
	if !slices.Contains(accountHomes("linux", none, ""), "/root") || !slices.Contains(accountHomes("darwin", none, ""), "/var/root") {
		t.Error("root's own home is not among the homes")
	}
	home, _ := os.UserHomeDir()
	if got := accountHomes(runtime.GOOS, os.Getenv, ""); !slices.Contains(got, home) {
		t.Errorf("this account's home %s is not among %v", home, got)
	}
	if got := machineSecrets("linux", none); !slices.Contains(got, "/var/lib/docker/containers") || !slices.Contains(got, "/var/lib/docker/swarm") {
		t.Errorf("linux, docker: %v", got)
	}
	if got := machineSecrets("windows", moved); !slices.Contains(got, `E:\PD\docker\containers`) || !slices.Contains(got, `E:\PD\docker\swarm`) {
		t.Errorf("windows, docker: %v", got)
	}

	for p, device := range map[string]bool{
		`\\.\PhysicalDrive0`: true, `//./C:`: true, `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy1\Windows\System32\config\SAM`: true,
		`\\?\C:\Users\x\file.txt`: true, `\\localhost\C$\Windows\System32\config\SAM`: true, `  \\server\share\f`: true,
		`C:\Users\x\file.txt`: false, `D:\data`: false, `notes.txt`: false, `..\x`: false,
	} {
		if got := notAFilePath("windows", p, p); got != device {
			t.Errorf("notAFilePath(windows, %q) = %v, want %v", p, got, device)
		}
		if notAFilePath("linux", p, p) {
			t.Errorf("notAFilePath(linux, %q): a rule for Windows was applied elsewhere", p)
		}
	}
	if !notAFilePath("windows", `C:\link`, `\\?\GLOBALROOT\Device\HarddiskVolume9\x`) {
		t.Error("a link that resolves into a volume's object name passed")
	}

	dir := filepath.Join(realTemp(t), "child")
	roots := childRoots(dir, nil, []string{"/operator/vault"})
	if len(roots.Write) != 0 || !slices.Contains(roots.Secret, dir) || !slices.Contains(roots.Secret, "/operator/vault") ||
		!slices.Contains(roots.Protect, exePath()) || !slices.Contains(roots.Protect, childStageDir(resolvedPath(exePath()))) || !slices.Contains(roots.Secret, filepath.Join(home, ".ssh")) {
		t.Errorf("roots: %d write roots; protect %v", len(roots.Write), roots.Protect)
	}
}

func TestChildSecretsCoverAHomeOutsideTheUsualParents(t *testing.T) {
	home := filepath.Join(realTemp(t), "var", "lib", "jenkins")
	key, history, plain := filepath.Join(home, ".ssh", "id_rsa"), filepath.Join(home, ".bash_history"), filepath.Join(home, "notes.txt")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{key, history, plain} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	account := map[string]string{"windows": home, "darwin": "jenkins                 " + home}[runtime.GOOS]
	if account == "" {
		account = "jenkins:x:112:118:Jenkins,,,:" + home + ":/bin/bash"
	}
	real := accountDatabase
	accountDatabase = func() string { return account + "\n" }
	t.Cleanup(func() { accountDatabase = real })

	roots := childRoots(filepath.Join(realTemp(t), "child"), nil, nil)
	for _, p := range []string{key, history} {
		if err := roots.Check(p, false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
			t.Errorf("a read of %s: %v, want it refused as a secret", p, err)
		}
	}
	if err := roots.Check(plain, false); err != nil {
		t.Errorf("a read of %s, which is no secret: %v", plain, err)
	}
}

func TestAccountDatabaseHomes(t *testing.T) {
	for _, c := range []struct {
		name, goos, db string
		want           []string
	}{
		{"passwd", "linux", strings.Join([]string{
			"root:x:0:0:root:/root:/bin/bash",
			"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin",
			"systemd-network:x:998:998:systemd Network Management:/:/usr/sbin/nologin",
			"_apt:x:42:65534::/nonexistent:/usr/sbin/nologin",
			"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin",
			"void:x:500:500::/dev/null:/bin/false",
			"empty:x:501:501:::/bin/false",
			"relative:x:502:502::srv/app:/bin/false",
			"jenkins:x:112:118:Jenkins,,,:/var/lib/jenkins:/bin/bash",
			"postgres:x:113:120:PostgreSQL administrator,,,:/var/lib/postgresql/:/bin/bash",
			"git:x:114:121::/srv//git:/usr/bin/git-shell",
			"app:x:1001:1001::/opt/app:/bin/sh",
			"alice:x:1000:1000:Alice:/home/alice:/bin/bash",
			"# a comment: with: colons: in: /it:",
			"+::::::",
			"short:x:1:1",
			"",
		}, "\n"), []string{"/root", "/usr/sbin", "/var/lib/jenkins", "/var/lib/postgresql", "/srv/git", "/opt/app", "/home/alice"}},
		{"passwd with CRLF", "linux", "git:x:114:121::/srv/git:/bin/sh\r\n", []string{"/srv/git"}},
		{"another unix reads passwd too", "freebsd", "www:*:80:80:World Wide Web Owner:/usr/local/www:/usr/sbin/nologin\n", []string{"/usr/local/www"}},
		{"dscl", "darwin", strings.Join([]string{
			"_www                    /Library/WebServer",
			"_postgres               /var/empty",
			"daemon                  /var/root",
			"nobody                  /var/empty",
			"root                    /var/root",
			"dylan                   /Users/dylan",
			"jenkins                 /Users/Shared/Jenkins",
			"moved\t/Volumes/Data/Home Folders/John Smith/",
			"slash                   /",
			"void                    /dev/null",
			"nohome",
			"",
		}, "\n"), []string{"/Library/WebServer", "/var/empty", "/var/root", "/var/empty", "/var/root", "/Users/dylan", "/Users/Shared/Jenkins", "/Volumes/Data/Home Folders/John Smith"}},
		{"profile list", "windows", strings.Join([]string{
			`C:\Windows\system32\config\systemprofile`,
			`C:\Windows\ServiceProfiles\LocalService`,
			`C:\Users\Dylan`,
			`D:\Profiles\svc-build\`,
			`E:/Homes/jenkins`,
			`%SystemDrive%\Users\unexpanded`,
			`\\fileserver\profiles\roaming`,
			`D:\`,
			`D:`,
			`relative\folder`,
			``,
		}, "\r\n"), []string{`C:\Windows\system32\config\systemprofile`, `C:\Windows\ServiceProfiles\LocalService`, `C:\Users\Dylan`, `D:\Profiles\svc-build`, `E:\Homes\jenkins`}},
		{"nothing", "linux", "", nil},
	} {
		if got := databaseHomes(c.goos, c.db); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}

	none := func(string) string { return "" }
	got := accountHomes("linux", none, "root:x:0:0::/root:/bin/sh\njenkins:x:112:118::/var/lib/jenkins:/bin/bash\nsys:x:3:3::/:/bin/false\n")
	if !slices.Contains(got, "/var/lib/jenkins") || slices.Contains(got, "/") || len(got) != len(slices.Compact(slices.Clone(got))) ||
		len(slices.DeleteFunc(slices.Clone(got), func(h string) bool { return h != "/root" })) != 1 {
		t.Errorf("linux homes with a database: %q", got)
	}
	if got := accountHomes("darwin", none, "jenkins   /Users/Shared/Jenkins\n"); !slices.Contains(got, "/Users/Shared/Jenkins") || !slices.Contains(got, "/var/root") {
		t.Errorf("darwin homes with a database: %q", got)
	}
	if got := accountHomes("windows", none, `D:\Profiles\svc-build`+"\n"); !slices.Contains(got, `D:\Profiles\svc-build`) {
		t.Errorf("windows homes with a database: %q", got)
	}
}

func TestAccountDatabaseIsKeptBetweenReadings(t *testing.T) {
	readings := []string{
		"jenkins:x:112:118::/var/lib/jenkins:/bin/bash\ngit:x:114:121::/srv/git:/bin/sh\n",
		" \n",
		"app:x:1001:1001::/opt/app:/bin/sh\n",
	}
	now, reads := time.Unix(1_000_000, 0), 0
	db := &accountDB{keep: 5 * time.Second, now: func() time.Time { return now },
		read: func() string { reads++; return readings[reads-1] }}
	none := func(string) string { return "" }
	check := func(when string, wantReads int, in []string, out ...string) {
		t.Helper()
		homes := accountHomes("linux", none, db.get())
		for _, h := range in {
			if !slices.Contains(homes, h) {
				t.Errorf("%s: %s is not among the homes %q", when, h, homes)
			}
		}
		for _, h := range out {
			if slices.Contains(homes, h) {
				t.Errorf("%s: %s is still among the homes %q", when, h, homes)
			}
		}
		if reads != wantReads {
			t.Errorf("%s: the database was read %d times, want %d", when, reads, wantReads)
		}
	}
	both := []string{"/var/lib/jenkins", "/srv/git"}
	check("the first call", 1, both)
	now = now.Add(4 * time.Second)
	check("four seconds later", 1, both)
	now = now.Add(time.Second)
	check("an empty reading", 2, both)
	now = now.Add(4 * time.Second)
	check("soon after the empty reading", 2, both)
	now = now.Add(time.Second)
	check("the next reading that holds accounts", 3, []string{"/opt/app"}, both...)

	empty := &accountDB{keep: 5 * time.Second, now: func() time.Time { return now }, read: func() string { reads++; return "" }}
	if got := empty.get() + empty.get(); got != "" || reads != 4 {
		t.Errorf("an empty database: %q after %d readings, want none after 4", got, reads)
	}
	now = now.Add(5 * time.Second)
	if got := empty.get(); got != "" || reads != 5 {
		t.Errorf("an empty database, five seconds on: %q after %d readings, want none after 5", got, reads)
	}
}

func TestAccountDatabaseOfThisMachine(t *testing.T) {
	want := map[string]string{"linux": "/root", "darwin": "/var/root",
		"windows": os.Getenv("SystemRoot") + `\system32\config\systemprofile`}[runtime.GOOS]
	if want == "" {
		t.Skip("no account is known to be on every " + runtime.GOOS + " machine")
	}
	db := readAccountDatabase()
	got := databaseHomes(runtime.GOOS, db)
	if !slices.ContainsFunc(got, func(h string) bool { return strings.EqualFold(h, want) }) {
		t.Errorf("%s is not among the homes %q read from this machine's account database:\n%s", want, got, db)
	}
}

func TestChildWaitsForConfirmation(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, said := enrollChild(t, m, "box", childInstallOpts{})
	if !strings.Contains(said, "Enrolled as box") || !strings.Contains(said, "tenant fleet confirm box") || !strings.Contains(said, "Installed") {
		t.Errorf("install said:\n%s", said)
	}
	if out, err := status(dir); exitCode(err) != 3 || !strings.Contains(out, "not started yet") || !strings.Contains(out, "ceiling:  full") {
		t.Errorf("status before the service ran (exit %d):\n%s", exitCode(err), out)
	}
	stop := startChild(t, dir)
	awaitStatus(t, dir, "waiting for confirmation", 3)
	if out, _ := status(dir); !strings.Contains(out, "type "+digits+" on the master (tenant fleet confirm box)") {
		t.Errorf("waiting, and the six digits %s are not shown again:\n%s", digits, out)
	}
	if _, err := m.store.Confirm(m.id.Fingerprint, mustMachine(t, m, "box").ID, wrongDigits(digits)); err == nil {
		t.Fatal("the master took the wrong digits")
	}
	mach := m.confirm("box", digits)
	m.awaitOnline(mach.ID, true)
	out := awaitStatus(t, dir, "connected to the master at "+m.mgr.Addr().String(), 0)
	if !strings.Contains(out, "machine:  box ("+mach.ID+")") {
		t.Errorf("status:\n%s", out)
	}
	if err := m.store.Revoke(mach.ID); err != nil {
		t.Fatal(err)
	}
	awaitStatus(t, dir, "the master rejected this machine: it is revoked", 3)
	stop()
	stop2 := startChild(t, dir)
	time.Sleep(300 * time.Millisecond)
	stop2()
	if out, _ := status(dir); !strings.Contains(out, "it is revoked") {
		t.Errorf("after a restart of a revoked child:\n%s", out)
	}
}

func mustMachine(t *testing.T, m *fleetMaster, name string) fleet.Machine {
	t.Helper()
	mach, err := m.store.ByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return mach
}

func wrongDigits(digits string) string {
	if digits[0] == '9' {
		return "0" + digits[1:]
	}
	return "9" + digits[1:]
}

func awaitStatus(t *testing.T, dir, want string, code int) string {
	t.Helper()
	for deadline := time.Now().Add(childWait); ; time.Sleep(20 * time.Millisecond) {
		out, err := status(dir)
		if strings.Contains(out, want) && exitCode(err) == code {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never said %q with exit %d; it says (exit %d, %v):\n%s", want, code, exitCode(err), err, out)
		}
	}
}

func TestChildStatusWords(t *testing.T) {
	if _, err := status(filepath.Join(t.TempDir(), "nothing")); err == nil || !strings.Contains(err.Error(), "no child is enrolled here") {
		t.Errorf("status with no child: %v", err)
	}
	m := newFleetMaster(t)
	dir, _, _ := enrollChild(t, m, "box", childInstallOpts{ceiling: "read-only"})
	child, err := fleet.LoadChild(fleet.ChildPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	held, err := fleet.OpenAudit(dir, nil)
	if err != nil || held.Ready() != nil {
		t.Fatal(err)
	}
	cert := strings.Repeat("ab", 48)
	for _, tc := range []struct {
		st   fleet.ChildStatus
		want string
	}{
		{fleet.ChildStatus{State: fleet.LinkWaiting, Certificate: cert}, "waiting for confirmation since 2026-11-18 12:00:00: type " + fleet.ConfirmCode(child.MasterFingerprint, cert) + " on the master"},
		{fleet.ChildStatus{State: fleet.LinkPaused}, "paused on the master"},
		{fleet.ChildStatus{State: fleet.LinkRejected, Detail: "x"}, "the master rejected this machine (since"},
		{fleet.ChildStatus{State: fleet.LinkRevoked}, "the master rejected this machine: it is revoked"},
		{fleet.ChildStatus{State: fleet.LinkOffline, Detail: "10.0.0.1:7443: connection refused"}, "offline since 2026-11-18 12:00:00, trying again: 10.0.0.1:7443: connection refused"},
		{fleet.ChildStatus{State: fleet.LinkOffline}, "trying again: the master could not be reached"},
	} {
		tc.st.Since = time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
		b, _ := json.Marshal(tc.st)
		if err := os.WriteFile(fleet.ChildStatusPath(dir), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := status(dir); exitCode(err) != 3 || !strings.Contains(out, tc.want) || !strings.Contains(out, "ceiling:  read-only") {
			t.Errorf("%s (exit %d):\n%s\nwant %q", tc.st.State, exitCode(err), out, tc.want)
		}
	}
	_ = held.Close()
	if out, _ := status(dir); !strings.Contains(out, "not running: no child process holds this directory (it last recorded \"offline\"") {
		t.Errorf("not running:\n%s", out)
	}
	var said bytes.Buffer
	if err := childPause(&said, dir, true); err != nil || !fleet.Paused(dir) || !strings.Contains(said.String(), "Paused") {
		t.Fatalf("pause: %v, %q", err, said.String())
	}
	if out, err := status(dir); exitCode(err) != 3 || !strings.Contains(out, "paused on this machine") {
		t.Errorf("paused:\n%s", out)
	}
	if err := childPause(&said, dir, false); err != nil || fleet.Paused(dir) {
		t.Fatalf("resume: %v", err)
	}
	if err := os.WriteFile(fleet.ChildPath(dir), bytes.Replace(mustRead(t, fleet.ChildPath(dir)), []byte(`"read-only"`), []byte(`"anything"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := status(dir); err == nil || !strings.Contains(err.Error(), "serves nothing") {
		t.Errorf("status on an invalid child.json: %v", err)
	}
	if err := childPause(&said, filepath.Join(t.TempDir(), "nothing"), true); err == nil {
		t.Error("paused a child that is not there")
	}
}

func TestChildEndToEnd(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	work := realTemp(t)
	id := mach.ID

	names := m.tools(id)
	for _, want := range []string{"os_read_file", "os_exec", "os_process", "os_write_file", "web_navigate"} {
		if !slices.Contains(names, want) {
			t.Errorf("the child does not serve %s", want)
		}
	}
	for _, name := range names {
		for _, never := range []string{"fleet_", "memory_", "ui_", "peer", "cron", "team", "helper", "research", "goal", "github", "gsuite", "discord"} {
			if strings.HasPrefix(name, never) {
				t.Errorf("the child serves %s", name)
			}
		}
	}

	note := filepath.Join(work, "note.txt")
	if err := os.WriteFile(note, []byte("the note's own words\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := m.ok(id, "os_read_file", map[string]any{"path": note})
	if !strings.Contains(res.Text, "the note's own words") || m.askedCount() != 0 {
		t.Errorf("read = %q; approvals asked: %d", res.Text, m.askedCount())
	}
	if sum, err := fleet.VerifyAudit(dir); err != nil || sum.Records != 2 || sum.LastHash != res.Audit || len(res.Audit) != 64 {
		t.Errorf("audit after one call: %+v, %v; the result carries %q", sum, err, res.Audit)
	}

	marker := filepath.Join(work, "ran.txt")
	m.allow.Store(false)
	m.refused(id, "os_exec", map[string]any{"command": beat(marker)}, "wasn't approved")
	if m.askedCount() != 1 || !strings.HasPrefix(m.lastAsked(), "os_exec|") {
		t.Errorf("asked: %q", m.lastAsked())
	}
	m.refused(id, "os_exec", map[string]any{"command": say("x")}, "wasn't approved")
	if m.askedCount() != 2 || m.lastAsked() != "os_exec|"+say("x") {
		t.Errorf("a command the classifier calls read-only: asked %q", m.lastAsked())
	}
	time.Sleep(300 * time.Millisecond)
	if exists(marker) {
		t.Error("a denied command ran")
	}
	m.allow.Store(true)
	if res := m.ok(id, "os_exec", map[string]any{"command": say("hello-from-the-child")}); !strings.Contains(res.Text, "hello-from-the-child") {
		t.Errorf("exec = %q", res.Text)
	}

	target := filepath.Join(work, "made", "by-the-master.txt")
	before := m.askedCount()
	m.ok(id, "os_write_file", map[string]any{"path": target, "content": "written"})
	if got := string(mustRead(t, target)); got != "written" || m.askedCount() != before+1 || !strings.HasPrefix(m.lastAsked(), "os_write|") {
		t.Errorf("write: file %q, asked %q", got, m.lastAsked())
	}

	back, front := filepath.Join(work, "back.txt"), filepath.Join(work, "front.txt")
	if res := m.ok(id, "os_exec", map[string]any{"command": beat(back), "background": true}); !strings.Contains(res.Text, "in the background") {
		t.Errorf("background = %q", res.Text)
	}
	awaitBeating(t, back)
	if res := m.ok(id, "os_process", map[string]any{"action": "list"}); !strings.Contains(res.Text, "running") {
		t.Errorf("os_process list = %q", res.Text)
	}
	running := make(chan error, 1)
	go func() {
		_, err := m.call(id, "os_exec", map[string]any{"command": beat(front), "timeout": 600})
		running <- err
	}()
	awaitBeating(t, front)

	var said bytes.Buffer
	if err := cmdChild(context.Background(), []string{"pause", "--dir", dir}); err != nil {
		t.Fatal(err)
	}
	m.awaitOnline(id, false)
	select {
	case err := <-running:
		if err == nil {
			t.Error("the call that was running when the machine was paused came back as if it had finished")
		}
	case <-time.After(childWait):
		t.Fatal("the call that was running when the machine was paused never returned")
	}
	awaitStill(t, front)
	awaitStill(t, back)
	if out, err := status(dir); exitCode(err) != 3 || !strings.Contains(out, "paused on this machine") {
		t.Errorf("status while paused:\n%s", out)
	}
	if _, err := m.call(id, "os_read_file", map[string]any{"path": note}); !errors.Is(err, fleet.ErrOffline) {
		t.Errorf("a call to a paused machine: %v, want offline", err)
	}

	if err := childPause(&said, dir, false); err != nil {
		t.Fatal(err)
	}
	m.awaitOnline(id, true)
	if res := m.ok(id, "os_process", map[string]any{"action": "list"}); strings.Contains(res.Text, "running") {
		t.Errorf("after pause and resume a background command is still listed as running: %q", res.Text)
	}
	awaitStatus(t, dir, "connected to the master", 0)

	last := m.ok(id, "os_sysinfo", nil)
	sum, err := fleet.VerifyAudit(dir)
	if err != nil || sum.Records < 16 || sum.Records%2 != 0 || sum.LastHash != last.Audit {
		t.Errorf("audit: %+v, %v; the last result carries %s", sum, err, last.Audit)
	}
	var out bytes.Buffer
	if err := childAudit(&out, dir); err != nil || !strings.Contains(out.String(), "chain holds") {
		t.Errorf("tenant child audit: %v\n%s", err, out.String())
	}
	lines := childOSLog.all()
	if len(lines) < sum.Records || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, "sha256="+last.Audit) }) {
		t.Errorf("%d lines for the system log, %d records; none for the last record", len(lines), sum.Records)
	}
	for _, l := range lines {
		if strings.Contains(l, "hello-from-the-child") || strings.Contains(l, work) {
			t.Errorf("the system log line carries what a tool was given: %q", l)
		}
	}
	for where, known := range map[string][]string{
		dir:                 {"child.json", "child.json.lock", "child-identity.pem", "child-link.json", "child-jobs.json", "child-paused", "child-access.json", "child-access-ask", "audit", "memory"},
		fleet.AuditDir(dir): {"audit.jsonl", "audit.lock"},
		childDataDir(dir):   {"proc", "screenshots", "wiki", "mcp", "logs"},
	} {
		entries, err := os.ReadDir(where)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !slices.Contains(known, e.Name()) {
				t.Errorf("the child left %s in %s; the files a child creates are a list the documentation gives", e.Name(), where)
			}
		}
	}

	logFile := filepath.Join(fleet.AuditDir(dir), "audit.jsonl")
	if err := os.WriteFile(logFile, bytes.Replace(mustRead(t, logFile), []byte("hello-from-the-child"), []byte("nothing-to-see-here!"), 1), 0o600); err == nil {
		if err := childAudit(&out, dir); err == nil {
			t.Error("a changed audit log verifies")
		}
	}
}

func TestChildCeilingOnDisk(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	id := mach.ID
	work := realTemp(t)
	note := filepath.Join(work, "note.txt")
	if err := os.WriteFile(note, []byte("readable"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := func(edit func(*fleet.Child)) {
		t.Helper()
		if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error { edit(c); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	m.ok(id, "os_exec", map[string]any{"command": say("full")})
	asked := m.askedCount()

	set(func(c *fleet.Child) { c.Ceiling = fleet.CeilingReadOnly })
	m.refused(id, "os_exec", map[string]any{"command": say("ro")}, "os_exec (ceiling read-only)")
	m.refused(id, "os_exec", map[string]any{"command": destructive()}, "os_exec_dangerous (ceiling read-only)")
	m.refused(id, "os_write_file", map[string]any{"path": filepath.Join(work, "w.txt"), "content": "x"}, "os_write (ceiling read-only)")
	m.refused(id, "os_make_dir", map[string]any{"path": filepath.Join(work, "d")}, "os_mkdir (ceiling read-only)")
	m.refused(id, "os_process", map[string]any{"action": "kill", "id": "abc123"}, "ceiling read-only")
	m.ok(id, "os_read_file", map[string]any{"path": note})
	m.ok(id, "os_list_dir", map[string]any{"path": work})
	if m.askedCount() != asked || exists(filepath.Join(work, "w.txt")) || exists(filepath.Join(work, "d")) {
		t.Errorf("under read-only the master was asked %d times, or something was written", m.askedCount()-asked)
	}

	set(func(c *fleet.Child) { c.Ceiling = fleet.CeilingNoExec })
	m.refused(id, "os_exec", map[string]any{"command": say("ne")}, "os_exec (ceiling no-exec)")
	if m.askedCount() != asked {
		t.Error("under no-exec the master was asked about a command")
	}
	m.ok(id, "os_write_file", map[string]any{"path": filepath.Join(work, "w.txt"), "content": "x"})
	if m.askedCount() != asked+1 {
		t.Error("under no-exec a write did not ask the master")
	}

	set(func(c *fleet.Child) { c.Ceiling, c.Tools = fleet.CeilingFull, []string{"os_read_file", "os_sysinfo"} })
	if got := m.tools(id); !slices.Equal(got, []string{"os_sysinfo", "os_read_file"}) && !slices.Equal(got, []string{"os_read_file", "os_sysinfo"}) {
		t.Errorf("served with a tools list: %v", got)
	}
	m.refused(id, "os_list_dir", map[string]any{"path": work}, "does not serve os_list_dir")
	m.refused(id, "os_exec", map[string]any{"command": say("x")}, "does not serve os_exec")
	m.ok(id, "os_read_file", map[string]any{"path": note})

	raw := mustRead(t, fleet.ChildPath(dir))
	for name, bad := range map[string][]byte{
		"a ceiling that is none": bytes.Replace(raw, []byte(`"ceiling": "full"`), []byte(`"ceiling": "unlimited"`), 1),
		"an unknown key":         bytes.Replace(raw, []byte(`"ceiling": "full"`), []byte(`"ceiling": "full", "allow_exec": true`), 1),
		"not JSON":               []byte("ceiling = full\n"),
		"empty":                  {},
	} {
		if err := os.WriteFile(fleet.ChildPath(dir), bad, 0o600); err != nil {
			t.Fatal(err)
		}
		m.refused(id, "os_read_file", map[string]any{"path": note}, "child.json cannot be read")
		if got := m.tools(id); len(got) != 0 {
			t.Errorf("%s: the child lists %v", name, got)
		}
	}
	if err := os.WriteFile(fleet.ChildPath(dir), bytes.Replace(raw, []byte(`"os_sysinfo"`), []byte(`"os_list_dir"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	m.ok(id, "os_list_dir", map[string]any{"path": work})
}

func TestChildSecretList(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	id := mach.ID
	work := realTemp(t)
	vault := filepath.Join(work, "vault")
	if err := os.MkdirAll(filepath.Join(vault, "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret, deep := filepath.Join(vault, "key.pem"), filepath.Join(vault, "deep", "token.json")
	for _, p := range []string{secret, deep} {
		if err := os.WriteFile(p, []byte("-----BEGIN THE SECRET-----\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.ok(id, "os_read_file", map[string]any{"path": secret})
	if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error { c.SecretPaths = []string{vault}; return nil }); err != nil {
		t.Fatal(err)
	}
	asked := m.askedCount()
	other := filepath.Join(work, "elsewhere")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	ways := map[string]string{"by its path": secret, "a file deeper in": deep,
		"with dots": work + string(filepath.Separator) + filepath.Join("elsewhere", "..", "vault", "deep", "token.json")}
	if err := os.Link(secret, filepath.Join(other, "hard.pem")); err == nil {
		ways["through a hard link"] = filepath.Join(other, "hard.pem")
	}
	if err := os.Symlink(secret, filepath.Join(other, "soft.pem")); err == nil {
		ways["through a symlink to the file"] = filepath.Join(other, "soft.pem")
	}
	if err := os.Symlink(vault, filepath.Join(other, "door")); err == nil {
		ways["through a symlink to its folder"] = filepath.Join(other, "door", "deep", "token.json")
	} else if runtime.GOOS != "windows" {
		t.Fatalf("no symlink here: %v", err)
	}
	for how, path := range ways {
		res, err := m.call(id, "os_read_file", map[string]any{"path": path})
		if err != nil || !res.IsError || !strings.Contains(res.Text, "holds secrets") || strings.Contains(res.Text, "BEGIN THE SECRET") {
			t.Errorf("the secret read %s (%s): %q, %v", how, path, res.Text, err)
		}
	}
	m.refused(id, "os_write_file", map[string]any{"path": filepath.Join(vault, "new.txt"), "content": "x"}, "holds secrets")
	m.refused(id, "os_list_dir", map[string]any{"path": vault}, "holds secrets")

	own := []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir), fleet.ChildStatusPath(dir), fleet.ChildJobsPath(dir),
		filepath.Join(fleet.AuditDir(dir), "audit.jsonl"), launchConfigPath(dir), fleet.AccessPath(dir), fleet.AccessAskPath(dir)}
	for _, p := range own {
		m.refused(id, "os_read_file", map[string]any{"path": p}, "holds secrets")
		m.refused(id, "os_write_file", map[string]any{"path": p, "content": "{}"}, "holds secrets")
	}
	m.refused(id, "os_write_file", map[string]any{"path": fleet.PausedPath(dir), "content": "x"}, "holds secrets")
	if exe := exePath(); exe != "" {
		m.refused(id, "os_write_file", map[string]any{"path": exe, "content": "x"}, "protected file")
	}
	if runtime.GOOS == "windows" {
		m.refused(id, "os_read_file", map[string]any{"path": `\\.\PhysicalDrive0`}, "names a device")
		m.refused(id, "os_read_file", map[string]any{"path": `\\localhost\C$\Windows\win.ini`}, "names a device")
	} else {
		device, passwords := "/proc/self/environ", "/etc/shadow"
		if runtime.GOOS == "darwin" {
			device, passwords = "/dev/disk0", "/etc/master.passwd"
		}
		m.refused(id, "os_read_file", map[string]any{"path": device}, "protected directory")
		m.refused(id, "os_read_file", map[string]any{"path": passwords}, "holds secrets")
	}
	for _, p := range append(own, secret) {
		if res := m.refused(id, "os_exec", map[string]any{"command": printFile(p)}, "holds secrets"); strings.Contains(res.Text, "Security log") {
			t.Errorf("a machine keeps no Security log, but it says so: %q", res.Text)
		}
	}
	if m.askedCount() != asked {
		t.Errorf("the master was asked %d times about what the machine refuses outright", m.askedCount()-asked)
	}
	shot := filepath.Join(childDataDir(dir), "screenshots", "s.txt")
	if err := os.MkdirAll(filepath.Dir(shot), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shot, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.ok(id, "os_read_file", map[string]any{"path": shot})
}

func TestChildRefusesCallsItCannotRecord(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	if err := os.WriteFile(fleet.AuditDir(dir), []byte("in the way of the audit log"), 0o600); err != nil {
		t.Fatal(err)
	}
	mach := m.confirm("box", digits)
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	note := filepath.Join(realTemp(t), "note.txt")
	if err := os.WriteFile(note, []byte("unread"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := m.refused(mach.ID, "os_read_file", map[string]any{"path": note}, "could not write its audit record, so it did not run the call")
	if res.Audit != "" || strings.Contains(res.Text, "unread") {
		t.Errorf("a call with no audit record: %+v", res)
	}
	if err := os.Remove(fleet.AuditDir(dir)); err != nil {
		t.Fatal(err)
	}
	if res := m.ok(mach.ID, "os_read_file", map[string]any{"path": note}); res.Audit == "" {
		t.Error("the call after the log came back carries no audit hash")
	}
}

func TestChildRunsOncePerDirectory(t *testing.T) {
	m := newFleetMaster(t)
	dir, _, _ := enrollChild(t, m, "box", childInstallOpts{})
	startChild(t, dir)
	for deadline := time.Now().Add(childWait); !fleet.AuditHeld(dir); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the running child never took its directory")
		}
	}
	if err := childRun(context.Background(), dir, quietLog, childRunOpts{}); !errors.Is(err, fleet.ErrAuditHeld) {
		t.Errorf("a second child on the same directory: %v", err)
	}
	if err := childRun(context.Background(), filepath.Join(t.TempDir(), "nothing"), quietLog, childRunOpts{}); err == nil || !strings.Contains(err.Error(), "no child is enrolled") {
		t.Errorf("a child with no child.json: %v", err)
	}
}

func TestChildUninstall(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	m.ok(mach.ID, "os_sysinfo", nil)
	stop()
	for _, p := range []string{fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir)} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec := &cmdRecorder{}
	rec.install(t)
	var out bytes.Buffer
	if err := childUninstall(context.Background(), &out, dir); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out.String())
	}
	for _, gone := range []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir), fleet.ChildStatusPath(dir), fleet.PausedPath(dir),
		fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir), childDataDir(dir)} {
		if exists(gone) {
			t.Errorf("uninstall left %s", gone)
		}
	}
	if !exists(filepath.Join(fleet.AuditDir(dir), "audit.jsonl")) || !strings.Contains(out.String(), "Kept: the audit log") ||
		!strings.Contains(out.String(), "tenant fleet revoke box") {
		t.Errorf("uninstall said:\n%s", out.String())
	}
	if len(rec.calls) == 0 {
		t.Error("uninstall did not ask the service manager to remove the unit")
	}
	if err := childUninstall(context.Background(), &out, dir); err == nil {
		t.Error("uninstalled a child that is not there")
	}
}

func TestChildHelperProcess(t *testing.T) {
	raw := os.Getenv("TENANT_CHILD_HELPER")
	if raw == "" {
		t.Skip("the tests that run tenant child as a process start this")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(9)
	}
	time.AfterFunc(10*time.Minute, func() { os.Exit(4) })
	if os.Getenv("TENANT_CHILD_HELPER_HOLD") != "" {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(3)
		}()
	}
	if log := os.Getenv("TENANT_CHILD_HELPER_CMDS"); log != "" {
		runCmd = func(_ context.Context, name string, a ...string) (string, error) {
			f, err := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			if err != nil {
				return "", err
			}
			defer f.Close()
			if _, err = fmt.Fprintln(f, strings.Join(append([]string{name}, a...), " ")); err != nil {
				return "", err
			}
			return notLoaded(name, a)
		}
	}
	childHelperSeams()
	killChildrenOnExit()
	err := cmdChild(context.Background(), args)
	if err != nil && err.Error() != "" {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
	}
	os.Exit(exitCode(err))
}

func tenantChild(t *testing.T, stdin io.Reader, hold bool, args ...string) *exec.Cmd {
	t.Helper()
	raw, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^TestChildHelperProcess$")
	cmd.Env = append(os.Environ(), "TENANT_CHILD_HELPER="+string(raw), "TENANT_CHILD_HELPER_CMDS="+filepath.Join(helperDir(t), "service-manager.log"),
		"TENANT_CHILD_HELPER_UNITS="+filepath.Join(helperDir(t), "units"))
	if hold {
		cmd.Env = append(cmd.Env, "TENANT_CHILD_HELPER_HOLD=1")
	}
	cmd.Stdin = stdin
	hideWindow(cmd)
	return cmd
}

var helperDirs sync.Map

func helperDir(t *testing.T) string {
	if d, ok := helperDirs.Load(t.Name()); ok {
		return d.(string)
	}
	d, _ := helperDirs.LoadOrStore(t.Name(), realTemp(t))
	return d.(string)
}

func runChildCmd(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	cmd := tenantChild(t, strings.NewReader(stdin), false, args...)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatalf("tenant child %v did not run: %v", args, err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestChildAsRealProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("starts several processes")
	}
	m := newFleetMaster(t)
	dir := filepath.Join(realTemp(t), "child")
	code := m.code("box")

	if out, exit := runChildCmd(t, "", "install", "--dir", dir, code); exit != 2 || !strings.Contains(out, "never from an argument") || exists(dir) {
		t.Fatalf("install with the code as an argument: exit %d\n%s", exit, out)
	}
	out, exit := runChildCmd(t, code+"\n", "install", "--dir", dir, "--ceiling", "full")
	found := confirmationCode.FindStringSubmatch(out)
	if exit != 0 || found == nil || !strings.Contains(out, "Installed") {
		t.Fatalf("install: exit %d\n%s", exit, out)
	}
	asked := string(mustRead(t, filepath.Join(helperDir(t), "service-manager.log")))
	if !strings.Contains(asked, "tenant-child") && !strings.Contains(asked, `\Tenant\Child`) && !strings.Contains(asked, "com.tenant.child") {
		t.Errorf("the service manager was asked:\n%s", asked)
	}
	if strings.Contains(asked, code) || strings.Contains(out, code) {
		t.Error("the enrollment code is in the service manager's commands or in what install printed")
	}
	mach := m.confirm("box", found[1])

	hold, holdW := io.Pipe()
	var logs bytes.Buffer
	run := tenantChild(t, hold, true, "run", "--dir", dir)
	run.Stdout, run.Stderr = &logs, &logs
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- run.Wait() }()
	t.Cleanup(func() {
		_ = holdW.Close()
		select {
		case <-ended:
		case <-time.After(childWait):
			_ = run.Process.Kill()
			<-ended
			t.Errorf("the child process had to be killed; it logged:\n%s", logs.String())
		}
	})
	m.awaitOnline(mach.ID, true)

	note := filepath.Join(realTemp(t), "note.txt")
	if err := os.WriteFile(note, []byte("read by another process"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := m.ok(mach.ID, "os_read_file", map[string]any{"path": note}); !strings.Contains(res.Text, "read by another process") || res.Audit == "" {
		t.Errorf("read = %+v", res)
	}
	if res := m.ok(mach.ID, "os_exec", map[string]any{"command": say("from-a-real-child")}); !strings.Contains(res.Text, "from-a-real-child") {
		t.Errorf("exec = %q", res.Text)
	}
	m.allow.Store(false)
	m.refused(mach.ID, "os_exec", map[string]any{"command": say("denied")}, "wasn't approved")
	m.allow.Store(true)
	if out, exit := runChildCmd(t, "", "status", "--dir", dir); exit != 0 || !strings.Contains(out, "connected to the master") {
		t.Errorf("status: exit %d\n%s", exit, out)
	}

	vault := filepath.Join(realTemp(t), "vault")
	secret := filepath.Join(vault, "key.pem")
	m.ok(mach.ID, "os_write_file", map[string]any{"path": secret, "content": "the key"})
	if got := string(mustRead(t, secret)); got != "the key" || !strings.HasPrefix(m.lastAsked(), "os_write|") {
		t.Errorf("write: file %q, asked %q", got, m.lastAsked())
	}
	if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error {
		c.SecretPaths, c.Ceiling = []string{vault}, fleet.CeilingReadOnly
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m.refused(mach.ID, "os_read_file", map[string]any{"path": secret}, "holds secrets")
	if door := filepath.Join(realTemp(t), "door"); os.Symlink(vault, door) == nil {
		m.refused(mach.ID, "os_read_file", map[string]any{"path": filepath.Join(door, "key.pem")}, "holds secrets")
	}
	before := m.askedCount()
	m.refused(mach.ID, "os_exec", map[string]any{"command": say("under-a-ceiling")}, "os_exec (ceiling read-only)")
	if m.askedCount() != before {
		t.Error("under read-only the master was asked")
	}
	if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error { c.Ceiling = fleet.CeilingFull; return nil }); err != nil {
		t.Fatal(err)
	}

	beatFile := filepath.Join(realTemp(t), "beat.txt")
	m.ok(mach.ID, "os_exec", map[string]any{"command": beat(beatFile), "background": true})
	awaitBeating(t, beatFile)
	if out, exit := runChildCmd(t, "", "pause", "--dir", dir); exit != 0 {
		t.Fatalf("pause: exit %d\n%s", exit, out)
	}
	m.awaitOnline(mach.ID, false)
	awaitStill(t, beatFile)
	if out, exit := runChildCmd(t, "", "status", "--dir", dir); exit != 3 || !strings.Contains(out, "paused on this machine") {
		t.Errorf("status while paused: exit %d\n%s", exit, out)
	}
	if out, exit := runChildCmd(t, "", "resume", "--dir", dir); exit != 0 {
		t.Fatalf("resume: exit %d\n%s", exit, out)
	}
	m.awaitOnline(mach.ID, true)
	m.ok(mach.ID, "os_sysinfo", nil)
	if out, exit := runChildCmd(t, "", "audit", "--dir", dir); exit != 0 || !strings.Contains(out, "chain holds") {
		t.Errorf("audit: exit %d\n%s", exit, out)
	}

	_ = holdW.Close()
	select {
	case <-ended:
		ended <- nil
	case <-time.After(childWait):
		t.Fatalf("the child process did not end when its test let go of it; it logged:\n%s", logs.String())
	}
	m.awaitOnline(mach.ID, false)
	if out, exit := runChildCmd(t, "", "status", "--dir", dir); exit != 3 || !strings.Contains(out, "not running") {
		t.Errorf("status with no child process: exit %d\n%s", exit, out)
	}
	if out, exit := runChildCmd(t, "", "uninstall", "--dir", dir); exit != 0 || exists(fleet.ChildIdentityPath(dir)) || !strings.Contains(out, "Kept: the audit log") {
		t.Errorf("uninstall: exit %d\n%s", exit, out)
	}
	if out, exit := runChildCmd(t, "", "status", "--dir", dir); exit != 1 || !strings.Contains(out, "no child is enrolled here") {
		t.Errorf("status after uninstall: exit %d\n%s", exit, out)
	}
}

func TestChildSandboxFailsClosed(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS has the restricted backend this test counts on being absent")
	}
	dir := filepath.Join(realTemp(t), "child")
	marker := filepath.Join(realTemp(t), "ran.txt")
	asked := 0
	confirm := func(context.Context, string, string) bool { asked++; return true }
	child := fleet.Child{Sandbox: "restricted", Ceiling: fleet.CeilingFull}
	var broken error
	current := func() (fleet.Child, error) { return child, broken }
	mux, _ := buildChildMux(context.Background(), dir, confirm, current, quietLog)
	defer mux.Close()
	run := func(command string) (string, bool) {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"command": command})
		out, failed, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_exec", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return out, failed
	}
	if out, failed := run(beat(marker)); !failed || !strings.Contains(out, "fail closed") || asked != 1 {
		t.Errorf("on a backend this machine has not: %q, failed %v, asked %d times", out, failed, asked)
	}
	broken = errors.New("child.json: not valid")
	if out, failed := run(beat(marker)); !failed || !strings.Contains(out, "child.json: not valid") {
		t.Errorf("with no child.json to read the backend from: %q, failed %v", out, failed)
	}
	time.Sleep(300 * time.Millisecond)
	if exists(marker) {
		t.Fatal("a command ran outside the sandbox the machine asked for")
	}
	child.Sandbox, broken = "host", nil
	if out, failed := run(say("on-the-host")); failed || !strings.Contains(out, "on-the-host") {
		t.Errorf("on the host: %q, failed %v", out, failed)
	}
}

func TestChildStartsOnAChildFileItCannotRead(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	good := mustRead(t, fleet.ChildPath(dir))
	if err := os.WriteFile(fleet.ChildPath(dir), bytes.Replace(good, []byte(`"ceiling": "full"`), []byte(`"ceiling": "everything"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	startChild(t, dir)
	time.Sleep(500 * time.Millisecond)
	if list, _ := m.mgr.Machines(); len(list) != 1 || list[0].Online {
		t.Fatalf("a child with a ceiling that is none connected: %+v", list)
	}
	if _, err := status(dir); err == nil || !strings.Contains(err.Error(), "serves nothing") {
		t.Errorf("status: %v", err)
	}
	if err := os.WriteFile(fleet.ChildPath(dir), good, 0o600); err != nil {
		t.Fatal(err)
	}
	m.awaitOnline(mach.ID, true)
	m.ok(mach.ID, "os_sysinfo", nil)
}

func TestChildWithoutAConfigItCanRead(t *testing.T) {
	dir := filepath.Join(realTemp(t), "child")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launchConfigPath(dir), []byte(`{"skills": {"sql": `), 0o600); err != nil {
		t.Fatal(err)
	}
	current := func() (fleet.Child, error) { return fleet.Child{Sandbox: "host", Ceiling: fleet.CeilingFull}, nil }
	mux, _ := buildChildMux(context.Background(), dir, func(context.Context, string, string) bool { return false }, current, quietLog)
	defer mux.Close()
	names := 0
	for _, spec := range mux.All() {
		names++
		if !strings.HasPrefix(spec.Name, "os_") && !strings.HasPrefix(spec.Name, "web_") {
			t.Errorf("with a config.json that does not load the child serves %s", spec.Name)
		}
	}
	if names == 0 {
		t.Error("with a config.json that does not load the child serves nothing at all")
	}
	var out bytes.Buffer
	if err := childAudit(&out, dir); err != nil || !strings.Contains(out.String(), "is empty") {
		t.Errorf("audit of a child that was never called: %v\n%s", err, out.String())
	}
	if got := childDenyRoots("darwin"); !slices.Contains(got, "/dev") || childDenyRoots("windows") != nil {
		t.Errorf("deny roots: darwin %v, windows %v", got, childDenyRoots("windows"))
	}
}

func ownChildAt(t *testing.T, dir string) {
	t.Helper()
	prev := childOwnDir
	childOwnDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { childOwnDir = prev })
}

func TestChildInstallBesideAnOwnChild(t *testing.T) {
	m := newFleetMaster(t)
	own := filepath.Join(t.TempDir(), "own")
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fleet.ChildPath(own), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	ownChildAt(t, own)
	sysDir := filepath.Join(t.TempDir(), "machine", "child")
	prevDir, prevExe := childSystemDir, checkChildExe
	childSystemDir, checkChildExe = func() string { return sysDir }, func(string) error { return nil }
	t.Cleanup(func() { childSystemDir, checkChildExe = prevDir, prevExe })
	fakeElevated(t, true)

	code := strings.NewReader(m.code("box") + "\n")
	unread := code.Len()
	var out bytes.Buffer
	err := childInstall(context.Background(), code, &out, sysDir, childInstallOpts{system: true, ceiling: "full", sandbox: "host"})
	if exitCode(err) != 2 || !strings.Contains(err.Error(), "already has a child of its own") || !strings.Contains(err.Error(), "tenant child uninstall") {
		t.Fatalf("an install beside this account's own child: %v (exit %d)", err, exitCode(err))
	}
	if exists(sysDir) || code.Len() != unread {
		t.Errorf("the refusal made %s (%v) or read the code (%d of %d bytes left)", sysDir, exists(sysDir), code.Len(), unread)
	}
	if dir, _, err := enrollWith(t, m.code("other"), childInstallOpts{ceiling: "full", sandbox: "host"}); err != nil || !exists(fleet.ChildPath(dir)) {
		t.Errorf("a --dir install with an own child present: %v", err)
	}
}

func TestChildWipe(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	stop := startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	m.ok(mach.ID, "os_sysinfo", nil)
	stop()

	exe := filepath.Join(t.TempDir(), "tenant")
	notes := filepath.Join(dir, "notes.txt")
	for _, p := range []string{exe, selfupdate.PrevPath(exe), notes, filepath.Join(dir, "config.json"), config.CredentialsPath(dir),
		filepath.Join(childMemoryDir(dir), "copy"), fleet.PausedPath(dir), fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir)} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := childSpecFor(runtime.GOOS, exe, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	unit, _ := spec.installed(context.Background())
	rec := &cmdRecorder{}
	rec.install(t)
	wd, _ := os.Getwd()

	err = childWipe(context.Background(), dir, exe)
	if err == nil || !strings.Contains(err.Error(), "not the child's") {
		t.Errorf("a wipe that left the operator's file said: %v", err)
	}
	if now, _ := os.Getwd(); now != wd {
		t.Errorf("the wipe left this process in %s, not %s", now, wd)
	}
	for _, gone := range []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir), fleet.ChildStatusPath(dir), fleet.PausedPath(dir),
		fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir), fleet.AuditDir(dir), childMemoryDir(dir), filepath.Join(dir, "config.json"), config.CredentialsPath(dir), childDataDir(dir), selfupdate.PrevPath(exe)} {
		if exists(gone) {
			t.Errorf("the wipe left %s", gone)
		}
	}
	if !exists(notes) || !exists(exe) {
		t.Errorf("the wipe deleted what is not the child's: notes %v, the binary %v", exists(notes), exists(exe))
	}
	if asked := fmt.Sprint(rec.calls); runtime.GOOS == "windows" {
		if !strings.Contains(asked, "schtasks /Delete /F /TN ") {
			t.Errorf("the wipe did not delete the child's task: %s", asked)
		}
	} else if now, _ := spec.installed(context.Background()); unit && now {
		t.Error("the wipe left the child's unit")
	}
	if unit && len(rec.calls) == 0 && runtime.GOOS != "darwin" {
		t.Error("the wipe did not ask the service manager about its own service")
	}
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	if err := childWipe(context.Background(), dir, exe); err != nil || exists(dir) {
		t.Errorf("a wipe of a directory that holds nothing else: %v, still there: %v", err, exists(dir))
	}
	if err := childRun(context.Background(), dir, quietLog, childRunOpts{}); err == nil || !strings.Contains(err.Error(), "no child is enrolled") {
		t.Errorf("a wiped machine still runs a child: %v", err)
	}
}

func TestChildKeepsAPictureNobodyApproved(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	file := filepath.Join(realTemp(t), "shot.png")
	if err := os.WriteFile(file, fleetPNG(t, 80, 60, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	res := m.refused(mach.ID, "os_read_image", map[string]any{"path": file}, "")
	first, rest, _ := strings.Cut(res.Text, "\n")
	if !strings.HasPrefix(first, "[fleet: NO PICTURE REACHED THE MODEL: nothing in this call was approved by the machine's master") || rest == "" ||
		!res.Unsent || len(res.Pictures) != 0 || m.askedCount() != 0 {
		t.Errorf("%d pictures, unsent %v, asked %d times, %q", len(res.Pictures), res.Unsent, m.askedCount(), res.Text)
	}
	if _, err := fleet.VerifyAudit(dir); err != nil {
		t.Error(err)
	}
	if rec := lastAuditRecord(t, dir); rec.Tool != "os_read_image" || rec.Outcome != fleet.AuditError ||
		!strings.HasPrefix(rec.Note, "pictures not in the answer: nothing in this call was approved") {
		t.Errorf("the record: %+v", rec)
	}
}
