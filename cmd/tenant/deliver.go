package main

import (
	"fmt"

	"slices"
	"strings"
	"sync"

	"tenant/internal/cron"
)

const deliverFeed = "feed"

type deliverRouter struct {
	cfgDir string
	lc     *launchConfig
	feed   func(string)

	mu       sync.Mutex
	channels map[string]*relayManager
}

func newDeliverRouter(cfgDir string, lc *launchConfig, feed func(string)) *deliverRouter {
	return &deliverRouter{cfgDir: cfgDir, lc: lc, feed: feed, channels: map[string]*relayManager{}}
}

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
		saved = ""
	}
	if d.lc == nil {
		return fmt.Errorf("deliver: no config.json to save to")
	}
	return persistLaunchConfig(d.cfgDir, d.lc, func(lc *launchConfig) { lc.Deliver = saved })
}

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

func (d *deliverRouter) send(line, body string) {
	d.feed(line)
	text := line
	if body = strings.TrimSpace(body); body != "" {
		text += "\n\n" + body
	}
	d.toChannel(text)
}

func (d *deliverRouter) cronRun(line string, rec cron.RunRecord) {
	body := rec.Summary
	if rec.Webhook {
		body = "(a webhook started this run; its result stays on this machine: the Scheduled jobs page has it)"
	}
	d.send(line, body)
}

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

func (d *deliverRouter) addRelays(discordMgr, telegramMgr *relayManager) {
	if d == nil {
		return
	}
	d.add(surfaceDiscord, discordMgr)
	d.add(surfaceTelegram, telegramMgr)
}
