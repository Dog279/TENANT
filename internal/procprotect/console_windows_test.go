package procprotect

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	envConsole     = "PROCPROTECT_CONSOLE"
	envLinger      = "PROCPROTECT_LINGER"
	envAnchorPause = "PROCPROTECT_ANCHOR_PAUSE"
	envAnchorWait  = "PROCPROTECT_ANCHOR_WAIT"

	envTamperThread = "PROCPROTECT_TAMPER_THREAD"
	envEndWalked    = "PROCPROTECT_END_WALKED"
	envThreads      = "PROCPROTECT_THREADS"

	namedStreams = 1 << 31
)

func victimBefore() {
	if list := os.Getenv(envTamperThread); list != "" {
		sd, err := windows.SecurityDescriptorFromString(list)
		if err == nil {
			err = windows.SetKernelObjectSecurity(windows.CurrentThread(), windows.DACL_SECURITY_INFORMATION, sd)
		}
		if err != nil {
			panic(err)
		}
	}
	sleeper := func(how uintptr) windows.Handle {
		h, _, err := kernel32.NewProc("CreateThread").Call(0, 64<<10, kernel32.NewProc("Sleep").Addr(), uintptr(windows.INFINITE),
			0x10000|how, 0)
		if h == 0 {
			panic(err)
		}
		return windows.Handle(h)
	}
	if n, _ := strconv.Atoi(os.Getenv(envThreads)); n > 0 {
		for range n {
			windows.CloseHandle(sleeper(0))
		}
	}
	if os.Getenv(envEndWalked) == "1" {
		h := sleeper(neverRuns)
		go func() {
			defer windows.CloseHandle(h)
			for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
				if sddl(h) == "D:(A;;0x1fffff;;;SY)(A;;0x1fffff;;;BA)(A;;0x121001;;;OW)" {
					_, _, _ = kernel32.NewProc("TerminateThread").Call(uintptr(h), 0)
					_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
					return
				}
			}
		}()
	}
	if d, err := time.ParseDuration(os.Getenv(envAnchorWait)); err == nil {
		anchorWait = d
	}
	if d, err := time.ParseDuration(os.Getenv(envAnchorPause)); err == nil {
		anchorUp = func(pid uint32) {
			_ = os.WriteFile(os.Getenv(envInfo)+".anchor", []byte(strconv.Itoa(int(pid))), 0o600)
			time.Sleep(d)
		}
	}
}

func helperIfAsked() {
	if len(os.Args) == 2 && os.Args[1] == anchorArg {
		anchor()
	}
	capsIfAsked()
	if len(os.Args) >= 3 && os.Args[1] == relayArg {
		relay(os.Args[2], os.Args[3:])
	}
}

func startConsoleVictim(t *testing.T, kind string) victimInfo {
	t.Helper()
	return startVictimWith(t, kind, windows.CREATE_NEW_CONSOLE, envConsole+"=1", envLinger+"=1")
}

func commandThatStays(t *testing.T, v victimInfo) uint32 {
	t.Helper()
	pid, err := strconv.Atoi(v.Self["info:a command that stays"])
	if err != nil {
		t.Fatalf("the victim could not start a command that stays: %q", v.Self["info:a command that stays"])
	}
	return uint32(pid)
}

func startVictimWith(t *testing.T, kind string, how uint32, env ...string) victimInfo {
	t.Helper()
	return launchVictim(t, kind, how, env...).await(t)
}

type launchedVictim struct {
	kind, info string
	process    windows.Handle
	pid        uint32
}

func launchVictim(t *testing.T, kind string, how uint32, env ...string) *launchedVictim {
	t.Helper()
	info := filepath.Join(t.TempDir(), "victim.json")
	var block []uint16
	for _, kv := range append(append(os.Environ(), envHelper+"=victim", envKind+"="+kind, envMarker+"=ten535-"+kind+"-"+t.Name(),
		envInfo+"="+info), env...) {
		block = append(block, windows.StringToUTF16(kv)...)
	}
	block = append(block, 0)
	cmdline := windows.StringToUTF16Ptr(windows.EscapeArg(os.Args[0]))
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	if how&namedStreams != 0 {
		si.Flags |= windows.STARTF_USESTDHANDLES
	}
	var pi windows.ProcessInformation
	flags := how&^namedStreams | windows.CREATE_UNICODE_ENVIRONMENT
	var err error
	if ordinaryToken != 0 {
		sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: ordinarySD}
		err = windows.CreateProcessAsUser(ordinaryToken, nil, cmdline, sa, sa, false, flags, &block[0], nil, &si, &pi)
	} else {
		err = windows.CreateProcess(nil, cmdline, nil, nil, false, flags, &block[0], nil, &si, &pi)
	}
	if err != nil {
		t.Fatalf("start a victim in a console of its own: %v", err)
	}
	windows.CloseHandle(pi.Thread)
	t.Cleanup(func() {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 10_000)
		windows.CloseHandle(pi.Process)
	})
	return &launchedVictim{kind: kind, info: info, process: pi.Process, pid: pi.ProcessId}
}

