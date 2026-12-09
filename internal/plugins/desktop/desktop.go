// Package desktop lets the agent work the machine's own screen the way a
// person does, for the programs that have no API: it takes a picture of the
// screen for the model to look at, and turns the model's answer ("click
// there", "type this") into pointer and keyboard events.
//
// It is Go and the operating system's own services. Nothing is linked in and
// nothing has to be installed:
//
//   - macOS: screencapture takes the picture and osascript sends the events
//     through CoreGraphics (darwin.js). The window server has no system call
//     that a Go binary built without cgo can make, so the two programs every
//     macOS ships are the way in.
//   - Windows: user32 and gdi32 through golang.org/x/sys/windows (BitBlt for
//     the picture, SendInput for the events), in-process (driver_windows.go).
//   - Linux, not built yet: the X11 protocol spoken over its socket in Go
//     (GetImage, and the XTEST extension). Wayland gives no program the
//     screen or the keyboard except through the desktop's portal, which is a
//     second driver.
//
// There are three layers:
//
//   - A Driver is one operating system. It says what is allowed and which
//     displays there are, captures a rectangle, says what an action would
//     act on, and sends Steps to it.
//   - Steps (steps.go) are the small vocabulary every Driver sends: move,
//     press, release, wheel, key, text, pause. A click, a drag and a typed
//     line are built from them here, once, so they are the same gesture on
//     every operating system.
//   - A Desk sits on a Driver and keeps the rules that hold everywhere.
//
// The Desk's rules:
//
//   - A position belongs to a picture. The model never sees the screen; it
//     sees a picture that has been scaled for it (model.FitImage), on a
//     display whose own units are not pixels either. A Frame remembers which
//     rectangle of the screen a picture shows and the size the model got,
//     and is the only thing that turns one into the other.
//   - Only the newest Frame can be acted on. An action names the Frame its
//     position was chosen in; if the screen has been looked at since, the
//     action is refused and the model looks again.
//   - Nothing is typed blind: keys and text are refused until there has
//     been a look.
//   - An action is aimed at a program. Before the operator is asked, the
//     operating system is asked what a click would land on, or what has the
//     keyboard (a Target), so the operator approves "click in Safari" and
//     not a pair of numbers. Answering takes the keyboard away from that
//     program, so the Driver brings it back before it sends, and sends
//     nothing if something else is there instead (ErrMoved).
//   - Keys never go to a terminal, or to a program with one inside it: what
//     is typed there runs as a command, past the rules os_exec answers to.
//     The pointer does only what cannot paste there: a plain left click and
//     the wheel (ErrTerminal).
//   - A few key chords are never sent (steps.go: never).
//   - One capture or gesture runs at a time.
//
// The Desk does not decide whether an action is allowed, and it files
// nothing in the log book: the tools (dispatch.go) do both.
package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // a Driver may hand back either
	"image/png"
	"math"
	"runtime"
	"sync"

	"tenant/internal/model"
)

var (
	// ErrUnsupported is a Driver's answer on an operating system it is not
	// built for yet.
	ErrUnsupported = errors.New("working the screen is not built for " + runtime.GOOS + " yet")
	// ErrNoAccess means the operating system has not allowed it. The error
	// that wraps it says what to switch on, and where.
	ErrNoAccess = errors.New("the operating system has not allowed Tenant")
	// ErrStale means a position was chosen in a picture that is not the
	// newest one, or that nothing has been looked at yet.
	ErrStale = errors.New("look at the screen again first")
	// ErrBlocked means a key chord is one that is never sent.
	ErrBlocked = errors.New("that key combination is never sent")
	// ErrFailed means the operating system's own screen or input services
	// failed: not a request the model could have made differently.
	ErrFailed = errors.New("the screen could not be worked")
	// ErrTerminal means the action is one that could put a command into a
	// terminal, or into a program with one inside it. The error that wraps it
	// names the program.
	ErrTerminal = errors.New("Tenant does not type into a terminal or a code editor")
	// ErrMoved means the program an action was approved for is no longer
	// where it was, and could not be brought back. The error that wraps it
	// says what is there instead, and whether anything had been sent.
	ErrMoved = errors.New("what this was approved for is no longer in place")
)

