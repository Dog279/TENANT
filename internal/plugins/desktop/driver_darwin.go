//go:build darwin

package desktop

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"tenant/internal/procprotect"
)

// The programs are named by their full path: all three sit under System
// Integrity Protection, and one of them is handed everything Tenant types.
const (
	screencapture = "/usr/sbin/screencapture"
	osascript     = "/usr/bin/osascript"
	opener        = "/usr/bin/open"
	launchctl     = "/bin/launchctl"
	sudo          = "/usr/bin/sudo"
)

// macSession is how a program is started so that it can reach the screen.
// Run by a person, Tenant is already in that person's session and starts it
// plainly. Run as root (a fleet child installed as the machine's own
// service) it is in no session: the window server answers only to a process
// of whoever is logged in at the screen, so the program is started in that
// user's session and as that user, and the picture it writes goes where
// that user may write. uid is that user, or -1 when nothing changes.
//
// ponytail: not run on a real root child yet. macOS's privacy grants are
// then asked of that user for Tenant's own binary, and how it asks (or
// whether a service can be granted at all without a management profile) is
// only known on a machine. The fix, if it cannot, is a per-user agent that
// the child talks to.
func macSession(euid int, console uint32) (prefix []string, uid int, err error) {
	switch {
	case euid != 0:
		return nil, -1, nil
	case console == 0:
		return nil, -1, fmt.Errorf("%w: nobody is logged in at this Mac's screen, and only a logged-in session has one", ErrNoAccess)
	}
	id := strconv.FormatUint(uint64(console), 10)
	return []string{launchctl, "asuser", id, sudo, "-n", "-u", "#" + id, "--"}, int(console), nil
}

// macCommand is exec.CommandContext through macSession.
func macCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, int, error) {
	var console uint32
	if fi, err := os.Stat("/dev/console"); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			console = st.Uid
		}
	}
	prefix, uid, err := macSession(os.Geteuid(), console)
	if err != nil {
		return nil, -1, err
	}
	if prefix != nil {
		name, args = prefix[0], append(append(prefix[1:], name), args...)
	}
	return exec.CommandContext(ctx, name, args...), uid, nil
}

// How long one call to a program may take. The Desk holds its lock for the
// whole of it, so a call that hangs would stop every agent's screen tools.
// A gesture, once started, runs to its end whatever happens to the turn: a
// drag cut off between press and release leaves the button held.
const (
	askTimeout  = 15 * time.Second
	sendTimeout = 30 * time.Second
	// macCharGap is the rest after each typed character, in milliseconds.
	// osascript's pause of 5 takes about 7, so 2000 characters take about
	// 15 seconds: macSend allows for them on top of sendTimeout.
	macCharGap = 5
)

//go:embed darwin.js
var darwinJS string

// Built reports whether Native is a real Driver on this operating system.
const Built = true

// Native returns this machine's Driver.
func Native() Driver { return mac{} }

type mac struct{}

func (mac) State(ctx context.Context) (State, error) {
	var r struct {
		Displays []struct {
			Main       bool
			X, Y, W, H float64
		}
		Screen, Input bool
		Front         string
	}
	if err := osa(ctx, macRequest{Op: "info"}, &r); err != nil {
		return State{}, err
	}
	st := State{Screen: r.Screen, Input: r.Input, Grant: macGrant(r.Screen, r.Input), Note: macAlert, Front: r.Front}
	for _, d := range r.Displays {
		disp := Display{Main: d.Main, Area: Rect{X: d.X, Y: d.Y, W: d.W, H: d.H}}
		if d.Main {
			st.Displays = append([]Display{disp}, st.Displays...)
		} else {
			st.Displays = append(st.Displays, disp)
		}
	}
	return st, nil
}

// macAlert is the question macOS puts apart from the two switches, to a
// program that reads the screen without the system's own window picker
// (TEN-655). It was met on macOS 26 with both switches on: the picture was
// taken all the same, and the dialog (the program UserNotificationCenter) had
// the keyboard until a person clicked Allow. Tenant does not answer it by
// itself, and by the owner's ruling does not hold keys back while it is up:
// keys an operator approves then go to it. A managed Mac can be told not to
// show it: the restriction
// forceBypassScreenCaptureAlert, macOS 15.1 and later, supervised Macs.
const macAlert = "With both switched on, macOS may still ask in a dialog of its own whether that program may " +
	"\"bypass the system private window picker and directly access your screen and audio\", " +
	"the first time the screen is read and again from time to time. " +
	"The dialog holds the keyboard until someone at the Mac clicks Allow."

