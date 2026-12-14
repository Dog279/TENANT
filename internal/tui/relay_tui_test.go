package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// chanRelay is a RelayControl for /relay and /telegram (TEN-526).
type chanRelay struct {
	running, opset, execOn bool
	perms                  *fakePerms
	operator               string
	timeout                time.Duration
}

func (f *chanRelay) Enable() error              { f.running = true; return nil }
func (f *chanRelay) Disable() error             { f.running = false; return nil }
func (f *chanRelay) Status() (bool, bool, bool) { return f.running, f.opset, f.execOn }
func (f *chanRelay) SetOperator(id string) error {
	f.operator, f.opset = id, true
	return nil
}
func (f *chanRelay) SetExec(on bool) error { f.execOn = on; return nil }
func (f *chanRelay) SetApprovalTimeout(d time.Duration) error {
	f.timeout = d
	return nil
}
func (f *chanRelay) ApprovalTimeout() time.Duration { return 10 * time.Minute }
func (f *chanRelay) Perms() PermissionControl {
	if f.perms == nil {
		return nil
	}
	return f.perms
}

// troubledRelay is a relay that reports what it is waiting out.
type troubledRelay struct {
	*chanRelay
	trouble string
}

func (t troubledRelay) Trouble() string { return t.trouble }

// lastAfter runs a slash line and returns what it printed.
func lastAfter(m *model, line string) string {
	m.handleSlash(line)
	return m.msgs[len(m.msgs)-1].content
}

func relayModel(cfg Config) *model {
	m := newModel(context.Background(), cfg)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	return m
}

func TestSlash_Telegram(t *testing.T) {
	fr := &chanRelay{perms: &fakePerms{modes: map[string]string{"exec": "ask"}}}
	m := relayModel(Config{Telegram: fr})
	want := map[string]string{
		"/telegram":                            "telegram relay: stopped (no operator set — the bot answers /start with your id; then /telegram allow <id>; exec off: read/research only)  ·  approvals auto-deny after 10m0s  ·  /telegram permissions for per-category gating",
		"/telegram on":                         "telegram: started — with no operator set the bot answers /start with your id; then /telegram allow <id>",
		"/telegram allow":                      "usage: /telegram allow <your-telegram-user-id>",
		"/telegram allow 42":                   "telegram: operator set to 42 — takes effect now",
		"/telegram exec on":                    "telegram: EXEC MODE ON — offsite exec/write/destructive/sandbox/send are now reachable, each following /telegram permissions (ask = your button approval). /telegram exec off to revoke.",
		"/telegram exec off":                   "telegram: exec mode off — offsite exec/write/destructive/sandbox/send are refused again",
		"/telegram timeout 5m":                 "telegram: approval cards now auto-deny after 5m0s",
		"/telegram permissions set exec allow": "🔐 telegram exec → allow",
		"/telegram permissions set nope allow": "no such category nope (see /telegram permissions)",
		"/telegram off":                        "telegram: stopped",
		"/telegram frob":                       "usage: /telegram [status|allow <id>|on|off|exec on|off|timeout <duration>|permissions [set <cat> <mode>]]",
	}
	// Ordered: on with no operator, then allow while running, then the rest.
	for _, line := range []string{"/telegram", "/telegram on", "/telegram allow", "/telegram allow 42", "/telegram exec on",
		"/telegram exec off", "/telegram timeout 5m", "/telegram permissions set exec allow",
		"/telegram permissions set nope allow", "/telegram off", "/telegram frob"} {
		if got := lastAfter(m, line); got != want[line] {
			t.Errorf("%s:\n got %q\nwant %q", line, got, want[line])
		}
	}
	if fr.operator != "42" || fr.timeout != 5*time.Minute || fr.perms.modes["exec"] != "allow" {
		t.Errorf("calls did not reach the control: %+v", fr)
	}
	if got := lastAfter(m, "/telegram allow 43"); got != "telegram: operator set to 43 — run /telegram on to start" {
		t.Errorf("allow on a stopped relay: %q", got)
	}
	if got := lastAfter(m, "/telegram on"); got != "telegram: started — DM your bot from the allowed account" {
		t.Errorf("on with an operator: %q", got)
	}
	perms := lastAfter(m, "/telegram permissions")
	if !strings.Contains(perms, "Telegram relay permissions") || !strings.Contains(perms, "/telegram permissions set") ||
		!strings.Contains(perms, "\nexec mode is off: exec, write, destructive, sandbox and send are refused whatever these modes say — /telegram exec on to unlock") {
		t.Errorf("permissions table:\n%s", perms)
	}
	if got := lastAfter(m, "/telegram permissions frob"); !strings.Contains(got, "(ask = button-approve in Telegram)") {
		t.Errorf("permissions usage: %q", got)
	}
}

func TestSlash_TelegramTroubleAndUnavailable(t *testing.T) {
	tr := troubledRelay{&chanRelay{running: true, opset: true}, "token in use elsewhere: another client is polling this bot"}
	got := lastAfter(relayModel(Config{Telegram: tr}), "/telegram status")
	if want := "telegram relay: running (operator set; exec off: read/research only)  ·  token in use elsewhere: another client is polling this bot  ·  approvals"; !strings.HasPrefix(got, want) {
		t.Errorf("status with trouble:\n got %q\nwant prefix %q", got, want)
	}
	tr.trouble = ""
	if got := lastAfter(relayModel(Config{Telegram: tr}), "/telegram"); strings.Contains(got, ")  ·  ·") || !strings.Contains(got, "exec off: read/research only)  ·  approvals") {
		t.Errorf("status with no trouble: %q", got)
	}
	m := relayModel(Config{Relay: &chanRelay{}})
	if got := lastAfter(m, "/telegram"); got != "telegram relay not available in this session" {
		t.Errorf("nil Telegram: %q", got)
	}
	if got := lastAfter(relayModel(Config{Telegram: &chanRelay{}}), "/telegram permissions"); got != "telegram permissions unavailable (telegram not configured — /skill configure telegram)" {
		t.Errorf("nil perms: %q", got)
	}
}

