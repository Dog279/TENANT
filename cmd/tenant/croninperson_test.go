package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
)

func TestAPowerGoesToTheJobThePopupShowed(t *testing.T) {
	f := wiredLab(t)
	web := f.machine("web1", false)
	const agents = "AGENT TEXT"
	setup := func(t *testing.T, edit string) (l *cronSetLab, a dashCron, seen string) {
		l = newCronSetLab(t, croneng.JobDef{ID: "j1"})
		l.m.setups.cfgDir = l.dir
		cronAgentOpen(l)
		call, _ := cronToolsOn(l, control.DenyOnce)
		a, seen = dashCron{l.m}, l.shown("j1")
		if out := call(operatorCtx(), "cron_edit", `{"id":"j1",`+edit+`}`); !strings.HasPrefix(out, "changed") {
			t.Fatalf("the agent's edit: %s", out)
		}
		l.ev.clear()
		return l, a, seen
	}
	gives := map[string]func(a dashCron, seen string) error{
		"sandbox": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeySandbox, "allow", seen)
		},
		"computer": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyComputer, "allow", seen)
		},
		"starts": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyStarts, "allow", seen)
		},
		"make changes": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyChanges, "allow", seen)
		},
		"irreversible": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyIrreversible, "allow", seen)
		},
		"improvement": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyImprove, "allow", seen)
		},
		"data": func(a dashCron, seen string) error {
			return a.SetPermission("j1", dashboard.CronKeyData, "external", seen)
		},
		"a machine":     func(a dashCron, seen string) error { return a.SetFleet("j1", []string{web.id}, seen) },
		"one default":   func(a dashCron, seen string) error { return a.UseDefault("j1", dashboard.CronKeyChanges, seen) },
		"every default": func(a dashCron, seen string) error { return a.UseDefault("j1", "", seen) },
		"an edit": func(a dashCron, seen string) error {
			return a.Edit("j1", seen, dashboard.CronJobEdit{Name: words("mail")})
		},
	}
	for name, give := range gives {
		t.Run(name, func(t *testing.T) {
			l, a, seen := setup(t, `"prompt":"`+agents+`"`)
			before := l.file()
			for _, stale := range []string{seen, ""} {
				if err := give(a, stale); !errors.Is(err, dashboard.ErrCronMoved) {
					t.Errorf("shown as %q: %v, want it refused", stale, err)
				}
			}
			wantSame(t, "config.json after the refusals", l.file(), before)
			l.records()
			if err := give(a, l.shown("j1")); err != nil {
				t.Errorf("once the popup shows the job as it is: %v", err)
			}
		})
	}
	for _, edit := range []string{`"spec":"@hourly"`, `"tz":"UTC"`, `"name":"mail"`, `"exec":true`} {
		_, a, seen := setup(t, edit)
		if err := gives["sandbox"](a, seen); !errors.Is(err, dashboard.ErrCronMoved) {
			t.Errorf("after the agent's %s: %v, want it refused", edit, err)
		}
	}
}

func TestTakingAwayIsNeverHeldUp(t *testing.T) {
	f := wiredLab(t)
	web, build := f.machine("web1", false), f.machine("build1", false)
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Exec: true, Outside: true, Fleet: []string{web.id, build.id}, Permissions: cronBothPowers, Improve: "allow", Data: "external"})
	l.m.setups.cfgDir = l.dir
	a := dashCron{l.m}
	for key, mode := range map[string]string{dashboard.CronKeyImprove: "off", dashboard.CronKeyData: "internal"} {
		if err := a.SetPermission("j1", key, mode, "an older page"); err != nil {
			t.Errorf("%s %s: %v", key, mode, err)
		}
	}
	for _, key := range []string{dashboard.CronKeySandbox, dashboard.CronKeyComputer, dashboard.CronKeyStarts, dashboard.CronKeyChanges, dashboard.CronKeyRun} {
		if err := a.SetPermission("j1", key, "deny", "an older popup"); err != nil {
			t.Errorf("%s denied: %v", key, err)
		}
	}
	for _, left := range [][]string{{web.id}, nil} {
		if err := a.SetFleet("j1", left, "an older popup"); err != nil {
			t.Errorf("the machines cut to %v: %v", left, err)
		}
	}
	if j, _ := l.m.job("j1"); len(j.Held()) != 0 || j.Exec || len(j.Fleet) != 0 || j.Modes[catExec] != croneng.ModeDeny {
		t.Errorf("the job still has %+v", j.JobDef)
	}
	was := l.shown("j1")
	if err := a.SetEnabled("j1", false, false); err != nil || l.shown("j1") != was {
		t.Errorf("turning a job off makes its popup out of date: %v", err)
	}
}

