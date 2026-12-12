//go:build darwin

package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

// Text goes one character to an event, an emoji (two UTF-16 units) whole,
// with a rest after each.
func TestTextGoesOneCharacterAtATime(t *testing.T) {
	text := "a😀é"
	wire, err := macSteps(typed(text))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, w := range wire {
		if want := []string{"text", "pause"}[i%2]; w.Op != want {
			t.Fatalf("step %d is %q, want %q: %+v", i, w.Op, want, wire)
		}
		if w.Op == "text" {
			got = append(got, w.Text)
		}
	}
	if !slices.Equal(got, strings.Split(text, "")) {
		t.Errorf("%q went as %q, want one character each", text, got)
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

// errScreenMoved is what a check answers when it saw the screen change under
// it: what it asked about is no longer what it read.
var errScreenMoved = errors.New("the screen changed under the check")

// whileStill runs check with the program that has the keyboard, read just
// before it and again just after. The tests that use it read the screen of
// a Mac somebody may be using. When the two readings differ, or the check
// says the screen moved (errScreenMoved), the screen changed under the check
// and its answer says nothing either way: it is tried again, and after three
// tries it is left unjudged, and says so. A wrong answer on a screen that
// held still fails as it always did. What a step does on a given screen is
// held, without a screen, by TestAStepGoesByWhatIsThereWhenItIsSent.
func whileStill(t *testing.T, drv Driver, what string, check func(front Target) error) {
	t.Helper()
	for range 3 {
		before, err := drv.Aim(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		failure := check(before)
		after, err := drv.Aim(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if after.PID == before.PID && after.Win == before.Win && !errors.Is(failure, errScreenMoved) {
			if failure != nil {
				t.Errorf("%s: %v", what, failure)
			}
			return
		}
		t.Logf("%s: the screen changed while it was asked (%s had the keyboard before, %s after), so it is asked again", what, before.Name, after.Name)
	}
	t.Logf("%s: not judged, the screen changed every time it was asked", what)
}

// Steps go to the program they were aimed at or nowhere. Whatever has the
// keyboard while this runs is the target; nothing is posted. Each step is
// judged by the screen as it is when the step is tried (whileStill): the
// program in front read once at the start is not what a later step meets
// when somebody is working at this Mac, and two runs failed on that.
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
	whileStill(t, drv, "keys to the program that has the keyboard", func(front Target) error {
		return macSend(ctx, &front, typed("ls\n"), false, false)
	})
	whileStill(t, drv, "keys aimed at another program", func(front Target) error {
		other := front
		other.PID = 1
		err := macSend(ctx, &other, typed("ls\n"), false, false)
		if !errors.Is(err, ErrMoved) || !errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), front.Name) {
			return fmt.Errorf("%v, want nothing sent and %s named", err, front.Name)
		}
		return nil
	})

	// A position on the main display: whatever is there is the target.
	st, err := drv.State(ctx)
	if err != nil || len(st.Displays) == 0 {
		t.Skip("this machine has no display")
	}
	at := func(p Point) Target {
		t.Helper()
		u, err := drv.Aim(ctx, &p)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	mid := Point{st.Displays[0].Area.W / 2, st.Displays[0].Area.H / 2}
	top := st.Displays[0].Area.Y // of the display mid is on
	// A press waits for its program to be in front, where Send can bring it
	// there: the first press on a window behind only wakes the program up.
	// The wheel never waits. A window of a program behind is looked for,
	// so that both cases are tried when the screen has one.
	behind := func(u, front Target) bool { return macNeedsFront(u) && u.PID != front.PID }
	found := behind(at(mid), front)
	for i := 0; i < 6*len(st.Displays) && !found; i++ {
		a := st.Displays[i/6].Area
		p := Point{a.X + a.W*float64(i%3*2+1)/6, a.Y + a.H*float64(i%6/3*2+1)/4}
		if u, err := drv.Aim(ctx, &p); err == nil && behind(u, front) {
			mid, top, found = p, a.Y, true
		}
	}
	// under reads what is at mid and runs send on it. held is false when
	// something else is at mid afterwards: the screen moved.
	under := func(send func(u Target) error) (u Target, held bool, err error) {
		u = at(mid)
		err = send(u)
		now := at(mid)
		return u, now.PID == u.PID && now.Where == u.Where, err
	}
	var tried Target
	var wasBehind bool
	whileStill(t, drv, "a click on what is at the point", func(front Target) error {
		u, held, err := under(func(u Target) error { return macSend(ctx, &u, click(mid.X, mid.Y, Left, 1, 0), false, false) })
		if !held {
			return errScreenMoved
		}
		tried, wasBehind = u, behind(u, front)
		if wasBehind && (!errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), front.Name)) {
			return fmt.Errorf("on %s while %s is in front: %v, want nothing sent and %s named", u, front.Name, err, front.Name)
		} else if !wasBehind && err != nil {
			return fmt.Errorf("at %v (%s): %v", mid, u, err)
		}
		return nil
	})
	whileStill(t, drv, "the wheel over what is at the point", func(Target) error {
		u, held, err := under(func(u Target) error { return macSend(ctx, &u, wheel(mid.X, mid.Y, 0, 3), false, false) })
		if !held {
			return errScreenMoved
		}
		if err != nil {
			return fmt.Errorf("at %v (%s): %v", mid, u, err)
		}
		return nil
	})
	t.Logf("tried on %s; a program behind: %v", tried, wasBehind)
	whileStill(t, drv, "a click aimed at a program that is not there", func(Target) error {
		elsewhere := at(mid)
		elsewhere.PID, elsewhere.Where = 1, OnWindow
		if err := macSend(ctx, &elsewhere, click(mid.X, mid.Y, Left, 1, 0), false, false); !errors.Is(err, errOffTarget) {
			return fmt.Errorf("%v, want nothing sent", err)
		}
		return nil
	})
	// A drag may not end in another program: the menu bar is never the
	// window's. The menu bar is looked for at the top of the display the
	// window is on. Another display's top is not at the main one's, and a
	// full-screen window has no menu bar over it: there the top row is the
	// window's own, and a drag to it stays inside the window.
	whileStill(t, drv, "a drag from a window to the menu bar", func(Target) error {
		bar := Point{mid.X, top + 2}
		if at(mid).Where != OnWindow || at(bar).Where != OnMenuBar {
			t.Logf("a drag from a window to the menu bar: not tried, there is no window at %v with the menu bar above it at %v", mid, bar)
			return nil
		}
		_, held, err := under(func(u Target) error { return macSend(ctx, &u, drag(mid.X, mid.Y, bar.X, bar.Y, Left), false, false) })
		if !held || at(bar).Where != OnMenuBar {
			return errScreenMoved
		}
		if !errors.Is(err, errOffTarget) {
			return fmt.Errorf("%v, want nothing sent", err)
		}
		return nil
	})
}

