package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"runtime"
	"sync"

	"tenant/internal/model"
)

var (
	ErrUnsupported = errors.New("working the screen is not built for " + runtime.GOOS + " yet")
	ErrNoAccess    = errors.New("the operating system has not allowed Tenant")
	ErrNobody      = fmt.Errorf("%w: nobody is logged in at this Mac's screen, and only a logged-in session has one", ErrNoAccess)
	ErrStale       = errors.New("look at the screen again first")
	ErrBlocked     = errors.New("that key combination is never sent")
	ErrFailed      = errors.New("the screen could not be worked")
	ErrTerminal    = errors.New("Tenant does not type into a terminal or a code editor")
	ErrMoved       = errors.New("what this was approved for is no longer in place")
)

type Rect struct{ X, Y, W, H float64 }

type Point struct{ X, Y float64 }

type Display struct {
	Main bool
	Area Rect
}

type State struct {
	Screen   bool
	Input    bool
	Grant    string
	Note     string
	Displays []Display
	Front    string
}

const (
	OnWindow   = "window"
	OnMenuBar  = "menubar"
	OnDock     = "dock"
	OnKeyboard = "keyboard"
	OnNothing  = "nothing"
)

type Target struct {
	Name   string
	Title  string
	Where  string
	Shell  bool
	Tenant bool
	PID    int
	ID     string
	Win    int
}

func (t Target) String() string {
	var s string
	switch {
	case t.Where == OnDock && (t.Name == "" || t.Name == "Dock"):
		return "the Dock"
	case t.Where == OnDock:
		return t.Name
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

func (t Target) allows(k kind) error {
	switch ruleFor(t.Shell, k, t.Where == OnMenuBar) {
	case passes:
		return nil
	case noKeys:
		return fmt.Errorf("%w, and %s has the keyboard", ErrTerminal, t.Name)
	}
	return fmt.Errorf("%w: in %s it sends only a plain left click and the scroll wheel, which cannot paste", ErrTerminal, t.Name)
}

const RootPictures = "/private/var/run/tenant-screen"

type picturesKeeper interface {
	keepIn(folder func() (string, error)) Driver
}

func NativeIn(folder func() (string, error)) Driver {
	drv := Native()
	if k, ok := drv.(picturesKeeper); ok {
		return k.keepIn(folder)
	}
	return drv
}

type Driver interface {
	State(ctx context.Context) (State, error)
	Capture(ctx context.Context, r Rect) ([]byte, error)
	Aim(ctx context.Context, p *Point) (Target, error)
	Send(ctx context.Context, t Target, steps []Step) error
}

type Window struct {
	Target
	Area      Rect
	Minimized bool
}

type Switcher interface {
	Windows(ctx context.Context) ([]Window, error)
	Raise(ctx context.Context, w Window) error
	Gone(ctx context.Context, t Target) bool
}

type Desk struct {
	drv    Driver
	mu     sync.Mutex
	last   Frame
	worked Target
	shown  int
}

func New(drv Driver) *Desk { return &Desk{drv: drv} }

type Frame struct {
	N    int
	Area Rect
	W, H int

	Display, Displays int
	Front             string
}

type At struct{ Frame, X, Y int }

func (f Frame) Screen(x, y int) (sx, sy float64, err error) {
	if x < 0 || y < 0 || x >= f.W || y >= f.H {
		return 0, 0, fmt.Errorf("%d,%d is outside the picture, which is %d by %d", x, y, f.W, f.H)
	}
	return f.Area.X + (float64(x)+0.5)*f.Area.W/float64(f.W),
		f.Area.Y + (float64(y)+0.5)*f.Area.H/float64(f.H), nil
}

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

func (d *Desk) Shown() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return max(d.shown, 1)
}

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

const zoomEdge = 1024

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

func (d *Desk) Check(at At) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.screen(at)
	return err
}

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

func (d *Desk) Scroll(ctx context.Context, t Target, at At, right, down int) error {
	return d.send(ctx, t, plain, func() ([]Step, error) {
		p, err := d.screen(at)
		return wheel(p.X, p.Y, right, down), err
	})
}

func (d *Desk) Type(ctx context.Context, t Target, text string) error {
	return d.send(ctx, t, keys, func() ([]Step, error) { return typed(text), nil })
}

func (d *Desk) Press(ctx context.Context, t Target, chord string) error {
	if _, err := CheckChord(chord); err != nil {
		return err
	}
	mods, key, _ := ParseChord(chord)
	return d.send(ctx, t, keys, func() ([]Step, error) { return press(mods, key), nil })
}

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
		d.worked = Target{}
	case err == nil && t.PID != 0 && !t.Shell:
		d.worked = Target{Name: t.Name, ID: t.ID, PID: t.PID, Win: t.Win, Where: OnKeyboard}
	}
	return err
}

var errNoSwitch = errors.New("bringing a program forward by name is not built for " + runtime.GOOS +
	" yet: switch to it with a click on its window, or on its icon in the Dock or taskbar")

func (d *Desk) Windows(ctx context.Context) ([]Window, error) {
	sw, ok := d.drv.(Switcher)
	if !ok {
		return nil, errNoSwitch
	}
	ws, err := sw.Windows(ctx)
	return ws, failed(err)
}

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

func (d *Desk) Return(ctx context.Context, t Target) error {
	sw, ok := d.drv.(Switcher)
	if !ok {
		return errNoSwitch
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return failed(sw.Raise(ctx, Window{Target: t}))
}

func (d *Desk) Gone(ctx context.Context, t Target) bool {
	sw, ok := d.drv.(Switcher)
	if !ok || t.ID == "" || !sw.Gone(ctx, t) {
		return false
	}
	d.mu.Lock()
	if d.worked.PID == t.PID && d.worked.Win == t.Win {
		d.worked.Win = 0
	}
	d.mu.Unlock()
	return true
}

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

func (d *Desk) Worked() (Target, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.worked, d.worked.PID != 0
}

func failed(err error) error {
	if err == nil || errors.Is(err, ErrNoAccess) || errors.Is(err, ErrMoved) || errors.Is(err, ErrUnsupported) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrFailed, err)
}
