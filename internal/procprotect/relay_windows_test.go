package procprotect

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// storeAlias is one of this machine's app execution aliases, for the tests
// that only need to look at one. winget is App Installer's and on nearly
// every Windows 11.
func storeAlias(t *testing.T) string {
	t.Helper()
	p := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "winget.exe")
	if _, err := os.Lstat(p); err != nil {
		t.Skipf("no app execution alias to look at here: %v", err)
	}
	return p
}

func TestIsAppExecAlias(t *testing.T) {
	if isAppExecAlias(os.Args[0]) {
		t.Error("an ordinary program was taken for an app execution alias")
	}
	if isAppExecAlias(filepath.Join(t.TempDir(), "python3.exe")) {
		t.Error("a missing file was taken for an app execution alias")
	}
	if isAppExecAlias(t.TempDir()) {
		t.Error("a directory was taken for an app execution alias")
	}
	if p := storeAlias(t); !isAppExecAlias(p) {
		t.Errorf("%s is an app execution alias and was not recognised as one", p)
	}
}

// A Microsoft Store program is started through this program as the relay,
// its own arguments following it untouched; every other program is started
// as it was asked for.
func TestRelayAliasWrapsOnlyAStoreProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	plain := exec.Command("cmd", "/c", "exit 0")
	path, args := plain.Path, slices.Clone(plain.Args)
	relayAlias(plain)
	if plain.Path != path || !slices.Equal(plain.Args, args) {
		t.Errorf("an ordinary program was changed: %q %q", plain.Path, plain.Args)
	}
	alias := storeAlias(t)
	c := exec.Command(alias, "--version", "two words", "")
	relayAlias(c)
	if want := []string{self, relayArg, alias, "--version", "two words", ""}; c.Path != self || !slices.Equal(c.Args, want) {
		t.Errorf("a Store program: path %q, arguments %q; want %q, %q", c.Path, c.Args, self, want)
	}
	relayAlias(c)
	if len(c.Args) != 6 {
		t.Errorf("wrapped twice: %q", c.Args)
	}
}

// asRelay is this test binary run as the relay for program (TestMain). The
// tests start it as Tenant starts everything (Run, Start, Ordinary): another
// test of this package may have called Protect in this process by now.
func asRelay(program string, args ...string) *exec.Cmd {
	return exec.Command(os.Args[0], append([]string{relayArg, program}, args...)...)
}

// To whoever started it, the relay is the program: the same input, output,
// standard error and exit code.
func TestRelayIsTheProgramToItsParent(t *testing.T) {
	c := asRelay("cmd.exe", "/d", "/c", "findstr /b in & echo to-stderr 1>&2 & exit 7")
	c.Stdin = strings.NewReader("in: one\r\nnot this\r\nin: two\r\n")
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	err := Run(c)
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 7 {
		t.Errorf("exit: %v; want the program's own code, 7", err)
	}
	if got := strings.Fields(out.String()); !slices.Equal(got, []string{"in:", "one", "in:", "two"}) {
		t.Errorf("output %q; want the two lines the program let through", out.String())
	}
	if !strings.Contains(errOut.String(), "to-stderr") {
		t.Errorf("standard error %q", errOut.String())
	}
}

func TestRelaySaysWhyAProgramDidNotStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-there.exe")
	c := asRelay(missing)
	var errOut bytes.Buffer
	c.Stderr = &errOut
	err := Run(c)
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != relayFailed {
		t.Errorf("exit: %v; want %d", err, relayFailed)
	}
	if !strings.Contains(errOut.String(), missing) {
		t.Errorf("standard error %q does not name the program", errOut.String())
	}
}

// Tenant ends the process it started. That is the relay, and the program
// must end with it: nothing else would.
func TestEndingTheRelayEndsTheProgram(t *testing.T) {
	c := asRelay("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$PID; Start-Sleep 300")
	var out io.ReadCloser
	var err error
	Ordinary(func() { out, err = c.StdoutPipe() })
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	pid, convErr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || convErr != nil {
		t.Fatalf("the program did not say its process id: %q, %v", line, err)
	}
	program, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatalf("the program (pid %d) is not running: %v", pid, err)
	}
	defer windows.CloseHandle(program)
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if ev, err := windows.WaitForSingleObject(program, uint32((20 * time.Second).Milliseconds())); err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid)).Run()
		t.Fatalf("the program outlived its relay (wait %d, %v)", ev, err)
	}
}

// storePython is the Microsoft Store's Python, when this machine has it: the
// one Store program that can be told to start a process of its own.
func storePython(t *testing.T) string {
	t.Helper()
	p := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "python3.exe")
	if _, err := os.Lstat(p); err != nil {
		t.Skipf("no Python from the Microsoft Store here: %v", err)
	}
	if err := Run(exec.Command(p, "-I", "-c", "pass")); err != nil {
		t.Skipf("%s does not run (the alias of a Python that is not installed): %v", p, err)
	}
	return p
}

