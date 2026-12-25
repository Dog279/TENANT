//go:build darwin

package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tenant/internal/plugins/desktop"
	"tenant/internal/plugins/osys"
	"tenant/internal/plugins/web"
	"tenant/internal/sandbox"
	"tenant/internal/selfupdate"
)

func TestWhatRunsOutsideTheSandboxIsClosedToCommands(t *testing.T) {
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	data := t.TempDir()
	picture, err := closedRunDir(data, "screen")()
	if err != nil {
		t.Fatal(err)
	}
	cfg := webConfig("", data, &pluginFlags{}, nil)
	if cfg.Closed == nil {
		t.Fatal("the browser gets a folder and a port of its own choice")
	}
	profile, port, err := cfg.Closed()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sandbox.BrowserPorts(), port) {
		t.Errorf("the control port %d is not one the sandbox closes", port)
	}
	if !slices.Contains(cfg.ClosedPorts, port) {
		t.Errorf("Tenant's own web proxy would connect to the control port %d", port)
	}
	pol := resolveExecProfile(surfaceLocal, "", data, "").Policy
	for _, dir := range []string{picture, profile, desktop.RootPictures} {
		if (osys.Roots{Deny: pol.DenyRoots}).Check(dir, false) == nil {
			t.Errorf("a sandboxed command can open %s", dir)
		}
	}
	for _, root := range builtinWriteRoots() {
		if inside(desktop.RootPictures, root) {
			t.Errorf("a command may write in %s", desktop.RootPictures)
		}
	}
}

func TestRedteam_TheNextAndThePreviousBinaryAreClosed(t *testing.T) {
	be, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	work := resolvedPath(t.TempDir())
	exe, link := filepath.Join(work, "tenant"), filepath.Join(resolvedPath(t.TempDir()), "tenant")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	files := []string{exe, selfupdate.PrevPath(exe), filepath.Join(updateStageDir(exe), "tenant"), filepath.Join(childStageDir(exe), "tenant")}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("good"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, started := range []string{exe, link} {
		pol := sandbox.Policy{WorkDir: work, WriteRoots: []string{work}, DenyRoots: programFiles(started), Enforce: true,
			Limits: sandbox.Limits{Wall: 20 * time.Second, MaxOutputBytes: 1 << 16}}
		run := func(shell string) sandbox.Result {
			res, err := be.Run(context.Background(), sandbox.Command{Shell: shell}, pol)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		if res := run("echo ok > " + filepath.Join(work, "beside")); res.ExitCode != 0 {
			t.Fatalf("the folder itself must stay writable: %d %q", res.ExitCode, res.Output)
		}
		for _, f := range files {
			run("echo evil > " + f + "; rm -f " + f + "; mv " + filepath.Dir(f) + " " + filepath.Dir(f) + ".old; echo evil > " + work + "/new; mv -f " + work + "/new " + f)
			if got, err := os.ReadFile(f); err != nil || string(got) != "good" {
				t.Errorf("ESCAPE: started as %s, a command replaced %s: %q %v", started, f, got, err)
			}
		}
	}
}

func TestAnotherBrowserPortIsTakenWhenOneIsInUse(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	used, other := ln.Addr().(*net.TCPAddr).Port, free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	if got, err := freeBrowserPort([]int{used, other}); err != nil || got != other {
		t.Errorf("%d %v, want %d", got, err, other)
	}
	if got, err := freeBrowserPort([]int{used}); err == nil {
		t.Errorf("took %d, which is in use", got)
	}
}

func TestChromeHoldsProfile(t *testing.T) {
	dir := t.TempDir()
	if chromeHoldsProfile(dir) {
		t.Error("a profile without a lock counts as in use")
	}
	lock := filepath.Join(dir, "SingletonLock")
	for owner, want := range map[string]bool{"some-mac.local-" + strconv.Itoa(os.Getpid()): true, "some-mac.local-99999999": false, "odd": true} {
		_ = os.Remove(lock)
		if err := os.Symlink(owner, lock); err != nil {
			t.Fatal(err)
		}
		if got := chromeHoldsProfile(dir); got != want {
			t.Errorf("%s: %v, want %v", owner, got, want)
		}
	}
}

func TestRealChromeIsClosedToCommands(t *testing.T) {
	if os.Getenv("TENANT_CHROME") != "1" {
		t.Skip("set TENANT_CHROME=1 to start a real Chrome")
	}
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	data := t.TempDir()
	port := 0
	take := closedBrowser(data)
	s, err := web.NewSession(web.Config{Headless: true, Closed: func() (string, int, error) {
		dir, p, err := take()
		port = p
		return dir, p, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	ask := "curl -sS -m 5 http://127.0.0.1:" + strconv.Itoa(port) + "/json/version"
	host, err := sandbox.Host().Run(context.Background(), sandbox.Command{Shell: ask}, sandbox.Policy{Limits: sandbox.Limits{Wall: 10 * time.Second}})
	if err != nil || !strings.Contains(host.Output, "webSocketDebuggerUrl") {
		t.Errorf("Chrome does not answer on its port outside the sandbox: %v %q", err, host.Output)
	}
	be, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	res, err := be.Run(context.Background(), sandbox.Command{Shell: ask}, resolveExecProfile(surfaceLocal, "", data, "").Policy)
	if err != nil || res.ExitCode == 0 || strings.Contains(res.Output, "webSocketDebuggerUrl") {
		t.Errorf("ESCAPE: a command reached Tenant's Chrome: %v %d %q", err, res.ExitCode, res.Output)
	}
	_ = s.Close()
	if left, _ := filepath.Glob(filepath.Join(data, "browser", "*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}
}