// Rect is a rectangle of the screen, in the unit the operating system's
// events use (points on macOS, pixels on Windows and X11), measured from the
// main display's top-left corner. A display left of or above the main one
// has negative coordinates.
type Rect struct{ X, Y, W, H float64 }

// Point is a position on the screen, in the same unit.
type Point struct{ X, Y float64 }

// Display is one screen.
type Display struct {
	Main bool
	Area Rect
}

// State is what a Driver knows without touching anything.
type State struct {
	Screen   bool      // this process may read the screen
	Input    bool      // this process may send pointer and keyboard events
	Grant    string    // when either is false: what to switch on and where, for the operator
	Displays []Display // the main display first
	Front    string    // the name of the program that has the keyboard, "" when unknown
}

// Where a Target is.
const (
	OnWindow   = "window"   // a window of the program
	OnMenuBar  = "menubar"  // the menu bar, which is the front program's
	OnDock     = "dock"     // the Dock or the taskbar
	OnKeyboard = "keyboard" // not a place: the program that has the keyboard
	OnNothing  = "nothing"  // no program's window
)

// Target is what an action would act on, as the operating system names it
// at the moment the action is planned: the program whose window is on top at
// a position, or the program that has the keyboard. The operator is shown
// it, and the Driver sends to it or to nothing.
type Target struct {
	Name  string // the program, as the operator knows it: "Safari"
	Title string // its window's title, when the operating system gives one
	Where string // OnWindow, OnMenuBar, OnDock, OnKeyboard or OnNothing
	// Shell: what is typed into this program runs as a command (a terminal,
	// a script editor, a code editor, or the terminal Tenant itself runs in).
	Shell bool
	// Tenant: this is the terminal Tenant itself runs in (one of its own
	// processes started from it), where the operator answers it. It is
	// also Shell.
	Tenant bool
	PID    int    // how the Driver knows the program again
	ID     string // how the Driver asks for it to come to the front
	// Win is the window's number where ID names the program and not the
	// window (macOS): how the Driver knows that window again. 0 elsewhere,
	// and for a program with no window.
	Win int
}

// String is how a Target reads on the operator's card.
func (t Target) String() string {
	var s string
	switch {
	case t.Where == OnDock && (t.Name == "" || t.Name == "Dock"):
		return "the Dock"
	case t.Where == OnDock:
		return t.Name // "the taskbar"
	case t.Where == OnNothing || t.Name == "":
		return "no program's window"
	case t.Where == OnMenuBar:
		s = "the menu bar of " + t.Name
	default:
		s = t.Name
	}
	if t.Title != "" {
		s += fmt.Sprintf(" (window %q)", t.Title)
	}
	return s
}

// What an action does, for what a Target allows.
type kind int

const (
	plain   kind = iota // a left click with no key held, or the wheel
	pointer             // anything else the pointer does
	keys                // keys and text
)

// allows reports why k may not be done to t, or nil.
func (t Target) allows(k kind) error {
	switch {
	case !t.Shell:
		return nil
	case k == keys:
		return fmt.Errorf("%w, and %s has the keyboard", ErrTerminal, t.Name)
	case k == pointer || t.Where == OnMenuBar:
		return fmt.Errorf("%w: in %s it sends only a plain left click and the scroll wheel, which cannot paste", ErrTerminal, t.Name)
	}
	return nil
}

