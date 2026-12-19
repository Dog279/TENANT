//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"tenant/internal/procprotect"
)

const sessionWatchArg = "__session-watch"

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmDestroyWatch    = 0x8000 + 1
)

var sessionEndWait = 4500 * time.Millisecond

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procFindWindowW              = user32.NewProc("FindWindowW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procSendMessageW             = user32.NewProc("SendMessageW")
	procGetModuleHandleW         = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	X, Y    int32
	Private uint32
}

type sessionWatch struct {
	hwnd     uintptr
	ending   chan struct{}
	finished chan struct{}
	endOnce  sync.Once
	finOnce  sync.Once
}

var (
	sessionClassOnce sync.Once
	sessionClassErr  error
	sessionClassName = func() *uint16 { p, _ := windows.UTF16PtrFromString("TenantSessionEnd"); return p }()
	sessionWatches   sync.Map
)

type sessionHelper struct {
	cmd      *exec.Cmd
	say      io.WriteCloser
	ending   chan struct{}
	endOnce  sync.Once
	finished atomic.Bool
}

var serveSessionHelper atomic.Pointer[sessionHelper]

const sessionHelperStart = 15 * time.Second

const maxHelperLine = 4096

func serveWindowTitle(dataDir string) string { return sessionWindowTitle("serve", dataDir) }

func sessionWindowTitle(what, dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return "tenant " + what + " " + strings.ToLower(filepath.Clean(dir))
}

func watchSessionEnd(what, dir string, hide bool) (ending <-chan struct{}, err error) {
	if ok, _ := svc.IsWindowsService(); ok {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	mode := "show"
	if hide {
		mode = "hide"
	}
	c := exec.Command(exe, sessionWatchArg, mode, sessionWindowTitle(what, dir))
	c.Env = append([]string{"SystemRoot=" + os.Getenv("SystemRoot")}, sessionHelperEnv...)
	h := &sessionHelper{cmd: c, ending: make(chan struct{})}
	var out io.ReadCloser
	procprotect.Child(c)
	procprotect.Ordinary(func() {
		if h.say, err = c.StdinPipe(); err == nil {
			if out, err = c.StdoutPipe(); err == nil {
				err = c.Start()
			}
		}
	})
	if err != nil {
		return nil, fmt.Errorf("the helper that owns serve's window did not start: %w", err)
	}
	lines := helperLines(out)
	ready := make(chan error, 1)
	go func() {
		var err error
		switch {
		case !lines.Scan():
			if err = lines.Err(); err == nil {
				err = io.ErrUnexpectedEOF
			}
		case strings.TrimSpace(lines.Text()) != "ready":
			err = errors.New(strings.TrimSpace(lines.Text()))
		}
		ready <- err
	}()
	select {
	case err = <-ready:
	case <-time.After(sessionHelperStart):
		err = errors.New("it did not make its window in time")
	}
	if err != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
		return nil, fmt.Errorf("the helper that owns serve's window: %w", err)
	}
	go func() {
		if followHelper(lines, func() { h.endOnce.Do(func() { close(h.ending) }) }) != nil {
			_ = c.Process.Kill()
		}
		_ = c.Wait()
		if !h.finished.Load() {
			sysUnavailable.Log(context.Background(), "component", "the helper that owns serve's window",
				"effect", "serve runs on, but a logoff, a shutdown and `tenant service stop` now end it without a clean stop", "err", "it ended")
		}
	}()
	serveSessionHelper.Store(h)
	return h.ending, nil
}

func helperLines(out io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(out)
	s.Buffer(make([]byte, 0, 256), maxHelperLine)
	return s
}

func followHelper(lines *bufio.Scanner, ending func()) error {
	for lines.Scan() {
		if strings.TrimSpace(lines.Text()) == "ending" {
			ending()
		}
	}
	return lines.Err()
}

func sessionEndFinished() {
	if h := serveSessionHelper.Load(); h != nil && !h.finished.Swap(true) {
		_, _ = io.WriteString(h.say, "finished\n")
	}
}

func runSessionWatcher() (was bool, code int) {
	if len(os.Args) != 4 || os.Args[1] != sessionWatchArg {
		return false, 0
	}
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	_, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessShutdownParameters").Call(0x3ff, 0)
	if os.Args[2] == "hide" {
		if hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call(); hwnd != 0 {
			_, _, _ = user32.NewProc("ShowWindow").Call(hwnd, 0)
		}
	}
	w, err := newSessionWatch(os.Args[3])
	if err != nil {
		fmt.Println(strings.ReplaceAll(err.Error(), "\n", " "))
		return true, 1
	}
	fmt.Println("ready")
	go func() {
		<-w.ending
		fmt.Println("ending")
	}()
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\n')
		if strings.TrimSpace(line) == "finished" {
			w.done()
		}
		if err != nil {
			break
		}
	}
	w.done()
	return true, 0
}

func newSessionWatch(title string) (*sessionWatch, error) {
	t, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return nil, err
	}
	w := &sessionWatch{ending: make(chan struct{}), finished: make(chan struct{})}
	ready := make(chan error, 1)
	go w.loop(t, ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return w, nil
}

func (w *sessionWatch) done() {
	w.finOnce.Do(func() {
		close(w.finished)
		_, _, _ = procPostMessageW.Call(w.hwnd, wmDestroyWatch, 0, 0)
	})
}

func (w *sessionWatch) loop(title *uint16, ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	inst, _, _ := procGetModuleHandleW.Call(0)
	sessionClassOnce.Do(func() {
		wc := wndClassEx{WndProc: windows.NewCallback(sessionWndProc), Instance: inst, ClassName: sessionClassName}
		wc.Size = uint32(unsafe.Sizeof(wc))
		if atom, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
			sessionClassErr = fmt.Errorf("RegisterClassEx: %w", e)
		}
	})
	if sessionClassErr != nil {
		ready <- sessionClassErr
		return
	}
	hwnd, _, e := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(sessionClassName)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, inst, 0)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowEx: %w", e)
		return
	}
	w.hwnd = hwnd
	sessionWatches.Store(hwnd, w)
	defer sessionWatches.Delete(hwnd)
	ready <- nil
	var m winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func sessionWndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	if v, ok := sessionWatches.Load(hwnd); ok {
		w := v.(*sessionWatch)
		switch msg {
		case wmQueryEndSession:
			return 1
		case wmEndSession:
			if wparam != 0 {
				w.endOnce.Do(func() { close(w.ending) })
				select {
				case <-w.finished:
				case <-time.After(sessionEndWait):
				}
			}
			return 0
		case wmClose:
			w.endOnce.Do(func() { close(w.ending) })
			return 0
		case wmDestroyWatch:
			_, _, _ = procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r
}

func askServeToStop(dataDir string, wait time.Duration) bool {
	title, err := windows.UTF16PtrFromString(serveWindowTitle(dataDir))
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(sessionClassName)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid == windows.GetCurrentProcessId() {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if ok, _, _ := procPostMessageW.Call(hwnd, wmClose, 0, 0); ok == 0 {
		return false
	}
	ev, err := windows.WaitForSingleObject(h, uint32(wait/time.Millisecond))
	return err == nil && ev == windows.WAIT_OBJECT_0
}
