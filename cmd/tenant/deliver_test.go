package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// dmDriver opens "dm-<user>" and runs nothing.
type dmDriver struct{}

func (dmDriver) serve(context.Context, *relay, relayReport) {}
func (dmDriver) openDM(_ context.Context, user string) (string, error) {
	return "dm-" + user, nil
}

// deliverRig is a router over one Telegram-shaped channel whose sends land
// in snd, with config.json in a temp dir.
func deliverRig(t *testing.T, running bool, operator string) (*deliverRouter, *fakeSender, *[]string) {
	t.Helper()
	cfgDir := t.TempDir()
	lc := &launchConfig{}
	if err := lc.Save(cfgDir); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	feed := &[]string{}
	d := newDeliverRouter(cfgDir, lc, func(s string) { mu.Lock(); *feed = append(*feed, s); mu.Unlock() })
	snd := &fakeSender{}
	m := &relayManager{base: context.Background(), ch: &telegramChannel, runner: &fakeRunner{}, drv: dmDriver{}, sender: snd,
		operatorID: operator, start: func(context.Context, string) error { return nil }}
	if running {
		if err := m.Enable(); err != nil {
			t.Fatal(err)
		}
	}
	d.add(surfaceTelegram, m)
	return d, snd, feed
}

func TestDeliver_FeedAndChannelExactlyOnce(t *testing.T) {
	d, snd, feed := deliverRig(t, true, "42")
	if err := d.SetDeliver("Telegram"); err != nil {
		t.Fatal(err)
	}
	if got := d.Deliver(); got != "telegram" {
		t.Fatalf("Deliver() = %q after SetDeliver(telegram)", got)
	}
	d.send(`cron: ran "brief" (12ms)`, "Three meetings today.")
	if !waitSends(snd, 1, 2*time.Second) {
		t.Fatal("nothing reached the channel")
	}
	time.Sleep(50 * time.Millisecond) // a second send would have landed by now
	if got := snd.all(); len(got) != 1 || !strings.Contains(got[0], `ran "brief"`) || !strings.Contains(got[0], "Three meetings today.") {
		t.Errorf("the channel got %q; want the line and the summary, once", got)
	}
	if len(*feed) != 1 || strings.Contains((*feed)[0], "Three meetings") {
		t.Errorf("the feed got %q; want the run line once, without the summary", *feed)
	}
}

func TestDeliver_RefusesAChannelThatCannotTakeIt(t *testing.T) {
	d, _, _ := deliverRig(t, false, "42")
	if err := d.SetDeliver("telegram"); err == nil || !strings.Contains(err.Error(), "/telegram on") {
		t.Errorf("an off channel: %v", err)
	}
	d, _, _ = deliverRig(t, true, "") // listening for /start, nobody to send to
	if err := d.SetDeliver("telegram"); err == nil || !strings.Contains(err.Error(), "no operator") {
		t.Errorf("a channel with no operator: %v", err)
	}
	if err := d.SetDeliver("pager"); err == nil || !strings.Contains(err.Error(), "feed, telegram") {
		t.Errorf("an unknown target: %v", err)
	}
	if err := d.SetDeliver("feed"); err != nil || d.Deliver() != deliverFeed {
		t.Errorf("feed is always a target: %v, %q", err, d.Deliver())
	}
}

func TestDeliver_ReadLiveAndFeedOnlyWhenOff(t *testing.T) {
	d, snd, feed := deliverRig(t, true, "42")
	// An edit to config.json by hand takes effect on the next result.
	if err := persistLaunchConfig(d.cfgDir, &launchConfig{}, func(lc *launchConfig) { lc.Deliver = "telegram" }); err != nil {
		t.Fatal(err)
	}
	d.toChannel("goal met")
	if !waitSends(snd, 1, 2*time.Second) {
		t.Fatal("a hand edit was not read")
	}
	// Turned off since: the result stays on the feed, which says so.
	if err := d.channel(surfaceTelegram).Disable(); err != nil {
		t.Fatal(err)
	}
	d.send("cron: ran", "")
	time.Sleep(50 * time.Millisecond)
	if len(snd.all()) != 1 {
		t.Errorf("an off channel was sent to: %q", snd.all())
	}
	if f := *feed; len(f) != 2 || !strings.Contains(f[1], "feed only") {
		t.Errorf("the feed: %q", f)
	}
}

func TestGoalOutcomeIsDelivered(t *testing.T) {
	var got []string
	gc := &goalControl{condition: "ship the release", turns: 5, maxTurns: 5, deliver: func(s string) { got = append(got, s) }}
	_, _, atCap, err := gc.Judge(context.Background(), "Tagged rc.3.\nDONE")
	if err != nil || !atCap {
		t.Fatalf("Judge = cap %v, %v", atCap, err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "turn cap: ship the release") || !strings.Contains(got[0], "Tagged rc.3.") || strings.Contains(got[0], "DONE") {
		t.Errorf("delivered %q", got)
	}
}