// Driver is one operating system's screen, pointer and keyboard.
type Driver interface {
	// State never asks the user for anything.
	State(ctx context.Context) (State, error)
	// Capture returns a PNG or JPEG of r at the screen's own resolution. r
	// is in whole units.
	Capture(ctx context.Context, r Rect) ([]byte, error)
	// Aim reports what an action at p would act on, or with a nil p what
	// has the keyboard. It touches nothing.
	Aim(ctx context.Context, p *Point) (Target, error)
	// Send performs steps on t, in order, bringing t back to the front
	// first if it is not there. It sends nothing, and returns an error that
	// wraps ErrMoved, unless every press, release and wheel turn would land
	// on t and every key would go to it; a key that finds another program
	// has taken the keyboard stops the rest. It returns an error that wraps
	// ErrNoAccess when the operating system would drop the steps.
	Send(ctx context.Context, t Target, steps []Step) error
}

// Window is one program's window a person could switch to.
type Window struct {
	Target         // Where is OnWindow; ID names the window
	Area      Rect // where it is on the screen
	Minimized bool
}

// Switcher is what a Driver also does when it can find a program's window
// and bring it to the front by name: a model that finds a window by its
// taskbar icon or its title bar gets it wrong (in the fourth Windows trial
// it clicked the × of Notepad's tab, aiming for the title bar, and spent
// thirteen minutes looking for the Notepad it had closed). The Windows and
// macOS Drivers have it. A Driver without it answers that desktop_front is
// not built there, and hands no keyboard back.
type Switcher interface {
	// Windows lists the windows a person could switch to, the front one
	// first. It touches nothing.
	Windows(ctx context.Context) ([]Window, error)
	// Raise brings w to the front, restoring it if it is minimized, and gives
	// it the keyboard. A w with Minimized and no window of its own (macOS: a
	// program with none on this Space) brings the program back. It returns
	// an error that wraps ErrMoved when the window is gone or the operating
	// system kept it back.
	Raise(ctx context.Context, w Window) error
	// Gone reports whether t's window has closed.
	Gone(ctx context.Context, t Target) bool
}

// Desk is one machine's screen, pointer and keyboard, with the rules that
// hold on every operating system (see the package comment). It is safe for
// concurrent use.
type Desk struct {
	drv  Driver
	mu   sync.Mutex
	last Frame // the newest Frame; its N is 0 until the first look
	// worked is the program the last action went to, with no PID until one
	// has. See Worked.
	worked Target
	shown  int // the display the newest look at a whole display was of
}

// New returns the Desk on drv. Native is this machine's Driver.
func New(drv Driver) *Desk { return &Desk{drv: drv} }

// Frame is one look at the screen: a picture, and what is needed to turn a
// position in it back into a position on the screen.
type Frame struct {
	N    int  // which look this is, from 1; an action names it
	Area Rect // the part of the screen the picture shows
	W, H int  // the picture's size as the model gets it

	// What a look at a whole display also learned; zero after a Zoom.
	Display, Displays int    // which display, of how many
	Front             string // the program that has the keyboard
}

// At is a position the model chose: pixel X,Y of Frame's picture, from its
// top-left corner.
type At struct{ Frame, X, Y int }

// Screen returns where pixel x,y of the picture is on the screen: the middle
// of the patch of screen that pixel shows.
func (f Frame) Screen(x, y int) (sx, sy float64, err error) {
	if x < 0 || y < 0 || x >= f.W || y >= f.H {
		return 0, 0, fmt.Errorf("%d,%d is outside the picture, which is %d by %d", x, y, f.W, f.H)
	}
	return f.Area.X + (float64(x)+0.5)*f.Area.W/float64(f.W),
		f.Area.Y + (float64(y)+0.5)*f.Area.H/float64(f.H), nil
}

