package main

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"tenant/internal/agent"
	"tenant/internal/approval"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
)

func desktopPlugin() *pluginDescriptor {
	actions := map[string]string{}
	for _, t := range append(slices.Clone(desktop.Looks), desktop.Acts...) {
		actions[t] = catComputer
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

var screenSwitch atomic.Bool

const howOn = "`/computer enable` in the terminal app, or Computer use on the dashboard's Approvals & safety page"

type desktopCtl struct {
	mux    *toolMux
	cfgDir string
	lc     *launchConfig
}

func (desktopCtl) Built() bool   { return desktop.Built }
func (desktopCtl) Enabled() bool { return screenSwitch.Load() }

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

func launchDesktop(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	if !desktop.Built {
		return nil, nil, nil
	}
	screenSwitch.Store(e.c != nil && e.c.lc != nil && e.c.lc.Desktop)
	data := ""
	if e.c != nil {
		data = e.c.dataDir
	}
	return []plugin{desktop.NewDispatcher(desktop.New(desktop.NativeIn(closedRunDir(data, "screen"))), desktop.Policy{
		On: screenSwitch.Load, HowOn: howOn,
		Confirm: e.confirm, Present: screenTurn, Waiting: approval.Asking, Own: ownDashboard, Asked: approval.Asked,
	})}, nil, nil
}

func originOf(ctx context.Context) turnOrigin {
	return turnOrigin{
		operator: agent.FromOperator(ctx),
		surface:  execSurfaceFrom(ctx),
		offsite:  offsiteConfirmFrom(ctx) != nil,
		script:   dashboard.FromScript(ctx),
	}
}

func operatorTurn(ctx context.Context) bool { return screenAllowed(originOf(ctx)) }

func screenTurn(ctx context.Context) bool {
	o := originOf(ctx)
	o.jobScreen = cronModesFrom(ctx)[catComputer] == croneng.ModeAllow
	if !screenAllowed(o) {
		noteRunRefusal(ctx, refusedScreen)
		return false
	}
	return true
}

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

func checkDesktopAccess(ctx context.Context, _ *doctorEnv) checkResult {
	if !desktop.Built {
		return checkResult{Status: statusSkip, Detail: "the screen tools are not built for " + runtime.GOOS + " yet"}
	}
	st, err := desktop.Native().State(ctx)
	switch {
	case err != nil:
		return checkResult{Status: statusSkip, Detail: "the screen could not be asked about: " + err.Error()}
	case st.Screen && st.Input:
		return checkResult{Status: statusOK, Detail: strings.TrimSpace("this program may see the screen and send clicks and keys. " + st.Note)}
	}
	detail := "the screen tools would not work yet (this only matters once computer use is switched on: " + howOn + "). " + st.Grant
	if st.Screen {
		detail = strings.TrimSpace(detail + " " + st.Note)
	}
	return checkResult{Status: statusSkip, Detail: detail}
}