func (l *launchedVictim) helper(t *testing.T) uint32 {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(l.info + ".anchor"); err == nil && len(b) > 0 {
			pid, _ := strconv.Atoi(string(b))
			return uint32(pid)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the %s victim did not say which process its console helper is", l.kind)
		}
	}
}

func (l *launchedVictim) await(t *testing.T) victimInfo {
	t.Helper()
	kind, info, process := l.kind, l.info, l.process
	deadline := time.Now().Add(30 * time.Second)
	for {
		b, err := os.ReadFile(info)
		var v victimInfo
		if err == nil && json.Unmarshal(b, &v) == nil && v.PID != 0 {
			if pid, err := strconv.Atoi(v.Self["info:a command that stays"]); err == nil {
				t.Cleanup(func() {
					if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
						_ = windows.TerminateProcess(h, 1)
						windows.CloseHandle(h)
					}
				})
			}
			return v
		}
		if ev, _ := windows.WaitForSingleObject(process, 50); ev == windows.WAIT_OBJECT_0 || time.Now().After(deadline) {
			t.Fatalf("the %s victim in its own console did not report (ended: %v): %v %s", kind, ev == windows.WAIT_OBJECT_0, err, b)
		}
	}
}

func consoleState() map[string]string {
	s := map[string]string{}
	say := func(k string, err error) {
		s[k] = "ok"
		if err != nil {
			s[k] = err.Error()
		}
	}
	for name, f := range map[string]*os.File{"stdin": os.Stdin, "stdout": os.Stdout, "stderr": os.Stderr} {
		var mode uint32
		say("console: os."+name+" is the console", windows.GetConsoleMode(windows.Handle(f.Fd()), &mode))
	}
	_, err := fmt.Fprintln(os.Stdout, "a line on the console")
	say("console: a line written to os.Stdout", err)
	say("console: a line through the log package's own logger", log.Default().Output(0, "a line from the log package"))
	var mode uint32
	in := windows.Handle(os.Stdin.Fd())
	err = windows.GetConsoleMode(in, &mode)
	if err == nil {
		err = windows.SetConsoleMode(in, mode)
	}
	say("console: the input mode read and set (what the terminal UI does)", err)
	conout, err := windows.CreateFile(windows.StringToUTF16Ptr("CONOUT$"), windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err == nil {
		var info windows.ConsoleScreenBufferInfo
		err = windows.GetConsoleScreenBufferInfo(conout, &info)
		windows.CloseHandle(conout)
	}
	say("console: its size read through CONOUT$ (how a resize is seen)", err)

	c := exec.Command("cmd", "/c", "echo a command on the console")
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	say("console: a command started on the console's streams", Run(c))

	type keyRecord struct {
		EventType uint16
		_         uint16
		KeyDown   int32
		Repeat    uint16
		VKey      uint16
		Scan      uint16
		Char      uint16
		Control   uint32
	}
	var keys []keyRecord
	for _, r := range "typed\r" {
		vk := uint16(0)
		if r == '\r' {
			vk = 0x0D
		}
		keys = append(keys, keyRecord{EventType: 1, KeyDown: 1, Repeat: 1, VKey: vk, Char: uint16(r)},
			keyRecord{EventType: 1, KeyDown: 0, Repeat: 1, VKey: vk, Char: uint16(r)})
	}
	var n uint32
	if r, _, e := kernel32.NewProc("WriteConsoleInputW").Call(uintptr(in), uintptr(unsafe.Pointer(&keys[0])), uintptr(len(keys)), uintptr(unsafe.Pointer(&n))); r == 0 {
		say("console: a line typed at the console is read from os.Stdin", e)
	} else {
		line := make(chan string, 1)
		go func() {
			l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			line <- l
		}()
		select {
		case l := <-line:
			err = nil
			if strings.TrimSpace(l) != "typed" {
				err = fmt.Errorf("read %q", l)
			}
		case <-time.After(5 * time.Second):
			err = errors.New("nothing was read in 5s")
		}
		say("console: a line typed at the console is read from os.Stdin", err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	err = windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0)
	if err == nil {
		select {
		case <-sig:
		case <-time.After(5 * time.Second):
			err = errors.New("no signal arrived in 5s")
		}
	}
	say("console: Ctrl-Break reaches the Go runtime as a signal", err)
	return s
}

func TestTheStandardStreamsSurviveTheConsoleBeingRejoined(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach")
	}
	type start struct {
		kind string
		how  uint32
	}
	for _, s := range []start{{"plain", windows.CREATE_NEW_CONSOLE}, {"protected", windows.CREATE_NEW_CONSOLE},
		{"plain", windows.CREATE_NEW_CONSOLE | namedStreams}, {"protected", windows.CREATE_NEW_CONSOLE | namedStreams}} {
		kind := s.kind
		if s.how&namedStreams != 0 {
			kind += ", its streams named at its start"
		}
		v := startVictimWith(t, s.kind, s.how, envConsole+"=1", envLinger+"=1")
		checked := 0
		for k, got := range v.Self {
			if !strings.HasPrefix(k, "console: ") {
				continue
			}
			checked++
			if got != "ok" {
				t.Errorf("%s victim: %s: %s", kind, strings.TrimPrefix(k, "console: "), got)
			}
		}
		if checked < 10 {
			t.Errorf("%s victim reported only %d console checks: %v", kind, checked, v.Self)
		}
		stays := commandThatStays(t, v)
		tree := processTree(uint32(v.PID))
		if tree[stays] != "ping.exe" || len(consoleHostsOf(stays)) != 0 {
			t.Errorf("%s victim: the command it started is not there, or was given a console of its own (hosts %v): %v", kind, consoleHostsOf(stays), tree)
		}
		if shown := visibleWindows(tree); len(shown) != 0 {
			t.Errorf("%s victim: windows of its processes are shown on the desktop: %v", kind, shown)
		}
		if s.kind == "protected" {
			var c Control
			for _, x := range v.Report.Controls {
				if x.ID == "windows.console-host" {
					c = x
				}
			}
			if !c.OK || c.Note != "the console was left and joined again" {
				t.Errorf("the console control of a victim alone on its console = %+v", c)
			}
		}
		if v.Child["error"] != "" {
			t.Errorf("%s victim: a command through a pipe: %s", kind, v.Child["error"])
		}
	}
}

func TestProtectWithNoConsoleAndWithNoWindow(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach")
	}
	if why := attackerTooStrong(); why != "" {
		t.Skip(why)
	}
	const name = "copy the console host's handle to it (conhost.exe)"
	console := func(v victimInfo) (c Control) {
		for _, x := range v.Report.Controls {
			if x.ID == "windows.console-host" {
				c = x
			}
		}
		return c
	}

	none := startVictimWith(t, "protected", windows.DETACHED_PROCESS, envLinger+"=1")
	if c := console(none); !c.OK || c.Note != "this process has no console" || len(none.Report.Missing()) != 0 {
		t.Errorf("a victim with no console: the console control = %+v, missing %+v", c, none.Report.Missing())
	}
	stays := commandThatStays(t, none)
	time.Sleep(500 * time.Millisecond)
	tree := processTree(uint32(none.PID))
	if tree[stays] != "ping.exe" || len(consoleHostsOf(stays)) == 0 {
		t.Errorf("the command the victim started is not there, or has no console at all: %v", tree)
	}
	if shown := visibleWindows(tree); len(shown) != 0 {
		t.Errorf("a victim with no console put windows on the desktop for a command it started: %v (its processes: %v)", shown, tree)
	}
	if hosts := consoleHostsOf(uint32(none.PID)); len(hosts) != 0 {
		t.Errorf("a victim started with no console has console hosts %v", hosts)
	}
	if none.Child["error"] != "" {
		t.Errorf("a victim with no console: a command through a pipe: %s", none.Child["error"])
	}
	if got, ok := attack(t, none)["ReadProcessMemory (PROCESS_VM_READ)"]; !ok || got.OK {
		t.Errorf("a victim with no console: its memory was read, or the attempt was not made: %+v", got)
	}

	control := attack(t, startVictimWith(t, "plain", windows.CREATE_NO_WINDOW))[name]
	t.Logf("a console with no window, no Protect (control): %s %s", verdict(control), control.Got)
	if !control.OK {
		t.Skipf("NOT SHOWN HERE: the host of a console with no window holds nothing that reads an unprotected process: %s", control.Err)
	}
	windowless := startVictimWith(t, "protected", windows.CREATE_NO_WINDOW)
	if c := console(windowless); !c.OK || c.Note != "the console was left and joined again" {
		t.Errorf("a victim on a console with no window: the console control = %+v", c)
	}
	got := attack(t, windowless)[name]
	t.Logf("a console with no window, after Protect: %s", verdict(got))
	if got.OK || !strings.Contains(got.Err, "0x101401") {
		t.Errorf("%q against a victim on a console with no window: let through %v (%q), refused with %q; want the owner's rights, 0x101401", name, got.OK, got.Got, got.Err)
	}
}