// Look takes a picture of display n (1 is the main one) and returns its
// Frame and the picture's bytes, for model.AttachImage. The Frame's size is
// the one the model will get, not the size of the bytes.
func (d *Desk) Look(ctx context.Context, n int) (Frame, []byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.drv.State(ctx)
	if err != nil {
		return Frame{}, nil, failed(err)
	}
	if !st.Screen {
		return Frame{}, nil, fmt.Errorf("%w to read the screen. %s", ErrNoAccess, st.Grant)
	}
	if n < 1 || n > len(st.Displays) {
		return Frame{}, nil, fmt.Errorf("there is no display %d: this machine has %d", n, len(st.Displays))
	}
	fr, data, err := d.look(ctx, st.Displays[n-1].Area, false)
	if err == nil {
		fr.Display, fr.Displays, fr.Front = n, len(st.Displays), st.Front
		d.last, d.shown = fr, n
	}
	return fr, data, err
}

// Shown is the display the newest look at a whole display was of: 1 before
// any.
func (d *Desk) Shown() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return max(d.shown, 1)
}

// Zoom takes a closer picture of the part of the newest Frame between two
// of its positions, for text too small to read in the whole screen. The
// Frame it returns replaces that one.
func (d *Desk) Zoom(ctx context.Context, from, to At) (Frame, []byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, err := d.screen(from)
	if err != nil {
		return Frame{}, nil, err
	}
	b, err := d.screen(to)
	if err != nil {
		return Frame{}, nil, err
	}
	return d.look(ctx, Rect{X: min(a.X, b.X), Y: min(a.Y, b.Y), W: math.Abs(b.X - a.X), H: math.Abs(b.Y - a.Y)}, true)
}

// look captures r, widened to whole units, and makes it the newest Frame. A
// zoom's picture is enlarged (enlarge).
func (d *Desk) look(ctx context.Context, r Rect, zoom bool) (Frame, []byte, error) {
	if r.W < 1 || r.H < 1 {
		return Frame{}, nil, errors.New("that part of the screen is too small to take a picture of")
	}
	x, y := math.Floor(r.X), math.Floor(r.Y)
	r = Rect{X: x, Y: y, W: math.Ceil(r.X+r.W) - x, H: math.Ceil(r.Y+r.H) - y}
	data, err := d.drv.Capture(ctx, r)
	if err != nil {
		return Frame{}, nil, failed(err)
	}
	if zoom {
		data = enlarge(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Frame{}, nil, fmt.Errorf("%w: the picture of the screen cannot be read: %w", ErrFailed, err)
	}
	w, h := model.FitImage(cfg.Width, cfg.Height)
	d.last = Frame{N: d.last.N + 1, Area: r, W: w, H: h}
	return d.last, data, nil
}

// zoomEdge is the long edge a zoom's picture is enlarged towards. A model
// shown a strip of the screen at its own size, 200 by 16 pixels say, cannot
// read the text in it any better than in the whole screen: in the first
// Windows trial the model zoomed again and again into strips it could not
// read. Enlarged by a whole factor, each pixel stays a clean block.
const zoomEdge = 1024

// enlarge returns a picture as a PNG enlarged by the largest whole factor,
// at most 8, that keeps its long edge within zoomEdge, or the picture as it
// is when it is already that large or cannot be read.
func enlarge(data []byte) []byte {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data
	}
	b := img.Bounds()
	k := min(8, zoomEdge/max(b.Dx(), b.Dy(), 1))
	if k < 2 {
		return data
	}
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()*k, b.Dy()*k))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := color.RGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.RGBA)
			for dy := 0; dy < k; dy++ {
				row := out.Pix[(y*k+dy)*out.Stride+x*k*4:]
				for dx := 0; dx < k; dx++ {
					copy(row[dx*4:], []byte{c.R, c.G, c.B, c.A})
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, out); err != nil {
		return data
	}
	return buf.Bytes()
}

