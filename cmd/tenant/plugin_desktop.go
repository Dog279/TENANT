package main

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"

	"tenant/internal/approval"
	"tenant/internal/dashboard"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
)

// desktopPlugin declares the screen plugin: the agent looks at this
// computer's screen and works it with the pointer and the keyboard, for the
// programs that have no other tool. Where it is built (macOS and Windows so far) the
// launch path always registers it, and it is offered only while this
// machine's switch for computer use is on (config.json `desktop`, turned
// with /desktop or on the dashboard): the switch is above the approvals, and
// nothing else turns the tools on. Elsewhere its stub says it is not built.
//
// Looking is filed under egress, because the picture leaves the machine with
// the model; acting is filed under destructive, because nobody can say what
// a click undoes. An action also hands the model a picture of the screen
// just after it, and its card says so: approving one (or a rule that allows
// one) sends that picture too. Every one of its actions is explicit-only (init): a
// category set to allow, or "always" on one prompt, approves none of them.
// The operator is asked each time, or writes a rule that names the tool.
func desktopPlugin() *pluginDescriptor {
	actions := map[string]string{}
	for _, t := range desktop.Looks {
		actions[t] = catEgress
	}
	for _, t := range desktop.Acts {
		actions[t] = catDestructive
	}
	return &pluginDescriptor{
		ID:       "desktop",
		Title:    "Screen (see and work this computer's screen)",
		Version:  1,
		Events:   desktop.Events,
		On:       func(*pluginFlags) bool { return screenSwitch.Load() },
		Launch:   launchDesktop,
		Tools:    func() []model.ToolSpec { return desktop.NewDispatcher(nil, desktop.Policy{}).Tools() },
		StubHint: "the screen tools are built for macOS and Windows only so far",
		Actions:  actions,
		Doctor:   []doctorCheck{{"screen access (for the desktop plugin)", checkDesktopAccess}},
	}
}

func init() {
	for _, t := range append(append([]string{}, desktop.Looks...), desktop.Acts...) {
		approval.RequireExplicit(t)
	}
}

// screenSwitch is this machine's switch for computer use: config.json's
// `desktop`, read at launch and turned live by desktopCtl. The tools read it
// for every call. It is one switch for the process, like the screen it opens.
var screenSwitch atomic.Bool

// howOn is what a refusal tells the model about turning the switch on.
const howOn = "`/desktop enable` in the terminal app, or Computer use on the dashboard's Approvals & safety page"

// desktopCtl is the switch as the terminal app and the dashboard turn it
// (tui.DesktopControl, dashboard.DesktopControl).
type desktopCtl struct {
	mux    *toolMux // where the tools are offered or not
	cfgDir string
	lc     *launchConfig
}

func (desktopCtl) Built() bool   { return desktop.Built }
func (desktopCtl) Enabled() bool { return screenSwitch.Load() }

// Set turns the switch: the tools are offered or withdrawn at once, the
// change is filed, and config.json is saved so it holds across a restart.
func (c desktopCtl) Set(on bool, surface string) error {
	if !desktop.Built {
		return errors.New("the screen tools are not built for " + runtime.GOOS + " yet")
	}
	if screenSwitch.Swap(on) == on {
		return nil
	}
	if c.mux != nil {
		_, _, _ = c.mux.SetEnabled("desktop", on)
	}
	state := "off"
	if on {
		state = "on"
	}
	desktop.Switched.Log(context.Background(), "state", state, "by", "from "+surface)
	if c.lc == nil {
		return nil
	}
	if err := persistLaunchConfig(c.cfgDir, c.lc, func(lc *launchConfig) { lc.Desktop = on }); err != nil {
		return errNotSaved("computer use", err)
	}
	return nil
}

// launchDesktop registers the plugin wherever a driver is built. The screen
// belongs to the session Tenant runs in, so there is one Desk for the
// process: every agent's positions are checked against the same newest
// picture.
func launchDesktop(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	if !desktop.Built {
		return nil, nil, nil // the stub answers with StubHint
	}
	screenSwitch.Store(e.c != nil && e.c.lc != nil && e.c.lc.Desktop)
	return []plugin{desktop.NewDispatcher(desktop.New(desktop.Native()), desktop.Policy{
		On: screenSwitch.Load, HowOn: howOn,
		Confirm: e.confirm, Present: atThisMachine, Waiting: approval.Asking, Own: ownDashboard, Asked: approval.Asked,
	})}, nil, nil
}

// atThisMachine reports whether a turn was started by someone at this
// machine: in its terminal app, or in its dashboard, signed in, in a browser
// on this computer. A turn from Discord, iMessage or a scheduled job is
// stamped with its surface and its own approver, and the dashboard marks a
// message that came from another computer, through a proxy such as
// `tailscale serve`, or from a script with the API key; the people behind
// those cannot see this screen, so they are never asked about a click on it.
//
// The dashboard's test is the one it uses for a fleet confirmation, with the
// same exception: a browser that reaches the loopback port through an SSH
// tunnel passes, being as local as a command line run over that SSH.
func atThisMachine(ctx context.Context) bool {
	return offsiteConfirmFrom(ctx) == nil && execSurfaceFrom(ctx) == surfaceLocal && !dashboard.FromRemote(ctx)
}

// ownDashboard reports whether a window with this title shows Tenant's own
// dashboard: its pages are titled "tenant" or "tenant · <page>" (the
// dashboard's layout.html), and a browser may add its own name after that.
// The screen tools never act on such a window: its buttons answer Tenant's
// own requests and change its permissions.
func ownDashboard(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "tenant" {
		return true
	}
	for _, sep := range []string{" · ", " - ", " – ", " — "} {
		if strings.HasPrefix(t, "tenant"+sep) {
			return true
		}
	}
	return false
}

// checkDesktopAccess reports whether the operating system lets the program
// doctor was started from read the screen and send clicks and keys. It is
// never a warning: most installs never turn the plugin on, and for those
// that do, the same sentence is what the tools answer with.
func checkDesktopAccess(ctx context.Context, _ *doctorEnv) checkResult {
	if !desktop.Built {
		return checkResult{Status: statusSkip, Detail: "the screen tools are not built for " + runtime.GOOS + " yet"}
	}
	st, err := desktop.Native().State(ctx)
	switch {
	case err != nil:
		return checkResult{Status: statusSkip, Detail: "the screen could not be asked about: " + err.Error()}
	case st.Screen && st.Input:
		return checkResult{Status: statusOK, Detail: "this program may see the screen and send clicks and keys"}
	}
	return checkResult{Status: statusSkip, Detail: "the screen tools would not work yet (this only matters once computer use is switched on: " + howOn + "). " + st.Grant}
}
