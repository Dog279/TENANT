//go:build darwin

package desktop

import (
	"bytes"
	"errors"
	"image"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// A key is either one that sits in the same place on every layout, with a
// code here, or one named by the character it makes, which darwin.js finds
// on the layout in use.
func TestEveryKeyCanBePressed(t *testing.T) {
	seen := map[int]string{}
	for _, k := range Keys {
		code, named := macKeys[k]
		if !named && len([]rune(k)) != 1 {
			t.Errorf("key %q has no macOS code and is not a character", k)
		}
		if other, dup := seen[code]; named && dup {
			t.Errorf("keys %q and %q share code %d", k, other, code)
		}
		if named {
			seen[code] = k
		}
	}
	for k := range macKeys {
		if !slices.Contains(Keys, k) {
			t.Errorf("macKeys has %q, which is not a key a Step can carry", k)
		}
	}
	// The letters are on every layout this is likely to run on; a digit or a
	// mark may need Shift on some, and then it is refused by name.
	var letters []Step
	for _, r := range "abcdefghijklmnopqrstuvwxyz" {
		letters = append(letters, press(Super, string(r))...)
	}
	if err := macSend(ctx, nil, letters, false, false); err != nil {
		t.Errorf("a letter has no key on this keyboard's layout: %v", err)
	}
	if err := macSend(ctx, nil, []Step{{Op: KeyDown, Key: "é"}}, false, false); err == nil || !strings.Contains(err.Error(), "no key that makes") {
		t.Logf("this layout makes é with one key (%v)", err)
	}
}

func TestTextIsCutBetweenCharacters(t *testing.T) {
	text := strings.Repeat("a😀é", 20) // the emoji is two UTF-16 units
	pieces := macPieces(text)
	if strings.Join(pieces, "") != text {
		t.Fatal("the pieces do not add up to the text")
	}
	for _, p := range pieces {
		if n := len(utf16.Encode([]rune(p))); n > macTextUnits || n == 0 || strings.ContainsRune(p, '�') {
			t.Errorf("piece %q is %d units", p, n)
		}
	}
	if macPieces("") != nil {
		t.Error("no text makes a piece")
	}
}

func TestTheWheelTurnsTheWayTheStepSays(t *testing.T) {
	w, err := macSteps([]Step{{Op: Wheel, DX: 2, DY: 3}})
	if err != nil || w[0].DX != -2 || w[0].DY != -3 {
		t.Errorf("down 3 and right 2 goes to CoreGraphics as %+v (it counts up and left as positive)", w)
	}
	if _, err := macSteps([]Step{{Op: KeyDown, Key: "hyper"}}); err == nil {
		t.Error("a key with no code was not refused")
	}
	if w, _ := macSteps(press(Super, "z")); w[0].Char != "z" || w[0].Flags != 1<<20 {
		t.Errorf("cmd+z goes to the script as %+v, want the character for it to find on the layout", w[0])
	}
	if w, _ := macSteps(press(0, "enter")); w[0].Char != "" || w[0].Code != 36 {
		t.Errorf("enter goes to the script as %+v, want its code", w[0])
	}
}

// Runs darwin.js for real with every kind of step, and posts nothing: the
// pointer does not move and no permission is needed. It fails when a call
// the script makes does not resolve on this macOS.
func TestTheScriptBuildsEveryStep(t *testing.T) {
	steps := click(10, 10, Left, 2, Super)
	steps = append(steps, drag(10, 10, 40, 40, Right)...)
	steps = append(steps, click(5, 5, Middle, 1, 0)...)
	steps = append(steps, wheel(10, 10, -1, 3)...)
	steps = append(steps, press(Ctrl|Alt|Shift|Super, "f12")...)
	steps = append(steps, typed("héllo → 你好 😀 \"quoted\"\n\tend")...)
	if err := macSend(ctx, nil, steps, false, false); err != nil {
		t.Fatal(err)
	}
}

// Steps go to the program they were aimed at or nowhere. Whatever has the
// keyboard while this runs is the target; nothing is posted.
func TestStepsGoToTheirTargetOrNowhere(t *testing.T) {
	drv := Native()
	front, err := drv.Aim(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if front.PID == 0 {
		t.Skip("no program has the keyboard on this machine")
	}
	if front.Where != OnKeyboard || front.Name == "" {
		t.Errorf("the keyboard's target is %+v", front)
	}
	if err := macSend(ctx, &front, typed("ls\n"), false, false); err != nil {
		t.Errorf("keys to the program that has the keyboard: %v", err)
	}
	other := front
	other.PID = 1
	err = macSend(ctx, &other, typed("ls\n"), false, false)
	if !errors.Is(err, ErrMoved) || !errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), front.Name) {
		t.Errorf("keys aimed at another program: %v, want nothing sent and %s named", err, front.Name)
	}

	// A position on the main display: whatever is there is the target.
	st, err := drv.State(ctx)
	if err != nil || len(st.Displays) == 0 {
		t.Skip("this machine has no display")
	}
	mid := Point{st.Displays[0].Area.W / 2, st.Displays[0].Area.H / 2}
	under, err := drv.Aim(ctx, &mid)
	if err != nil {
		t.Fatal(err)
	}
	// A press waits for its program to be in front, where Send can bring it
	// there: the first press on a window behind only wakes the program up.
	// The wheel never waits. A window of a program behind is looked for,
	// so that both cases are tried when the screen has one.
	behind := func(u Target) bool { return macNeedsFront(u) && u.PID != front.PID }
	for i := 0; i < 6*len(st.Displays) && !behind(under); i++ {
		a := st.Displays[i/6].Area
		p := Point{a.X + a.W*float64(i%3*2+1)/6, a.Y + a.H*float64(i%6/3*2+1)/4}
		if u, err := drv.Aim(ctx, &p); err == nil && behind(u) {
			mid, under = p, u
		}
	}
	err = macSend(ctx, &under, click(mid.X, mid.Y, Left, 1, 0), false, false)
	if behind(under) && (!errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), front.Name)) {
		t.Errorf("a click on %s while %s is in front: %v, want nothing sent and %s named", under, front.Name, err, front.Name)
	} else if !behind(under) && err != nil {
		t.Errorf("a click on what is at %v (%s): %v", mid, under, err)
	}
	if err := macSend(ctx, &under, wheel(mid.X, mid.Y, 0, 3), false, false); err != nil {
		t.Errorf("the wheel over what is at %v (%s): %v", mid, under, err)
	}
	t.Logf("tried on %s; in front: %s; a program behind: %v", under, front.Name, behind(under))
	elsewhere := under
	elsewhere.PID, elsewhere.Where = 1, OnWindow
	if err := macSend(ctx, &elsewhere, click(mid.X, mid.Y, Left, 1, 0), false, false); !errors.Is(err, errOffTarget) {
		t.Errorf("a click aimed at a program that is not there: %v, want nothing sent", err)
	}
	// A drag may not end in another program: the menu bar is never the window's.
	if under.Where == OnWindow {
		if err := macSend(ctx, &under, drag(mid.X, mid.Y, mid.X, 2, Left), false, false); !errors.Is(err, errOffTarget) {
			t.Errorf("a drag from a window to the menu bar: %v, want nothing sent", err)
		}
	}
}