// screen returns where at is on the screen, refusing a position that is not
// in the newest Frame. The caller holds d.mu.
func (d *Desk) screen(at At) (Point, error) {
	switch {
	case d.last.N == 0:
		return Point{}, fmt.Errorf("%w: nothing has been looked at yet", ErrStale)
	case at.Frame != d.last.N:
		return Point{}, fmt.Errorf("%w: that position is from picture %d and the newest is %d", ErrStale, at.Frame, d.last.N)
	}
	x, y, err := d.last.Screen(at.X, at.Y)
	return Point{x, y}, err
}

// Aim reports what an action at a position would act on, or with a nil at
// what keys would go to. The tools ask before they ask the operator, and
// hand the answer back to the method that acts.
func (d *Desk) Aim(ctx context.Context, at *At) (Target, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var p *Point
	if at != nil {
		q, err := d.screen(*at)
		if err != nil {
			return Target{}, err
		}
		p = &q
	} else if d.last.N == 0 {
		return Target{}, fmt.Errorf("%w: nothing has been looked at yet", ErrStale)
	}
	t, err := d.drv.Aim(ctx, p)
	return t, failed(err)
}

// Check reports why at cannot be acted on (ErrStale, or a position outside
// the picture), or nil.
func (d *Desk) Check(at At) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.screen(at)
	return err
}

// CheckChord returns the one spelling of a key chord, or why Press would
// refuse it: it cannot be read, or it is never sent (ErrBlocked).
func CheckChord(chord string) (string, error) {
	mods, key, err := ParseChord(chord)
	if err != nil {
		return "", err
	}
	name := chordName(mods, key)
	if never(runtime.GOOS, mods, key) {
		return name, fmt.Errorf("%w: %s %s", ErrBlocked, name, whyNever(runtime.GOOS, name))
	}
	return name, nil
}

// Click presses and releases b on t at a position, times times (2 is a
// double click), with mods held.
func (d *Desk) Click(ctx context.Context, t Target, at At, b Button, times int, mods Mods) error {
	if times < 1 || times > 3 {
		return fmt.Errorf("a click is 1, 2 or 3 presses, not %d", times)
	}
	k := pointer
	if b == Left && mods == 0 {
		k = plain
	}
	return d.send(ctx, t, k, func() ([]Step, error) {
		p, err := d.screen(at)
		return click(p.X, p.Y, b, times, mods), err
	})
}

// Drag presses b on t at from, moves to to with it held, and releases it.
// Both ends are on t: nothing is dragged from one program into another.
func (d *Desk) Drag(ctx context.Context, t Target, from, to At, b Button) error {
	return d.send(ctx, t, pointer, func() ([]Step, error) {
		p, err := d.screen(from)
		if err != nil {
			return nil, err
		}
		q, err := d.screen(to)
		return drag(p.X, p.Y, q.X, q.Y, b), err
	})
}

// Scroll turns the wheel over t at a position: right and down in lines,
// negative for left and up.
func (d *Desk) Scroll(ctx context.Context, t Target, at At, right, down int) error {
	return d.send(ctx, t, plain, func() ([]Step, error) {
		p, err := d.screen(at)
		return wheel(p.X, p.Y, right, down), err
	})
}

// Type types text into t. A newline is the Enter key and a tab is the Tab
// key.
func (d *Desk) Type(ctx context.Context, t Target, text string) error {
	return d.send(ctx, t, keys, func() ([]Step, error) { return typed(text), nil })
}

// Press presses one key chord in t, such as "cmd+shift+s" or "enter". It
// returns ErrBlocked for a chord that is never sent.
func (d *Desk) Press(ctx context.Context, t Target, chord string) error {
	if _, err := CheckChord(chord); err != nil {
		return err
	}
	mods, key, _ := ParseChord(chord)
	return d.send(ctx, t, keys, func() ([]Step, error) { return press(mods, key), nil })
}