func TestTheConsoleHostsHandleIsNoWayIn(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach")
	}
	if why := attackerTooStrong(); why != "" {
		t.Skip(why)
	}
	const name = "copy the console host's handle to it (conhost.exe)"
	control := attack(t, startConsoleVictim(t, "plain"))[name]
	t.Logf("no Protect (control): %s %s", verdict(control), control.Got)
	if !control.OK {
		t.Skipf("NOT SHOWN HERE: the console host's handle to an unprotected process reads nothing either: %s", control.Err)
	}
	got := attack(t, startConsoleVictim(t, "protected"))[name]
	t.Logf("after Protect: %s", verdict(got))
	if got.OK {
		t.Errorf("%q was NOT refused after Protect (got %q)", name, got.Got)
	}
	if !strings.Contains(got.Err, "0x101401") {
		t.Errorf("the console host's handle after Protect: %s; want the owner's rights, 0x101401", got.Err)
	}
}

func born(pid uint32) (time.Time, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return time.Time{}, false
	}
	return time.Unix(0, created.Nanoseconds()), true
}

func startedBy(child, parent uint32) bool {
	from, ok := born(parent)
	if !ok {
		return true
	}
	at, ok := born(child)
	return ok && !at.Before(from)
}

func processTree(root uint32) map[uint32]string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	parent, name := map[uint32]uint32{}, map[uint32]string{}
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		parent[pe.ProcessID], name[pe.ProcessID] = pe.ParentProcessID, strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
	}
	tree := map[uint32]string{root: name[root]}
	for grew := true; grew; {
		grew = false
		for pid, p := range parent {
			if _, in := tree[p]; !in || pid == p {
				continue
			}
			if _, seen := tree[pid]; !seen && startedBy(pid, p) {
				tree[pid], grew = name[pid], true
			}
		}
	}
	return tree
}

