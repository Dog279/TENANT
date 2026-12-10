//go:build windows && (amd64 || arm64)

package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows is worked in-process, through user32 and gdi32: BitBlt takes the
// picture, WindowFromPoint and GetForegroundWindow say what an action would
// act on, and SendInput sends the events. Nothing is started and nothing is
// asked of the user: Windows has no permission for either, only three walls,
// which State and Send report.
//
//   - Session 0. A Windows service (`tenant service install --system`, or a
//     fleet child installed as SYSTEM) runs where there is no screen.
//   - The secure desktop. While the screen is locked, or a sign-in or
//     administrator prompt is up, no program on the user's desktop may see it
//     or send to it.
//   - Integrity levels. A program that runs as administrator takes no input
//     from one that does not, and Windows drops it without saying so; Send
//     asks first instead.
//
// Every call runs on one locked OS thread that is per-monitor DPI aware, so
// that every position, every display and every picture is in the screen's
// own pixels whatever each display's scale. Without it Windows answers a
// program in made-up units scaled to the main display.
//
// The build is 64-bit only: WindowFromPoint takes a POINT by value, which is
// one register there.

// Built reports whether Native is a real Driver on this operating system.
const Built = true

// Native returns this machine's Driver.
func Native() Driver { return win{} }

type win struct{}

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	pSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	pEnumDisplayMonitors          = user32.NewProc("EnumDisplayMonitors")
	pGetMonitorInfoW              = user32.NewProc("GetMonitorInfoW")
	pGetDC                        = user32.NewProc("GetDC")
	pReleaseDC                    = user32.NewProc("ReleaseDC")
	pGetCursorInfo                = user32.NewProc("GetCursorInfo")
	pGetIconInfo                  = user32.NewProc("GetIconInfo")
	pDrawIconEx                   = user32.NewProc("DrawIconEx")
	pWindowFromPoint              = user32.NewProc("WindowFromPoint")
	pGetAncestor                  = user32.NewProc("GetAncestor")
	pGetClassNameW                = user32.NewProc("GetClassNameW")
	pGetWindowTextW               = user32.NewProc("GetWindowTextW")
	pFindWindowExW                = user32.NewProc("FindWindowExW")
	pGetDlgItem                   = user32.NewProc("GetDlgItem")
	pSendInput                    = user32.NewProc("SendInput")
	pSetCursorPos                 = user32.NewProc("SetCursorPos")
	pGetCursorPos                 = user32.NewProc("GetCursorPos")
	pGetSystemMetrics             = user32.NewProc("GetSystemMetrics")
	pSetForegroundWindow          = user32.NewProc("SetForegroundWindow")
	pBringWindowToTop             = user32.NewProc("BringWindowToTop")
	pShowWindow                   = user32.NewProc("ShowWindow")
	pIsIconic                     = user32.NewProc("IsIconic")
	pAttachThreadInput            = user32.NewProc("AttachThreadInput")
	pMapVirtualKeyW               = user32.NewProc("MapVirtualKeyW")
	pVkKeyScanExW                 = user32.NewProc("VkKeyScanExW")
	pGetWindow                    = user32.NewProc("GetWindow")
	pGetWindowLongPtrW            = user32.NewProc("GetWindowLongPtrW")
	pGetWindowRect                = user32.NewProc("GetWindowRect")
	pToUnicodeEx                  = user32.NewProc("ToUnicodeEx")
	pGetKeyState                  = user32.NewProc("GetKeyState")
	pOpenInputDesktop             = user32.NewProc("OpenInputDesktop")
	pCloseDesktop                 = user32.NewProc("CloseDesktop")
	pGetUserObjectInformationW    = user32.NewProc("GetUserObjectInformationW")

	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pGetDIBits              = gdi32.NewProc("GetDIBits")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
)

const (
	dpiPerMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, (HANDLE)-4

	smSwapButton = 23
	smXVirtual   = 76
	smYVirtual   = 77
	smCXVirtual  = 78
	smCYVirtual  = 79

	gaRoot = 2

	srcCopy    = 0x00CC0020
	captureBlt = 0x40000000
	diNormal   = 3

	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseVirtual    = 0x4000
	mouseAbsolute   = 0x8000
	wheelDelta      = 120

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004

	vkShift = 0xA0 // the left ones: a chord is pressed the way a person presses it
	vkCtrl  = 0xA2
	vkAlt   = 0xA4
	vkWin   = 0x5B

	vkShiftAny = 0x10 // either Shift, as a keyboard state reads it
	vkCapital  = 0x14 // Caps Lock
)

// onScreen runs f on a locked thread that is per-monitor DPI aware, and
// puts the thread back as it was.
func onScreen[T any](f func() (T, error)) (T, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old, _, _ := pSetThreadDpiAwarenessContext.Call(dpiPerMonitorV2)
	if old == 0 {
		var zero T
		return zero, errors.New("this version of Windows cannot report the screen in its own pixels (Windows 10 1703 or later is needed)")
	}
	defer pSetThreadDpiAwarenessContext.Call(old)
	return f()
}

// winWall says why nothing on this desktop can be seen or sent to right now,
// or "".
func winWall() string {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err == nil && session == 0 {
		return "Tenant is running as a Windows service (session 0), where there is no screen. " +
			"Computer use needs Tenant in the signed-in person's session: the terminal app, `tenant service install` without --system (a task at logon), " +
			"or on a fleet machine `tenant child install --dir`."
	}
	if name := winInputDesktop(); name != "default" {
		return "The screen is locked, or Windows is showing its secure desktop (a sign-in or administrator prompt). Unlock it or answer the prompt, then try again."
	}
	return ""
}