// send does one gesture of kind k on t: the rules, then the steps, which
// are worked out under the lock so a position is read against the Frame
// that is newest when the gesture goes.
func (d *Desk) send(ctx context.Context, t Target, k kind, steps func() ([]Step, error)) error {
	if err := t.allows(k); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.last.N == 0 {
		return fmt.Errorf("%w: nothing has been looked at yet", ErrStale)
	}
	s, err := steps()
	if err != nil {
		return err
	}
	err = failed(d.drv.Send(ctx, t, s))
	switch {
	case err != nil && t.PID == d.worked.PID:
		d.worked = Target{} // it may be gone, or under something else
	case err == nil && t.PID != 0 && !t.Shell:
		d.worked = Target{Name: t.Name, ID: t.ID, PID: t.PID, Win: t.Win, Where: OnKeyboard}
	}
	return err
}

// errNoSwitch is a Driver with no Switcher: the rest of the screen tools
// work.
var errNoSwitch = errors.New("bringing a program forward by name is not built for " + runtime.GOOS +
	" yet: switch to it with a click on its window, or on its icon in the Dock or taskbar")

// Windows lists the windows a person could switch to, the front one first.
func (d *Desk) Windows(ctx context.Context) ([]Window, error) {
	sw, ok := d.drv.(Switcher)
	if !ok {
		return nil, errNoSwitch
	}
	ws, err := sw.Windows(ctx)
	return ws, failed(err)
}

// Raise brings w to the front and makes it the program keys and text go to
// while the keyboard is with Tenant's own window (see Worked).
func (d *Desk) Raise(ctx context.Context, w Window) error {
	sw, ok := d.drv.(Switcher)
	if !ok {
		return errNoSwitch
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := failed(sw.Raise(ctx, w)); err != nil {
		return err
	}
	if !w.Shell {
		d.worked = Target{Name: w.Name, ID: w.ID, PID: w.PID, Win: w.Win, Where: OnKeyboard}
	}
	return nil
}

// Return gives the keyboard back to t, the window of Tenant's own that an
// action was answered in. Unlike Raise it leaves Worked alone: the next keys
// and text still go to the program the last action went to.
func (d *Desk) Return(ctx context.Context, t Target) error {
	sw, ok := d.drv.(Switcher)
	if !ok {
		return errNoSwitch
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return failed(sw.Raise(ctx, Window{Target: t}))
}

// Gone reports whether t's window has closed, as far as the Driver can
// tell: false when it cannot.
func (d *Desk) Gone(ctx context.Context, t Target) bool {
	sw, ok := d.drv.(Switcher)
	if !ok || t.ID == "" || !sw.Gone(ctx, t) {
		return false
	}
	// Where a program outlives its window (Win), the next keys still go to
	// the program: its closed window is said once, not after every one.
	d.mu.Lock()
	if d.worked.PID == t.PID && d.worked.Win == t.Win {
		d.worked.Win = 0
	}
	d.mu.Unlock()
	return true
}

// DisplayOf is the display that holds the middle of r, from 1, or 0 when
// none does.
func (d *Desk) DisplayOf(ctx context.Context, r Rect) int {
	st, err := d.drv.State(ctx)
	if err != nil {
		return 0
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	for i, s := range st.Displays {
		if a := s.Area; x >= a.X && x < a.X+a.W && y >= a.Y && y < a.Y+a.H {
			return i + 1
		}
	}
	return 0
}

// Worked is the program the last action went to, for keys and text asked
// for while the keyboard is with the window Tenant is answered in. The
// operator answers each request in Tenant's terminal or dashboard, and
// answering gives that window the keyboard: without this, text asked for
// after any answered look would be aimed at the terminal and refused. It
// carries no window title, because the window in front of that program may
// have changed since; and it is never a terminal or a code editor.
func (d *Desk) Worked() (Target, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.worked, d.worked.PID != 0
}

// failed marks a Driver's error as the operating system's failure, unless
// it already says something more exact.
func failed(err error) error {
	if err == nil || errors.Is(err, ErrNoAccess) || errors.Is(err, ErrMoved) || errors.Is(err, ErrUnsupported) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrFailed, err)
}