// macScreen is a screen for darwin.js to answer about in place of this
// Mac's: the program that has the keyboard, and what is at each point.
type macScreen struct {
	front Target
	at    map[Point]Target
}

// pretend makes darwin.js see screen until the test ends or pretends
// another. Only the two readings are replaced, which program has the
// keyboard (front) and what is at a point (aim); the rest of the script runs
// as it is, the decision whether a step is on its target included.
func pretend(t *testing.T, screen macScreen) {
	t.Helper()
	type place struct {
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
		PID   int     `json:"pid"`
		Name  string  `json:"name"`
		ID    string  `json:"id"`
		Where string  `json:"where"`
	}
	places := []place{}
	for p, u := range screen.at {
		places = append(places, place{p.X, p.Y, u.PID, u.Name, u.ID, u.Where})
	}
	front, err := json.Marshal(place{PID: screen.front.PID, Name: screen.front.Name, ID: screen.front.ID, Where: OnKeyboard})
	if err != nil {
		t.Fatal(err)
	}
	at, err := json.Marshal(places)
	if err != nil {
		t.Fatal(err)
	}
	if realDarwinJS == "" {
		realDarwinJS = darwinJS
	}
	t.Cleanup(func() { darwinJS = realDarwinJS })
	// A function declared again later in a script replaces the earlier one.
	darwinJS = realDarwinJS + `
var PRETEND_FRONT = ` + string(front) + `, PRETEND_AT = ` + string(at) + `;
function front() { return PRETEND_FRONT; }
function aim(at) {
  if (!at) return PRETEND_FRONT;
  for (var i = 0; i < PRETEND_AT.length; i++) if (PRETEND_AT[i].x === at.x && PRETEND_AT[i].y === at.y) return PRETEND_AT[i];
  return {pid: 0, name: "", id: "", title: "", where: "nothing"};
}
`
}

