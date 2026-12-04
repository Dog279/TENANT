package tui

import (
	"errors"
	"strings"
	"testing"
)

type fakeDesktop struct {
	built, on bool
	fail      error
	from      []string
}

func (f *fakeDesktop) Built() bool   { return f.built }
func (f *fakeDesktop) Enabled() bool { return f.on }
func (f *fakeDesktop) Set(on bool, surface string) error {
	if f.fail != nil {
		return f.fail
	}
	f.on, f.from = on, append(f.from, surface)
	return nil
}

// /desktop is the operator's switch for computer use: it says how it stands,
// turns it both ways, and says so when it could not.
func TestDesktopSwitchCommand(t *testing.T) {
	f := &fakeDesktop{built: true}
	m := newBareModel()
	m.cfg.Desktop = f
	said := func(line string) string {
		m.handleSlash(line)
		return string(m.msgs[len(m.msgs)-1].content)
	}
	if got := said("/desktop"); !strings.Contains(got, "OFF") || !strings.Contains(got, "/desktop enable") {
		t.Errorf("/desktop with it off said %q", got)
	}
	if got := said("/desktop enable"); !f.on || !strings.Contains(got, "ON") || !strings.Contains(got, "asks you before every look") {
		t.Errorf("/desktop enable left it %v and said %q", f.on, got)
	}
	if got := said("/desktop status"); !strings.Contains(got, "ON") {
		t.Errorf("/desktop status with it on said %q", got)
	}
	if got := said("/desktop off"); f.on || !strings.Contains(got, "OFF") {
		t.Errorf("/desktop off left it %v and said %q", f.on, got)
	}
	if len(f.from) != 2 || f.from[0] != "the terminal app" {
		t.Errorf("the switch was turned from %v", f.from)
	}
	if got := said("/desktop sideways"); !strings.Contains(got, "usage") || len(f.from) != 2 {
		t.Errorf("/desktop sideways said %q", got)
	}
	f.fail = errors.New("config.json could not be written")
	if got := said("/desktop on"); f.on || !strings.Contains(got, "could not be written") {
		t.Errorf("a failed switch said %q", got)
	}
	// Where the screen tools are not built there is no switch to turn.
	m.cfg.Desktop = &fakeDesktop{}
	if got := said("/desktop enable"); !strings.Contains(got, "not built") {
		t.Errorf("/desktop enable where nothing is built said %q", got)
	}
	m.cfg.Desktop = nil
	if got := said("/desktop"); !strings.Contains(got, "not built") {
		t.Errorf("/desktop with no control said %q", got)
	}
}
