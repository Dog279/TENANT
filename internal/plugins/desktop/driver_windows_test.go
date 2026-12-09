//go:build windows && (amd64 || arm64)

package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The structs SendInput reads are laid out as Windows lays out INPUT.
func TestInputIsLaidOutAsWindowsReadsIt(t *testing.T) {
	if n := unsafe.Sizeof(winInput{}); n != 40 {
		t.Errorf("INPUT is %d bytes, want 40", n)
	}
	if unsafe.Sizeof(winKey{}) > unsafe.Sizeof(winMouse{}) {
		t.Error("a keyboard event does not fit in the union")
	}
	if unsafe.Offsetof(winInput{}.mi) != 8 {
		t.Errorf("the union starts at %d, want 8", unsafe.Offsetof(winInput{}.mi))
	}
	in := keyEv(0x41, 0x1E, keyUp)
	if k := in.key(); in.kind != inputKeyboard || k.vk != 0x41 || k.scan != 0x1E || k.flags != keyUp {
		t.Errorf("a key event reads back as %+v", k)
	}
}

// Every key a Step can carry is a key on Windows: a code of its own, a
// letter or digit, or a mark found on the layout in use.
func TestEveryKeyCanBePressed(t *testing.T) {
	layout := winLayout()
	seen := map[uint16]string{}
	for _, k := range Keys {
		vk, err := winVK(k, layout)
		if err != nil {
			if _, named := winVKs[k]; named || len([]rune(k)) != 1 || strings.ContainsAny(k, "abcdefghijklmnopqrstuvwxyz0123456789") {
				t.Errorf("key %q: %v", k, err)
			} else {
				t.Logf("this layout has no single key for %q (%v)", k, err)
			}
			continue
		}
		if other, dup := seen[vk]; dup {
			t.Errorf("keys %q and %q share code %#x", k, other, vk)
		}
		seen[vk] = k
	}
	for k := range winVKs {
		if !slices.Contains(Keys, k) {
			t.Errorf("winVKs has %q, which is not a key a Step can carry", k)
		}
	}
	if vk, _ := winVK("z", layout); vk != 'Z' {
		t.Errorf("z is %#x, want the Z key's code whatever the layout", vk)
	}
	if _, err := winVK("hyper", layout); err == nil {
		t.Error("a key with no code was not refused")
	}
}

// An absolute move names a pixel in units of 1/65536 of the screen; the unit
// chosen must land on that pixel exactly, on any display arrangement.
func TestAnAbsoluteMoveLandsOnItsPixel(t *testing.T) {
	for _, c := range []struct{ origin, size int32 }{{0, 1920}, {0, 3840}, {-1920, 3840}, {-1080, 4000}, {0, 1366}, {0, 7}} {
		for px := c.origin; px < c.origin+c.size; px++ {
			n := winAbs(px, c.origin, c.size)
			if got := c.origin + int32(int64(n)*int64(c.size)/65536); got != px || n < 0 || n > 65535 {
				t.Fatalf("pixel %d of %d from %d: unit %d lands on %d", px, c.size, c.origin, n, got)
			}
		}
	}
}

// rec is a winIO that sends nothing: it records what would go and where the
// pointer would move, with the keyboard always the target's.
type rec struct {
	in    []winInput
	moves []Point
	off   string
}

func (r *rec) io() winIO {
	return winIO{
		post:    func(in []winInput) error { r.in = append(r.in, in...); return nil },
		move:    func(x, y float64) error { r.moves = append(r.moves, Point{x, y}); return nil },
		keysOff: func(Target) string { return r.off },
	}
}

func (r *rec) keys() (out []string) {
	for _, in := range r.in {
		if in.kind != inputKeyboard {
			continue
		}
		k := in.key()
		s := "+"
		if k.flags&keyUp != 0 {
			s = "-"
		}
		if k.flags&keyUnicode != 0 {
			out = append(out, s+string(rune(k.scan)))
		} else {
			out = append(out, fmt.Sprintf("%s%02X", s, k.vk))
		}
	}
	return out
}

func runPlan(t *testing.T, steps []Step, r *rec) error {
	t.Helper()
	p, err := winEvents(steps)
	if err != nil {
		t.Fatal(err)
	}
	return p.run(Target{PID: 1}, r.io())
}

