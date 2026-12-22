//go:build !windows

package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"tenant/internal/fleet"
)

func startOnPipe(t *testing.T, root, await string, args ...string) (cmd *exec.Cmd, closeOutput func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	cmd = exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "HOME="+root, "TENANT_LOG=info", "TENANT_MAIN_HELPER="+strings.Join(args, "\n"))
	cmd.Stdout, cmd.Stderr = w, w
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_ = r.SetReadDeadline(time.Now().Add(2 * time.Minute))
	var said strings.Builder
	for sc := bufio.NewScanner(r); ; {
		if !sc.Scan() {
			t.Fatalf("never said %q (%v):\n%s", await, sc.Err(), said.String())
		}
		said.WriteString(sc.Text() + "\n")
		if strings.Contains(sc.Text(), await) {
			return cmd, func() { _ = r.Close() }
		}
	}
}

func awaitCleanExit(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the stop ended with %v, want exit 0", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("it did not stop")
	}
}

func TestServeStopsCleanlyWhenItsOutputHasClosed(t *testing.T) {
	if testing.Short() {
		t.Skip("starts serve as a process")
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			root := t.TempDir()
			data := filepath.Join(root, "data")
			cmd, closeOutput := startOnPipe(t, root, "Ctrl-C / SIGTERM to stop", "serve", "--backend", "echo", "--allow-no-memory",
				"--data", data, "--config", filepath.Join(root, "cfg"), "--dashboard-addr", "127.0.0.1:0")
			closeOutput()
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			awaitCleanExit(t, cmd)

			assertEmptyDir(t, filepath.Join(data, "logs", "boots"))
			hub := openBootTestHub(t, filepath.Join(data, "logs"))
			if err := hub.CheckBoots(context.Background()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
			if got := criticalEntries(hub); len(got) != 0 {
				t.Fatalf("the next start reports %+v", got)
			}
		})
	}
}

func TestChildRunStopsCleanlyWhenItsOutputHasClosed(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a child as a process")
	}
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	cmd, closeOutput := startOnPipe(t, realTemp(t), "linked to the master", "child", "run", "--dir", dir)
	m.awaitOnline(mach.ID, true)
	closeOutput()
	if err := fleet.SetPaused(dir, true); err != nil {
		t.Fatal(err)
	}
	m.awaitOnline(mach.ID, false)
	time.Sleep(3 * childPoll)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	awaitCleanExit(t, cmd)
}