// winInputDesktop names the desktop that gets the keyboard and the pointer,
// in lower case: "default" is the person's, anything else (or "") is one no
// program of theirs may reach.
func winInputDesktop() string {
	const desktopReadObjects = 0x0001
	h, _, _ := pOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return ""
	}
	defer pCloseDesktop.Call(h)
	var buf [64]uint16
	var n uint32
	const uoiName = 2
	if ok, _, _ := pGetUserObjectInformationW.Call(h, uoiName, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n))); ok == 0 {
		return ""
	}
	return strings.ToLower(windows.UTF16ToString(buf[:]))
}

func (win) State(context.Context) (State, error) {
	return onScreen(func() (State, error) {
		if wall := winWall(); wall != "" {
			return State{Grant: wall}, nil
		}
		ds, err := winDisplays()
		if err != nil {
			return State{}, err
		}
		return State{Screen: true, Input: true, Displays: ds, Front: winKeyboard().Name}, nil
	})
}

type monitorInfo struct {
	size          uint32
	monitor, work windows.Rect
	flags         uint32
}

var (
	monitorsMu  sync.Mutex
	monitorsOut []Display
	monitorsCB  = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(h, _, _, _ uintptr) uintptr {
			mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
			if ok, _, _ := pGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&mi))); ok != 0 {
				r := mi.monitor
				monitorsOut = append(monitorsOut, Display{Main: mi.flags&1 != 0,
					Area: Rect{X: float64(r.Left), Y: float64(r.Top), W: float64(r.Right - r.Left), H: float64(r.Bottom - r.Top)}})
			}
			return 1
		})
	})
)

// winDisplays lists the displays, the main one first, in pixels from the
// main display's top-left corner.
func winDisplays() ([]Display, error) {
	monitorsMu.Lock()
	defer monitorsMu.Unlock()
	monitorsOut = nil
	if ok, _, err := pEnumDisplayMonitors.Call(0, 0, monitorsCB(), 0); ok == 0 {
		return nil, fmt.Errorf("EnumDisplayMonitors: %w", err)
	}
	ds := monitorsOut
	slices.SortStableFunc(ds, func(a, b Display) int {
		switch {
		case a.Main == b.Main:
			return 0
		case a.Main:
			return -1
		}
		return 1
	})
	return ds, nil
}

type bitmapInfoHeader struct {
	size                        uint32
	width, height               int32
	planes, bitCount            uint16
	compression, sizeImage      uint32
	xPerMeter, yPerMeter        int32
	colorsUsed, colorsImportant uint32
}

// Capture takes the picture with the pointer drawn in, so the model can see
// where a move left it.
func (win) Capture(_ context.Context, r Rect) ([]byte, error) {
	return onScreen(func() ([]byte, error) {
		if wall := winWall(); wall != "" {
			return nil, fmt.Errorf("%w to read the screen. %s", ErrNoAccess, wall)
		}
		x, y, w, h := int32(r.X), int32(r.Y), int32(r.W), int32(r.H)
		if w < 1 || h < 1 {
			return nil, errors.New("nothing to take a picture of")
		}
		screen, _, _ := pGetDC.Call(0)
		if screen == 0 {
			return nil, errors.New("GetDC: the screen cannot be read")
		}
		defer pReleaseDC.Call(0, screen)
		mem, _, _ := pCreateCompatibleDC.Call(screen)
		if mem == 0 {
			return nil, errors.New("CreateCompatibleDC failed")
		}
		defer pDeleteDC.Call(mem)
		bmp, _, _ := pCreateCompatibleBitmap.Call(screen, uintptr(w), uintptr(h))
		if bmp == 0 {
			return nil, fmt.Errorf("CreateCompatibleBitmap %dx%d failed", w, h)
		}
		defer pDeleteObject.Call(bmp)
		old, _, _ := pSelectObject.Call(mem, bmp)
		ok, _, err := pBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(x), uintptr(y), srcCopy|captureBlt)
		if ok == 0 {
			pSelectObject.Call(mem, old)
			return nil, fmt.Errorf("BitBlt: %w", err)
		}
		winDrawPointer(mem, x, y)
		pSelectObject.Call(mem, old)                                          // GetDIBits reads a bitmap no DC holds
		bi := bitmapInfoHeader{width: w, height: -h, planes: 1, bitCount: 32} // top-down, BGRA
		bi.size = uint32(unsafe.Sizeof(bi))
		pix := make([]byte, int(w)*int(h)*4)
		if n, _, _ := pGetDIBits.Call(mem, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi)), 0); n == 0 {
			return nil, errors.New("GetDIBits: the picture could not be read back")
		}
		return winPNG(pix, int(w), int(h))
	})
}