func visibleWindows(tree map[uint32]string) (shown []string) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	each := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		if v, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); v == 0 {
			return 1
		}
		var pid uint32
		_, _, _ = user32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if program, in := tree[pid]; in {
			class := make([]uint16, 128)
			_, _, _ = user32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
			shown = append(shown, fmt.Sprintf("%s of %s (%d)", windows.UTF16ToString(class), program, pid))
		}
		return 1
	})
	_, _, _ = user32.NewProc("EnumWindows").Call(each, 0)
	return shown
}

func consoleControl(v victimInfo) (c Control) {
	for _, x := range v.Report.Controls {
		if x.ID == "windows.console-host" {
			c = x
		}
	}
	return c
}

func squat() {
	pid, _ := strconv.Atoi(os.Getenv(envTarget))
	_, _, _ = procFreeConsole.Call()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if r, _, _ := procAttachConsole.Call(uintptr(pid)); r != 0 {
			fmt.Println("on")
			time.Sleep(time.Minute)
			return
		}
	}
	fmt.Println("no console to join")
}

func TestTheConsoleHelperCannotBeTurnedAgainstTheControl(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach")
	}
	if why := attackerTooStrong(); why != "" {
		t.Skip(why)
	}
	const hostAttempt = "copy the console host's handle to it (conhost.exe)"
	const forGood = "this process left its console and did not join it again: "
	noWayIn := func(t *testing.T, v victimInfo, wantHost bool) {
		t.Helper()
		if len(v.Report.Missing()) != 0 {
			t.Errorf("the victim reports controls not in force: %+v", v.Report.Missing())
		}
		got := attack(t, v)[hostAttempt]
		switch {
		case got.OK:
			t.Errorf("the console host's handle read the victim: %q", got.Got)
		case wantHost && !strings.Contains(got.Err, "0x101401"):
			t.Errorf("the console host's handle: %s; want the owner's rights, 0x101401", got.Err)
		case !wantHost && !strings.Contains(got.Err, "no console host"):
			t.Errorf("the victim left its console for good, and: %s; want no console host at all", got.Err)
		}
	}

	t.Run("suspended, read or redirected: refused; ended: the victim leaves its console for good", func(t *testing.T) {
		l := launchVictim(t, "protected", windows.CREATE_NEW_CONSOLE, envAnchorPause+"=4s")
		helper := l.helper(t)
		got := attack(t, victimInfo{PID: int(helper)})
		refused := 0
		for _, a := range attempts {
			o := got[a.name]
			switch {
			case a.name == hostAttempt:
			case o.OK && !stillAllowed[a.name]:
				t.Errorf("against the helper, %q was NOT refused (got %q)", a.name, o.Got)
			case !o.OK:
				refused++
			}
		}
		if o := got["suspend the whole process (NtSuspendProcess)"]; o.OK || o.Name == "" {
			t.Errorf("the helper was suspended, or the attempt was not made: %+v", o)
		}
		t.Logf("%d attempts against the helper were refused", refused)
		v := l.await(t)
		if c := consoleControl(v); !c.OK || !strings.HasPrefix(c.Note, forGood) {
			t.Errorf("with its helper ended, the victim's console control = %+v; want it in force, the console left for good", c)
		}
		noWayIn(t, v, false)
	})

	t.Run("late: the victim leaves its console for good", func(t *testing.T) {
		v := startVictimWith(t, "protected", windows.CREATE_NEW_CONSOLE, envAnchorWait+"=1ns")
		if c := consoleControl(v); !c.OK || !strings.HasPrefix(c.Note, forGood) || !strings.Contains(c.Note, "was not on the console in time") {
			t.Errorf("with its helper late, the victim's console control = %+v; want it in force, the console left for good", c)
		}
		if v.Child["error"] != "" {
			t.Errorf("a victim that left its console for good could not start a command: %s", v.Child["error"])
		}
		noWayIn(t, v, false)
	})

	t.Run("a third program on the console: the console is left and joined all the same", func(t *testing.T) {
		l := launchVictim(t, "protected", windows.CREATE_NEW_CONSOLE, envAnchorPause+"=3s")
		l.helper(t)
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), envHelper+"=squat", envTarget+"="+strconv.Itoa(int(l.pid)))
		var out io.ReadCloser
		var err error
		Ordinary(func() { out, err = c.StdoutPipe() })
		if err != nil {
			t.Fatal(err)
		}
		if err := Start(c); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = c.Process.Kill()
			_ = c.Wait()
		})
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "on" {
			t.Fatalf("the third program did not join the victim's console: %q %v", line, err)
		}
		v := l.await(t)
		if c := consoleControl(v); !c.OK || c.Note != "the console was left and joined again" {
			t.Errorf("with a third program on its console, the victim's console control = %+v", c)
		}
		noWayIn(t, v, true)
	})
}

