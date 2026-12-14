package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"tenant/internal/dashboard"
)

// The Access adapter phrases the failures it can (D21): a bad phone number
// or email, and a channel this Tenant doesn't have.
func TestDashAccess_PlainErrors(t *testing.T) {
	var pe dashboard.PlainError
	if _, _, err := (dashAccess{}).IMessageAllow("a@b.c"); !errors.As(err, &pe) {
		t.Errorf("iMessage unavailable = %v, want a PlainError", err)
	}
	if err := (dashAccess{}).SetRelayEnabled(true); !errors.As(err, &pe) {
		t.Errorf("Discord unavailable = %v, want a PlainError", err)
	}
	a := dashAccess{im: newIMessageAllowManager(nil, nil)}
	if _, _, err := a.IMessageAllow("not a handle"); !errors.As(err, &pe) {
		t.Errorf("a bad handle = %v, want a PlainError", err)
	}
	if norm, added, err := a.IMessageAllow("a@b.c"); err != nil || !added || norm == "" {
		t.Errorf("a good handle = %q %v %v", norm, added, err)
	}
}

// Telegram and the deliver select (TEN-526/527): with neither wired the page
// shows them unavailable and each action is a PlainError; a channel that
// can't take results is refused in the page's words; the rest forwards.
func TestDashAccess_TelegramAndDeliver(t *testing.T) {
	var pe dashboard.PlainError
	none := dashAccess{}
	if v := none.View(); v.Telegram.Available || v.Telegram.Configured || v.DeliverTargets != nil {
		t.Errorf("nothing wired, yet the view offers it: %+v", v)
	}
	_, permErr := none.SetTelegramPermission("web", "deny")
	for name, err := range map[string]error{
		"enable": none.SetTelegramEnabled(true), "operator": none.SetTelegramOperator("1"),
		"exec": none.SetTelegramExec(true), "permission": permErr, "deliver": none.SetDeliver("feed"),
	} {
		if !errors.As(err, &pe) {
			t.Errorf("%s with nothing wired = %v, want a PlainError", name, err)
		}
	}

	d, _, _ := deliverRig(t, false, "42")
	a := dashAccess{telegram: d.channel(surfaceTelegram), deliver: d}
	if err := a.SetDeliver(" Telegram "); !errors.As(err, &pe) || err.Error() != "Telegram is stopped: start its relay below first." {
		t.Errorf("a stopped channel = %v", err)
	}
	if err := a.SetTelegramEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTelegramExec(true); err != nil {
		t.Fatal(err)
	}
	v := a.View()
	if tg := v.Telegram; !tg.Configured || !tg.Running || !tg.OperatorSet || tg.OperatorID != "42" || !tg.ExecOn || tg.Trouble != "" {
		t.Errorf("Telegram's view = %+v", tg)
	}
	if v.Deliver != "feed" || !slices.Equal(v.DeliverTargets, []string{"feed", "telegram"}) {
		t.Errorf("deliver = %q of %v", v.Deliver, v.DeliverTargets)
	}
	if err := a.SetDeliver("telegram"); err != nil || d.Deliver() != "telegram" {
		t.Errorf("a running channel with its user ID: %v, deliver %q", err, d.Deliver())
	}

	d, _, _ = deliverRig(t, true, "") // listening for /start: nobody to send to
	a = dashAccess{telegram: d.channel(surfaceTelegram), deliver: d}
	if err := a.SetDeliver("telegram"); !errors.As(err, &pe) || !strings.Contains(err.Error(), "no user ID set") {
		t.Errorf("a channel with no user ID = %v", err)
	}
}
