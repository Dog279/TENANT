package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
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
		tools := composite{shared: mux, local: newToolMux(), router: router, scriptsSomewhere: scriptToolsSomewhere(c.lc)}
		got := dashTools{tools}.ToolList()
		if len(got) != 1 || got[0].Enabled != c.enabled || (got[0].Note != "") != c.note {
			t.Errorf("%s: %+v, want enabled %v, a note %v", c.name, got, c.enabled, c.note)
		}
	}
}