// realDarwinJS is the script as it is built in, once a test has pretended a
// screen.
var realDarwinJS string

// A step goes by what is on the screen at the moment it is sent, and to the
// program it was aimed at or nowhere. The screen here is one the test
// describes (pretend), so every case is tried on every run, whatever this
// Mac's screen holds and whoever is using it: the test above tries the case
// of a press on a program behind only when a window of one happens to be
// under one of the points it looks at, which on a Mac with one program
// filling the display is never.
//
// The second and third cases are the two answers of one call. A press on
// Notes is refused while Numbers is in front, and sent once Notes is: that
// the answer follows the screen, and not what a caller read earlier, is what
// two runs of the test above failed on while somebody brought the program
// forward in the middle of them.
func TestAStepGoesByWhatIsThereWhenItIsSent(t *testing.T) {
	numbers := Target{Name: "Numbers", ID: "com.apple.iWork.Numbers", PID: 100, Where: OnWindow}
	notes := Target{Name: "Notes", ID: "com.apple.Notes", PID: 200, Where: OnWindow}
	textedit := Target{Name: "TextEdit", ID: "com.apple.TextEdit", PID: 300, Where: OnWindow}
	menu := func(of Target) Target { of.Where = OnMenuBar; return of }
	keys := func(of Target) Target { of.Where = OnKeyboard; return of }
	p, q, bar := Point{300, 400}, Point{300, 40}, Point{300, 2}
	for _, c := range []struct {
		name   string
		screen macScreen
		to     Target
		steps  []Step
		names  string // "": the steps are sent; else nothing is, and this program is named
	}{
		{"keys to the program that has the keyboard", macScreen{front: numbers}, keys(numbers), typed("ls\n"), ""},
		{"keys to a program that does not have it", macScreen{front: numbers}, keys(notes), typed("ls\n"), "Numbers"},
		{"a press on a window of a program behind", macScreen{numbers, map[Point]Target{p: notes}}, notes, click(p.X, p.Y, Left, 1, 0), "Numbers"},
		{"the same press once that program is in front", macScreen{notes, map[Point]Target{p: notes}}, notes, click(p.X, p.Y, Left, 1, 0), ""},
		{"the wheel over a window of a program behind", macScreen{numbers, map[Point]Target{p: notes}}, notes, wheel(p.X, p.Y, 0, 3), ""},
		{"a press where another program's window now is", macScreen{notes, map[Point]Target{p: textedit}}, notes, click(p.X, p.Y, Left, 1, 0), "TextEdit"},
		{"a press where nothing is any more", macScreen{front: notes}, notes, click(p.X, p.Y, Left, 1, 0), "something else"},
		{"a drag inside one window", macScreen{notes, map[Point]Target{p: notes, q: notes}}, notes, drag(p.X, p.Y, q.X, q.Y, Left), ""},
		{"a drag from a window to the menu bar", macScreen{notes, map[Point]Target{p: notes, bar: menu(notes)}}, notes, drag(p.X, p.Y, bar.X, bar.Y, Left), "Notes"},
		{"a drag that ends in another program's window", macScreen{notes, map[Point]Target{p: notes, q: textedit}}, notes, drag(p.X, p.Y, q.X, q.Y, Left), "TextEdit"},
		{"a press on the menu bar, which is the front program's", macScreen{notes, map[Point]Target{bar: menu(notes)}}, menu(notes), click(bar.X, bar.Y, Left, 1, 0), ""},
		{"a press on the menu bar aimed at a program that is not in front", macScreen{notes, map[Point]Target{bar: menu(notes)}}, menu(numbers), click(bar.X, bar.Y, Left, 1, 0), "Notes"},
	} {
		pretend(t, c.screen)
		err := macSend(ctx, &c.to, c.steps, false, false)
		switch {
		case c.names == "" && err != nil:
			t.Errorf("%s: %v, want it sent", c.name, err)
		case c.names != "" && (!errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), c.names+" is there instead")):
			t.Errorf("%s: %v, want nothing sent and %s named", c.name, err, c.names)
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
	for _, id := range []string{"com.apple.Terminal", "com.googlecode.iterm2", "com.jetbrains.goland", "com.microsoft.VSCode",
		"com.apple.ScriptEditor2", "com.apple.Automator", "com.apple.shortcuts"} {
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

// The windows a person could switch to, asked of this machine for real. It
// moves nothing: the only window "raised" is the one already in front.
func TestTheWindowsAPersonCouldSwitchTo(t *testing.T) {
	drv := Native()
	sw := drv.(Switcher)
	front, err := drv.Aim(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := sw.Windows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if front.PID == 0 || len(ws) == 0 {
		t.Skip("no program has a window on this machine")
	}
	here, away := map[int]bool{}, 0
	for _, w := range ws {
		if w.Where != OnWindow || w.Name == "" || w.PID == 0 {
			t.Errorf("a window that is not a program's: %+v", w)
		}
		switch {
		case !w.Minimized:
			if away > 0 || w.Win == 0 || w.Area.W < 1 || w.Area.H < 1 {
				t.Errorf("a window on screen after the programs with none, or with no number or size: %+v", w)
			}
			here[w.PID] = true
		case w.Win != 0 || here[w.PID]:
			t.Errorf("a program listed as having no window here has one: %+v", w)
		default:
			away++
		}
	}
	t.Logf("%d windows on screen, %d programs with none here; in front: %s", len(ws)-away, away, ws[0].Target)
	// What follows compares with the program that has the keyboard, which
	// somebody working at this Mac changes: each is judged by a reading
	// taken with it (whileStill), not by the one at the start.
	whileStill(t, drv, "the first window listed", func(front Target) error {
		ws, err := sw.Windows(ctx)
		if err != nil || len(ws) == 0 {
			return fmt.Errorf("the windows: %d, %v", len(ws), err)
		}
		if front.Win != 0 && (ws[0].PID != front.PID || ws[0].Win != front.Win) {
			return fmt.Errorf("it is %+v, and the keyboard is with %+v", ws[0].Target, front)
		}
		return nil
	})

	// A window that is there is not gone; a number no window has is.
	if ws[0].Win != 0 && sw.Gone(ctx, ws[0].Target) {
		t.Errorf("%s is on screen and reported closed", ws[0].Target)
	}
	if !sw.Gone(ctx, Target{Win: 1 << 30}) || sw.Gone(ctx, Target{}) {
		t.Error("a window that does not exist must be gone, and a target with no window must not be")
	}

	// The window already in front has arrived; a program that is not in
	// front has not, and the answer names what is there.
	whileStill(t, drv, "the window in front", func(front Target) error {
		if front.Win == 0 {
			return nil
		}
		return macRaised(ctx, Window{Target: front})
	})
	whileStill(t, drv, "a program that never came forward", func(front Target) error {
		err := macRaised(ctx, Window{Target: Target{Name: "Nothing", PID: 1}})
		if !errors.Is(err, ErrMoved) || !strings.Contains(err.Error(), front.Name) {
			return fmt.Errorf("%v, want ErrMoved naming %s", err, front.Name)
		}
		return nil
	})

	// Raise asks open for nothing it cannot name, and never starts a program
	// that has quit.
	if err := sw.Raise(ctx, Window{Target: Target{Name: "Odd", ID: "not a bundle", PID: os.Getpid()}}); !errors.Is(err, ErrMoved) {
		t.Errorf("a program with no bundle id: %v, want ErrMoved", err)
	}
	quit := exec.Command("/usr/bin/true")
	if err := quit.Run(); err != nil {
		t.Fatal(err)
	}
	err = sw.Raise(ctx, Window{Target: Target{Name: "Quit", ID: "com.example.tenant-test-quit", PID: quit.Process.Pid}})
	if !errors.Is(err, ErrMoved) || !strings.Contains(err.Error(), "no longer running") {
		t.Errorf("a program that has quit: %v, want ErrMoved saying so", err)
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
	if !here.Shell || !here.Tenant {
		t.Errorf("the program this test runs in is not treated as a terminal, and as the one this process runs in: %+v", here)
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

// liveTextEdit opens TextEdit on new plain-text files in a temporary folder
// and waits for each one's window. Each file starts with a line that is not
// ASCII, so that TextEdit reads it, and saves it, as UTF-8.
func liveTextEdit(t *testing.T, names ...string) (files []string, wins []Window) {
	t.Helper()
	sw := Native().(Switcher)
	dir := t.TempDir()
	for _, name := range names {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(liveSeed), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(opener, "-a", "TextEdit", f).CombinedOutput(); err != nil {
			t.Fatalf("open -a TextEdit: %v: %s", err, out)
		}
		var w Window
		for range 100 {
			ws, _ := sw.Windows(ctx)
			// The title is the file's name, without ".txt" where Finder hides it.
			if i := slices.IndexFunc(ws, func(w Window) bool { return strings.HasPrefix(w.Title, strings.TrimSuffix(name, ".txt")) }); i >= 0 {
				w = ws[i]
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if w.Win == 0 {
			t.Fatalf("TextEdit's window for %s is not in the windows list", name)
		}
		files, wins = append(files, f), append(wins, w)
	}
	time.Sleep(500 * time.Millisecond) // a window is listed before its text view takes keys
	return files, wins
}

const liveSeed = "Tenant live test ✓\n"

// kbd is a window as the target of keys.
func kbd(w Window) Target {
	return Target{Name: w.Name, ID: w.ID, PID: w.PID, Win: w.Win, Where: OnKeyboard}
}

// Typing into a real program, on request: TENANT_LIVE_DESKTOP=1 go test -run LiveTyping ./internal/plugins/desktop
// It opens TextEdit on a new temporary file, goes to the end of it, types,
// saves with cmd+s, closes the window with cmd+w, and checks the file holds
// exactly what was typed. On Windows, text sent faster than Notepad read it
// came out as its last character over and over; this is the same check here.
func TestLiveTyping(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open TextEdit, type into it and save")
	}
	drv := Native()
	back, _ := drv.Aim(ctx, nil)
	files, wins := liveTextEdit(t, "typing.txt")
	te := kbd(wins[0])
	defer Native().(Switcher).Raise(ctx, Window{Target: back})
	defer drv.Send(ctx, te, press(Super, "w"))
	if err := drv.Send(ctx, te, press(Super, "down")); err != nil {
		t.Fatal(err)
	}
	// Nothing here is what macOS corrects as it is typed: no sentence starts
	// in lower case (in the two-app trial "checked" came out "Checked") and
	// no two spaces follow a word.
	line := " - Hello from TENANT, café ✓ 😀 AbCdEf (x) [y] {z} mmm eeee 1234×5678\t"
	want := strings.Repeat(line, 4) + "\nDONE"
	start := time.Now()
	if err := drv.Send(ctx, te, typed(want)); err != nil {
		t.Fatal(err)
	}
	typedIn := time.Since(start)
	if err := drv.Send(ctx, te, press(Super, "s")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for range 60 {
		time.Sleep(100 * time.Millisecond)
		if got, _ = os.ReadFile(files[0]); len(got) > len(liveSeed) {
			break
		}
	}
	if string(got) != liveSeed+want {
		t.Errorf("TextEdit saved %q, want %q", got, liveSeed+want)
	}
	t.Logf("%d characters typed in %v", len([]rune(want)), typedIn.Round(time.Millisecond))
}

// The sentence that tells an operator what to switch on also names the
// dialog macOS puts up after the screen switch is on, which nothing else
// tells them about (TEN-655). It is about reading the screen, so a sentence
// about Accessibility alone leaves it out, and with nothing missing there is
// no sentence.
func TestMacGrantNamesTheDialogThatComesAfterTheSwitches(t *testing.T) {
	const dialog = "bypass the system private window picker"
	for _, c := range []struct {
		screen, input, names bool
	}{
		{false, false, true},
		{false, true, true},
		{true, false, false},
	} {
		got := macGrant(c.screen, c.input)
		if got == "" || strings.Contains(got, dialog) != c.names {
			t.Errorf("macGrant(screen %v, input %v) = %q; names the dialog: want %v", c.screen, c.input, got, c.names)
		}
	}
	if got := macGrant(true, true); got != "" {
		t.Errorf("with nothing missing: %q", got)
	}
	if !strings.Contains(macAlert, dialog) || !strings.Contains(macAlert, "Allow") {
		t.Errorf("the note for a Mac with both switched on does not name the dialog and its answer: %q", macAlert)
	}
}

// Switching windows on request: TENANT_LIVE_DESKTOP=1 go test -run LiveFront ./internal/plugins/desktop
// It opens TextEdit on two new temporary files and then, as desktop_front
// and the keyboard's return to Tenant's terminal do:
//
//   - brings the terminal this runs in back over them, as after an answer;
//   - brings each TextEdit window forward by its entry, the second time from
//     under the other one, which only the accessibility API can do;
//   - closes one with cmd+w and sees it gone;
//   - minimizes the other with cmd+m, finds TextEdit listed with no window
//     here, and brings it back;
//   - closes that one and gives the terminal the keyboard again.
//
// Quit TextEdit the ordinary way between runs. Ended with a signal, it comes
// back with the windows it had, and the minimizing steps are then left out.
func TestLiveFront(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open TextEdit and switch windows")
	}
	drv := Native()
	sw := drv.(Switcher)
	home, err := drv.Aim(ctx, nil)
	if err != nil || home.Win == 0 {
		t.Fatalf("the window this runs in: %+v, %v", home, err)
	}
	_, wins := liveTextEdit(t, "switching-a.txt", "switching-b.txt")
	a, b := wins[0], wins[1]
	// TextEdit's other windows change what this can try. They are looked for
	// once TextEdit runs, not before: macOS reopens the windows of a TextEdit
	// that was ended with a signal, and those are nowhere until it starts
	// again (TEN-654).
	open, _ := sw.Windows(ctx)
	busy := slices.ContainsFunc(open, func(w Window) bool {
		return w.ID == "com.apple.TextEdit" && !w.Minimized && w.Win != a.Win && w.Win != b.Win
	})
	t.Logf("a: %s at %+v; b: %s at %+v; home: %s", a.Target, a.Area, b.Target, b.Area, home)
	defer sw.Raise(ctx, Window{Target: home})

	raise := func(w Window) {
		t.Helper()
		start := time.Now()
		if err := sw.Raise(ctx, w); err != nil {
			t.Fatalf("bringing %s forward: %v", w.Target, err)
		}
		now, _ := drv.Aim(ctx, nil)
		if now.PID != w.PID || (w.Win != 0 && now.Win != w.Win) {
			t.Fatalf("after Raise(%s), %s has the keyboard (window %d, want %d)", w.Target, now, now.Win, w.Win)
		}
		t.Logf("%s came to the front in %v", w.Target, time.Since(start).Round(time.Millisecond))
	}
	raise(Window{Target: home}) // the keyboard's return after an answered action
	raise(a)                    // another program's window
	raise(b)                    // the other window of the program in front
	raise(a)
	if sw.Gone(ctx, a.Target) {
		t.Fatal("an open window is reported gone")
	}
	if err := drv.Send(ctx, kbd(a), press(Super, "w")); err != nil {
		t.Fatal(err)
	}
	closed := false
	for range 40 {
		if closed = sw.Gone(ctx, a.Target); closed {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !closed {
		var r struct{ Gone bool }
		err := osa(ctx, macRequest{Op: "gone", PID: &a.PID, Win: a.Win, Title: a.Title}, &r)
		t.Errorf("after cmd+w closed it, the window is not reported gone (darwin.js answered %+v, %v)", r, err)
	}

	if busy {
		t.Log("TextEdit has a window this test did not open, so minimizing its only window and bringing the program back is not tried: close TextEdit's windows, quit it and run again for that")
		if err := drv.Send(ctx, kbd(b), press(Super, "w")); err != nil {
			t.Error(err)
		}
		return
	}
	// b is in front now. Minimized, it is not gone, and TextEdit is listed
	// once, with no window here.
	if err := drv.Send(ctx, kbd(b), press(Super, "m")); err != nil {
		t.Fatal(err)
	}
	var away Window
	for range 40 {
		time.Sleep(50 * time.Millisecond)
		ws, _ := sw.Windows(ctx)
		if i := slices.IndexFunc(ws, func(w Window) bool { return w.PID == b.PID }); i >= 0 && ws[i].Minimized {
			away = ws[i]
			break
		}
	}
	if away.PID == 0 {
		t.Fatal("with its only window minimized, TextEdit is not listed as a program with no window here")
	}
	if sw.Gone(ctx, b.Target) {
		t.Error("a minimized window is reported gone")
	}
	raise(Window{Target: home})
	raise(away)
	var back Target
	for range 40 { // the window comes out of the Dock after its program arrives
		if back, _ = drv.Aim(ctx, nil); back.Win == b.Win {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if back.Win != b.Win {
		t.Errorf("TextEdit came back with %s in front, want its minimized window %q", back, b.Title)
	}
	if err := drv.Send(ctx, back, press(Super, "w")); err != nil {
		t.Error(err)
	}
}

// A panel that takes the keyboard without its program coming to the front, on
// request: TENANT_LIVE_DESKTOP=1 go test -run LiveSpotlight ./internal/plugins/desktop
// It opens Spotlight with cmd+space over the program this runs in, and checks
// that the driver names Spotlight as the program with the keyboard: the card
// an operator approves is worded from that name, and it said "into TextEdit"
// for text that went into Spotlight (TEN-652). Keys aimed at the program
// behind are not sent while Spotlight has the keyboard, and Escape, sent to
// Spotlight, gives the keyboard back.
func TestLiveSpotlight(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open Spotlight and close it again")
	}
	drv := Native()
	behind, err := drv.Aim(ctx, nil)
	if err != nil || behind.PID == 0 {
		t.Fatalf("the program this runs in: %+v, %v", behind, err)
	}
	if err := drv.Send(ctx, behind, press(Super, "space")); err != nil {
		t.Fatal(err)
	}
	// Whatever the checks below find, Spotlight is not left open.
	defer macSend(ctx, nil, press(0, "escape"), true, false)
	has := func(want func(Target) bool) (now Target) {
		for range 40 {
			if now, _ = drv.Aim(ctx, nil); want(now) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		return now
	}
	spot := has(func(now Target) bool { return now.ID == "com.apple.Spotlight" })
	if spot.ID != "com.apple.Spotlight" {
		t.Fatalf("after cmd+space the keyboard is reported as %s: either cmd+space does not open Spotlight on this Mac, or its panel is not seen", spot)
	}
	t.Logf("with Spotlight open over %s, the keyboard is %s's (terminal or editor: %v)", behind, spot, spot.Shell)
	if spot.Shell {
		t.Error("Spotlight is taken for a terminal")
	}
	if err := macSend(ctx, &behind, press(0, "right"), true, false); !errors.Is(err, errOffTarget) || !strings.Contains(err.Error(), "Spotlight") {
		t.Errorf("a key aimed at %s while Spotlight has the keyboard: %v, want it not sent and Spotlight named", behind, err)
	}
	if err := drv.Send(ctx, spot, press(0, "escape")); err != nil {
		t.Errorf("Escape to Spotlight: %v", err)
	}
	if back := has(func(now Target) bool { return now.PID == behind.PID }); back.PID != behind.PID {
		t.Errorf("after Escape the keyboard is %s's, want it back with %s", back, behind)
	}
}

// Text and keys into a program that is not a text view, on request:
// TENANT_LIVE_DESKTOP=1 go test -run LiveCalculator ./internal/plugins/desktop
// It opens Calculator, works out 12 × 3 twice (typed as text, then pressed
// as keys), copies each answer with cmd+c and reads it from the clipboard,
// which it puts back as it was. Typed text is sent as characters on no real
// key: a program that reads which key was pressed, not what it made, would
// not see them, and on Windows that is why text now goes key by key.
func TestLiveCalculator(t *testing.T) {
	if os.Getenv("TENANT_LIVE_DESKTOP") != "1" {
		t.Skip("set TENANT_LIVE_DESKTOP=1 to open Calculator, work out 12 × 3 in it and copy the answer")
	}
	const id = "com.apple.calculator"
	drv := Native()
	home, _ := drv.Aim(ctx, nil)
	held, _ := exec.Command("/usr/bin/pbpaste").Output()
	defer func() {
		back := exec.Command("/usr/bin/pbcopy")
		back.Stdin = bytes.NewReader(held)
		back.Run()
	}()
	if out, err := exec.Command(opener, "-b", id).CombinedOutput(); err != nil {
		t.Fatalf("open -b %s: %v: %s", id, err, out)
	}
	var calc Target
	for range 100 {
		if calc, _ = drv.Aim(ctx, nil); calc.ID == id {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if calc.ID != id {
		t.Fatalf("Calculator did not come to the front: %s has the keyboard", calc)
	}
	defer Native().(Switcher).Raise(ctx, Window{Target: home})
	time.Sleep(500 * time.Millisecond)
	answer := func(how string, steps []Step) {
		t.Helper()
		for _, s := range [][]Step{press(0, "escape"), steps, press(Super, "c")} {
			if err := drv.Send(ctx, calc, s); err != nil {
				t.Fatalf("%s: %v", how, err)
			}
			time.Sleep(300 * time.Millisecond)
		}
		got, _ := exec.Command("/usr/bin/pbpaste").Output()
		t.Logf("12 × 3 %s: Calculator's answer is %q", how, got)
		if strings.TrimSpace(string(got)) != "36" {
			t.Errorf("12 × 3 %s gave %q, want 36", how, got)
		}
	}
	answer("typed as text", typed("12*3="))
	var keyed []Step
	for _, k := range []struct {
		m   Mods
		key string
	}{{0, "1"}, {0, "2"}, {Shift, "8"}, {0, "3"}, {0, "="}} {
		keyed = append(append(keyed, press(k.m, k.key)...), Step{Op: Pause, Wait: 50 * time.Millisecond})
	}
	answer("pressed as keys", keyed)
	// Nothing is left on the display: a 36 left there was the start of a
	// model's sum in the two-app trial.
	drv.Send(ctx, calc, press(0, "escape"))
}