// macGrant says what to switch on. macOS grants both to the program a
// process was started from, not to the process, and reads the screen
// recording grant only when that program starts. Where the screen is what is
// missing, it names the dialog that comes next as well (macAlert).
func macGrant(screen, input bool) string {
	var need []string
	if !screen {
		need = append(need, "Screen & System Audio Recording (to see the screen)")
	}
	if !input {
		need = append(need, "Accessibility (to click and type)")
	}
	if need == nil {
		return ""
	}
	words := "macOS decides this for the program Tenant was started from: the terminal app, or Tenant itself when it runs as a service. " +
		"In System Settings > Privacy & Security, switch that program on under " + strings.Join(need, " and under ") +
		", then quit it and start it again."
	if !screen {
		words += " " + macAlert
	}
	return words
}

// Capture takes the picture with the pointer in it, so the model can see
// where a move left it.
func (mac) Capture(ctx context.Context, r Rect) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	// The picture is written by screencapture and read back here: 0600, in
	// this user's own temporary folder, or for a root child in /private/tmp
	// and handed to the user whose session takes it.
	dir := ""
	_, uid, err := macCommand(ctx, screencapture)
	if err != nil {
		return nil, err
	}
	if uid >= 0 {
		dir = "/private/tmp"
	}
	f, err := os.CreateTemp(dir, "tenant-screen-*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	f.Close()
	defer os.Remove(path)
	if uid >= 0 {
		if err := os.Chown(path, uid, -1); err != nil {
			return nil, err
		}
	}
	cmd, _, err := macCommand(ctx, screencapture, "-x", "-C", "-t", "png",
		fmt.Sprintf("-R%d,%d,%d,%d", int(r.X), int(r.Y), int(r.W), int(r.H)), path)
	if err != nil {
		return nil, err
	}
	if out, err := procprotect.CombinedOutput(cmd); err != nil {
		return nil, fmt.Errorf("screencapture: %w: %s", err, bytes.TrimSpace(out))
	}
	data, err := os.ReadFile(path)
	if err == nil && len(data) == 0 {
		err = errors.New("screencapture wrote no picture")
	}
	return data, err
}

// macShells are the programs whose keyboard runs commands, by bundle id, or
// by the start of one when it ends in a dot: terminals, the script editor,
// Automator and Shortcuts (a workflow there can hold a shell script, typed
// into it), and the code editors that have a terminal inside them. The
// terminal Tenant itself runs in is one too, whatever it is (macAncestors).
// Spotlight is not one: it starts a program or opens a file, as a double
// click does, and takes no command line.
//
// ponytail: a list of the ones in common use, so a terminal that is neither
// on it nor Tenant's own is typed into like any other program. Every action
// still asks the operator first, naming the program; this stops the ones
// that would be easy to miss. Add a program here when one turns up.
var macShells = []string{
	"com.apple.Terminal", "com.googlecode.iterm2", "dev.warp.Warp-Stable", "net.kovidgoyal.kitty",
	"com.github.wez.wezterm", "org.alacritty", "io.alacritty", "com.mitchellh.ghostty", "co.zeit.hyper", "org.tabby",
	"com.apple.ScriptEditor2", "com.apple.Automator", "com.apple.shortcuts",
	"com.microsoft.VSCode", "com.microsoft.VSCodeInsiders", "com.vscodium", "com.todesktop.230313mzl4w4u92", // the last is Cursor
	"com.exafunction.windsurf", "dev.zed.Zed", "com.jetbrains.", "com.anthropic.claudefordesktop",
}

func macShell(id string, pid int) bool {
	listed := slices.ContainsFunc(macShells, func(s string) bool {
		return id == s || (strings.HasSuffix(s, ".") && strings.HasPrefix(id, s))
	})
	return listed || (pid > 1 && slices.Contains(macAncestors(), pid))
}