func TestATamperedThreadIsNotReportedClosed(t *testing.T) {
	if Disabled {
		t.Skip("built with -tags debugattach")
	}
	if why := attackerTooStrong(); why != "" {
		t.Skip(why)
	}
	const prefix = "a thread that existed at start could not be given the access list: "
	for _, tc := range []struct{ what, list, cause, more string }{
		{"its owner refused WRITE_DAC, everyone let in", "D:(D;;WD;;;OW)(A;;GA;;;WD)", threadNotClosed, ""},
		{"its owner refused everything (a walk passes over it)", "D:(D;;GA;;;OW)", threadHidden, ""},
		{"the owner's three rights, and everything for a SID Tenant lacks", "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x101001;;;OW)(A;;GA;;;LS)", threadUnreadable, ""},
		{"the restricted list, and one entry more for a SID Tenant lacks", "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x121001;;;OW)(A;;GA;;;LS)", threadNotClosed, ""},
		{"one hidden, and one that was handled ended", "D:P(D;;0x1fffff;;;OW)", threadHidden, envEndWalked + "=1"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			env := []string{envTamperThread + "=" + tc.list}
			if tc.more != "" {
				env = append(env, tc.more)
			}
			v := startVictim(t, "protected", env...)
			var c Control
			for _, x := range v.Report.Controls {
				if x.ID == "windows.thread-dacl" {
					c = x
				}
			}
			if c.OK || c.Reason != prefix+tc.cause {
				t.Errorf("windows.thread-dacl: ok=%v reason %q; want it off, for %q", c.OK, c.Reason, prefix+tc.cause)
			}
			t.Logf("thread-dacl ok=%v reason=%q detail=%q", c.OK, c.Reason, c.Detail)
		})
	}
	t.Run("more threads than a starting Tenant has", func(t *testing.T) {
		start := time.Now()
		v := startVictim(t, "protected", envThreads+"="+strconv.Itoa(maxThreads))
		took := time.Since(start)
		for _, c := range v.Report.Controls {
			if c.ID == "windows.thread-dacl" && (c.OK || c.Reason != threadsTooMany) {
				t.Errorf("windows.thread-dacl with %d threads more: ok=%v reason %q; want it off, for %q", maxThreads, c.OK, c.Reason, threadsTooMany)
			}
			if c.ID == "windows.thread-dacl" {
				t.Logf("thread-dacl ok=%v reason=%q detail=%q; the victim was up in %v", c.OK, c.Reason, c.Detail, took)
			}
		}
	})
}

