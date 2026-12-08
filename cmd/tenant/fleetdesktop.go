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

// fleetDesktop asks a fleet machine how its switch for computer use stands
// and, with set, turns it first: over the link, in this process, which must
// be the one that holds the fleet. The machine saves the switch in its own
// child.json and writes the change in its audit log; here it goes in the
// fleet log, with the surface it was turned from. Nothing is kept on the
// master: the machine is asked each time, since the switch is also turned on
// the machine itself.
func fleetDesktop(m fleet.Machine, set *bool, surface string) (fleet.DesktopState, error) {
	mgr := fleetManager()
	if mgr == nil {
		if elsewhere := fleetHeldElsewhere(); elsewhere != "" {
			return fleet.DesktopState{}, errors.New(strings.TrimPrefix(elsewhere, "fleet: ") + ", and a machine is asked from the process that holds the fleet")
		}
		return fleet.DesktopState{}, errors.New("no process holds the fleet right now, so no machine is online")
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

// --- the dashboard (dashboard.FleetControl) ---

func (d dashFleet) Desktop(id string) (dashboard.FleetDesktop, error) {
	m, err := d.machine(id)
	if err != nil {
		return dashboard.FleetDesktop{}, err
	}
	st, err := fleetDesktop(m, nil, "")
	if err != nil {
		return dashboard.FleetDesktop{}, dashboard.PlainError("Its switch can't be read: " + err.Error() + ".")
	}
	return dashboard.FleetDesktop{Built: st.Built, On: st.On}, nil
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

// --- the terminal app (tui.FleetControl) ---

// Desktop is /fleet desktop <name> [enable|disable]: with no word, how the
// machine's switch stands.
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