// macAncestors are the processes this one was started from, nearest first:
// the shell, and the terminal program it runs in.
func macAncestors() []int {
	var up []int
	for pid := os.Getppid(); pid > 1 && len(up) < 32; {
		up = append(up, pid)
		kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil {
			break
		}
		pid = int(kp.Eproc.Ppid)
	}
	return up
}

// macWindow is a program, and one window of it, as darwin.js reports them.
type macWindow struct {
	PID, Win               int
	Name, ID, Title, Where string
	X, Y, W, H             float64
	Away                   bool // the program has no window on this Space
}

func (w macWindow) target() Target {
	return Target{Name: w.Name, Title: w.Title, Where: w.Where, PID: w.PID, ID: w.ID, Win: w.Win,
		Shell: macShell(w.ID, w.PID), Tenant: w.PID > 1 && slices.Contains(macAncestors(), w.PID)}
}

func (mac) Aim(ctx context.Context, p *Point) (Target, error) {
	var r macWindow
	req := macRequest{Op: "aim"}
	if p != nil {
		req.At = &macPoint{p.X, p.Y}
	}
	if err := osa(ctx, req, &r); err != nil {
		return Target{}, err
	}
	return r.target(), nil
}

// Windows lists each ordinary program's windows on this Space, front first,
// then the programs that have none here (hidden, minimized, or on another
// Space) as one entry each with no window, which Raise brings back.
func (mac) Windows(ctx context.Context) ([]Window, error) {
	var r []macWindow
	if err := osa(ctx, macRequest{Op: "windows"}, &r); err != nil {
		return nil, err
	}
	out := make([]Window, 0, len(r))
	for _, w := range r {
		out = append(out, Window{Target: w.target(), Area: Rect{X: w.X, Y: w.Y, W: w.W, H: w.H}, Minimized: w.Away})
	}
	return out, nil
}

// Raise asks the program forward the way Send does, with open: macOS lets
// any process ask that, and it also brings back a program that is hidden or
// whose windows are all minimized or on another Space. darwin.js then waits
// for it to arrive and puts w on top of the program's other windows.
//
// ponytail: open brings every window of the program forward, not only w, so
// a program with many windows can cover the one beside it. Bringing one
// window alone is NSRunningApplication's activate, which since macOS 14 is a
// request the system may decline; open is the call that has been tried for
// real. Use activate if it proves dependable from a process with no window.
func (mac) Raise(ctx context.Context, w Window) error {
	switch {
	case !macBundleID.MatchString(w.ID):
		return fmt.Errorf("%w: %s is not an application macOS can be asked to bring forward: click its window instead", ErrMoved, w.Name)
	case errors.Is(syscall.Kill(w.PID, 0), syscall.ESRCH):
		return fmt.Errorf("%w: %s is no longer running", ErrMoved, w.Name) // open would start it again
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askTimeout)
	defer cancel()
	cmd, _, err := macCommand(ctx, opener, "-b", w.ID)
	if err != nil {
		return err
	}
	if out, err := procprotect.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("open -b %s: %w: %s", w.ID, err, bytes.TrimSpace(out))
	}
	return macRaised(ctx, w)
}

// macRaised is the half of Raise that moves nothing unless a window of the
// program in front is under another of its own.
func macRaised(ctx context.Context, w Window) error {
	err := osa(ctx, macRequest{Op: "raise", PID: &w.PID, Win: w.Win, Title: w.Title}, nil)
	if now, ok := macSaid(err, "not-in-front:"); ok {
		return fmt.Errorf("%w: macOS did not let %s come to the front, and %s has the keyboard", ErrMoved, w.Name, now)
	}
	if now, ok := macSaid(err, "window-behind:"); ok {
		return fmt.Errorf("%w: %s came to the front with %s on top, and its window %q stayed behind", ErrMoved, w.Name, now, w.Title)
	}
	if code, ok := macSaid(err, "no-windows:"); ok {
		return fmt.Errorf("%w: %s came to the front, and macOS would not list its windows to put %q on top (accessibility error %s)", ErrMoved, w.Name, w.Title, code)
	}
	if _, ok := macSaid(err, "no-input-access"); ok {
		return fmt.Errorf("%w to bring one window of a program forward. %s", ErrNoAccess, macGrant(true, false))
	}
	return err
}