// A chord holds its modifiers around its key and lets them go after; the
// arrows are sent as the arrow keys, not the number pad's.
func TestAChordHoldsItsModifiersAndLetsGo(t *testing.T) {
	var r rec
	if err := runPlan(t, press(Ctrl|Shift, "s"), &r); err != nil {
		t.Fatal(err)
	}
	want := []string{"+A2", "+A0", "+53", "-53", "-A0", "-A2"}
	if got := r.keys(); !slices.Equal(got, want) {
		t.Errorf("ctrl+shift+s sends %v, want %v", got, want)
	}
	r = rec{}
	_ = runPlan(t, press(0, "left"), &r)
	if k := r.in[0].key(); k.vk != 0x25 || k.flags&keyExtended == 0 {
		t.Errorf("left is sent as %+v, want VK_LEFT marked extended", k)
	}
	r = rec{}
	_ = runPlan(t, press(Super, "e"), &r)
	if k := r.in[0].key(); k.vk != vkWin || k.flags&keyExtended == 0 {
		t.Errorf("the Windows key is sent as %+v", k)
	}
}

// Text is typed with the keys that make it on the layout, Shift held for a
// capital, and what the layout has no key for goes as Unicode characters: an
// emoji as its two UTF-16 halves. A newline is the Enter key.
func TestTextIsTypedAsCharacters(t *testing.T) {
	layout := winLayout()
	if _, ok := winKeyFor('a', layout, false); !ok {
		t.Skip("this keyboard's layout has no key for a Latin a")
	}
	if winKeyToggled(vkCapital) {
		t.Skip("Caps Lock is on: a capital is typed without Shift")
	}
	var r rec
	if err := runPlan(t, typed("Te✓😀\nz"), &r); err != nil {
		t.Fatal(err)
	}
	u := func(s string, unit uint16) string { return s + string(rune(unit)) }
	want := []string{"+A0", "+54", "-54", "-A0", "+45", "-45",
		u("+", '✓'), u("-", '✓'), u("+", 0xD83D), u("-", 0xD83D), u("+", 0xDE00), u("-", 0xDE00),
		"+0D", "-0D", "+5A", "-5A"}
	if got := r.keys(); !slices.Equal(got, want) {
		t.Errorf("Te✓😀, Enter, z sends %q, want %q", got, want)
	}
	// One character per call: Notepad reads a batch of characters slower than
	// they arrive, and then shows some of them as others.
	calls := 0
	io := r.io()
	io.post = func(in []winInput) error {
		for _, e := range in {
			if k := e.key(); k.flags&keyUnicode != 0 || !slices.Contains([]uint16{vkShift, vkCtrl, vkAlt, vkWin}, k.vk) {
				if len(in) > 4 {
					t.Errorf("%d events in one call for typed text, want one character's", len(in))
				}
				calls++
				break
			}
		}
		return nil
	}
	p0, _ := winEvents(typed(" from Te😀"))
	if err := p0.run(Target{PID: 1}, io); err != nil || calls != 9 {
		t.Errorf("9 characters went in %d calls (%v), want 9", calls, err)
	}
	long := strings.Repeat("a", 3*winTextRunes+1)
	p, _ := winEvents(typed(long))
	if n := len(p.steps[0].pieces); n != 4 || strings.Join(p.steps[0].pieces, "") != long {
		t.Errorf("%d characters went in %d pieces", len(long), n)
	}
}

// A click is a move, then the press and the release where the move went.
// The wheel turns the way the Step says: Windows counts up as positive.
func TestPointerStepsAndTheWheel(t *testing.T) {
	var r rec
	if err := runPlan(t, click(10, 20, Right, 1, 0), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.moves) == 0 || r.moves[0] != (Point{10, 20}) {
		t.Errorf("the pointer went to %v", r.moves)
	}
	swap := winMetric(smSwapButton) != 0
	var flags []uint32
	for _, in := range r.in {
		flags = append(flags, in.mi.flags)
	}
	if want := []uint32{winButton(Right, false, swap), winButton(Right, true, swap)}; !slices.Equal(flags, want) {
		t.Errorf("a right click sends %x, want %x", flags, want)
	}
	r = rec{}
	_ = runPlan(t, wheel(10, 20, 2, 3), &r)
	if len(r.in) != 2 || int32(r.in[0].mi.data) != -3*wheelDelta || r.in[0].mi.flags != mouseWheel ||
		int32(r.in[1].mi.data) != 2*wheelDelta || r.in[1].mi.flags != mouseHWheel {
		t.Errorf("down 3, right 2 sends %+v", r.in)
	}
	if winButton(Left, false, true) != mouseRightDown || winButton(Middle, true, true) != mouseMiddleUp {
		t.Error("with the buttons swapped, the primary button is not the right one")
	}
}

