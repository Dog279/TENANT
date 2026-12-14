package main

// access_dashctl.go adapts the live iMessage allowlist/responder manager, the
// Discord and Telegram relay managers and the deliver router to
// dashboard.AccessControl (TEN-208, TEN-526, TEN-527) — the web "Access" page.
// It is THIN: it only translates types (tui.PermissionInfo →
// dashboard.PermissionRow) and forwards to the existing managers' methods, which
// already own all persistence + locking + fail-soft behavior. This is the only
// place tui types touch the dashboard contract, so internal/dashboard never
// imports internal/tui.

import (
	"runtime"
	"strings"

	"tenant/internal/dashboard"
	"tenant/internal/tui"
)

// dashAccess wraps the live managers behind dashboard.AccessControl. Both
// managers are always constructed in cmdTUI (cross-platform), so the forwards
// are safe; per-channel availability is surfaced via the *Available flags in
// View() and the managers themselves return friendly errors for platform/config
// -gated actions (responder off-macOS, relay without a token).
type dashAccess struct {
	im       *imessageAllowManager
	relay    *relayManager  // Discord's
	telegram *relayManager  // nil: the Telegram section shows as not available
	deliver  *deliverRouter // nil: so does the deliver select
}

var _ dashboard.AccessControl = dashAccess{}

// toPermRows translates the tui permission view into the dashboard-local one.
func toPermRows(p tui.PermissionControl) []dashboard.PermissionRow {
	if p == nil {
		return nil
	}
	in := p.Permissions()
	out := make([]dashboard.PermissionRow, 0, len(in))
	for _, pi := range in {
		out = append(out, dashboard.PermissionRow{Category: pi.Category, Mode: pi.Mode, Desc: pi.Desc, Title: pi.Title, Can: pi.Can, New: pi.New})
	}
	return out
}

func (a dashAccess) View() dashboard.AccessView {
	v := dashboard.AccessView{}
	if a.im != nil {
		v.IMessageAvailable = a.im.Perms() != nil
		// The responder runs on a Mac (native) or against a BlueBubbles
		// server; the allowlist + permissions are cross-platform policy.
		v.ResponderAvailable = runtime.GOOS == "darwin" || a.im.bridge
		v.ResponderOn = a.im.ResponderOn()
		v.Passive = a.im.Passive()
		v.Handles = a.im.AllowList()
		v.SingleHandle = len(v.Handles) == 1 // last-entry removal confirms in the UI
		v.IMessagePerms = toPermRows(a.im.Perms())
	}
	if a.relay != nil {
		v.DiscordAvailable = a.relay.Perms() != nil
		v.RelayConfigured = a.relay.Configured()
		running, opSet, execOn := a.relay.Status()
		v.RelayRunning = running
		v.OperatorSet = opSet
		v.ExecOn = execOn
		v.OperatorID = a.relay.OperatorID()
		v.DiscordPerms = toPermRows(a.relay.Perms())
	}
	if a.telegram != nil {
		running, opSet, execOn := a.telegram.Status()
		v.Telegram = dashboard.RelayView{
			Available: a.telegram.Perms() != nil, Configured: a.telegram.Configured(),
			Running: running, OperatorSet: opSet, OperatorID: a.telegram.OperatorID(), ExecOn: execOn,
			Perms: toPermRows(a.telegram.Perms()), Trouble: a.telegram.Trouble(),
		}
	}
	if a.deliver != nil {
		v.Deliver, v.DeliverTargets = a.deliver.Deliver(), a.deliver.DeliverTargets()
	}
	return v
}

// The mutation methods nil-guard their manager before forwarding. In production
// both managers are always constructed in cmdTUI, but the guard keeps the
// adapter safe under partial wiring / tests (and mirrors View()'s own guards).

