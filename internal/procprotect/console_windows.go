package procprotect

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const anchorArg = "__console-anchor"

var anchorWait = 30 * time.Second

const attachWait = 3 * time.Second

var anchorUp func(pid uint32)

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
	procAttachConsole         = kernel32.NewProc("AttachConsole")
	procSetConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

var consoleRejoined bool

func consoleClients() []uint32 {
	buf := make([]uint32, 64)
	for {
		n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			return nil
		}
		if int(n) <= len(buf) {
			return buf[:n]
		}
		buf = make([]uint32, n)
	}
}

type stdStream struct {
	which   uint32
	file    **os.File
	sys     *syscall.Handle
	device  string
	saved   windows.Handle
	console bool
}

func stdStreams() []*stdStream {
	return []*stdStream{
		{which: windows.STD_INPUT_HANDLE, file: &os.Stdin, sys: &syscall.Stdin, device: "CONIN$"},
		{which: windows.STD_OUTPUT_HANDLE, file: &os.Stdout, sys: &syscall.Stdout, device: "CONOUT$"},
		{which: windows.STD_ERROR_HANDLE, file: &os.Stderr, sys: &syscall.Stderr, device: "CONOUT$"},
	}
}

func isConsole(h windows.Handle) bool {
	var mode uint32
	return h != 0 && h != windows.InvalidHandle && windows.GetConsoleMode(h, &mode) == nil
}

func sysfd(f *os.File) (p *syscall.Handle) {
	defer func() {
		if recover() != nil {
			p = nil
		}
	}()
	if f == nil {
		return nil
	}
	fd := reflect.ValueOf(f).Elem().Field(0).Elem().FieldByName("pfd").FieldByName("Sysfd")
	if !fd.IsValid() || fd.Kind() != reflect.Uintptr || !fd.CanAddr() {
		return nil
	}
	p = (*syscall.Handle)(unsafe.Pointer(fd.UnsafeAddr()))
	if *p != syscall.Handle(f.Fd()) {
		return nil
	}
	return p
}

func goCtrlHandler() uintptr {
	probe := windows.NewCallback(func(uint32) uintptr { return 0 })
	for back := uintptr(1); back <= 1<<16; back++ {
		if r, _, _ := procSetConsoleCtrlHandler.Call(probe-back, 0); r != 0 {
			return probe - back
		}
	}
	return 0
}

func rejoinConsole() (note string, err error) {
	if consoleRejoined {
		return "", nil
	}
	clients := consoleClients()
	if len(clients) == 0 {
		return "this process has no console", nil
	}
	streams := stdStreams()
	for _, s := range streams {
		s.saved, _ = windows.GetStdHandle(s.which)
		if s.console = isConsole(s.saved); s.console && sysfd(*s.file) == nil {
			return "", errors.New("this Go toolchain's standard streams cannot be pointed at the console again, so the console was not left")
		}
	}
	handler := goCtrlHandler()
	if handler == 0 {
		return "", errors.New("the Go runtime's console control handler was not found, so the console was not left")
	}
	defer procSetConsoleCtrlHandler.Call(handler, 1)

	why := ""
	target := uint32(os.Getppid())
	if slices.Contains(clients, target) && target != windows.GetCurrentProcessId() {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, target); err == nil {
			defer windows.CloseHandle(h)
		}
	} else {
		end, pid, err := startAnchor()
		if err != nil {
			why = "the helper that keeps a console open " + err.Error()
		} else {
			defer end()
			target = pid
			if anchorUp != nil {
				anchorUp(pid)
			}
		}
	}

	if r, _, e := procFreeConsole.Call(); r == 0 {
		return "", fmt.Errorf("FreeConsole: %w", e)
	}
	consoleRejoined = true
	for _, s := range streams {
		if s.console {
			s.set(windows.InvalidHandle)
		}
	}
	if why == "" {
		for deadline := time.Now().Add(attachWait); ; time.Sleep(10 * time.Millisecond) {
			r, _, e := procAttachConsole.Call(uintptr(target))
			if r != 0 {
				why = ""
				break
			}
			why = "AttachConsole: " + e.Error()
			if time.Now().After(deadline) {
				break
			}
		}
	}
	for _, s := range streams {
		if !s.console {
			_ = windows.SetStdHandle(s.which, s.saved)
			continue
		}
		device := s.device
		if why != "" {
			device = "NUL"
		}
		sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
		h, err := windows.CreateFile(windows.StringToUTF16Ptr(device), windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &sa, windows.OPEN_EXISTING, 0, 0)
		if err != nil && why == "" {
			why = "opening " + s.device + ": " + err.Error()
			_, _, _ = procFreeConsole.Call()
			h, _ = windows.CreateFile(windows.StringToUTF16Ptr("NUL"), windows.GENERIC_READ|windows.GENERIC_WRITE,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &sa, windows.OPEN_EXISTING, 0, 0)
		}
		s.set(h)
	}
	if why != "" {
		return "this process left its console and did not join it again: " + why, nil
	}
	return "the console was left and joined again", nil
}

func (s *stdStream) set(h windows.Handle) {
	_ = windows.SetStdHandle(s.which, h)
	*s.sys = syscall.Handle(h)
	if p := sysfd(*s.file); p != nil {
		*p = syscall.Handle(h)
	}
}

func startAnchor() (end func(), pid uint32, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, 0, errors.New("could not be started: " + err.Error())
	}
	sd, err := windows.SecurityDescriptorFromString(processSDDL)
	var tsd *windows.SECURITY_DESCRIPTOR
	if err == nil {
		tsd, err = windows.SecurityDescriptorFromString(threadSDDL)
	}
	if err != nil {
		return nil, 0, errors.New("could not be started: " + err.Error())
	}
	closed := &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: uintptr(unsafe.Pointer(sd))}
	closedThread := &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: uintptr(unsafe.Pointer(tsd))}
	c := exec.Command(exe, anchorArg)
	c.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot")}
	c.SysProcAttr = &syscall.SysProcAttr{ProcessAttributes: closed, ThreadAttributes: closedThread}
	var in io.WriteCloser
	Ordinary(func() { in, err = c.StdinPipe() })
	if err == nil {
		err = c.Start()
	}
	runtime.KeepAlive(sd)
	runtime.KeepAlive(tsd)
	if err != nil {
		return nil, 0, errors.New("could not be started: " + err.Error())
	}
	gone := make(chan struct{})
	go func() {
		_ = c.Wait()
		close(gone)
	}()
	end = func() {
		_ = c.Process.Kill()
		in.Close()
		<-gone
	}
	pid = uint32(c.Process.Pid)
	for deadline := time.Now().Add(anchorWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if slices.Contains(consoleClients(), pid) {
			return end, pid, nil
		}
		select {
		case <-gone:
			in.Close()
			return nil, 0, errors.New("ended before it was on the console")
		default:
		}
	}
	end()
	return nil, 0, errors.New("was not on the console in time")
}

func anchor() {
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}
