package desktop

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Op is what a Step does.
type Op int

const (
	Move    Op = iota + 1 // the pointer goes to X,Y
	Down                  // Button is pressed at X,Y
	Up                    // Button is released at X,Y
	Wheel                 // the wheel turns DX lines right and DY lines down
	KeyDown               // Key is pressed
	KeyUp                 // Key is released
	Text                  // Text is typed as characters, whatever the keyboard layout
	Pause                 // nothing happens for Wait
)

// Button is a pointer button.
type Button int

const (
	Left Button = iota
	Right
	Middle
)

// Mods is the set of modifier keys held.
type Mods uint8

const (
	Ctrl  Mods = 1 << iota
	Alt        // Option on a Mac
	Shift      //
	Super      // Command on a Mac, the Windows key on a PC
)

// Step is one thing a Driver does to the pointer or the keyboard. The
// vocabulary is the same on every operating system; a Driver only knows how
// to say each word.
type Step struct {
	Op     Op
	X, Y   float64       // Move, Down, Up: where, in the screen's unit
	Button Button        // Down, Up: which button. Move: the one held, when Held
	Held   bool          // Move: a button is down on the way (a drag)
	Clicks int           // Down, Up: 1 for a click, 2 for the second press of a double click
	Mods   Mods          // Down, Up, KeyDown, KeyUp: the modifier keys held
	Key    string        // KeyDown, KeyUp: a name from Keys
	DX, DY int           // Wheel
	Text   string        // Text
	Wait   time.Duration // Pause
}

// How long a gesture rests. A program that follows the pointer has to see it
// arrive before a button goes down, and has to see the button down before it
// comes up; events sent in the same instant are dropped by some.
const (
	settle = 30 * time.Millisecond
	hold   = 20 * time.Millisecond
	glide  = 10 * time.Millisecond // between the moves of a drag
)

func click(x, y float64, b Button, times int, m Mods) []Step {
	s := []Step{{Op: Move, X: x, Y: y}, {Op: Pause, Wait: settle}}
	for i := 1; i <= times; i++ {
		s = append(s,
			Step{Op: Down, X: x, Y: y, Button: b, Clicks: i, Mods: m},
			Step{Op: Pause, Wait: hold},
			Step{Op: Up, X: x, Y: y, Button: b, Clicks: i, Mods: m})
	}
	return s
}

// drag moves in several small moves: a program decides a press has become a
// drag from the pointer travelling, and one jump to the far end is a click
// somewhere else to many of them.
func drag(x0, y0, x1, y1 float64, b Button) []Step {
	const moves = 12
	s := []Step{{Op: Move, X: x0, Y: y0}, {Op: Pause, Wait: settle},
		{Op: Down, X: x0, Y: y0, Button: b, Clicks: 1}, {Op: Pause, Wait: settle}}
	for i := 1; i <= moves; i++ {
		t := float64(i) / moves
		s = append(s, Step{Op: Move, X: x0 + (x1-x0)*t, Y: y0 + (y1-y0)*t, Button: b, Held: true}, Step{Op: Pause, Wait: glide})
	}
	return append(s, Step{Op: Up, X: x1, Y: y1, Button: b, Clicks: 1})
}

func wheel(x, y float64, right, down int) []Step {
	return []Step{{Op: Move, X: x, Y: y}, {Op: Pause, Wait: settle}, {Op: Wheel, DX: right, DY: down}}
}

func press(m Mods, key string) []Step {
	return []Step{{Op: KeyDown, Key: key, Mods: m}, {Op: Pause, Wait: hold}, {Op: KeyUp, Key: key, Mods: m}}
}

// typed turns text into steps: runs of characters, with Enter for a newline
// and Tab for a tab, which is what a person typing it would press. A
// carriage return is dropped.
func typed(text string) []Step {
	var s []Step
	run := func(t string) {
		if t != "" {
			s = append(s, Step{Op: Text, Text: t})
		}
	}
	start := 0
	for i, r := range text {
		key := ""
		switch r {
		case '\n':
			key = "enter"
		case '\t':
			key = "tab"
		case '\r':
		default:
			continue
		}
		run(text[start:i])
		start = i + 1
		if key != "" {
			s = append(s, press(0, key)...)
		}
	}
	run(text[start:])
	return s
}

