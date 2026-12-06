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

// /computer is the operator's switch for computer use: it says how it
// stands, turns it both ways, and says so when it could not. /desktop, the
// name it had first, is the same command.
func TestComputerSwitchCommand(t *testing.T) {
	f := &fakeDesktop{built: true}
	m := newBareModel()
	m.cfg.Desktop = f
	said := func(line string) string {
		m.handleSlash(line)
		return string(m.msgs[len(m.msgs)-1].content)
	}
	if got := said("/computer"); !strings.Contains(got, "OFF") || !strings.Contains(got, "/computer enable") {
		t.Errorf("/computer with it off said %q", got)
	}
	// On, it says what decides the asking: the computer category.
	if got := said("/computer enable"); !f.on || !strings.Contains(got, "ON") || !strings.Contains(got, "asks you before each look") || !strings.Contains(got, "/permissions set computer allow") {
		t.Errorf("/computer enable left it %v and said %q", f.on, got)
	}
	if got := said("/desktop status"); !strings.Contains(got, "ON") {
		t.Errorf("/desktop status with it on said %q", got)
	}
	if got := said("/computer off"); f.on || !strings.Contains(got, "OFF") {
		t.Errorf("/computer off left it %v and said %q", f.on, got)
	}
	if len(f.from) != 2 || f.from[0] != "the terminal app" {
		t.Errorf("the switch was turned from %v", f.from)
	}
	// A flag with no machine, or more than one word beside it, turns nothing.
	for _, line := range []string{"/computer sideways", "/computer enable now", "/computer enable --fleet", "/computer enable disable --fleet web1"} {
		if got := said(line); !strings.Contains(got, "usage") || len(f.from) != 2 {
			t.Errorf("%s said %q", line, got)
		}
	}
	// --fleet is another machine's switch: this one's is left alone.
	if got := said("/computer enable --fleet web1"); f.on || len(f.from) != 2 || !strings.Contains(got, "fleet") {
		t.Errorf("/computer enable --fleet web1 with no fleet turned this machine's switch (%v) or said %q", f.on, got)
	}
	f.fail = errors.New("config.json could not be written")
	if got := said("/computer on"); f.on || !strings.Contains(got, "could not be written") {
		t.Errorf("a failed switch said %q", got)
	}
	// Where the screen tools are not built there is no switch to turn.
	m.cfg.Desktop = &fakeDesktop{}
	if got := said("/computer enable"); !strings.Contains(got, "not built") {
		t.Errorf("/computer enable where nothing is built said %q", got)
	}
	m.cfg.Desktop = nil
	if got := said("/computer"); !strings.Contains(got, "not built") {
		t.Errorf("/computer with no control said %q", got)
	}
}