// ended waits for the process behind h to end, and ends it itself, failing
// the test, when it does not.
func ended(t *testing.T, what string, pid int, h windows.Handle) {
	t.Helper()
	if ev, err := windows.WaitForSingleObject(h, uint32((20 * time.Second).Milliseconds())); err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid)).Run()
		t.Errorf("%s (pid %d) outlived the relay (wait %d, %v)", what, pid, ev, err)
	}
}

// Windows starts a Store program outside every job its starter is in, so
// none of the jobs Tenant ends a command with holds it. The relay's own job
// does, and holds what the program starts: a Python runner's child processes
// went on running after the runner was reset, and after Tenant was killed,
// until the relay took the program into a job itself.
func TestEndingTheRelayEndsAStoreProgramAndWhatItStarted(t *testing.T) {
	code := strings.Join([]string{
		"import os, subprocess, sys, time",
		"p = subprocess.Popen([sys.executable, '-I', '-c', 'import time; time.sleep(300)'])",
		"print(os.getpid(), p.pid, flush=True)",
		"time.sleep(300)",
	}, "\n")
	c := asRelay(storePython(t), "-I", "-c", code)
	var out io.ReadCloser
	var err error
	Ordinary(func() { out, err = c.StdoutPipe() })
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	var pids [2]int
	if _, scanErr := fmt.Sscan(line, &pids[0], &pids[1]); err != nil || scanErr != nil {
		t.Fatalf("the program did not say its process id and its child's: %q, %v, %v", line, err, scanErr)
	}
	var running [2]windows.Handle
	for i, what := range []string{"the program", "the program's child"} {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pids[i]))
		if err != nil {
			t.Fatalf("%s (pid %d) is not running: %v", what, pids[i], err)
		}
		defer windows.CloseHandle(h)
		running[i] = h
	}
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	ended(t, "the Store program", pids[0], running[0])
	ended(t, "what the Store program started", pids[1], running[1])
}

// capsArg makes this test binary print the limits of the job it is in and
// exit: the program of the test below.
const capsArg = "__own-job-caps"

func capsIfAsked() {
	if len(os.Args) != 2 || os.Args[1] != capsArg {
		return
	}
	var own windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&own)), uint32(unsafe.Sizeof(own)), nil); err != nil {
		fmt.Println("no job:", err)
		os.Exit(1)
	}
	fmt.Println(own.BasicLimitInformation.LimitFlags, own.BasicLimitInformation.ActiveProcessLimit, uint64(own.JobMemoryLimit))
	os.Exit(0)
}

// The program runs in the relay's job, not in the one Tenant put the relay
// in, when it is a Store program. What Tenant's job caps, the relay's job
// caps too, and it lets nothing leave.
func TestTheProgramIsHeldToTheCapsOfTheRelaysJob(t *testing.T) {
	const processes, memory = 37, 3 << 30
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK |
		windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	info.BasicLimitInformation.ActiveProcessLimit = processes
	info.JobMemoryLimit = memory
	if _, err := windows.SetInformationJobObject(job, uint32(windows.JobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	c := asRelay(os.Args[0], capsArg)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := Start(c); err != nil {
		t.Fatal(err)
	}
	if err := assignAndResume(job, uint32(c.Process.Pid)); err != nil {
		_ = c.Process.Kill()
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatalf("the program: %v: %s", err, out.String())
	}
	var flags, active uint32
	var mem uint64
	if _, err := fmt.Sscan(out.String(), &flags, &active, &mem); err != nil {
		t.Fatalf("the program's report %q: %v", out.String(), err)
	}
	if want := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY); flags != want {
		t.Errorf("the limits of the program's job are %#x; want %#x: the caps, kill-on-close, and no leave to break away", flags, want)
	}
	if active != processes || mem != memory {
		t.Errorf("the program's job allows %d processes and %d bytes; want %d and %d", active, mem, processes, memory)
	}
}

// What a program left running when it ended by itself ends with it too: the
// relay cannot tell a program that was done from one that ended because
// Tenant closed its input, and after the second nothing may be left.
func TestAProgramThatEndsTakesWhatItLeftRunning(t *testing.T) {
	c := asRelay("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$p = Start-Process -FilePath ping.exe -ArgumentList '-n','120','127.0.0.1' -WindowStyle Hidden -PassThru; $p.Id")
	var out bytes.Buffer
	c.Stdout = &out
	if err := Run(c); err != nil {
		t.Fatalf("the program: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatalf("the program did not say what it started: %q", out.String())
	}
	left, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return // gone already
	}
	defer windows.CloseHandle(left)
	ended(t, "what the program left running", pid, left)
}
