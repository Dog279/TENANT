package procprotect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const envTracee = "PROCPROTECT_TRACEE"

func init() {
	if os.Getenv(envHelper) != "ptrace" {
		return
	}
	pid, err := strconv.Atoi(os.Getenv(envTracee))
	if err != nil {
		fmt.Println("refused:", err)
		os.Exit(0)
	}
	runtime.LockOSThread()
	if err := unix.PtraceAttach(pid); err != nil {
		fmt.Println("refused:", err)
		os.Exit(0)
	}
	fmt.Println("attached")
	var ws unix.WaitStatus
	_, _ = unix.Wait4(pid, &ws, 0, nil)
	_ = unix.PtraceDetach(pid)
	os.Exit(0)
}

var controlIDs = []string{"darwin.deny-attach", "darwin.core-limit"}

var stillAllowed = map[string]bool{}

func attackerTooStrong() string {
	if os.Geteuid() == 0 {
		return "running as root: root attaches to any process, which no control here stops"
	}
	return ""
}

func cleanupMachine() {}
func victimReady()    {}

func selfState() map[string]string {
	var lim unix.Rlimit
	err := unix.Getrlimit(unix.RLIMIT_CORE, &lim)
	return map[string]string{"core soft limit is 0": fmt.Sprint(lim.Cur == 0, err)}
}

func childState() map[string]string { return selfState() }

var attempts = []attempt{
	{"ptrace attach (PT_ATTACH; stands in for lldb -p)", func(v victimInfo) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, os.Args[0])
		c.Env = append(os.Environ(), envHelper+"=ptrace", envTracee+"="+strconv.Itoa(v.PID))
		out, err := CombinedOutput(c)
		said := strings.TrimSpace(string(out))
		switch {
		case strings.HasPrefix(said, "attached"):
			return "attached", nil
		case err == nil && strings.HasPrefix(said, "refused: "):
			return "", errors.New(strings.TrimPrefix(said, "refused: "))
		case bytes.Contains(out, []byte("SIGSEGV")):
			return "", errors.New("the tracer was sent SIGSEGV, the kernel's answer to an attach that was denied")
		}
		if len(said) > 200 {
			said = said[:200]
		}
		return "", fmt.Errorf("the tracer ended another way: %v: %s", err, said)
	}},
}

func TestWhatAProcessSeesOfItself(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach: the controls are compiled out")
	}
	v := startVictim(t, "protected")
	if got := v.Self["core soft limit is 0"]; got != "true <nil>" {
		t.Errorf("victim: core soft limit is 0 = %q", got)
	}
	if got := v.Child["core soft limit is 0"]; got != "true <nil>" {
		t.Errorf("a command the victim started: core soft limit is 0 = %q (%v)", got, v.Child)
	}
}

func TestProtectThisProcess(t *testing.T) {
	for _, id := range controlIDs {
		ForceFail(id, "forced")
	}
	if m := Protect().Missing(); !Disabled && (len(m) != len(controlIDs) || m[0].Reason != "forced") {
		t.Fatalf("forced: missing = %+v", m)
	}
	for _, id := range controlIDs {
		ForceFail(id, "")
	}
	if Disabled {
		t.Skip("built with -tags debugattach: nothing to apply")
	}
	r := Protect()
	if len(r.Missing()) != 0 || len(r.Controls) != len(controlIDs) || r.Controls[0].Note != "attach denied, not verified" {
		t.Fatalf("Protect() = %+v", r)
	}
	if got := selfState()["core soft limit is 0"]; got != "true <nil>" {
		t.Fatalf("after Protect: core soft limit is 0 = %q", got)
	}
}