// Gone reports whether the window t named has closed, as far as macOS lets
// it be told from one that is minimized, hidden or behind a tab (darwin.js:
// gone). Without the grant to work other programs it cannot, and says no.
func (mac) Gone(ctx context.Context, t Target) bool {
	var r struct{ Gone bool }
	return t.Win != 0 && osa(ctx, macRequest{Op: "gone", PID: &t.PID, Win: t.Win, Title: t.Title}, &r) == nil && r.Gone
}

// macSaid finds what darwin.js said after mark in an error it threw.
func macSaid(err error, mark string) (string, bool) {
	if err == nil {
		return "", false
	}
	_, rest, ok := strings.Cut(err.Error(), mark)
	rest, _, _ = strings.Cut(rest, " (-") // osascript ends its message with its own error number
	return rest, ok
}

// Send tries once, and when something else is in the target's place asks
// the target to come to the front (the operator answered in another window)
// and tries once more, giving it a moment to arrive.
// macNeedsFront says whether a press on t waits for t's program to be in
// front. macOS gives the first press on a window of a program that is not
// in front to few controls: for the rest, a text area among them, that press
// only brings the program forward, and the click the operator approved
// would do nothing they were told. It is asked only where Send can bring
// the program forward itself.
func macNeedsFront(t Target) bool { return t.Where == OnWindow && macBundleID.MatchString(t.ID) }

func (m mac) Send(ctx context.Context, t Target, steps []Step) error {
	err := macSend(ctx, &t, steps, true, false)
	if errors.Is(err, errOffTarget) && macBundleID.MatchString(t.ID) && (t.Where == OnWindow || t.Where == OnKeyboard || t.Where == OnMenuBar) {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askTimeout)
		cmd, _, aerr := macCommand(actx, opener, "-b", t.ID)
		if aerr == nil {
			_, aerr = procprotect.CombinedOutput(cmd)
		}
		cancel()
		if aerr == nil {
			err = macSend(ctx, &t, steps, true, true)
		}
	}
	return err
}

// macBundleID is what a bundle id looks like. The id comes from macOS, and
// it becomes an argument of open.
var macBundleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// errOffTarget: nothing was sent, because something else is where the
// target was.
var errOffTarget = fmt.Errorf("%w: nothing was sent", ErrMoved)

// macSend sends steps to t, or with post false only builds their events
// (the test of darwin.js on this macOS). A nil t sends them to whatever is
// there, which only that test does.
func macSend(ctx context.Context, t *Target, steps []Step, post, wait bool) error {
	wire, err := macSteps(steps)
	if err != nil {
		return err
	}
	req := macRequest{Op: "send", Steps: wire, Post: post, Wait: wait}
	if t != nil {
		req.PID, req.Where, req.Front = &t.PID, t.Where, macNeedsFront(*t)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout+time.Duration(len(wire))*4*macCharGap*time.Millisecond)
	defer cancel()
	err = osa(ctx, req, nil)
	if _, ok := macSaid(err, "no-input-access"); ok {
		return fmt.Errorf("%w to click and type. %s", ErrNoAccess, macGrant(true, false))
	}
	if now, ok := macSaid(err, "not-on-target:"); ok {
		return fmt.Errorf("%w, and %s is there instead", errOffTarget, now)
	}
	if now, ok := macSaid(err, "interrupted:"); ok {
		return fmt.Errorf("%w: %s took the keyboard part of the way through, and the rest was not sent", ErrMoved, now)
	}
	if ch, ok := macSaid(err, "no-key:"); ok {
		return fmt.Errorf("this keyboard's layout has no key that makes %q by itself", ch)
	}
	return err
}

type macPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type macRequest struct {
	Op    string    `json:"op"`
	At    *macPoint `json:"at,omitempty"`
	Steps []macStep `json:"steps,omitempty"`
	Post  bool      `json:"post"`
	Wait  bool      `json:"wait,omitempty"`
	Front bool      `json:"front,omitempty"` // a press needs the program in front
	PID   *int      `json:"pid,omitempty"`   // absent: send to whatever is there
	Where string    `json:"where,omitempty"`
	Win   int       `json:"win,omitempty"`   // raise, gone: the window's number
	Title string    `json:"title,omitempty"` // raise, gone: the window's title
}