// Keys is every key name a Step can carry. Each Driver maps all of them to
// its operating system's codes, and its test holds it to this list.
var Keys = func() []string {
	k := strings.Split("abcdefghijklmnopqrstuvwxyz0123456789-=[]\\;',./`", "")
	k = append(k, "enter", "tab", "space", "escape", "backspace", "delete",
		"up", "down", "left", "right", "home", "end", "pageup", "pagedown")
	for i := 1; i <= 12; i++ {
		k = append(k, fmt.Sprintf("f%d", i))
	}
	return k
}()

var (
	modNames = map[string]Mods{
		"ctrl": Ctrl, "control": Ctrl,
		"alt": Alt, "option": Alt, "opt": Alt,
		"shift": Shift,
		"super": Super, "cmd": Super, "command": Super, "win": Super, "meta": Super,
	}
	keyAliases = map[string]string{"return": "enter", "esc": "escape", "del": "delete"}
)

// ParseChord reads a key chord: any modifiers and then one key, joined by
// "+", in any case, such as "cmd+shift+s", "Ctrl+C" or "enter".
func ParseChord(chord string) (Mods, string, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(chord)), "+")
	var mods Mods
	for _, p := range parts[:len(parts)-1] {
		m, ok := modNames[strings.TrimSpace(p)]
		if !ok {
			return 0, "", fmt.Errorf("%q in %q is not a modifier key (ctrl, alt, shift, cmd)", p, chord)
		}
		mods |= m
	}
	key := strings.TrimSpace(parts[len(parts)-1])
	if a, ok := keyAliases[key]; ok {
		key = a
	}
	if !slices.Contains(Keys, key) {
		return 0, "", fmt.Errorf("%q in %q is not a key Tenant can press", key, chord)
	}
	return mods, key, nil
}

// chordName is the one spelling of a chord, modifiers in a fixed order.
func chordName(m Mods, key string) string {
	var b strings.Builder
	for _, n := range []struct {
		m    Mods
		name string
	}{{Ctrl, "ctrl+"}, {Alt, "alt+"}, {Shift, "shift+"}, {Super, "super+"}} {
		if m&n.m != 0 {
			b.WriteString(n.name)
		}
	}
	return b.String() + key
}

// neverSent lists, per operating system, the chords Press refuses whoever
// approved the action. Each ends the session or takes the screen away from
// the person watching it (lock, log out, force quit, kill the display
// server), or opens the Run dialog, where what is typed runs as a command
// (the dialog itself is a terminal to the Desk, however it was opened).
// Nothing the agent is asked to do needs one: a program is started from the
// Start menu, a command with os_exec. What a chord does inside a program
// (quit it, close a window, delete a file) is not this list's business:
// that is what approval is for.
var neverSent = map[string][]string{
	"darwin": {
		"ctrl+super+q",      // lock the screen
		"shift+super+q",     // log out
		"alt+shift+super+q", // log out without asking
		"alt+super+escape",  // force quit
	},
	"windows": {"ctrl+alt+delete", "super+l", "super+r"},
	"linux":   {"ctrl+alt+delete", "ctrl+alt+backspace", "super+l"},
}

// whyNever is what a chord on the list would do, for the refusal the model
// reads.
func whyNever(goos, chord string) string {
	if goos == "windows" && chord == "super+r" {
		return "opens the Run dialog, where what is typed runs as a command: start a program from the Start menu, and run a command with os_exec"
	}
	return "ends or locks the session"
}

func never(goos string, m Mods, key string) bool {
	if goos == "linux" && m&(Ctrl|Alt) == Ctrl|Alt && strings.HasPrefix(key, "f") && len(key) > 1 {
		return true // ctrl+alt+F1..F12 switches to another console
	}
	return slices.Contains(neverSent[goos], chordName(m, key))
}
