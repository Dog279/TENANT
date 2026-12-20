package main

import (
	"context"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/model"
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

func TestScriptCallableToolsAreReadOnlyAndExist(t *testing.T) {
	specs := map[string]model.ToolSpec{}
	add := func(list []model.ToolSpec) {
		for _, s := range list {
			specs[s.Name] = s
		}
	}
	for _, d := range plugins().All() {
		add(d.Tools())
	}
	add((&recallTool{}).Tools())
	add(newMemoryHistoryDispatcher("", nil).Tools())
	add([]model.ToolSpec{skillReadSpec()})
	for _, name := range agent.ScriptCallable() {
		s, ok := specs[name]
		switch {
		case !ok:
			t.Errorf("%s is on the script list but in no default registry", name)
		case s.Gated || s.Outbound:
			t.Errorf("%s is on the script list but is gated (%v) or outbound (%v)", name, s.Gated, s.Outbound)
		}
	}
}

func TestScriptContextPostsNoRelayCard(t *testing.T) {
	posted := false
	relay := func(context.Context, string, string) bool { posted = true; return true }
	brokerAsked := false
	broker := func(context.Context, string, string) bool { brokerAsked = true; return false }
	ctx := agent.MarkFromScript(withOffsiteConfirm(context.Background(), relay))
	if originConfirm(broker)(ctx, "wiki_read", "a look") || posted || !brokerAsked {
		t.Fatalf("a script's context: posted %v, broker %v", posted, brokerAsked)
	}
	if !originConfirm(broker)(withOffsiteConfirm(context.Background(), relay), "wiki_read", "a look") || !posted {
		t.Fatal("a model's context no longer reaches the relay")
	}
	fs := &fakeSender{}
	card := newDiscordApprover(fs, nil)
	card.timeout = 200 * time.Millisecond
	card.setChannel("dm1")
	if card.Confirm(agent.MarkFromScript(context.Background()), "wiki_read", "a look") || len(fs.all()) != 0 || len(fs.cardsAll()) != 0 {
		t.Fatalf("the card approver posted for a script's context: %v %v", fs.all(), fs.cardsAll())
	}
	im := &fakeApproveSender{}
	imsg := newIMessageApprover(im, opHandle, nil)
	imsg.timeout = 200 * time.Millisecond
	imsg.setChat("chat1")
	if imsg.Confirm(agent.MarkFromScript(context.Background()), "wiki_read", "a look") || len(im.texts()) != 0 {
		t.Fatalf("the iMessage approver posted for a script's context: %v", im.texts())
	}
}