// winPNG encodes a top-down BGRA picture as an opaque PNG.
func winPNG(bgra []byte, w, h int) ([]byte, error) {
	for i := 0; i+3 < len(bgra); i += 4 {
		bgra[i], bgra[i+2], bgra[i+3] = bgra[i+2], bgra[i], 0xFF
	}
	img := &image.NRGBA{Pix: bgra, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// winDrawPointer draws the pointer into a picture whose top-left corner is
// the screen's x,y. BitBlt leaves it out.
func winDrawPointer(dc uintptr, x, y int32) {
	var ci struct {
		size, flags uint32
		cursor      uintptr
		x, y        int32
	}
	ci.size = uint32(unsafe.Sizeof(ci))
	if ok, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok == 0 || ci.flags&1 == 0 || ci.cursor == 0 {
		return // hidden, as it is while typing in some programs
	}
	var ii struct {
		icon        int32
		xHot, yHot  uint32
		mask, color uintptr
	}
	if ok, _, _ := pGetIconInfo.Call(ci.cursor, uintptr(unsafe.Pointer(&ii))); ok == 0 {
		return
	}
	for _, b := range []uintptr{ii.mask, ii.color} {
		if b != 0 {
			defer pDeleteObject.Call(b)
		}
	}
	pDrawIconEx.Call(dc, uintptr(ci.x-int32(ii.xHot)-x), uintptr(ci.y-int32(ii.yHot)-y), ci.cursor, 0, 0, 0, 0, diNormal)
}

func winClass(h uintptr) string {
	var buf [256]uint16
	n, _, _ := pGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

func winTitle(h uintptr) string {
	var buf [512]uint16
	n, _, _ := pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

func winPID(h uintptr) int {
	var pid uint32
	_, _ = windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
	return int(pid)
}

// winTaskbar are the classes of the taskbar on the main display and on the
// others: the Dock's counterpart.
var winTaskbar = []string{"Shell_TrayWnd", "Shell_SecondaryTrayWnd"}

// winAt names what is on top at p: the program whose top-level window is
// there, the taskbar, or nothing.
func winAt(p Point) Target {
	x, y := int32(p.X), int32(p.Y)
	h, _, _ := pWindowFromPoint.Call(uintptr(uint32(x)) | uintptr(uint32(y))<<32)
	if h == 0 {
		return Target{Where: OnNothing}
	}
	root, _, _ := pGetAncestor.Call(h, gaRoot)
	if root == 0 {
		root = h
	}
	if slices.Contains(winTaskbar, winClass(root)) {
		return Target{Name: "the taskbar", Where: OnDock}
	}
	return winTarget(root, OnWindow)
}

// winKeyboard names the program that has the keyboard.
func winKeyboard() Target {
	h := uintptr(windows.GetForegroundWindow())
	if h == 0 {
		return Target{Where: OnKeyboard} // between two windows, or the secure desktop
	}
	return winTarget(h, OnKeyboard)
}

// winTarget names the program of top-level window root. A Store app's
// window belongs to ApplicationFrameHost, which only draws its frame; the
// program is the one whose window is inside it.
func winTarget(root uintptr, where string) Target {
	class := winClass(root)
	pid := winPID(root)
	if class == "ApplicationFrameWindow" {
		core, _ := windows.UTF16PtrFromString("Windows.UI.Core.CoreWindow")
		if c, _, _ := pFindWindowExW.Call(root, 0, uintptr(unsafe.Pointer(core)), 0); c != 0 {
			pid = winPID(c)
		}
	}
	prog := winProgram(pid)
	title := winTitle(root)
	run := winRunDialog(root, class)
	if run {
		prog.name = "the Run dialog" // Explorer's or Task Manager's: the card and a refusal say what it is
	}
	if class == "ApplicationFrameWindow" && strings.EqualFold(filepath.Base(prog.exe), "ApplicationFrameHost.exe") && title != "" {
		prog.name = title // a suspended Store app has no window inside the frame to find it by
	}
	return Target{Name: prog.name, Title: title, Where: where, PID: pid,
		ID: "hwnd:" + strconv.FormatUint(uint64(root), 16), Shell: run || winShell(prog.exe, class, pid),
		Tenant: pid > 0 && slices.Contains(winAncestors(), pid)}
}

type winProg struct{ name, exe string }

var winDescriptions sync.Map // exe path → its FileDescription, "" when it has none

// winProgram names a process as the operator knows it: its file's
// description ("Notepad", "Microsoft Edge"), else its file name.
func winProgram(pid int) winProg {
	if pid == 0 {
		return winProg{}
	}
	exe := winExe(pid)
	if exe == "" {
		return winProg{name: "process " + strconv.Itoa(pid)}
	}
	desc, ok := winDescriptions.Load(exe)
	if !ok {
		desc, _ = winDescriptions.LoadOrStore(exe, winDescription(exe))
	}
	name := desc.(string)
	if name == "" || strings.EqualFold(name, filepath.Base(exe)) {
		name = filepath.Base(exe) // some describe themselves by file name: Notepad says "Notepad.exe"
	}
	if strings.EqualFold(filepath.Ext(name), ".exe") {
		name = name[:len(name)-4]
	}
	return winProg{name: name, exe: exe}
}

func winExe(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func winDescription(exe string) string {
	size, err := windows.GetFileVersionInfoSize(exe, nil)
	if err != nil || size == 0 {
		return ""
	}
	info := make([]byte, size)
	if windows.GetFileVersionInfo(exe, 0, size, unsafe.Pointer(&info[0])) != nil {
		return ""
	}
	langs := []string{"040904b0", "040904e4", "000004b0"}
	var p unsafe.Pointer
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&p), &n) == nil && n >= 4 {
		for _, t := range unsafe.Slice((*[2]uint16)(p), n/4) {
			langs = append([]string{fmt.Sprintf("%04x%04x", t[0], t[1])}, langs...)
		}
	}
	for _, l := range langs {
		if windows.VerQueryValue(unsafe.Pointer(&info[0]), `\StringFileInfo\`+l+`\FileDescription`, unsafe.Pointer(&p), &n) == nil && n > 1 {
			if d := strings.TrimSpace(windows.UTF16PtrToString((*uint16)(p))); d != "" {
				return d
			}
		}
	}
	return ""
}

// winShells are the programs whose keyboard runs commands, by file name:
// the shells (a console window reports the program running in it), the
// terminals, and the code editors that have a terminal inside them. The
// terminal Tenant itself runs in is one too, whatever it is (winAncestors).
// The management console is on it for Task Scheduler and the snap-ins like
// it (Services, Group Policy, Event Viewer): what is typed into their forms
// is a command Windows runs later, as another account if the form says so.
// The Run dialog is known by what is in it, not by a name (winRunDialog).
//
// ponytail: a list of the ones in common use, as on macOS. Every action still
// asks the operator first, naming the program; this stops the ones that
// would be easy to miss. Add a program here when one turns up.
var winShells = []string{
	"cmd.exe", "powershell.exe", "pwsh.exe", "powershell_ise.exe", "conhost.exe", "openconsole.exe",
	"windowsterminal.exe", "wt.exe", "wsl.exe", "wslhost.exe", "bash.exe", "mintty.exe",
	"alacritty.exe", "wezterm-gui.exe", "hyper.exe", "tabby.exe", "conemu.exe", "conemu64.exe", "warp.exe",
	"putty.exe", "kitty.exe", "mobaxterm.exe", "termius.exe",
	"code.exe", "code - insiders.exe", "vscodium.exe", "cursor.exe", "windsurf.exe", "zed.exe", "devenv.exe",
	"idea64.exe", "goland64.exe", "pycharm64.exe", "webstorm64.exe", "rider64.exe", "clion64.exe",
	"phpstorm64.exe", "rubymine64.exe", "datagrip64.exe", "rustrover64.exe", "dataspell64.exe",
	"claude.exe",
	"mmc.exe",
}

// winRunBox is the number of the text box in the Run dialog. It is the same
// in every language, which the dialog's title is not, and no other dialog
// of the shell has a control with it.
const winRunBox = 12298

// winRunDialog reports whether top-level window h is the Run dialog: a
// dialog whose control winRunBox is a combo box. What is typed there runs as
// a command, so it is a terminal to the Desk. The dialog belongs to whoever
// opened it: Explorer for Win+R and the Start button's menu, Task Manager
// for "Run new task".
//
// ponytail: the other places that run what is typed are not known this way,
// or at all: the Start menu's search box, an Explorer window's address bar,
// a browser's address bar and its developer console. Typing there is what
// the operator's approval is for, and the docs say so where computer is set
// to allow.
func winRunDialog(h uintptr, class string) bool {
	if class != "#32770" {
		return false
	}
	box, _, _ := pGetDlgItem.Call(h, winRunBox)
	return box != 0 && winClass(box) == "ComboBox"
}

// winShellClasses are window classes that are a terminal whoever draws them:
// the console, Windows Terminal, and mintty (Git Bash, MSYS2, Cygwin).
var winShellClasses = []string{"ConsoleWindowClass", "CASCADIA_HOSTING_WINDOW_CLASS", "PseudoConsoleWindow", "mintty"}

func winShell(exe, class string, pid int) bool {
	return slices.Contains(winShellClasses, class) ||
		slices.Contains(winShells, strings.ToLower(filepath.Base(exe))) ||
		(pid > 0 && slices.Contains(winAncestors(), pid))
}

// winAncestors are the processes this one was started from, nearest first:
// the shell, and the terminal program it runs in.
func winAncestors() []int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	parent := map[uint32]uint32{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		parent[e.ProcessID] = e.ParentProcessID
	}
	var up []int
	seen := map[uint32]bool{}
	for pid := parent[windows.GetCurrentProcessId()]; pid > 4 && !seen[pid] && len(up) < 32; pid = parent[pid] {
		seen[pid] = true
		up = append(up, int(pid))
	}
	return up
}

// winIntegrity is a process's integrity level (0x2000 medium, 0x3000 high:
// an administrator's), or -1 when its token cannot be read.
func winIntegrity(pid int) int {
	var tok windows.Token
	if pid == 0 || pid == int(windows.GetCurrentProcessId()) {
		tok = windows.GetCurrentProcessToken()
	} else {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return -1
		}
		defer windows.CloseHandle(h)
		if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok) != nil {
			return -1
		}
		defer tok.Close()
	}
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &n)
	if n == 0 {
		return -1
	}
	buf := make([]byte, n)
	if windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], n, &n) != nil {
		return -1
	}
	sid := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0])).Label.Sid
	c := sid.SubAuthorityCount()
	if c == 0 {
		return -1
	}
	return int(sid.SubAuthority(uint32(c - 1)))
}

// winAbove says why t takes no input from this process, or nil: it runs at
// a higher integrity level (as administrator, or as the system), and Windows
// would drop every event without a word. A token that cannot be read is
// one of those.
func winAbove(t Target) error {
	if t.PID == 0 {
		return nil
	}
	mine, theirs := winIntegrity(0), winIntegrity(t.PID)
	if mine >= 0 && theirs >= 0 && theirs <= mine {
		return nil
	}
	return fmt.Errorf("%w to click or type in %s: it runs as administrator (or as the system), and Windows lets only a program that does too send it clicks and keys", ErrNoAccess, t.Name)
}

func (win) Aim(_ context.Context, p *Point) (Target, error) {
	return onScreen(func() (Target, error) {
		if wall := winWall(); wall != "" {
			return Target{}, fmt.Errorf("%w to click and type. %s", ErrNoAccess, wall)
		}
		t := winKeyboard()
		if p != nil {
			t = winAt(*p)
		}
		if t.Shell {
			return t, nil // refused or redirected by the rules for a terminal, not by this
		}
		return t, winAbove(t)
	})
}

// errOffTarget: nothing was sent, because something else is where the
// target was.
var errOffTarget = fmt.Errorf("%w: nothing was sent", ErrMoved)

func (win) Send(_ context.Context, t Target, steps []Step) error {
	_, err := onScreen(func() (struct{}, error) { return struct{}{}, winSend(t, steps, winReal) })
	return err
}

// winIO is how a plan reaches Windows. The tests swap it so that nothing is
// sent and the pointer stays where it is.
type winIO struct {
	post    func(in []winInput) error
	move    func(x, y float64) error
	keysOff func(t Target) string
}

var winReal = winIO{post: winPost, move: func(x, y float64) error { return winMoveTo(x, y, winPost) }, keysOff: winKeysOff}

type winPoster func(in []winInput) error

// winSend checks that every pointer step and the first key step would reach
// t, bringing t to the front once if they would not, and then sends the
// steps in order, checking each later key again (a key can itself change
// which program has the keyboard). Whatever it leaves pressed when it stops
// early, it releases.
// winForwardSettle is the rest after a window is brought forward, before
// anything is sent to it.
const winForwardSettle = 150 * time.Millisecond

func winSend(t Target, steps []Step, io winIO) error {
	if wall := winWall(); wall != "" {
		return fmt.Errorf("%w to click and type. %s", ErrNoAccess, wall)
	}
	if err := winAbove(t); err != nil {
		return err
	}
	ev, err := winEvents(steps)
	if err != nil {
		return err
	}
	off := winOff(t, ev)
	if off != "" && (t.Where == OnWindow || t.Where == OnKeyboard) && winForward(t) {
		for range 30 {
			if off = winOff(t, ev); off == "" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if off == "" {
			// The window is in front before the place in it that takes keys
			// has the focus back.
			time.Sleep(winForwardSettle)
		}
	}
	if off != "" {
		return fmt.Errorf("%w, and %s is there instead", errOffTarget, off)
	}
	return ev.run(t, io)
}

// winOff says what the first key step, or any press, release or wheel turn,
// would reach instead of t, or "".
func winOff(t Target, ev winPlan) string {
	for _, p := range ev.at {
		if a := winAt(p); a.PID != t.PID || a.Where != t.Where {
			return cmpOr(a.Name, "something else")
		}
	}
	if ev.keys {
		return winKeysOff(t)
	}
	return ""
}

func winKeysOff(t Target) string {
	if k := winKeyboard(); t.PID == 0 || k.PID != t.PID {
		return cmpOr(k.Name, "another program")
	}
	return ""
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// winForward brings t's window to the front, once. Windows lets a program
// do that only while it owns the keyboard's queue, so this one borrows the
// queue of the program in front for the moment it asks. The window must
// still be the one t was aimed at: a window handle can be reused.
func winForward(t Target) bool {
	h, ok := winHandle(t)
	if !ok || !windows.IsWindow(windows.HWND(h)) || winTarget(h, t.Where).PID != t.PID {
		return false
	}
	if ic, _, _ := pIsIconic.Call(h); ic != 0 {
		const swRestore = 9
		pShowWindow.Call(h, swRestore)
	}
	if ok, _, _ := pSetForegroundWindow.Call(h); ok != 0 && uintptr(windows.GetForegroundWindow()) == h {
		return true
	}
	fg := windows.GetForegroundWindow()
	theirs, _ := windows.GetWindowThreadProcessId(fg, nil)
	mine := windows.GetCurrentThreadId()
	if theirs != 0 && theirs != mine {
		if ok, _, _ := pAttachThreadInput.Call(uintptr(mine), uintptr(theirs), 1); ok != 0 {
			defer pAttachThreadInput.Call(uintptr(mine), uintptr(theirs), 0)
		}
	}
	pBringWindowToTop.Call(h)
	set, _, _ := pSetForegroundWindow.Call(h)
	return set != 0
}

// winInput is INPUT: a type and the largest member of its union, which a
// keyboard event is written over.
type winInput struct {
	kind uint32
	mi   winMouse
}

type winMouse struct {
	dx, dy            int32
	data, flags, time uint32
	extra             uintptr
}

type winKey struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}

func mouseEv(flags uint32, data int32) winInput {
	return winInput{kind: inputMouse, mi: winMouse{data: uint32(data), flags: flags}}
}

func keyEv(vk, scan uint16, flags uint32) winInput {
	in := winInput{kind: inputKeyboard}
	*(*winKey)(unsafe.Pointer(&in.mi)) = winKey{vk: vk, scan: scan, flags: flags}
	return in
}

func (in winInput) key() winKey { return *(*winKey)(unsafe.Pointer(&in.mi)) }

func winPost(in []winInput) error {
	if len(in) == 0 {
		return nil
	}
	n, _, err := pSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	if int(n) == len(in) {
		return nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%w to click and type: Windows refused the input (the screen may be locked or an administrator prompt is up)", ErrNoAccess)
	}
	return fmt.Errorf("SendInput sent %d of %d events: %w", n, len(in), err)
}

// winPlan is steps turned into what Windows is sent: one entry per step,
// and where the presses, releases and wheel turns land.
type winPlan struct {
	steps []winStep
	at    []Point
	keys  bool // there is a key or text step
}

type winStep struct {
	Step
	vk     uint16 // KeyDown, KeyUp
	pieces []string
	keyed  map[rune]winTyped // Text: the characters this layout has a key for
}

// winTyped is the key that types a character on this keyboard layout, and
// whether Shift is held for it.
type winTyped struct {
	vk    uint16
	shift bool
}

// winTextRunes is how many characters go between two checks of who has the
// keyboard.
const winTextRunes = 16

// A character is typed with the key that makes it on the keyboard layout,
// as a person types it, and only one the layout has no key for (a symbol, an
// emoji, a letter of another alphabet) is sent as a Unicode character. A
// Unicode key does not carry its character in the message the program reads:
// a program that reads it late, as Windows 11's Notepad does, reads whichever
// was sent last ("TTTTTTenant", "fffffrom", found in the first Windows trial).
// A real key carries its own.
//
// Each character waits for the one before to be read. Notepad loses keys that
// come faster than it reads them, and nothing Windows offers says when it has
// (WaitForInputIdle and a WM_NULL round trip both answer at once). Measured on
// Notepad over 272 characters: real keys 12 ms apart lost 8, 16 ms lost 2,
// 20 and 25 ms none; Unicode characters 20 ms apart lost some, 40 ms none.
// The gaps leave room for a slower machine.
var (
	winCharGap    = 30 * time.Millisecond // after a character typed with its key
	winUnicodeGap = 40 * time.Millisecond // after one sent as Unicode
)

// winKeyFor is the key, and Shift, that types r on the layout, checked by
// asking the layout what that key makes, with Caps Lock as it is; ok is false
// when none does without other modifiers (AltGr is never held: ctrl+alt with
// a key is a shortcut in some programs).
func winKeyFor(r rune, layout uintptr, caps bool) (winTyped, bool) {
	if r > 0xFFFF {
		return winTyped{}, false
	}
	v, _, _ := pVkKeyScanExW.Call(uintptr(r), layout)
	res := int16(v)
	if res == -1 || res>>8&^1 != 0 {
		return winTyped{}, false
	}
	vk, shift := uint16(res&0xFF), res>>8&1 != 0
	// VkKeyScan answers for Caps Lock off: with it on, a letter takes the
	// other Shift.
	for _, k := range []winTyped{{vk, shift}, {vk, !shift}} {
		var state [256]byte
		if k.shift {
			state[vkShiftAny] = 0x80
		}
		if caps {
			state[vkCapital] = 0x01
		}
		const mapVKToVSC, keepKernelState = 0, 0x4
		scan, _, _ := pMapVirtualKeyW.Call(uintptr(k.vk), mapVKToVSC)
		var out [8]uint16
		n, _, _ := pToUnicodeEx.Call(uintptr(k.vk), scan, uintptr(unsafe.Pointer(&state[0])),
			uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), keepKernelState, layout)
		if int32(n) == 1 && rune(out[0]) == r {
			return k, true
		}
	}
	return winTyped{}, false
}

func winEvents(steps []Step) (winPlan, error) {
	var p winPlan
	var at Point
	layout := winLayout()
	for _, s := range steps {
		w := winStep{Step: s}
		switch s.Op {
		case Move:
			at = Point{s.X, s.Y}
		case Down, Up:
			p.at = append(p.at, Point{s.X, s.Y})
		case Wheel:
			p.at = append(p.at, at)
		case KeyDown, KeyUp:
			vk, err := winVK(s.Key, layout)
			if err != nil {
				return winPlan{}, err
			}
			w.vk, p.keys = vk, true
		case Text:
			r := []rune(s.Text)
			for len(r) > 0 {
				n := min(len(r), winTextRunes)
				w.pieces, r = append(w.pieces, string(r[:n])), r[n:]
			}
			caps := winKeyToggled(vkCapital)
			w.keyed = map[rune]winTyped{}
			for _, ch := range s.Text {
				if k, ok := winKeyFor(ch, layout, caps); ok {
					w.keyed[ch] = k
				}
			}
			p.keys = true
		case Pause:
		default:
			return winPlan{}, fmt.Errorf("unknown step %d", s.Op)
		}
		p.steps = append(p.steps, w)
	}
	return p, nil
}

// run sends the plan. Modifier keys are held from the press they are named
// on until a step names others, and everything held is let go at the end,
// or where it stops.
func (p winPlan) run(t Target, io winIO) error {
	post := io.post
	var mods Mods
	var buttons []Button
	swap := winMetric(smSwapButton) != 0
	setMods := func(want Mods) error {
		var in []winInput
		for _, m := range []Mods{Ctrl, Alt, Shift, Super} {
			if want&m != 0 && mods&m == 0 {
				in = append(in, winModKey(m, false))
			}
		}
		for _, m := range []Mods{Super, Shift, Alt, Ctrl} {
			if want&m == 0 && mods&m != 0 {
				in = append(in, winModKey(m, true))
			}
		}
		mods = want
		return post(in)
	}
	defer func() {
		var in []winInput
		for _, b := range buttons {
			in = append(in, mouseEv(winButton(b, true, swap), 0))
		}
		post(in)
		setMods(0)
	}()
	keyed := false
	for _, s := range p.steps {
		if keyed && (s.Op == KeyDown || s.Op == Text) {
			if off := io.keysOff(t); off != "" {
				return fmt.Errorf("%w: %s took the keyboard part of the way through, and the rest was not sent", ErrMoved, off)
			}
		}
		var err error
		switch s.Op {
		case Move:
			err = io.move(s.X, s.Y)
		case Down, Up:
			if err = setMods(s.Mods); err != nil {
				break
			}
			if err = io.move(s.X, s.Y); err != nil {
				break
			}
			err = post([]winInput{mouseEv(winButton(s.Button, s.Op == Up, swap), 0)})
			if s.Op == Down {
				buttons = append(buttons, s.Button)
			} else if i := slices.Index(buttons, s.Button); i >= 0 {
				buttons = slices.Delete(buttons, i, i+1)
			}
		case Wheel:
			if err = setMods(0); err != nil {
				break
			}
			var in []winInput
			if s.DY != 0 {
				in = append(in, mouseEv(mouseWheel, int32(-s.DY*wheelDelta))) // Windows counts a turn away from the person, up, as positive
			}
			if s.DX != 0 {
				in = append(in, mouseEv(mouseHWheel, int32(s.DX*wheelDelta)))
			}
			err = post(in)
		case KeyDown, KeyUp:
			if err = setMods(s.Mods); err != nil {
				break
			}
			err = post([]winInput{winKeyEv(s.vk, s.Op == KeyUp)})
			keyed = true
		case Text:
			if err = setMods(0); err != nil {
				break
			}
			for i, piece := range s.pieces {
				if i > 0 {
					if off := io.keysOff(t); off != "" {
						return fmt.Errorf("%w: %s took the keyboard part of the way through, and the rest was not sent", ErrMoved, off)
					}
					time.Sleep(5 * time.Millisecond)
				}
				for _, ch := range piece {
					k, ok := s.keyed[ch]
					if !ok {
						if err = setMods(0); err == nil {
							err = post(winText(string(ch)))
						}
						if err != nil {
							break
						}
						time.Sleep(winUnicodeGap)
						continue
					}
					m := Mods(0)
					if k.shift {
						m = Shift
					}
					if m != mods {
						// Shift is a key too, and is lost the same way: a
						// letter right behind it comes out in the wrong case.
						if err = setMods(m); err != nil {
							break
						}
						time.Sleep(winCharGap)
					}
					err = post([]winInput{winKeyEv(k.vk, false), winKeyEv(k.vk, true)})
					if err != nil {
						break
					}
					time.Sleep(winCharGap)
				}
				if err != nil {
					break
				}
			}
			keyed = true
		case Pause:
			time.Sleep(s.Wait)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func winMetric(i int) int {
	v, _, _ := pGetSystemMetrics.Call(uintptr(i))
	return int(int32(v))
}

// winMoveTo moves the pointer to x,y with an absolute move across every
// display, and puts it there exactly if Windows' rounding of that move did
// not.
func winMoveTo(x, y float64, post winPoster) error {
	px, py := int32(x), int32(y)
	vx, vy, vw, vh := int32(winMetric(smXVirtual)), int32(winMetric(smYVirtual)), int32(winMetric(smCXVirtual)), int32(winMetric(smCYVirtual))
	if vw < 1 || vh < 1 {
		return errors.New("Windows reports no screen to move the pointer on")
	}
	in := mouseEv(mouseMove|mouseAbsolute|mouseVirtual, 0)
	in.mi.dx, in.mi.dy = winAbs(px, vx, vw), winAbs(py, vy, vh)
	if err := post([]winInput{in}); err != nil {
		return err
	}
	var now struct{ x, y int32 }
	if ok, _, _ := pGetCursorPos.Call(uintptr(unsafe.Pointer(&now))); ok != 0 && (now.x != px || now.y != py) {
		pSetCursorPos.Call(uintptr(px), uintptr(py))
	}
	return nil
}

// winAbs is pixel px of a span that starts at origin and is size pixels long,
// in the 0–65535 units of an absolute move. Windows takes unit n to pixel
// n*size/65536, rounded down, so this is the smallest n that lands on px.
func winAbs(px, origin, size int32) int32 {
	return int32((int64(px-origin)*65536 + int64(size) - 1) / int64(size))
}

func winButton(b Button, up, swap bool) uint32 {
	if swap && b != Middle {
		b = Left + Right - b // the person's primary button is the right one
	}
	f := [...][2]uint32{Left: {mouseLeftDown, mouseLeftUp}, Right: {mouseRightDown, mouseRightUp}, Middle: {mouseMiddleDown, mouseMiddleUp}}[b]
	if up {
		return f[1]
	}
	return f[0]
}

func winModKey(m Mods, up bool) winInput {
	vk := map[Mods]uint16{Ctrl: vkCtrl, Alt: vkAlt, Shift: vkShift, Super: vkWin}[m]
	return winKeyEv(vk, up)
}

func winKeyEv(vk uint16, up bool) winInput {
	var flags uint32
	if slices.Contains(winExtended, vk) {
		flags |= keyExtended
	}
	if up {
		flags |= keyUp
	}
	const mapVKToVSC = 0
	scan, _, _ := pMapVirtualKeyW.Call(uintptr(vk), mapVKToVSC)
	return keyEv(vk, uint16(scan), flags)
}

// winText is text as characters, whatever the keyboard layout: each UTF-16
// unit pressed and released as a Unicode key. run sends one character per
// call (winUnicodeGap).
func winText(s string) []winInput {
	var in []winInput
	for _, u := range utf16.Encode([]rune(s)) {
		in = append(in, keyEv(0, u, keyUnicode), keyEv(0, u, keyUnicode|keyUp))
	}
	return in
}

// winVKs are the keys that are the same key on every layout, by Windows
// virtual key code. A letter or a digit is its own code on every layout (a
// shortcut is read by code, so ctrl+z is the key that types z). A
// punctuation key is found on the layout of the program in front.
var winVKs = map[string]uint16{
	"enter": 0x0D, "tab": 0x09, "space": 0x20, "escape": 0x1B, "backspace": 0x08, "delete": 0x2E,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
}

// winExtended are the keys whose event says "extended": without it the
// arrows and their block are read as the number pad's.
var winExtended = []uint16{0x2E, 0x26, 0x28, 0x25, 0x27, 0x24, 0x23, 0x21, 0x22, vkWin}

// winLayout is the keyboard layout of the program in front.
// winKeyToggled reports whether a lock key such as Caps Lock is on.
func winKeyToggled(vk uint16) bool {
	s, _, _ := pGetKeyState.Call(uintptr(vk))
	return s&1 != 0
}

func winLayout() uintptr {
	tid, _ := windows.GetWindowThreadProcessId(windows.GetForegroundWindow(), nil)
	return uintptr(windows.GetKeyboardLayout(tid))
}

func winVK(key string, layout uintptr) (uint16, error) {
	if vk, ok := winVKs[key]; ok {
		return vk, nil
	}
	r := []rune(key)
	switch {
	case len(r) != 1:
		return 0, fmt.Errorf("%q is not a key Tenant can press", key)
	case r[0] >= 'a' && r[0] <= 'z':
		return uint16('A' + r[0] - 'a'), nil
	case r[0] >= '0' && r[0] <= '9':
		return uint16(r[0]), nil
	}
	v, _, _ := pVkKeyScanExW.Call(uintptr(r[0]), layout)
	res := int16(v)
	if res == -1 || res>>8&0xFF != 0 {
		return 0, fmt.Errorf("this keyboard's layout has no key that makes %q by itself", key)
	}
	return uint16(res & 0xFF), nil
}

// winListed are the windows EnumWindows reported to winListCB, top first.
var (
	winListMu sync.Mutex
	winListed []uintptr
	winListCB = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(h, _ uintptr) uintptr {
			winListed = append(winListed, h)
			return 1
		})
	})
)

// winNotSwitched are the classes of windows that are part of the desktop
// itself, not a program's.
var winNotSwitched = append([]string{"Progman", "WorkerW"}, winTaskbar...)

// winSwitchable reports whether h is a window alt+tab would show: a visible
// top-level window with a title, owned by nobody, not a tool window, and not
// cloaked (a Store app suspended, or a window on another virtual desktop).
func winSwitchable(h uintptr) bool {
	const (
		gwOwner     = 4
		gwlExStyle  = -20
		toolWindow  = 0x80
		appWindow   = 0x40000
		dwmaCloaked = 14
	)
	if !windows.IsWindowVisible(windows.HWND(h)) || winTitle(h) == "" || slices.Contains(winNotSwitched, winClass(h)) {
		return false
	}
	if owner, _, _ := pGetWindow.Call(h, gwOwner); owner != 0 {
		return false
	}
	index := int32(gwlExStyle) // negative: passed sign-extended, as Windows reads an int
	ex, _, _ := pGetWindowLongPtrW.Call(h, uintptr(index))
	if ex&toolWindow != 0 && ex&appWindow == 0 {
		return false
	}
	var cloaked uint32
	if windows.DwmGetWindowAttribute(windows.HWND(h), dwmaCloaked, unsafe.Pointer(&cloaked), 4) == nil && cloaked != 0 {
		return false
	}
	return true
}

func (win) Windows(context.Context) ([]Window, error) {
	return onScreen(func() ([]Window, error) {
		if wall := winWall(); wall != "" {
			return nil, fmt.Errorf("%w to see the windows. %s", ErrNoAccess, wall)
		}
		winListMu.Lock()
		winListed = winListed[:0]
		err := windows.EnumWindows(winListCB(), nil)
		hs := slices.Clone(winListed)
		winListMu.Unlock()
		if err != nil {
			return nil, err
		}
		var out []Window
		for _, h := range hs {
			if !winSwitchable(h) {
				continue
			}
			var r windows.Rect
			pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
			ic, _, _ := pIsIconic.Call(h)
			out = append(out, Window{Target: winTarget(h, OnWindow), Minimized: ic != 0,
				Area: Rect{X: float64(r.Left), Y: float64(r.Top), W: float64(r.Right - r.Left), H: float64(r.Bottom - r.Top)}})
		}
		return out, nil
	})
}

func (win) Raise(_ context.Context, w Window) error {
	_, err := onScreen(func() (struct{}, error) {
		if wall := winWall(); wall != "" {
			return struct{}{}, fmt.Errorf("%w to bring a window forward. %s", ErrNoAccess, wall)
		}
		h, ok := winHandle(w.Target)
		if !ok || !windows.IsWindow(windows.HWND(h)) {
			return struct{}{}, fmt.Errorf("%w: %s has closed that window", ErrMoved, w.Name)
		}
		winForward(w.Target)
		for range 20 {
			if uintptr(windows.GetForegroundWindow()) == h {
				time.Sleep(winForwardSettle)
				return struct{}{}, nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return struct{}{}, fmt.Errorf("%w: Windows did not let %s come to the front, and %s has the keyboard", ErrMoved, w.Name, cmpOr(winKeyboard().Name, "nothing"))
	})
	return err
}

func (win) Gone(_ context.Context, t Target) bool {
	h, ok := winHandle(t)
	return ok && (!windows.IsWindow(windows.HWND(h)) || !windows.IsWindowVisible(windows.HWND(h)))
}

// winHandle is the window a Target's ID names.
func winHandle(t Target) (uintptr, bool) {
	id, ok := strings.CutPrefix(t.ID, "hwnd:")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseUint(id, 16, 64)
	return uintptr(v), err == nil && v != 0
}