// macStep is a Step as darwin.js reads it.
type macStep struct {
	Op     string  `json:"op"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	Button Button  `json:"button"`
	Held   bool    `json:"held,omitempty"`
	Clicks int     `json:"clicks,omitempty"`
	Flags  uint64  `json:"flags,omitempty"`
	Code   int     `json:"code"`           // a key that is the same on every layout
	Char   string  `json:"char,omitempty"` // a key named by the character it makes: darwin.js finds its code
	DX     int     `json:"dx"`
	DY     int     `json:"dy"`
	Text   string  `json:"text,omitempty"`
	MS     int64   `json:"ms,omitempty"`
}

// CoreGraphics' modifier flags (CGEventFlags).
var macFlags = map[Mods]uint64{Shift: 1 << 17, Ctrl: 1 << 18, Alt: 1 << 19, Super: 1 << 20}

func macSteps(steps []Step) ([]macStep, error) {
	var out []macStep
	for _, s := range steps {
		var flags uint64
		for m, f := range macFlags {
			if s.Mods&m != 0 {
				flags |= f
			}
		}
		w := macStep{X: s.X, Y: s.Y, Button: s.Button, Held: s.Held, Clicks: s.Clicks, Flags: flags}
		switch s.Op {
		case Move:
			w.Op = "move"
		case Down:
			w.Op = "down"
		case Up:
			w.Op = "up"
		case Wheel:
			// CoreGraphics counts a wheel turn up and to the left as positive.
			w.Op, w.DX, w.DY = "wheel", -s.DX, -s.DY
		case KeyDown, KeyUp:
			code, named := macKeys[s.Key]
			switch {
			case named:
				w.Code = code
			case utf8.RuneCountInString(s.Key) == 1:
				w.Char = s.Key
			default:
				return nil, fmt.Errorf("%q is not a key Tenant can press", s.Key)
			}
			w.Op = "keydown"
			if s.Op == KeyUp {
				w.Op = "keyup"
			}
		case Text:
			// One character to an event, as a key makes one. An event has
			// room for twenty, and a text view takes them all, but a program
			// that handles keys itself (Calculator) reads an event as one
			// key; on Windows, text sent several characters to a call came
			// out of Notepad as its last character over and over.
			for _, r := range s.Text {
				out = append(out, macStep{Op: "text", Text: string(r)}, macStep{Op: "pause", MS: macCharGap})
			}
			continue
		case Pause:
			w.Op, w.MS = "pause", s.Wait.Milliseconds()
		default:
			return nil, fmt.Errorf("unknown step %d", s.Op)
		}
		out = append(out, w)
	}
	return out, nil
}

// osa runs darwin.js with req on its standard input and reads its answer
// into into, when there is one to read.
func osa(ctx context.Context, req macRequest, into any) error {
	in, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, askTimeout)
		defer cancel()
	}
	cmd, _, err := macCommand(ctx, osascript, "-l", "JavaScript", "-e", darwinJS)
	if err != nil {
		return err
	}
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := procprotect.Output(cmd)
	if err != nil {
		return fmt.Errorf("osascript: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(out, into)
}

// macKeys are the keys that sit in the same place on every keyboard layout,
// by macOS virtual key code. A key named by the character it makes (a
// letter, a digit, a punctuation mark) has no entry: darwin.js asks the
// layout in use which key makes it, so cmd+z is the Z key on a German
// keyboard too.
var macKeys = map[string]int{
	"enter": 36, "tab": 48, "space": 49, "backspace": 51, "escape": 53,
	"f5": 96, "f6": 97, "f7": 98, "f3": 99, "f8": 100, "f9": 101, "f11": 103,
	"f10": 109, "f12": 111, "home": 115, "pageup": 116, "delete": 117, "f4": 118,
	"end": 119, "f2": 120, "pagedown": 121, "f1": 122,
	"left": 123, "right": 124, "down": 125, "up": 126,
}
