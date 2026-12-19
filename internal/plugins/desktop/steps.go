package desktop

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type Op int

const (
	Move Op = iota + 1
	Down
	Up
	Wheel
	KeyDown
	KeyUp
	Text
	Pause
)

type Button int

const (
	Left Button = iota
	Right
	Middle
)

type Mods uint8

const (
	Ctrl Mods = 1 << iota
	Alt
	Shift
	Super
)

type Step struct {
	Op     Op
	X, Y   float64
	Button Button
	Held   bool
	Clicks int
	Mods   Mods
	Key    string
	DX, DY int
	Text   string
	Wait   time.Duration
}

const (
	settle = 30 * time.Millisecond
	hold   = 20 * time.Millisecond
	glide  = 10 * time.Millisecond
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

var neverSent = map[string][]string{
	"darwin": {
		"ctrl+super+q",
		"shift+super+q",
		"alt+shift+super+q",
		"alt+super+escape",
	},
	"windows": {"ctrl+alt+delete", "super+l", "super+r"},
	"linux":   {"ctrl+alt+delete", "ctrl+alt+backspace", "super+l"},
}

func whyNever(goos, chord string) string {
	if goos == "windows" && chord == "super+r" {
		return "opens the Run dialog, where what is typed runs as a command: start a program from the Start menu, and run a command with os_exec"
	}
	return "ends or locks the session"
}

func never(goos string, m Mods, key string) bool {
	if goos == "linux" && m&(Ctrl|Alt) == Ctrl|Alt && strings.HasPrefix(key, "f") && len(key) > 1 {
		return true
	}
	return slices.Contains(neverSent[goos], chordName(m, key))
}
