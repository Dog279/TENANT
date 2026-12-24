package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/fleet"
)

type noHolderError string

func (e noHolderError) Error() string { return string(e) }

func fleetHolder() (*fleet.Manager, error) {
	if mgr := fleetManager(); mgr != nil {
		return mgr, nil
	}
	if elsewhere := fleetHeldElsewhere(); elsewhere != "" {
		return nil, noHolderError(strings.TrimPrefix(elsewhere, "fleet: ") + ", and a machine is asked from the process that holds the fleet")
	}
	return nil, noHolderError("no process holds the fleet right now, so no machine is online")
}

func fleetDesktop(m fleet.Machine, set *bool, surface string) (fleet.DesktopState, error) {
	mgr, err := fleetHolder()
	if err != nil {
		return fleet.DesktopState{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := mgr.Desktop(ctx, m.ID, set)
	if err != nil {
		return st, errors.New(strings.TrimPrefix(err.Error(), "fleet: "))
	}
	if set != nil {
		fleet.DesktopSwitched.Log(ctx, "name", m.Name, "machine", m.ID, "state", onOff(st.On), "by", "from "+surface)
	}
	return st, nil
}

func fleetDesktopAccess(m fleet.Machine, ask bool, surface string) (fleet.DesktopState, error) {
	mgr, err := fleetHolder()
	if err != nil {
		return fleet.DesktopState{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	read := mgr.DesktopAccess
	if ask {
		read = mgr.DesktopAsk
	}
	st, err := read(ctx, m.ID)
	if err != nil {
		return st, err
	}
	if ask && st.Access != nil && st.Access.Asking {
		fleet.DesktopAsked.Log(ctx, "name", m.Name, "machine", m.ID, "by", "from "+surface)
	}
	return st, nil
}

func fleetAskSaid(st fleet.DesktopState, err error) error {
	a := st.Access
	switch {
	case err != nil:
		return fleetAskFailed(err)
	case a != nil && a.Problem == fleet.AccessNobody:
		return dashboard.PlainError("Nothing was asked: nobody is logged in at this Mac's screen.")
	case a != nil && a.Problem == "" && a.Asking:
		return nil
	case a != nil && a.Problem == "" && a.Screen && a.Input:
		return dashboard.PlainError("Nothing was asked: macOS already lets Tenant see this Mac's screen, and click and type on it.")
	}
	return dashboard.PlainError("Nothing was asked: this Mac did not say what macOS allows.")
}

func fleetAskFailed(err error) error {
	var unheld noHolderError
	switch {
	case errors.As(err, &unheld), errors.Is(err, fleet.ErrOffline), errors.Is(err, fleet.ErrNoDesktopAccess), errors.Is(err, fleet.ErrNoDesktopSwitch):
		return dashboard.PlainError("Nothing was asked: " + strings.TrimPrefix(err.Error(), "fleet: ") + ".")
	case errors.Is(err, fleet.ErrOutcomeUnknown), errors.Is(err, context.DeadlineExceeded):
		return dashboard.PlainError("This Mac did not answer. Reload to see whether it is asking.")
	}
	return err
}

func fleetAccessShown(a *fleet.DesktopAccess) *dashboard.FleetAccess {
	if a == nil {
		return nil
	}
	shown := &dashboard.FleetAccess{Screen: a.Screen, Input: a.Input, Asking: a.Asking}
	switch a.Problem {
	case "":
	case fleet.AccessNobody:
		shown.Problem = "Nobody is logged in at this Mac's screen."
	default:
		shown.Problem = "This Mac did not say what macOS allows."
	}
	return shown
}

func (d dashFleet) Desktop(id string) (dashboard.FleetDesktop, error) {
	m, err := d.machine(id)
	if err != nil {
		return dashboard.FleetDesktop{}, err
	}
	st, err := fleetDesktopAccess(m, false, "")
	if err != nil {
		return dashboard.FleetDesktop{}, dashboard.PlainError("Its switch can't be read: " + strings.TrimPrefix(err.Error(), "fleet: ") + ".")
	}
	return dashboard.FleetDesktop{Built: st.Built, On: st.On, Access: fleetAccessShown(st.Access)}, nil
}

func (d dashFleet) AskDesktop(id string) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	return fleetAskSaid(fleetDesktopAccess(m, true, "the dashboard"))
}

func (d dashFleet) SetDesktop(id string, on bool) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	if _, err := fleetDesktop(m, &on, "the dashboard"); err != nil {
		return dashboard.PlainError("Nothing changed: " + err.Error() + ".")
	}
	return nil
}

func (f fleetTUIControl) Desktop(name, word string) (string, error) {
	m, err := f.ops.machine(name)
	if err != nil {
		return "", err
	}
	var set *bool
	switch strings.ToLower(word) {
	case "", "status":
	case "enable", "on":
		on := true
		set = &on
	case "disable", "off":
		off := false
		set = &off
	default:
		return "", errors.New("usage: /computer [enable|disable] --fleet <name>")
	}
	st, err := fleetDesktop(m, set, "the terminal app")
	switch {
	case err != nil:
		return "", err
	case !st.Built:
		return fmt.Sprintf("computer use on %s: the screen tools are not built for that machine's operating system yet", m.Name), nil
	case st.On:
		return fmt.Sprintf("computer use on %s: ON. Your agent may be shown that machine's screen and may click and type on it (fleet_call). Each look and each action is asked of you first, until that machine's permissions say otherwise (/permissions fleet %s set computer allow). /computer disable --fleet %s turns it off; so does `tenant child desktop disable` on the machine.", m.Name, m.Name, m.Name), nil
	}
	return fmt.Sprintf("computer use on %s: OFF. That machine serves no screen tool. /computer enable --fleet %s turns it on.", m.Name, m.Name), nil
}