func (a dashAccess) IMessageAllow(h string) (string, bool, error) {
	if a.im == nil {
		return "", false, errIMessageUnavailable
	}
	norm, added, err := a.im.Allow(h)
	if err != nil && norm == "" { // it didn't normalize: not a phone number or email
		return "", false, dashboard.PlainError("That isn't a phone number or an email address.")
	}
	return norm, added, err
}
func (a dashAccess) IMessageDeny(h string) (string, bool, error) {
	if a.im == nil {
		return "", false, errIMessageUnavailable
	}
	return a.im.Deny(h)
}
func (a dashAccess) IMessageClear() (int, error) {
	if a.im == nil {
		return 0, errIMessageUnavailable
	}
	return a.im.Clear()
}
func (a dashAccess) SetIMessageResponder(on bool) (string, error) {
	if a.im == nil {
		return "", errIMessageUnavailable
	}
	return a.im.SetResponder(on)
}
func (a dashAccess) SetIMessagePassive(on bool) (string, error) {
	if a.im == nil {
		return "", errIMessageUnavailable
	}
	return a.im.SetPassive(on)
}

func (a dashAccess) SetIMessagePermission(cat, mode string) (bool, error) {
	if a.im == nil {
		return false, errIMessageUnavailable
	}
	p := a.im.Perms()
	if p == nil {
		return false, errIMessageUnavailable
	}
	return setPermissionFromDashboard(p, cat, mode)
}

func (a dashAccess) SetRelayEnabled(on bool) error {
	if a.relay == nil {
		return errDiscordUnavailable
	}
	if on {
		return a.relay.Enable()
	}
	return a.relay.Disable()
}
func (a dashAccess) SetRelayOperator(id string) error {
	if a.relay == nil {
		return errDiscordUnavailable
	}
	return a.relay.SetOperator(id)
}
func (a dashAccess) SetRelayExec(on bool) error {
	if a.relay == nil {
		return errDiscordUnavailable
	}
	return a.relay.setExecFrom(on, "dashboard")
}

func (a dashAccess) SetRelayPermission(cat, mode string) (bool, error) {
	if a.relay == nil {
		return false, errDiscordUnavailable
	}
	p := a.relay.Perms()
	if p == nil {
		return false, errDiscordUnavailable
	}
	return setPermissionFromDashboard(p, cat, mode)
}

func (a dashAccess) SetTelegramEnabled(on bool) error {
	switch {
	case a.telegram == nil:
		return errTelegramUnavailable
	case on:
		return a.telegram.Enable()
	}
	return a.telegram.Disable()
}

// SetTelegramOperator restarts a running relay, bound to the new operator.
func (a dashAccess) SetTelegramOperator(id string) error {
	if a.telegram == nil {
		return errTelegramUnavailable
	}
	return a.telegram.SetOperator(id)
}

func (a dashAccess) SetTelegramExec(on bool) error {
	if a.telegram == nil {
		return errTelegramUnavailable
	}
	return a.telegram.setExecFrom(on, "dashboard")
}

func (a dashAccess) SetTelegramPermission(cat, mode string) (bool, error) {
	if a.telegram == nil || a.telegram.Perms() == nil {
		return false, errTelegramUnavailable
	}
	return setPermissionFromDashboard(a.telegram.Perms(), cat, mode)
}

// SetDeliver says in the page's words why a channel can't take results
// (the router's own reason names the terminal's commands), then lets the
// router check again and save.
func (a dashAccess) SetDeliver(target string) error {
	if a.deliver == nil {
		return errDeliverUnavailable
	}
	if m := a.deliver.channel(strings.ToLower(strings.TrimSpace(target))); m != nil {
		label := m.kind().label
		switch running, opSet, _ := m.Status(); {
		case !running:
			return dashboard.PlainError(label + " is stopped: start its relay below first.")
		case !opSet:
			return dashboard.PlainError(label + " has no user ID set: set yours below first.")
		}
	}
	return a.deliver.SetDeliver(target)
}

// setPermissionFromDashboard sets a category's mode, naming the dashboard in
// the change's Security record when p is a broker.
func setPermissionFromDashboard(p tui.PermissionControl, cat, mode string) (bool, error) {
	if b, ok := p.(*approvalBroker); ok {
		return b.SetPermissionFrom("dashboard", cat, mode)
	}
	return p.SetPermission(cat, mode)
}

// The page shows these as they are (D21).
var (
	errIMessageUnavailable = dashboard.PlainError("iMessage isn't available here: it needs Tenant running on a Mac.")
	errDiscordUnavailable  = dashboard.PlainError("Discord isn't set up yet: add a bot token on the Integrations page first.")
	errTelegramUnavailable = dashboard.PlainError("Telegram isn't available on this Tenant.")
	errDeliverUnavailable  = dashboard.PlainError("Choosing where results go isn't available on this Tenant.")
)
