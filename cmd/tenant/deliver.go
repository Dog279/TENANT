package main

// deliver.go is TEN-527: where cron and /goal results go besides the
// activity feed. config.json's "deliver" names the target: "feed" (the
// default) or a channel ("discord", "telegram"). It is read from the file on
// every result, so an edit takes effect at once (D2). The feed always keeps
// its line; a channel that runs and has an operator also gets the result
// through its manager's NotifyOperator. The router is the only caller of
// NotifyOperator for these results, so nothing is sent twice.

import (
	"fmt"

	"slices"
	"strings"
	"sync"

	"tenant/internal/cron"
)

const deliverFeed = "feed"

// deliverRouter fans a result out to the feed and the configured channel.
// It is built before the channels and they join it once they exist: the
// scheduler may report a run in between, which then reaches the feed only.
type deliverRouter struct {
	cfgDir string
	lc     *launchConfig // the process's config, which SetDeliver persists through
	feed   func(string)

	mu       sync.Mutex
	channels map[string]*relayManager
}

func newDeliverRouter(cfgDir string, lc *launchConfig, feed func(string)) *deliverRouter {
	return &deliverRouter{cfgDir: cfgDir, lc: lc, feed: feed, channels: map[string]*relayManager{}}
}

// add makes a channel a target.
func (d *deliverRouter) add(name string, m *relayManager) {
	d.mu.Lock()
	d.channels[name] = m
	d.mu.Unlock()
}

func (d *deliverRouter) channel(name string) *relayManager {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.channels[name]
}

// Deliver is the target config.json names now: "feed" when unset or when
// the file cannot be read.
func (d *deliverRouter) Deliver() string {
	lc, err := loadLaunchConfig(d.cfgDir)
	if err != nil || lc == nil {
		return deliverFeed
	}
	if t := strings.ToLower(strings.TrimSpace(lc.Deliver)); t != "" {
		return t
	}
	return deliverFeed
}

// DeliverTargets are the names SetDeliver takes.
func (d *deliverRouter) DeliverTargets() []string {
	d.mu.Lock()
	out := []string{deliverFeed}
	for name := range d.channels {
		out = append(out, name)
	}
	d.mu.Unlock()
	slices.Sort(out[1:])
	return out
}

// SetDeliver points results at target and saves it. A channel that is off
// or has no operator is refused with the reason: it could not take them.
func (d *deliverRouter) SetDeliver(target string) error {
	t := strings.ToLower(strings.TrimSpace(target))
	if t != deliverFeed {
		m := d.channel(t)
		if m == nil {
			return fmt.Errorf("no target %q (choose %s)", target, strings.Join(d.DeliverTargets(), ", "))
		}
		if err := deliverable(m); err != nil {
			return err
		}
	}
	saved := t
	if t == deliverFeed {
		saved = "" // the default, left out of the file
	}
	if d.lc == nil {
		return fmt.Errorf("deliver: no config.json to save to")
	}
	return persistLaunchConfig(d.cfgDir, d.lc, func(lc *launchConfig) { lc.Deliver = saved })
}

// deliverable says why a channel cannot take results now, nil when it can.
func deliverable(m *relayManager) error {
	running, opSet, _ := m.Status()
	ch := m.kind()
	switch {
	case !running:
		return fmt.Errorf("%s is off: turn it on with %s on first", ch.label, ch.cmd)
	case !opSet:
		return fmt.Errorf("%s has no operator: set one with %s allow <id> first", ch.label, ch.cmd)
	}
	return nil
}

// send writes line to the feed and line plus body to the configured
// channel: a cron run's line and its summary.
func (d *deliverRouter) send(line, body string) {
	d.feed(line)
	text := line
	if body = strings.TrimSpace(body); body != "" {
		text += "\n\n" + body
	}
	d.toChannel(text)
}

// cronRun is the scheduler's notifier: the run line to the feed, and the line
// and the job's summary to the channel. A webhook run's summary stays on this
// machine: the payload may have steered the run to read anything, and a run
// given one sends nothing out (TEN-593).
func (d *deliverRouter) cronRun(line string, rec cron.RunRecord) {
	body := rec.Summary
	if rec.Webhook {
		body = "(a webhook started this run; its result stays on this machine: the Scheduled jobs page has it)"
	}
	d.send(line, body)
}

// toChannel sends text to the configured channel, chunked to its limit,
// off the caller's goroutine (each chunk may wait up to 15 s). A channel
// that cannot take it now leaves a note on the feed, which has the result.
func (d *deliverRouter) toChannel(text string) {
	target := d.Deliver()
	if target == deliverFeed {
		return
	}
	m := d.channel(target)
	if m == nil {
		d.feed("deliver: no channel " + target + "; the result is on the feed only")
		return
	}
	if err := deliverable(m); err != nil {
		d.feed("deliver: " + err.Error() + "; the result is on the feed only")
		return
	}
	go func() {
		for _, c := range chunkMessage(text, m.kind().limit) {
			if err := m.NotifyOperator(c); err != nil {
				d.feed("deliver: " + target + ": " + err.Error())
				return
			}
		}
	}()
}

// addRelays makes both relays deliver targets.
func (d *deliverRouter) addRelays(discordMgr, telegramMgr *relayManager) {
	if d == nil {
		return
	}
	d.add(surfaceDiscord, discordMgr)
	d.add(surfaceTelegram, telegramMgr)
}