func consoleHostsOf(pid uint32) []uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []uint32
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if pe.ParentProcessID == pid && (name == "conhost.exe" || name == "openconsole.exe") && startedBy(pe.ProcessID, pid) {
			out = append(out, pe.ProcessID)
		}
	}
	return out
}

type handleEntry struct {
	Object     uintptr
	PID        uintptr
	Handle     uintptr
	Granted    uint32
	BackTrace  uint16
	TypeIndex  uint16
	Attributes uint32
	Reserved   uint32
}

func systemHandles() ([]handleEntry, error) {
	size := uint32(1 << 22)
	for {
		buf := make([]byte, size)
		var n uint32
		err := windows.NtQuerySystemInformation(64, unsafe.Pointer(&buf[0]), size, &n)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH {
			size = n + 1<<20
			continue
		}
		if err != nil {
			return nil, err
		}
		count := *(*uintptr)(unsafe.Pointer(&buf[0]))
		return unsafe.Slice((*handleEntry)(unsafe.Pointer(&buf[2*unsafe.Sizeof(uintptr(0))])), count), nil
	}
}

func init() {
	attempts = append([]attempt{{"copy the console host's handle to it (conhost.exe)", func(v victimInfo) (string, error) {
		hosts := consoleHostsOf(uint32(v.PID))
		if len(hosts) == 0 {
			return "", errors.New("it has no console host of its own (it shares a console someone else started)")
		}
		mine, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(v.PID))
		if err != nil {
			return "", err
		}
		defer windows.CloseHandle(mine)
		all, err := systemHandles()
		if err != nil {
			return "", err
		}
		processType := uint16(0)
		for _, e := range all {
			if uint32(e.PID) == windows.GetCurrentProcessId() && windows.Handle(e.Handle) == mine {
				processType = e.TypeIndex
			}
		}
		same := windows.NewLazySystemDLL("kernelbase.dll").NewProc("CompareObjectHandles")
		var held []string
		for _, host := range hosts {
			hp, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, host)
			if err != nil {
				return "", fmt.Errorf("open its console host: %w", err)
			}
			defer windows.CloseHandle(hp)
			for _, e := range all {
				if uint32(e.PID) != host || e.TypeIndex != processType {
					continue
				}
				var dup windows.Handle
				if windows.DuplicateHandle(hp, windows.Handle(e.Handle), windows.CurrentProcess(), &dup, 0, false, windows.DUPLICATE_SAME_ACCESS) != nil {
					continue
				}
				if r, _, _ := same.Call(uintptr(dup), uintptr(mine)); r == 0 {
					windows.CloseHandle(dup)
					continue
				}
				held = append(held, fmt.Sprintf("%#x", e.Granted))
				if e.Granted&windows.PROCESS_VM_READ != 0 {
					b := make([]byte, v.Len)
					var n uintptr
					err := windows.ReadProcessMemory(dup, v.Addr, &b[0], uintptr(len(b)), &n)
					windows.CloseHandle(dup)
					if err == nil && string(b) == v.Marker {
						return fmt.Sprintf("read the marker through the console host's handle (%#x)", e.Granted), nil
					}
					return "", fmt.Errorf("the console host's handle carries %#x but the read failed: %v", e.Granted, err)
				}
				windows.CloseHandle(dup)
			}
		}
		return "", fmt.Errorf("the console host's handle to it carries %s: nothing to read with", strings.Join(held, ", "))
	}}}, attempts...)
}