func TestAPressWaitsOnlyForAProgramSendCanBringForward(t *testing.T) {
	for _, c := range []struct {
		t    Target
		want bool
	}{
		{Target{Where: OnWindow, ID: "com.apple.TextEdit"}, true},
		{Target{Where: OnWindow}, false}, // no bundle: nothing to open it by
		{Target{Where: OnMenuBar, ID: "com.apple.TextEdit"}, false},
		{Target{Where: OnDock}, false},
	} {
		if got := macNeedsFront(c.t); got != c.want {
			t.Errorf("macNeedsFront(%+v) = %v, want %v", c.t, got, c.want)
		}
	}
}

// The terminal Tenant runs in counts as one, whatever it is: its process is
// one this process was started from.
func TestTheProgramTenantRunsInIsATerminal(t *testing.T) {
	up := macAncestors()
	if len(up) == 0 || up[0] != os.Getppid() {
		t.Fatalf("the processes this one was started from are %v, want the parent first", up)
	}
	if !macShell("com.example.unlisted", up[len(up)-1]) {
		t.Error("an unlisted program this process runs inside is not treated as a terminal")
	}
	if macShell("com.example.unlisted", 1) || macShell("com.apple.Notes", 0) {
		t.Error("an ordinary program is treated as a terminal")
	}
	for _, id := range []string{"com.apple.Terminal", "com.googlecode.iterm2", "com.jetbrains.goland", "com.microsoft.VSCode"} {
		if !macShell(id, 0) {
			t.Errorf("%s is not treated as a terminal", id)
		}
	}
}

func TestStateSeesTheDisplays(t *testing.T) {
	st, err := Native().State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Displays) == 0 {
		t.Skip("this machine has no display")
	}
	if d := st.Displays[0]; !d.Main || d.Area.W < 1 || d.Area.H < 1 {
		t.Errorf("the first display is %+v, want the main one", d)
	}
	// The list once named the main display once per display attached.
	for i, d := range st.Displays[1:] {
		if d.Main || d.Area == st.Displays[0].Area {
			t.Errorf("display %d is %+v, the main display again", i+2, d)
		}
	}
	if (st.Grant == "") != (st.Screen && st.Input) {
		t.Errorf("screen %v, input %v, and what to grant is %q", st.Screen, st.Input, st.Grant)
	}
}