// /relay says what it said before /telegram shared its code, except that an
// operator set on a running relay takes effect at once.
func TestSlash_RelayTextsUnchanged(t *testing.T) {
	m := relayModel(Config{Relay: &chanRelay{}})
	for _, c := range [][2]string{
		{"/relay", "discord relay: stopped (no operator set — /relay allow <id>; exec off: read/research/Discord comms only)  ·  approvals auto-deny after 10m0s  ·  /relay permissions for per-category gating"},
		{"/relay allow", "usage: /relay allow <your-discord-user-id>"},
		{"/relay allow 7", "relay: operator set to 7 — run /relay on to start"},
		{"/relay on", "relay: started — DM your bot from the allowed account"},
		{"/relay exec", "usage: /relay exec on|off  (on = unlock dangerous tools offsite, each following /relay permissions)"},
		{"/relay exec on", "relay: EXEC MODE ON — offsite exec/write/destructive/sandbox/send are now reachable, each following /relay permissions (ask = your button approval). /relay exec off to revoke."},
		{"/relay", "discord relay: running (operator set; EXEC ON: dangerous tools follow /relay permissions)  ·  approvals auto-deny after 10m0s  ·  /relay permissions for per-category gating"},
		{"/relay exec off", "relay: exec mode off — offsite exec/write/destructive/sandbox/send are refused again (Discord posts still follow /relay permissions)"},
		{"/relay timeout", "usage: /relay timeout <duration>  (e.g. 10m — how long an approval card waits for your tap before auto-denying; currently 10m0s)"},
		{"/relay timeout 5m", "relay: approval cards now auto-deny after 5m0s"},
		{"/relay permissions", "relay permissions unavailable (discord not configured — /skill configure discord)"},
		{"/relay off", "relay: stopped"},
		{"/relay frob", "usage: /relay [status|allow <id>|on|off|exec on|off|timeout <duration>|permissions [set <cat> <mode>]]"},
	} {
		if got := lastAfter(m, c[0]); got != c[1] {
			t.Errorf("%s:\n got %q\nwant %q", c[0], got, c[1])
		}
	}
	if got := lastAfter(relayModel(Config{}), "/relay"); got != "discord relay not available in this session" {
		t.Errorf("nil relay: %q", got)
	}
	m = relayModel(Config{Relay: &chanRelay{perms: &fakePerms{modes: map[string]string{"exec": "ask"}}}})
	for _, c := range [][2]string{
		{"/relay permissions set exec deny", "🔐 relay exec → deny"},
		{"/relay permissions frob", "usage: /relay permissions   |   /relay permissions set <category> <ask|allow|deny>   (ask = button-approve in Discord)"},
	} {
		if got := lastAfter(m, c[0]); got != c[1] {
			t.Errorf("%s:\n got %q\nwant %q", c[0], got, c[1])
		}
	}
	if got := lastAfter(m, "/relay permissions"); !strings.HasSuffix(got, "  run commands\nexec mode is off: exec, write, destructive, sandbox and send (Discord posts excepted) are refused whatever these modes say — /relay exec on to unlock") {
		t.Errorf("the exec-off note goes on its own line:\n%s", got)
	}
}

// fakeDeliver is a DeliverControl that refuses discord (TEN-527).
type fakeDeliver struct{ target string }

func (f *fakeDeliver) Deliver() string          { return f.target }
func (f *fakeDeliver) DeliverTargets() []string { return []string{"feed", "discord", "telegram"} }
func (f *fakeDeliver) SetDeliver(t string) error {
	if t == "discord" {
		return errors.New("discord is off — /relay on first")
	}
	f.target = t
	return nil
}

func TestSlash_Deliver(t *testing.T) {
	fd := &fakeDeliver{target: "feed"}
	m := relayModel(Config{Deliver: fd})
	for _, c := range [][2]string{
		{"/deliver", "deliver: feed (cron and /goal results go to the activity feed only)  ·  choices: feed, discord, telegram"},
		{"/deliver Telegram", "deliver: telegram — cron and /goal results also go to Telegram; the feed always keeps them"},
		{"/deliver", "deliver: telegram (cron and /goal results also go to Telegram; the feed always keeps them)  ·  choices: feed, discord, telegram"},
		{"/deliver discord", "deliver: discord is off — /relay on first"},
		{"/deliver feed", "deliver: feed — cron and /goal results go to the activity feed only"},
	} {
		if got := lastAfter(m, c[0]); got != c[1] {
			t.Errorf("%s:\n got %q\nwant %q", c[0], got, c[1])
		}
	}
	if fd.target != "feed" {
		t.Errorf("target = %q, want feed", fd.target)
	}
	if got := lastAfter(relayModel(Config{}), "/deliver"); got != "deliver not available in this session" {
		t.Errorf("nil deliver: %q", got)
	}
}
