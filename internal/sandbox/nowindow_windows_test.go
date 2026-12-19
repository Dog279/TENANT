//go:build windows

package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func consoleWindow(t *testing.T, has bool) {
	t.Helper()
	prev := hasConsoleWindow
	hasConsoleWindow = func() bool { return has }
	t.Cleanup(func() { hasConsoleWindow = prev })
}

func TestCommandsGetNoConsoleWindowWhenTenantHasNone(t *testing.T) {
	consoleWindow(t, false)
	const opens = windows.CREATE_NEW_CONSOLE | windows.DETACHED_PROCESS
	c := exec.Command("anything")
	detach(c)
	if a := c.SysProcAttr; a == nil || a.CreationFlags&windows.CREATE_NO_WINDOW == 0 || !a.HideWindow || a.CreationFlags&opens != 0 {
		t.Fatalf("a host command is created with %+v", a)
	}
	if a := procAttr(windows.CREATE_SUSPENDED); a.CreationFlags != windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW || !a.HideWindow {
		t.Fatalf("a job object command is created with %+v", a)
	}

	for _, name := range []string{"host", "jobobject"} {
		be, err := For(name)
		if err != nil {
			t.Fatal(err)
		}
		res, err := be.Run(context.Background(), Command{Shell: "Write-Output windowless"}, Policy{Limits: Limits{Wall: time.Minute}})
		if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "windowless") {
			t.Errorf("%s: run = %+v, %v", name, res, err)
		}
		p, err := Start(context.Background(), be, helperArgv(), helperPolicy("echo"))
		if err != nil {
			t.Fatalf("%s: start: %v", name, err)
		}
		fmt.Fprintln(p.Stdin(), "no-window")
		if got := readLine(t, p); got != "echo:no-window" {
			t.Errorf("%s: a started process answered %q", name, got)
		}
		_ = p.Close(5 * time.Second)
	}
}

func TestCommandsShareTenantsConsoleWhenItHasOne(t *testing.T) {
	consoleWindow(t, true)
	c := exec.Command("anything")
	detach(c)
	if a := c.SysProcAttr; a == nil || a.CreationFlags != 0 || a.HideWindow {
		t.Fatalf("a host command is created with %+v", a)
	}
	if a := procAttr(windows.CREATE_SUSPENDED); a.CreationFlags != windows.CREATE_SUSPENDED || a.HideWindow {
		t.Fatalf("a job object command is created with %+v", a)
	}
}