// A person's Tenant starts the system's programs plainly. A root one, which
// is in nobody's session, starts them in the session of whoever is logged in
// at the screen, as that user; with nobody logged in there is no screen.
func TestARootChildReachesTheLoggedInUsersScreen(t *testing.T) {
	if prefix, uid, err := macSession(501, 501); prefix != nil || uid != -1 || err != nil {
		t.Errorf("a person's Tenant: %v, %d, %v, want no change", prefix, uid, err)
	}
	prefix, uid, err := macSession(0, 502)
	want := []string{"/bin/launchctl", "asuser", "502", "/usr/bin/sudo", "-n", "-u", "#502", "--"}
	if err != nil || uid != 502 || !slices.Equal(prefix, want) {
		t.Errorf("a root child with user 502 at the screen: %v, %d, %v, want %v", prefix, uid, err, want)
	}
	if _, _, err := macSession(0, 0); !errors.Is(err, ErrNoAccess) || !strings.Contains(err.Error(), "nobody is logged in") {
		t.Errorf("a root child with nobody logged in: %v, want ErrNoAccess saying so", err)
	}
	// This test's own process is a person's: its commands are not wrapped.
	if os.Geteuid() != 0 {
		cmd, uid, err := macCommand(ctx, osascript, "-e", "1")
		if err != nil || uid != -1 || cmd.Path != osascript {
			t.Errorf("macCommand for a person: %v, %d, %v", cmd, uid, err)
		}
	}
}

// The real thing, on request: TENANT_LIVE_DESKTOP=1 go test -run Live ./internal/plugins/desktop
// macOS must have allowed the program this runs in to record the screen and
// to control the computer. It does four things to the real desktop:
//
//   - takes a picture of every display, and keeps none of them;
//   - moves the pointer to the middle of the main display;
//   - brings Finder to the front and this terminal back, twice;
//   - presses Escape in Finder, once, which does nothing there.
//
// The last two are what happens after an operator answers a request in the
// terminal: the keyboard is here, the action was approved for another
// program, and that program has to be brought back before a key is sent.
func TestLiveDesk(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to take real pictures, move the real pointer, switch to Finder and back, and press Escape in Finder")
	}
	drv := Native()
	st, err := drv.State(ctx)
	if err != nil {
		t.Fatal(err)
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
		t.Logf("picture %d, display %d of %d at %.0f,%.0f: %s %dx%d (%d KB) of %.0fx%.0f units in %v; the model gets %dx%d",
			fr.N, fr.Display, fr.Displays, fr.Area.X, fr.Area.Y, kind, cfg.Width, cfg.Height, len(data)>>10,
			fr.Area.W, fr.Area.H, time.Since(start).Round(time.Millisecond), fr.W, fr.H)
		if float64(cfg.Width) < fr.Area.W || float64(cfg.Height) < fr.Area.H {
			t.Errorf("display %d: the picture is smaller than the display it shows", n+1)
		}
		if n == 0 {
			main = fr
		}
	}

	x, y, _ := main.Screen(main.W/2, main.H/2)
	under, err := drv.Aim(ctx, &Point{x, y})
	if err != nil {
		t.Fatal(err)
	}
	here, err := drv.Aim(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("at %.0f,%.0f: %s (terminal or editor: %v)", x, y, under, under.Shell)
	t.Logf("the keyboard: %s (terminal or editor: %v)", here, here.Shell)
	if !here.Shell {
		t.Errorf("the program this test runs in is not treated as a terminal: %+v", here)
	}
	if err := drv.Send(ctx, under, []Step{{Op: Move, X: x, Y: y}}); err != nil {
		t.Fatal(err)
	}
	t.Logf("pointer moved to %.0f,%.0f", x, y)

	// A key approved for another program, with the keyboard here.
	front := func(id string) Target {
		t.Helper()
		if out, err := exec.Command(opener, "-b", id).CombinedOutput(); err != nil {
			t.Fatalf("open -b %s: %v: %s", id, err, out)
		}
		var now Target
		for range 40 {
			if now, _ = drv.Aim(ctx, nil); now.ID == id {
				return now
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s did not come to the front: %s has the keyboard", id, now)
		return now
	}
	finder := front("com.apple.finder")
	defer front(here.ID)
	front(here.ID)
	start := time.Now()
	if err := drv.Send(ctx, finder, press(0, "escape")); err != nil {
		t.Fatalf("a key for Finder with the keyboard in %s: %v", here.Name, err)
	}
	now, _ := drv.Aim(ctx, nil)
	t.Logf("Escape went to Finder in %v, brought back from behind %s; the keyboard is now with %s", time.Since(start).Round(time.Millisecond), here.Name, now.Name)
	if now.PID != finder.PID {
		t.Errorf("after a key for Finder the keyboard is with %s", now)
	}
	// The same key for a program that is not there is not sent anywhere.
	gone := finder
	gone.PID, gone.ID = 1, ""
	if err := drv.Send(ctx, gone, press(0, "escape")); !errors.Is(err, ErrMoved) {
		t.Errorf("a key for a program that is not in front and cannot be brought there: %v, want ErrMoved", err)
	}
}
