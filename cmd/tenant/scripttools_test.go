package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/script"
)

func TestScriptToolsKeys(t *testing.T) {
	on, off := true, false
	cases := []struct {
		name string
		lc   *launchConfig
		p    *providerConfig
		want bool
	}{
		{"no config", nil, nil, false},
		{"default", &launchConfig{}, &providerConfig{}, false},
		{"install on", &launchConfig{ScriptTools: true}, &providerConfig{}, true},
		{"install on, provider off", &launchConfig{ScriptTools: true}, &providerConfig{ScriptTools: &off}, false},
		{"provider on", &launchConfig{}, &providerConfig{ScriptTools: &on}, true},
	}
	for _, c := range cases {
		if got := scriptToolsOn(c.lc, c.p); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	c := &commonFlags{backend: "echo", lc: &launchConfig{ScriptTools: true}}
	gen, _, err := genProfiles(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(gen) == 0 {
		t.Fatal("no profiles built")
	}
	for _, p := range gen {
		if !p.ScriptTools {
			t.Fatalf("profile %s did not get script_tools from config.json", p.ID)
		}
	}
}

func TestScriptContextReachesTheRelayAndItsCardsSaySo(t *testing.T) {
	posted := false
	relay := func(context.Context, string, string) bool { posted = true; return true }
	broker := func(context.Context, string, string) bool { return false }
	if !originConfirm(broker)(agent.MarkFromScript(withOffsiteConfirm(context.Background(), relay)), "wiki_read", "a look") || !posted {
		t.Fatal("a script's call does not reach its turn's relay")
	}
	fs := &fakeSender{}
	card := newDiscordApprover(fs, nil)
	card.timeout = 200 * time.Millisecond
	card.setChannel("dm1")
	card.Confirm(agent.MarkFromScript(context.Background()), "os_write", "write /tmp/a")
	if cards := fs.cardsAll(); len(cards) != 1 || !strings.Contains(cards[0], "[from a script] write /tmp/a") {
		t.Fatalf("the card for a script's call: %q %q", cards, fs.all())
	}
	im := &fakeApproveSender{}
	imsg := newIMessageApprover(im, opHandle, nil)
	imsg.timeout = 200 * time.Millisecond
	imsg.setChat("chat1")
	imsg.Confirm(agent.MarkFromScript(context.Background()), "os_write", "write /tmp/a")
	if texts := im.texts(); len(texts) == 0 || !strings.Contains(texts[0], "[from a script] write /tmp/a") {
		t.Fatalf("the iMessage prompt for a script's call: %q", texts)
	}
}

func TestToolListSaysWhenTheScriptToolIsGatedOff(t *testing.T) {
	on, off := true, false
	mux := newToolMux()
	mux.Add("script", script.Dispatcher{})
	for _, c := range []struct {
		name          string
		lc            *launchConfig
		enabled, note bool
	}{
		{"no key", &launchConfig{Provider: "a", Providers: map[string]*providerConfig{"a": {}, "b": {}}}, false, true},
		{"install on", &launchConfig{ScriptTools: true, Provider: "a", Providers: map[string]*providerConfig{"a": {}}}, true, false},
		{"install on, the one provider off", &launchConfig{ScriptTools: true, Provider: "a", Providers: map[string]*providerConfig{"a": {ScriptTools: &off}}}, false, true},
		{"this provider on", &launchConfig{Provider: "a", Providers: map[string]*providerConfig{"a": {ScriptTools: &on}, "b": {}}}, true, false},
		{"only another provider on", &launchConfig{Provider: "a", Providers: map[string]*providerConfig{"a": {}, "b": {ScriptTools: &on}}}, true, true},
	} {
		router, err := buildRouter(&commonFlags{backend: "echo", lc: c.lc}, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		tools := composite{shared: mux, local: newToolMux(), router: router, scriptsSomewhere: func() bool { return scriptToolsSomewhere(c.lc) }}
		got := dashTools{tools}.ToolList()
		if len(got) != 1 || got[0].Enabled != c.enabled || (got[0].Note != "") != c.note {
			t.Errorf("%s: %+v, want enabled %v, a note %v", c.name, got, c.enabled, c.note)
		}
	}
}

func TestToolListFollowsProvidersChangedWhileRunning(t *testing.T) {
	on := true
	c := &commonFlags{backend: "echo", cfgDir: t.TempDir(), lc: &launchConfig{Provider: "a", Providers: map[string]*providerConfig{"a": {}, "b": {}}}}
	if err := c.lc.Save(c.cfgDir); err != nil {
		t.Fatal(err)
	}
	router, err := buildRouter(c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	mux := newToolMux()
	mux.Add("script", script.Dispatcher{})
	tools := composite{shared: mux, local: newToolMux(), router: router, scriptsSomewhere: c.scriptsSomewhereNow}
	if got := tools.ToolList(); got[0].Enabled || got[0].Note == "" {
		t.Fatalf("no provider has the key: %+v", got)
	}
	changed, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	changed.Providers["b"].ScriptTools = &on
	if err := changed.Save(c.cfgDir); err != nil {
		t.Fatal(err)
	}
	if got := tools.ToolList(); !got[0].Enabled || got[0].Note == "" {
		t.Errorf("another provider got the key while Tenant runs: %+v", got)
	}
}

func TestToolListSaysWhenRecallIsGatedOff(t *testing.T) {
	small := model.Profile{ID: "small", Role: model.RolePlanner, Backend: "fake", ProviderKind: "anthropic", Endpoint: "http://small", ContextLength: 8192, PlanLoopCeiling: 5}
	big := small
	big.ID, big.ContextLength = "big", 200000
	routed := big
	routed.Role = plannerBigRole
	off := &routeConfig{BigRole: "b"}
	no := false
	shadow, active, assist, one, watched, other := *off, *off, *off, *off, *off, *off
	for _, r := range []*routeConfig{&shadow, &active, &assist, &one, &watched, &other} {
		r.Enabled = true
	}
	watched.Agents, other.Agents = map[string]routeAgentConfig{"main": {Mode: "shadow"}}, map[string]routeAgentConfig{"main": {NeverCloud: &no}}
	active.Mode, assist.Assist, one.Agents = "active", true, map[string]routeAgentConfig{"main": {Mode: "active"}}
	for _, c := range []struct {
		name          string
		profiles      []model.Profile
		route         *routeConfig
		enabled, note bool
	}{
		{"a small context", []model.Profile{small}, nil, false, true},
		{"a large context", []model.Profile{big}, nil, true, false},
		{"a small context, hard turns routed to a large one", []model.Profile{small, routed}, &active, true, true},
		{"a large model on request", []model.Profile{small, routed}, &assist, true, true},
		{"one agent routed", []model.Profile{small, routed}, &one, true, true},
		{"a large model set and routing off", []model.Profile{small, routed}, off, false, true},
		{"routing only watches", []model.Profile{small, routed}, &shadow, false, true},
		{"one agent only watched", []model.Profile{small, routed}, &watched, false, true},
		{"one agent with another setting", []model.Profile{small, routed}, &other, false, true},
	} {
		reg := model.NewEmptyRegistry()
		for _, p := range c.profiles {
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		local := newToolMux()
		local.Add("recall", &recallTool{})
		flags := &commonFlags{cfgDir: t.TempDir(), lc: &launchConfig{Provider: "a", Route: c.route, Providers: map[string]*providerConfig{"a": {}, "b": {Kind: "anthropic"}}}}
		if err := flags.lc.Save(flags.cfgDir); err != nil {
			t.Fatal(err)
		}
		tools := composite{local: local, router: model.NewRouter(reg, slog.New(slog.DiscardHandler)), hardTurnsRouted: flags.hardTurnsRoutedNow}
		got := dashTools{tools}.ToolList()
		if len(got) != 2 {
			t.Fatalf("%s: %+v", c.name, got)
		}
		available := skillToolsAvailable(tools)
		for _, ti := range got {
			if ti.Enabled != c.enabled || strings.Contains(ti.Note, "context is too small") != c.note || available(ti.Name) != c.enabled {
				t.Errorf("%s: %+v, want enabled %v, a note %v", c.name, ti, c.enabled, c.note)
			}
		}
	}
}
