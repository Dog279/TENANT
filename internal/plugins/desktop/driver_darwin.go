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
	"path/filepath"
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

const (
	screencapture = "/usr/sbin/screencapture"
	osascript     = "/usr/bin/osascript"
	opener        = "/usr/bin/open"
	launchctl     = "/bin/launchctl"
	sudo          = "/usr/bin/sudo"
)

func macSession(euid int, console uint32) (prefix []string, uid int, err error) {
	switch {
	case euid != 0:
		return nil, -1, nil
	case console == 0:
		return nil, -1, ErrNobody
	}
	id := strconv.FormatUint(uint64(console), 10)
	return []string{launchctl, "asuser", id, sudo, "-n", "-u", "#" + id, "--"}, int(console), nil
}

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
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = macWaitDelay
	return cmd, uid, nil
}

const (
	askTimeout   = 15 * time.Second
	sendTimeout  = 30 * time.Second
	macWaitDelay = time.Second
	macCharGap   = 5
)

//go:embed darwin.js
var darwinJS string

const Built = true

func Native() Driver { return mac{} }

type mac struct {
	pictures func() (string, error)
}

func (m mac) keepIn(folder func() (string, error)) Driver { return mac{pictures: folder} }

func (m mac) pictureDir(uid int) (string, error) {
	if uid < 0 {
		if m.pictures == nil {
			return os.MkdirTemp("", "tenant-screen-")
		}
		return m.pictures()
	}
	if err := os.Mkdir(RootPictures, 0o711); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if fi, err := os.Lstat(RootPictures); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder (%v)", RootPictures, err)
	}
	if err := os.Chmod(RootPictures, 0o711); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(RootPictures, "run-")
	if err != nil {
		return "", err
	}
	return dir, os.Chown(dir, uid, -1)
}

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

func macAsk(ctx context.Context, what string, post bool) (pane string, opened bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var r struct {
		Pane   string
		Opened bool
	}
	err = osa(ctx, macRequest{Op: "ask", What: what, Post: post}, &r)
	return r.Pane, r.Opened, err
}

func (mac) Request(ctx context.Context, what string) error {
	_, opened, err := macAsk(ctx, what, true)
	if err != nil {
		return err
	}
	if !opened {
		return fmt.Errorf("%w: macOS did not open System Settings", ErrFailed)
	}
	return nil
}

const macAlert = "With both switched on, macOS may still ask in a dialog of its own whether that program may " +
	"\"bypass the system private window picker and directly access your screen and audio\", " +
	"the first time the screen is read and again from time to time. " +
	"The dialog holds the keyboard until someone at the Mac clicks Allow."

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

func (m mac) Capture(ctx context.Context, r Rect) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	_, uid, err := macCommand(ctx, screencapture)
	if err != nil {
		return nil, err
	}
	dir, err := m.pictureDir(uid)
	if dir != "" {
		defer func() { _ = os.RemoveAll(dir) }()
	}
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "screen.png")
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

var macShells = []string{
	"com.apple.Terminal", "com.googlecode.iterm2", "dev.warp.Warp-Stable", "net.kovidgoyal.kitty",
	"com.github.wez.wezterm", "org.alacritty", "io.alacritty", "com.mitchellh.ghostty", "co.zeit.hyper", "org.tabby",
	"com.apple.ScriptEditor2", "com.apple.Automator", "com.apple.shortcuts",
	"com.microsoft.VSCode", "com.microsoft.VSCodeInsiders", "com.vscodium", "com.todesktop.230313mzl4w4u92",
	"com.exafunction.windsurf", "dev.zed.Zed", "com.jetbrains.", "com.anthropic.claudefordesktop",
}

func macShell(id string, pid int) bool {
	listed := slices.ContainsFunc(macShells, func(s string) bool {
		return id == s || (strings.HasSuffix(s, ".") && strings.HasPrefix(id, s))
	})
	return listed || (pid > 1 && slices.Contains(macAncestors(), pid))
}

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

type macWindow struct {
	PID, Win               int
	Name, ID, Title, Where string
	X, Y, W, H             float64
	Away                   bool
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

func (mac) Raise(ctx context.Context, w Window) error {
	switch {
	case !macBundleID.MatchString(w.ID):
		return fmt.Errorf("%w: %s is not an application macOS can be asked to bring forward: click its window instead", ErrMoved, w.Name)
	case errors.Is(syscall.Kill(w.PID, 0), syscall.ESRCH):
		return fmt.Errorf("%w: %s is no longer running", ErrMoved, w.Name)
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

func (mac) Gone(ctx context.Context, t Target) bool {
	var r struct{ Gone bool }
	return t.Win != 0 && osa(ctx, macRequest{Op: "gone", PID: &t.PID, Win: t.Win, Title: t.Title}, &r) == nil && r.Gone
}

func macSaid(err error, mark string) (string, bool) {
	if err == nil {
		return "", false
	}
	_, rest, ok := strings.Cut(err.Error(), mark)
	rest, _, _ = strings.Cut(rest, " (-")
	return rest, ok
}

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

var macBundleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

var errOffTarget = fmt.Errorf("%w: nothing was sent", ErrMoved)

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
	Front bool      `json:"front,omitempty"`
	PID   *int      `json:"pid,omitempty"`
	Where string    `json:"where,omitempty"`
	Win   int       `json:"win,omitempty"`
	Title string    `json:"title,omitempty"`
	What  string    `json:"what,omitempty"`
}

type macStep struct {
	Op     string  `json:"op"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	Button Button  `json:"button"`
	Held   bool    `json:"held,omitempty"`
	Clicks int     `json:"clicks,omitempty"`
	Flags  uint64  `json:"flags,omitempty"`
	Code   int     `json:"code"`
	Char   string  `json:"char,omitempty"`
	DX     int     `json:"dx"`
	DY     int     `json:"dy"`
	Text   string  `json:"text,omitempty"`
	MS     int64   `json:"ms,omitempty"`
}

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

var macKeys = map[string]int{
	"enter": 36, "tab": 48, "space": 49, "backspace": 51, "escape": 53,
	"f5": 96, "f6": 97, "f7": 98, "f3": 99, "f8": 100, "f9": 101, "f11": 103,
	"f10": 109, "f12": 111, "home": 115, "pageup": 116, "delete": 117, "f4": 118,
	"end": 119, "f2": 120, "pagedown": 121, "f1": 122,
	"left": 123, "right": 124, "down": 125, "up": 126,
}