// A key that finds another program has taken the keyboard stops the rest,
// and nothing is left held down.
func TestWhatIsHeldIsLetGoWhenItStops(t *testing.T) {
	r := rec{}
	p, _ := winEvents(append(press(Ctrl, "a"), press(Ctrl, "c")...))
	io := r.io()
	io.keysOff = func(Target) string { return "Notepad" }
	err := p.run(Target{PID: 1}, io)
	if !errors.Is(err, ErrMoved) || !strings.Contains(err.Error(), "Notepad") {
		t.Fatalf("stopped part way: %v, want ErrMoved naming what took the keyboard", err)
	}
	if got, want := r.keys(), []string{"+A2", "+41", "-41", "-A2"}; !slices.Equal(got, want) {
		t.Errorf("sent %v, want %v: the first chord, then ctrl let go", got, want)
	}
	r = rec{}
	p, _ = winEvents([]Step{{Op: Move, X: 1, Y: 1}, {Op: Down, X: 1, Y: 1, Button: Left}})
	_ = p.run(Target{PID: 1}, r.io())
	if last := r.in[len(r.in)-1]; last.mi.flags != winButton(Left, true, winMetric(smSwapButton) != 0) {
		t.Errorf("a press left without its release is not let go: last event %+v", last.mi)
	}
}

// Keys aimed at a program that does not have the keyboard go nowhere. This
// test's own process has no window, so it never has it.
func TestKeysGoToTheirTargetOrNowhere(t *testing.T) {
	if wall := winWall(); wall != "" {
		t.Skip(wall)
	}
	var r rec
	me := Target{Name: "the test", PID: int(windows.GetCurrentProcessId()), Where: OnKeyboard}
	err := winSend(me, typed("dir\n"), winIO{post: r.io().post, move: r.io().move, keysOff: winKeysOff})
	if !errors.Is(err, errOffTarget) || len(r.in) != 0 {
		t.Errorf("keys for a program without the keyboard: %v, %d events, want nothing sent", err, len(r.in))
	}
	if err := winSend(Target{Where: OnKeyboard}, typed("dir\n"), winIO{post: r.io().post, keysOff: winKeysOff}); !errors.Is(err, errOffTarget) {
		t.Errorf("keys for no program: %v, want nothing sent", err)
	}
}

// The terminal Tenant runs in counts as one, whatever it is: its process is
// one this process was started from.
func TestTheProgramTenantRunsInIsATerminal(t *testing.T) {
	up := winAncestors()
	if len(up) == 0 || up[0] != os.Getppid() {
		t.Fatalf("the processes this one was started from are %v, want the parent (%d) first", up, os.Getppid())
	}
	if !winShell(`C:\Tools\unlisted.exe`, "SomeClass", up[0]) {
		t.Error("an unlisted program this process runs inside is not treated as a terminal")
	}
	if winShell(`C:\Windows\System32\notepad.exe`, "Notepad", 0) {
		t.Error("Notepad is treated as a terminal")
	}
	for _, c := range [][2]string{
		{`C:\Program Files\PowerShell\7\pwsh.exe`, ""}, {`C:\Users\x\AppData\Local\Programs\Microsoft VS Code\Code.exe`, ""},
		{`C:\anything.exe`, "ConsoleWindowClass"}, {`C:\anything.exe`, "CASCADIA_HOSTING_WINDOW_CLASS"},
		{`C:\Windows\System32\mmc.exe`, "MMCMainFrame"}, // Task Scheduler and the other management consoles
	} {
		if !winShell(c[0], c[1], 0) {
			t.Errorf("%s (%s) is not treated as a terminal", c[0], c[1])
		}
	}
}

