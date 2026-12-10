package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"tenant/internal/model"
)

// fake is a Driver that records what it was asked and touches nothing.
type fake struct {
	st      State
	pw, ph  int // the size of the picture Capture hands back
	asked   []Rect
	sent    [][]Step
	sentTo  []Target
	aim     Target   // what every Aim answers
	kbd     *Target  // what Aim answers for the keyboard instead, when set
	calls   []string // "send", "capture" and "raise", in the order they came
	aimed   []*Point // what was asked
	sendErr error    // what Send answers instead of sending
	capErr  error    // what Capture answers instead of a picture

	wins     []Window        // what Windows answers, front first
	raised   []Window        // what was brought to the front
	raiseErr error           // what Raise answers instead
	gone     map[string]bool // the IDs of windows that have closed
}

func (f *fake) Windows(context.Context) ([]Window, error) { return f.wins, nil }
func (f *fake) Raise(_ context.Context, w Window) error {
	if f.raiseErr != nil {
		return f.raiseErr
	}
	f.raised, f.calls = append(f.raised, w), append(f.calls, "raise")
	return nil
}
func (f *fake) Gone(_ context.Context, t Target) bool { return f.gone[t.ID] }

func (f *fake) State(context.Context) (State, error) { return f.st, nil }
func (f *fake) Capture(_ context.Context, r Rect) ([]byte, error) {
	f.asked, f.calls = append(f.asked, r), append(f.calls, "capture")
	if f.capErr != nil {
		return nil, f.capErr
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, f.pw, f.ph))); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func (f *fake) Aim(_ context.Context, p *Point) (Target, error) {
	f.aimed = append(f.aimed, p)
	t := f.aim
	if p == nil {
		if f.kbd != nil {
			t = *f.kbd
		}
		t.Where = OnKeyboard
	}
	return t, nil
}
func (f *fake) Send(_ context.Context, t Target, s []Step) error {
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent, f.sentTo, f.calls = append(f.sent, s), append(f.sentTo, t), append(f.calls, "send")
	return nil
}

// notes is an ordinary program with a window, the fake's answer to Aim.
var notes = Target{Name: "Notes", Title: "Shopping", Where: OnWindow, PID: 77, ID: "com.apple.Notes"}

// one is a machine with one display of w by h units whose pictures are pw by ph.
func one(w, h float64, pw, ph int) *fake {
	calc := Target{Name: "Calculator", Title: "Calculator", Where: OnWindow, PID: 78, ID: "calc"}
	return &fake{st: State{Screen: true, Input: true, Front: "Notes", Displays: []Display{{Main: true, Area: Rect{W: w, H: h}}}}, pw: pw, ph: ph, aim: notes,
		wins: []Window{{Target: notes, Area: Rect{X: 10, Y: 10, W: 50, H: 50}}, {Target: calc, Area: Rect{X: 20, Y: 20, W: 30, H: 40}}}}
}

var ctx = context.Background()