func TestTheKeyAloneNeverStartsAHeldJob(t *testing.T) {
	ran := make(chan string, 8)
	runner := func(_ context.Context, j croneng.Job) (string, string, error) {
		ran <- j.ID
		return "", "", nil
	}
	job := func(id string, on bool, d croneng.JobDef) croneng.JobDef {
		d.ID, d.Spec, d.Prompt, d.Enabled = id, "@daily", "write the report", on
		return d
	}
	engine := croneng.NewEngine([]croneng.JobDef{
		job("sandbox", true, croneng.JobDef{Permissions: map[string]string{catSandbox: croneng.ModeAllow}}),
		job("computer", true, croneng.JobDef{Exec: true, Permissions: map[string]string{catComputer: croneng.ModeAllow}}),
		job("outside", true, croneng.JobDef{Kind: croneng.KindShell, Outside: true}),
		job("off", false, croneng.JobDef{Outside: true}),
		job("plain", true, croneng.JobDef{}),
	}, runner, nil)
	m := newCronManager(context.Background(), engine, &execGate{}, nil)
	srv := dashboard.New(dashboard.Config{}, nil, nil, nil, nil, nil)
	srv.SetCron(dashCron{m})
	post := func(path, form string) int {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		return rec.Code
	}
	for _, id := range []string{"sandbox", "computer", "outside", "off"} {
		job := url.Values{"job": {id}, "enabled": {"true"}}.Encode()
		for path, form := range map[string]string{"/cron/run": job, "/cron/enable": job, "/api/cron/" + id + "/run": "", "/api/cron/" + id + "/run?": "payload"} {
			if code := post(path, form); code != http.StatusForbidden {
				t.Errorf("%s %s with the key alone: %d, want 403", path, id, code)
			}
		}
	}
	if j, _ := m.job("off"); j.Enabled || len(ran) != 0 || len(engine.History()) != 0 {
		t.Errorf("a refused call turned the job on (%v) or ran one: %+v", j.Enabled, engine.History())
	}
	if code := post("/api/cron/plain/run", ""); code != http.StatusAccepted || <-ran != "plain" {
		t.Errorf("a job without a power: %d", code)
	}
	for i, start := range []func() error{
		func() error { return dashCron{m}.RunNow("sandbox", true) },
		func() error { return tuiCron{m}.RunNow("sandbox") },
	} {
		if err := start(); err != nil || <-ran != "sandbox" {
			t.Errorf("the operator's own start %d: %v", i, err)
		}
	}
	if _, on, err := (tuiCron{m}).SetEnabled("off", true); err != nil || !on {
		t.Errorf("/cron on: %v %v", on, err)
	}
}

func TestAPowerGivenWhileAScriptsRunWaitsStopsThatRun(t *testing.T) {
	for _, name := range []string{"run now", "webhook"} {
		t.Run(name, func(t *testing.T) {
			running, release, queued := make(chan string, 2), make(chan struct{}), make(chan bool, 4)
			engine := croneng.NewEngine([]croneng.JobDef{
				{ID: "first", Spec: "@daily", Prompt: "x", Enabled: true}, {ID: "j1", Spec: "@daily", Prompt: "x", Enabled: true},
			}, func(_ context.Context, j croneng.Job) (string, string, error) {
				running <- j.ID
				<-release
				return "", "", nil
			}, nil)
			m := newCronManager(context.Background(), engine, &execGate{}, nil)
			if err := m.runAsync("first"); err != nil {
				t.Fatal(err)
			}
			<-running
			if name == "webhook" {
				if err := (dashCron{m}).Trigger("j1", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				tell := func(croneng.Job) error { queued <- true; return nil }
				if err := m.runAsync("j1", append(cronStartChecks(false), tell)...); err != nil {
					t.Fatal(err)
				}
				<-queued
				<-queued
			}
			if err := m.setPerm("j1", cronPermStarts, []string{cronOutside}, surfaceTUI); err != nil {
				t.Fatal(err)
			}
			close(release)
			eventually(t, "the waiting run ends", func() bool {
				_, waits := m.hooked.Load("j1")
				return !waits && (name == "webhook" || len(engine.History()) == 2)
			})
			for _, r := range engine.History() {
				if r.JobID == "j1" && r.Err != dashboard.ErrCronInPerson.Error() {
					t.Errorf("the run that waited: %+v, want it refused", r)
				}
			}
			if len(running) != 0 {
				t.Error("the job ran with a power its starter could not give")
			}
		})
	}
}

func TestTheReplyShowsWhatGotThePower(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1"})
	if _, err := (tuiCron{l.m}).CronEdit("j1", "prompt", "read\nthe \x1b[2Jmail "+strings.Repeat("x", 9000-1000)+" END"); err != nil {
		t.Fatal(err)
	}
	got, err := tuiCron{l.m}.CronPerms([]string{"job", "j1", "set", "sandbox", "allow"})
	text, ok := strings.CutPrefix(got, "cron: j1 sandbox allow (its own)\n  the job: read the ")
	if err != nil || !ok || strings.ContainsAny(text, "\n\x1b") || !strings.HasSuffix(text, " END") || len([]rune(text)) > maxCronPermText+20 {
		t.Errorf("%v %q", err, got)
	}
}
