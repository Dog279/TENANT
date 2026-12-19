package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/logs/alerts"
	"tenant/internal/logs/store"
	"tenant/internal/plugins/imessage"
)

var alertCron atomic.Pointer[func(name, prompt string)]

func setAlertCron(base context.Context, engine *croneng.Engine) {
	fn := func(name, prompt string) {
		go engine.RunOnce(base, croneng.JobDef{Name: name, Prompt: prompt, Enabled: true})
	}
	alertCron.Store(&fn)
}

func alertEvaluator(cfgDir string, st *store.Store, notify func(string)) *alerts.Evaluator {
	return &alerts.Evaluator{
		Store:  st,
		Notify: notify,
		Specs: func() []alerts.Spec {
			lc, err := loadLaunchConfig(cfgDir)
			if err != nil || lc == nil {
				return nil
			}
			return alertSpecs(lc.Logs.Alerts)
		},
		Act: func(ctx context.Context, a alerts.Alert) error {
			if a.Action == alerts.Investigate {
				return investigateAlert(ctx, cfgDir, st, a, notify)
			}
			return sendAlert(ctx, cfgDir, a)
		},
	}
}

func alertSpecs(rules []config.AlertRule) []alerts.Spec {
	out := make([]alerts.Spec, len(rules))
	for i, r := range rules {
		out[i] = alerts.Spec{Name: r.Name, Filter: r.Filter, Count: r.Threshold.Count, Window: r.Threshold.Window,
			Action: r.Action.Kind, Target: r.Action.Target, Throttle: r.Throttle, Disabled: r.Disabled}
	}
	return out
}

func sendAlert(ctx context.Context, cfgDir string, a alerts.Alert) error {
	lc, _ := loadLaunchConfig(cfgDir)
	link := alerts.Link(dashboardBase(lc), a.Seq)
	switch a.Action {
	case alerts.Discord:
		dm := witnessDM.Load()
		if dm == nil {
			return errors.New("no Discord relay runs in this process")
		}
		return (*dm)(a.Text(link))
	case alerts.IMessage:
		var op string
		if lc != nil {
			op = strings.TrimSpace(lc.IMessage.Operator)
		}
		if op == "" {
			return errors.New("imessage.operator is not set")
		}
		nat, err := imessage.OpenNative(imessage.NativeConfig{})
		if err != nil {
			return err
		}
		defer nat.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, err = nat.NewChat(ctx, op, a.Text(link))
		return err
	case alerts.Cron:
		run := alertCron.Load()
		if run == nil {
			return errors.New("no cron scheduler runs in this process")
		}
		(*run)("alert "+a.Rule, a.Target+"\n\n"+a.Facts(link))
		return nil
	}
	return fmt.Errorf("unknown action %q", a.Action)
}

func dashboardBase(lc *launchConfig) string {
	base := attachBaseURL("", lc)
	if lc != nil && lc.Dashboard.TLSCert != "" {
		base = "https://" + strings.TrimPrefix(base, "http://")
	}
	return base
}