// Where a program outlives its window (macOS), a window that has closed is
// said once: the program stays where keys and text go, without the window.
func TestAClosedWindowIsSaidOnceAndItsProgramKept(t *testing.T) {
	f := one(100, 100, 100, 100)
	f.aim.Win = 7
	d := New(f)
	fr, _, err := d.Look(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Click(ctx, f.aim, At{fr.N, 5, 5}, Left, 1, 0); err != nil {
		t.Fatal(err)
	}
	w, _ := d.Worked()
	if w.Win != 7 {
		t.Fatalf("the program the click went to is remembered as %+v, want its window 7", w)
	}
	f.gone = map[string]bool{w.ID: true}
	if !d.Gone(ctx, w) {
		t.Fatal("a closed window is not reported gone")
	}
	if w, ok := d.Worked(); !ok || w.PID != f.aim.PID || w.Win != 0 {
		t.Errorf("after its window closed the program is remembered as %+v, %v: want the program, with no window", w, ok)
	}
}

func TestAPositionInThePictureLandsOnTheScreen(t *testing.T) {
	f := Frame{N: 1, Area: Rect{X: -100, Y: 50, W: 100, H: 100}, W: 50, H: 50}
	for _, c := range []struct {
		x, y   int
		sx, sy float64
	}{{0, 0, -99, 51}, {49, 49, -1, 149}, {25, 0, -49, 51}} {
		sx, sy, err := f.Screen(c.x, c.y)
		if err != nil || sx != c.sx || sy != c.sy {
			t.Errorf("Screen(%d,%d) = %v,%v,%v, want %v,%v", c.x, c.y, sx, sy, err, c.sx, c.sy)
		}
	}
	for _, p := range [][2]int{{50, 0}, {0, 50}, {-1, 0}} {
		if _, _, err := f.Screen(p[0], p[1]); err == nil {
			t.Errorf("Screen(%d,%d) is outside the picture and was not refused", p[0], p[1])
		}
	}
}

// A Mac laptop: 1512 by 982 points, 3024 by 1964 pixels, and a picture the
// model gets smaller than either. The frame must use the model's size.
func TestAFrameIsMeasuredInThePictureTheModelGets(t *testing.T) {
	drv := one(1512, 982, 3024, 1964)
	d := New(drv)
	fr, data, err := d.Look(ctx, 1)
	if err != nil || len(data) == 0 {
		t.Fatalf("Look: %v", err)
	}
	w, h := model.FitImage(3024, 1964)
	if fr.N != 1 || fr.W != w || fr.H != h || w >= 1512 {
		t.Fatalf("frame %+v, want picture %dx%d (smaller than the screen)", fr, w, h)
	}
	if err := d.Click(ctx, notes, At{Frame: 1, X: w - 1, Y: h - 1}, Left, 1, 0); err != nil {
		t.Fatal(err)
	}
	down := drv.sent[0][2]
	if down.Op != Down || down.X < 1510 || down.X >= 1512 || down.Y < 980 || down.Y >= 982 {
		t.Errorf("the picture's last pixel pressed at %v,%v, want the screen's last point", down.X, down.Y)
	}
}

func TestOnlyTheNewestPictureCanBeActedOn(t *testing.T) {
	drv := one(100, 100, 100, 100)
	d := New(drv)
	if err := d.Click(ctx, notes, At{Frame: 1, X: 5, Y: 5}, Left, 1, 0); !errors.Is(err, ErrStale) {
		t.Fatalf("a click before any look: %v, want ErrStale", err)
	}
	d.Look(ctx, 1)
	d.Look(ctx, 1)
	for name, act := range map[string]func(At) error{
		"click":  func(a At) error { return d.Click(ctx, notes, a, Left, 1, 0) },
		"drag":   func(a At) error { return d.Drag(ctx, notes, a, a, Left) },
		"scroll": func(a At) error { return d.Scroll(ctx, notes, a, 0, 3) },
		"zoom":   func(a At) error { _, _, err := d.Zoom(ctx, a, At{Frame: a.Frame, X: 50, Y: 50}); return err },
	} {
		if err := act(At{Frame: 1, X: 5, Y: 5}); !errors.Is(err, ErrStale) {
			t.Errorf("%s in picture 1 after picture 2: %v, want ErrStale", name, err)
		}
	}
	if len(drv.sent) != 0 || len(drv.asked) != 2 {
		t.Fatalf("a refused action reached the driver: sent %d, captured %d", len(drv.sent), len(drv.asked))
	}
	if err := d.Click(ctx, notes, At{Frame: 2, X: 5, Y: 5}, Left, 1, 0); err != nil || len(drv.sent) != 1 {
		t.Fatalf("a click in the newest picture: %v, sent %d", err, len(drv.sent))
	}
}

func TestNothingIsTypedBlind(t *testing.T) {
	drv := one(100, 100, 100, 100)
	d := New(drv)
	if err := d.Type(ctx, notes, "hello"); !errors.Is(err, ErrStale) {
		t.Errorf("Type before a look: %v, want ErrStale", err)
	}
	if err := d.Press(ctx, notes, "enter"); !errors.Is(err, ErrStale) {
		t.Errorf("Press before a look: %v, want ErrStale", err)
	}
	if len(drv.sent) != 0 {
		t.Fatal("keys were sent before anything was looked at")
	}
	d.Look(ctx, 1)
	if err := d.Type(ctx, notes, "hello"); err != nil || len(drv.sent) != 1 {
		t.Fatalf("Type after a look: %v", err)
	}
}

func TestALookNeedsTheScreenAndTheDisplay(t *testing.T) {
	drv := one(100, 100, 100, 100)
	drv.st.Screen, drv.st.Grant = false, "switch it on in Settings"
	d := New(drv)
	if _, _, err := d.Look(ctx, 1); !errors.Is(err, ErrNoAccess) || !strings.Contains(err.Error(), "switch it on in Settings") {
		t.Errorf("Look without access: %v, want ErrNoAccess with what to grant", err)
	}
	drv.st.Screen = true
	for _, n := range []int{0, 2, -1} {
		if _, _, err := d.Look(ctx, n); err == nil {
			t.Errorf("Look(%d) on a machine with one display was not refused", n)
		}
	}
	if len(drv.asked) != 0 {
		t.Fatal("a refused look reached the driver")
	}
}

func TestZoomLooksAtPartOfThePicture(t *testing.T) {
	drv := one(100, 100, 50, 50) // each pixel of the picture is 2 units of screen
	d := New(drv)
	d.Look(ctx, 1)
	fr, _, err := d.Zoom(ctx, At{Frame: 1, X: 20, Y: 30}, At{Frame: 1, X: 10, Y: 10})
	if err != nil {
		t.Fatal(err)
	}
	want := Rect{X: 21, Y: 21, W: 20, H: 40} // pixel centres 21,21 and 41,61, corners in either order
	if drv.asked[1] != want || fr.Area != want || fr.N != 2 {
		t.Errorf("zoom captured %+v as frame %+v, want %+v as picture 2", drv.asked[1], fr, want)
	}
	// The 50 by 50 picture of that part is enlarged 8 times for the model to
	// read, and a position in the enlarged picture is still on that part.
	if fr.W != 400 || fr.H != 400 {
		t.Errorf("the zoomed picture is %dx%d, want 400x400", fr.W, fr.H)
	}
	if x, y, err := fr.Screen(399, 0); err != nil || x < want.X+want.W-1 || x > want.X+want.W || y < want.Y || y > want.Y+1 {
		t.Errorf("the enlarged picture's top-right pixel is at %v,%v (%v), want the zoomed part's top-right corner", x, y, err)
	}
	if _, _, err := d.Zoom(ctx, At{Frame: 2, X: 3, Y: 3}, At{Frame: 2, X: 3, Y: 3}); err == nil {
		t.Error("a zoom into nothing was not refused")
	}
	// A look at a whole display is never enlarged, nor is a picture already
	// near the size a model reads.
	d.Look(ctx, 1)
	if d.last.W != 50 {
		t.Errorf("a look's picture became %d wide", d.last.W)
	}
	var big bytes.Buffer
	png.Encode(&big, image.NewGray(image.Rect(0, 0, 600, 40)))
	if got := enlarge(big.Bytes()); !bytes.Equal(got, big.Bytes()) {
		t.Error("a picture 600 wide was enlarged")
	}
}

func TestGestures(t *testing.T) {
	ops := func(s []Step) (o []Op) {
		for _, st := range s {
			if st.Op != Pause {
				o = append(o, st.Op)
			}
		}
		return o
	}
	dbl := click(3, 4, Right, 2, Shift)
	if got := ops(dbl); !reflect.DeepEqual(got, []Op{Move, Down, Up, Down, Up}) {
		t.Errorf("a double click is %v", got)
	}
	if last := dbl[len(dbl)-1]; last.Clicks != 2 || last.Button != Right || last.Mods != Shift || last.X != 3 || last.Y != 4 {
		t.Errorf("the second release is %+v", last)
	}

	dr := drag(0, 0, 120, 60, Left)
	if dr[2].Op != Down || dr[2].X != 0 || dr[len(dr)-1].Op != Up || dr[len(dr)-1].X != 120 || dr[len(dr)-1].Y != 60 {
		t.Errorf("a drag presses at %+v and releases at %+v", dr[2], dr[len(dr)-1])
	}
	moves := 0
	for _, s := range dr[3 : len(dr)-1] {
		if s.Op == Move {
			moves++
			if !s.Held || s.X <= 0 || s.X > 120 {
				t.Errorf("a move of the drag is %+v, want the button held on the way", s)
			}
		}
	}
	if moves < 2 {
		t.Errorf("a drag travels in %d moves: one jump is a click somewhere else", moves)
	}

	want := []Step{{Op: Text, Text: "a"}, {Op: KeyDown, Key: "tab"}, {Op: KeyUp, Key: "tab"},
		{Op: Text, Text: "b é"}, {Op: KeyDown, Key: "enter"}, {Op: KeyUp, Key: "enter"}, {Op: Text, Text: "c"}}
	var got []Step
	for _, s := range typed("a\tb é\r\nc") {
		if s.Op != Pause {
			got = append(got, s)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("typed text is %+v, want %+v", got, want)
	}
}

func TestParseChord(t *testing.T) {
	for in, want := range map[string]string{
		"cmd+shift+s":       "shift+super+s",
		"Shift+Command+S":   "shift+super+s",
		"Ctrl+C":            "ctrl+c",
		"enter":             "enter",
		" Return ":          "enter",
		"esc":               "escape",
		"option+del":        "alt+delete",
		"ctrl+alt+shift+f5": "ctrl+alt+shift+f5",
		"win+l":             "super+l",
		"cmd+/":             "super+/",
	} {
		m, k, err := ParseChord(in)
		if got := chordName(m, k); err != nil || got != want {
			t.Errorf("ParseChord(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "cmd+", "+", "hyper+a", "cmd+banana", "s+cmd", "ctrl+c+v"} {
		if _, _, err := ParseChord(bad); err == nil {
			t.Errorf("ParseChord(%q) was not refused", bad)
		}
	}
}

func TestSomeChordsAreNeverSent(t *testing.T) {
	for _, c := range []struct {
		goos, chord string
		want        bool
	}{
		{"darwin", "cmd+ctrl+q", true}, {"darwin", "cmd+shift+q", true}, {"darwin", "cmd+opt+esc", true},
		{"darwin", "cmd+q", false}, {"darwin", "cmd+w", false}, {"darwin", "ctrl+alt+f2", false},
		{"windows", "win+l", true}, {"windows", "ctrl+alt+del", true}, {"windows", "alt+f4", false},
		{"windows", "win+r", true}, {"windows", "ctrl+r", false}, {"windows", "win+shift+r", false}, {"darwin", "cmd+r", false},
		{"linux", "ctrl+alt+f2", true}, {"linux", "ctrl+alt+backspace", true}, {"linux", "ctrl+alt+f", false}, {"linux", "ctrl+f2", false},
	} {
		m, k, err := ParseChord(c.chord)
		if err != nil {
			t.Fatal(err)
		}
		if got := never(c.goos, m, k); got != c.want {
			t.Errorf("never(%s, %s) = %v, want %v", c.goos, c.chord, got, c.want)
		}
	}
	if why := whyNever("windows", "super+r"); !strings.Contains(why, "Run dialog") || strings.Contains(whyNever("windows", "super+l"), "Run dialog") {
		t.Errorf("the reasons given for win+r and win+l: %q, %q", why, whyNever("windows", "super+l"))
	}
	// Through a Desk, on whatever this test runs on.
	chords := neverSent[runtime.GOOS]
	if len(chords) == 0 {
		t.Skip("no list for " + runtime.GOOS)
	}
	drv := one(100, 100, 100, 100)
	d := New(drv)
	d.Look(ctx, 1)
	if err := d.Press(ctx, notes, chords[0]); !errors.Is(err, ErrBlocked) || len(drv.sent) != 0 {
		t.Errorf("Press(%s): %v, sent %d, want ErrBlocked and nothing sent", chords[0], err, len(drv.sent))
	}
}

// A kind of action the rule does not know is refused to a terminal, and not
// passed for want of a case that names it.
func TestATerminalRefusesAKindItDoesNotKnow(t *testing.T) {
	term := Target{Name: "Terminal", Where: OnWindow, Shell: true}
	if err := term.allows(kind(7)); !errors.Is(err, ErrTerminal) {
		t.Errorf("a terminal and a kind of action nobody declared: %v", err)
	}
	if err := (Target{Name: "Notes", Where: OnWindow}).allows(kind(7)); err != nil {
		t.Errorf("a program that is no terminal: %v", err)
	}
}

// In a terminal, or a program with one inside it, the pointer does only what
// cannot paste, and the keyboard does nothing. The same holds for the
// terminal's menu bar, where Paste lives.
func TestATerminalTakesOnlyAPlainClickAndTheWheel(t *testing.T) {
	drv := one(100, 100, 100, 100)
	d := New(drv)
	d.Look(ctx, 1)
	term := Target{Name: "Terminal", Where: OnWindow, PID: 5, Shell: true}
	at := At{Frame: 1, X: 5, Y: 5}
	for name, err := range map[string]error{
		"type":         d.Type(ctx, term, "rm -rf ~\n"),
		"key":          d.Press(ctx, term, "cmd+v"),
		"right click":  d.Click(ctx, term, at, Right, 1, 0),
		"middle click": d.Click(ctx, term, at, Middle, 1, 0),
		"held click":   d.Click(ctx, term, at, Left, 1, Super),
		"drag":         d.Drag(ctx, term, at, at, Left),
		"menu bar":     d.Click(ctx, Target{Name: "Terminal", Where: OnMenuBar, Shell: true}, at, Left, 1, 0),
	} {
		if !errors.Is(err, ErrTerminal) || !strings.Contains(err.Error(), "Terminal") {
			t.Errorf("%s in a terminal: %v, want ErrTerminal naming it", name, err)
		}
	}
	if len(drv.sent) != 0 {
		t.Fatalf("%d gestures reached a terminal", len(drv.sent))
	}
	if err := d.Click(ctx, term, at, Left, 2, 0); err != nil {
		t.Errorf("a plain double click in a terminal: %v", err)
	}
	if err := d.Scroll(ctx, term, at, 0, 3); err != nil {
		t.Errorf("the wheel in a terminal: %v", err)
	}
	if len(drv.sent) != 2 || drv.sentTo[0].PID != 5 {
		t.Errorf("sent %d gestures to %+v, want 2 to the terminal", len(drv.sent), drv.sentTo)
	}
}

// Aim asks about the position on the screen, not in the picture, and about
// the keyboard when there is no position.
func TestAimAsksAboutTheScreen(t *testing.T) {
	drv := one(200, 200, 100, 100) // each pixel of the picture is 2 units of screen
	d := New(drv)
	if _, err := d.Aim(ctx, nil); !errors.Is(err, ErrStale) {
		t.Errorf("Aim before a look: %v, want ErrStale", err)
	}
	d.Look(ctx, 1)
	if _, err := d.Aim(ctx, &At{Frame: 1, X: 10, Y: 20}); err != nil {
		t.Fatal(err)
	}
	if p := drv.aimed[0]; p == nil || p.X != 21 || p.Y != 41 {
		t.Errorf("aimed at %+v, want the middle of the pixel on the screen, 21,41", p)
	}
	if tg, err := d.Aim(ctx, nil); err != nil || drv.aimed[1] != nil || tg.Where != OnKeyboard {
		t.Errorf("aiming the keyboard asked about %+v and got %+v, %v", drv.aimed[1], tg, err)
	}
	if _, err := d.Aim(ctx, &At{Frame: 9, X: 1, Y: 1}); !errors.Is(err, ErrStale) || len(drv.aimed) != 2 {
		t.Errorf("an old position reached the driver: %v", err)
	}
	for tg, want := range map[Target]string{
		notes:                              `Notes (window "Shopping")`,
		{Name: "Safari", Where: OnMenuBar}: "the menu bar of Safari",
		{Name: "Dock", Where: OnDock}:      "the Dock",
		{Where: OnNothing}:                 "no program's window",
	} {
		if got := tg.String(); got != want {
			t.Errorf("a target reads %q on the card, want %q", got, want)
		}
	}
}