// The Run dialog is a terminal: what is typed there runs as a command. The
// driver knows it by the text box inside it, whose number is the same in
// every language, so this builds a dialog with that box and ones that only
// look like it. Nothing is shown on the screen.
func TestTheRunDialogIsATerminal(t *testing.T) {
	runtime.LockOSThread() // a window belongs to the thread that made it
	defer runtime.UnlockOSThread()
	create, destroy := user32.NewProc("CreateWindowExW"), user32.NewProc("DestroyWindow")
	const wsPopup, wsChild = 0x80000000, 0x40000000
	window := func(class string, style, parent, id uintptr) uintptr {
		c, _ := windows.UTF16PtrFromString(class)
		h, _, err := create.Call(0, uintptr(unsafe.Pointer(c)), 0, style, 0, 0, 200, 100, parent, id, 0, 0)
		if h == 0 {
			t.Fatalf("no %s window: %v", class, err)
		}
		return h
	}
	for _, c := range []struct {
		name, top, box string
		id             uintptr
		want           bool
	}{
		{"the Run dialog", "#32770", "ComboBox", winRunBox, true},
		{"a dialog whose box has another number", "#32770", "ComboBox", 1001, false},
		{"a dialog with a plain field under that number", "#32770", "Edit", winRunBox, false},
		{"a window that is not a dialog", "Static", "ComboBox", winRunBox, false},
	} {
		top := window(c.top, wsPopup, 0, 0)
		defer destroy.Call(top) // takes the box inside it along
		window(c.box, wsChild, top, c.id)
		if got := winRunDialog(top, winClass(top)); got != c.want {
			t.Errorf("%s: taken for the Run dialog: %v, want %v", c.name, got, c.want)
		}
		tg := winTarget(top, OnKeyboard)
		if tg.Shell != c.want || errors.Is(tg.allows(keys), ErrTerminal) != c.want {
			t.Errorf("%s: a terminal to the Desk: %v (typing: %v), want %v", c.name, tg.Shell, tg.allows(keys), c.want)
		}
		if c.want && tg.Name != "the Run dialog" {
			t.Errorf("%s is named %q on the card", c.name, tg.Name)
		}
	}
}

// TestLiveRunDialog opens the real Run dialog, checks that the driver takes
// it for a terminal, and closes it. Nothing is typed into it. The dialog is
// the shell's own (shell32's RunFileDlg, the one Win+R, the Start button's
// menu and Task Manager open), started from this process.
func TestLiveRunDialog(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open the Run dialog for a moment and close it")
	}
	find := func() uintptr {
		class, _ := windows.UTF16PtrFromString("#32770")
		for h := uintptr(0); ; {
			if h, _, _ = pFindWindowExW.Call(0, h, uintptr(unsafe.Pointer(class)), 0); h == 0 {
				return 0
			}
			if winRunDialog(h, "#32770") {
				return h
			}
		}
	}
	if find() != 0 {
		t.Skip("a Run dialog is open already: close it and run this again")
	}
	shell, err := windows.LoadLibrary("shell32.dll")
	if err != nil {
		t.Fatal(err)
	}
	runFileDlg, err := windows.GetProcAddressByOrdinal(shell, 61)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { // the call returns when the dialog closes
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _, _ = syscall.SyscallN(runFileDlg, 0, 0, 0, 0, 0, 0)
		close(closed)
	}()
	var h uintptr
	for range 100 {
		if h = find(); h != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if h == 0 {
		t.Fatal("the Run dialog did not open, or the driver does not know it")
	}
	tg := winTarget(h, OnKeyboard)
	t.Logf("the Run dialog: %s; window class %s, text box %d", tg, winClass(h), winRunBox)
	if !tg.Shell || !errors.Is(tg.allows(keys), ErrTerminal) {
		t.Errorf("the Run dialog is not a terminal to the Desk: %+v, typing: %v", tg, tg.allows(keys))
	}
	_, _, _ = user32.NewProc("PostMessageW").Call(h, 0x0010 /* WM_CLOSE */, 0, 0)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the Run dialog did not close when asked: close it by hand")
	}
}

func TestStateSeesTheDisplays(t *testing.T) {
	st, err := Native().State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Screen {
		if st.Grant == "" || len(st.Displays) != 0 {
			t.Errorf("no screen, and the state is %+v", st)
		}
		t.Skip(st.Grant)
	}
	if len(st.Displays) == 0 {
		t.Fatal("a screen with no displays")
	}
	if d := st.Displays[0]; !d.Main || d.Area.X != 0 || d.Area.Y != 0 || d.Area.W < 1 {
		t.Errorf("the first display is %+v, want the main one at 0,0", d)
	}
	for i, d := range st.Displays[1:] {
		if d.Main || d.Area == st.Displays[0].Area {
			t.Errorf("display %d is %+v, the main display again", i+2, d)
		}
	}
	if lvl := winIntegrity(0); lvl < 0x1000 {
		t.Errorf("this process's integrity level reads %#x", lvl)
	}
	k, err := Native().Aim(ctx, nil)
	t.Logf("displays %+v; the keyboard is with %s (%+v, %v)", st.Displays, k, k, err)
}

// The real thing, on request: TENANT_LIVE_DESKTOP=1 go test -run Live ./internal/plugins/desktop
// Run it from a terminal on an unlocked desktop. It does four things to it:
//
//   - takes a picture of every display, and keeps none of them;
//   - moves the pointer to the middle of the main display;
//   - starts Character Map, brings this terminal back to the front, and
//     closes Character Map at the end;
//   - presses Home in Character Map, once, which selects its first character.
//
// The last two are what happens after an operator answers a request in the
// terminal: the keyboard is here, the action was approved for another
// program, and that program has to be brought back before a key is sent.
func TestLiveDesk(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to take real pictures, move the real pointer, open Character Map and press Home in it")
	}
	drv := Native()
	st, err := drv.State(ctx)
	if err != nil || !st.Screen {
		t.Fatalf("%+v, %v", st, err)
	}
	desk := New(drv)
	var main Frame
	for n := range st.Displays {
		start := time.Now()
		fr, data, err := desk.Look(ctx, n+1)
		if err != nil {
			t.Fatalf("display %d: %v", n+1, err)
		}
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("display %d: %v", n+1, err)
		}
		t.Logf("picture %d, display %d of %d at %.0f,%.0f: %s %dx%d (%d KB) in %v; the model gets %dx%d",
			fr.N, fr.Display, fr.Displays, fr.Area.X, fr.Area.Y, kind, cfg.Width, cfg.Height, len(data)>>10,
			time.Since(start).Round(time.Millisecond), fr.W, fr.H)
		if float64(cfg.Width) != fr.Area.W || float64(cfg.Height) != fr.Area.H {
			t.Errorf("display %d: the picture is %dx%d of a %.0fx%.0f display", n+1, cfg.Width, cfg.Height, fr.Area.W, fr.Area.H)
		}
		if n == 0 {
			main = fr
		}
	}

	here, err := drv.Aim(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the keyboard: %s (terminal or editor: %v)", here, here.Shell)
	if !here.Shell || !here.Tenant {
		t.Errorf("the program this test runs in is not treated as a terminal, and as the one this process runs in: %+v", here)
	}
	x, y, _ := main.Screen(main.W/2, main.H/2)
	under, err := drv.Aim(ctx, &Point{x, y})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("at %.0f,%.0f: %s (terminal or editor: %v)", x, y, under, under.Shell)
	if err := drv.Send(ctx, under, []Step{{Op: Move, X: x, Y: y}}); err != nil {
		t.Fatal(err)
	}
	if _, err := onScreen(func() (int, error) {
		var now struct{ x, y int32 }
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&now)))
		if now.x != int32(x) || now.y != int32(y) {
			t.Errorf("the pointer is at %d,%d, want %.0f,%.0f", now.x, now.y, x, y)
		}
		return 0, nil
	}); err != nil {
		t.Fatal(err)
	}

	// A key approved for Character Map, with the keyboard back here.
	charmap := exec.Command("charmap.exe")
	if err := charmap.Start(); err != nil {
		t.Fatal(err)
	}
	defer charmap.Process.Kill()
	var cm Target
	for range 100 {
		if cm, _ = drv.Aim(ctx, nil); cm.PID == charmap.Process.Pid {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cm.PID != charmap.Process.Pid {
		t.Fatalf("Character Map did not come to the front: %s has the keyboard", cm)
	}
	if !winForward(here) {
		t.Fatalf("this terminal could not be brought back to the front")
	}
	start := time.Now()
	if err := drv.Send(ctx, cm, press(0, "home")); err != nil {
		t.Fatalf("a key for Character Map with the keyboard in %s: %v", here.Name, err)
	}
	now, _ := drv.Aim(ctx, nil)
	t.Logf("Home went to %s in %v, brought back from behind %s", cm, time.Since(start).Round(time.Millisecond), here.Name)
	if now.PID != cm.PID {
		t.Errorf("after a key for Character Map the keyboard is with %s", now)
	}
	winForward(here)
	gone := cm
	gone.PID, gone.ID = int(windows.GetCurrentProcessId()), ""
	if err := drv.Send(ctx, gone, press(0, "home")); !errors.Is(err, ErrMoved) {
		t.Errorf("a key for a program that is not in front and cannot be brought there: %v, want ErrMoved", err)
	}
}

// Typing into a real program, on request: TENANT_LIVE_DESKTOP=1 go test -run LiveTyping ./internal/plugins/desktop
// It opens Notepad on a new temporary file, types into it, saves it with
// ctrl+s, closes that tab with ctrl+w, and checks the file holds exactly what
// was typed. Text sent faster than Notepad reads it once came out as its last
// character over and over.
func TestLiveTyping(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open Notepad, type into it and save")
	}
	f := filepath.Join(t.TempDir(), "typing.txt")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("notepad.exe", f).Start(); err != nil {
		t.Fatal(err)
	}
	drv := Native()
	var np Target
	for range 100 {
		if np, _ = drv.Aim(ctx, nil); strings.Contains(np.Title, "typing") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(np.Title, "typing") {
		t.Fatalf("Notepad did not come to the front with the file: %s has the keyboard", np)
	}
	time.Sleep(500 * time.Millisecond) // Notepad shows its title before its editor takes keys
	line := " - Hello from TENANT, café ✓ 😀 AbCdEf (x) [y] {z} mmm eeee 1234×5678\t"
	want := strings.Repeat(line, 4)
	start := time.Now()
	if err := drv.Send(ctx, np, typed(want+"\nDONE")); err != nil {
		t.Fatal(err)
	}
	typedIn := time.Since(start)
	if err := drv.Send(ctx, np, press(Ctrl, "s")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for range 60 {
		time.Sleep(100 * time.Millisecond)
		if got, _ = os.ReadFile(f); len(got) > 0 {
			break
		}
	}
	defer drv.Send(ctx, np, press(Ctrl, "w"))
	if g := strings.ReplaceAll(string(got), "\r\n", "\n"); g != want+"\nDONE" {
		t.Errorf("Notepad saved %q, want %q", g, want+"\nDONE")
	}
	t.Logf("%d characters typed in %v", len([]rune(want))+5, typedIn.Round(time.Millisecond))
}

// Switching windows on request: TENANT_LIVE_DESKTOP=1 go test -run LiveFront ./internal/plugins/desktop
// It opens Notepad on a new temporary file, finds it in the windows list,
// brings the window that was in front before back over it, brings Notepad
// forward again by its entry, closes it with ctrl+w, and checks it is gone.
func TestLiveFront(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open Notepad and switch windows")
	}
	drv := Native().(Switcher)
	before, err := drv.Windows(ctx)
	if err != nil || len(before) == 0 {
		t.Fatalf("the windows: %v, %v", before, err)
	}
	f := filepath.Join(t.TempDir(), "switching.txt")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("notepad.exe", f).Start(); err != nil {
		t.Fatal(err)
	}
	var np Window
	for range 100 {
		ws, _ := drv.Windows(ctx)
		if i := slices.IndexFunc(ws, func(w Window) bool { return strings.Contains(w.Title, "switching") }); i >= 0 {
			np = ws[i]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if np.ID == "" {
		t.Fatal("Notepad's window is not in the windows list")
	}
	t.Logf("Notepad: %s at %+v; %d windows before it opened, the front one %s", np.Target, np.Area, len(before), before[0].Target)
	time.Sleep(500 * time.Millisecond)
	if err := drv.Raise(ctx, before[0]); err != nil {
		t.Fatalf("bringing %s back: %v", before[0].Target, err)
	}
	start := time.Now()
	if err := drv.Raise(ctx, np); err != nil {
		t.Fatalf("bringing Notepad forward: %v", err)
	}
	if k := winKeyboard(); k.ID != np.ID {
		t.Fatalf("after Raise, %s has the keyboard", k)
	}
	t.Logf("Notepad came to the front in %v", time.Since(start).Round(time.Millisecond))
	if drv.Gone(ctx, np.Target) {
		t.Fatal("an open window is reported gone")
	}
	if err := Native().Send(ctx, Target{Name: np.Name, ID: np.ID, PID: np.PID, Where: OnKeyboard}, press(Ctrl, "w")); err != nil {
		t.Fatal(err)
	}
	for range 40 {
		if drv.Gone(ctx, np.Target) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("after ctrl+w closed its only tab, Notepad's window is not reported gone")
}
