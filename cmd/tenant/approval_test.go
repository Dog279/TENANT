package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/model"
	"tenant/internal/plugins/discord"
	"tenant/internal/plugins/mcpremote"
)

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestCategorize(t *testing.T) {
	cases := map[string]string{
		"os_exec":           catExec,
		"os_exec_dangerous": catDestructive,
		"sql_ddl":           catDestructive,
		"web_transact":      catDestructive,
		"web_interact":      catWeb,
		"gsuite_send":       catSend,
		"imessage_send":     catSend,
		"x_post":            catSend,
		"sensitive_egress":  catEgress,
		"something_unknown": catDestructive,
		"web_click":         catDestructive,
		"jira_write":        catDestructive,
		"github_write":      catDestructive,
		"wiki_save":         catWrite,
		"mcp_add":           catMCP,
	}
	for action, want := range cases {
		if got := categorize(action); got != want {
			t.Errorf("categorize(%q)=%q want %q", action, got, want)
		}
	}
}

func TestBroker_SeedAndLoadModes(t *testing.T) {
	b := newApprovalBroker(testLog())
	seedFromFlags(b, testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).allowExec = true; gsuiteFlagsOf(pf).allowSend = true }))
	modes := b.Modes()
	if modes[catExec] != "allow" || modes[catSend] != "allow" {
		t.Fatal("flags should seed allow")
	}
	if modes[catDestructive] != "ask" {
		t.Fatal("destructive must never be flag-seeded to allow")
	}
	b.LoadModes(map[string]string{"exec": "deny", "web": "allow", "bogus": "allow"}, nil)
	modes = b.Modes()
	if modes[catExec] != "deny" || modes[catWeb] != "allow" {
		t.Fatal("LoadModes should override")
	}
	if _, ok := modes["bogus"]; ok {
		t.Fatal("unknown categories must be ignored")
	}
}

func TestAPluginsRequestBoundIsTheApprovalBound(t *testing.T) {
	if model.MaxAskDetail != approval.MaxDetail {
		t.Fatalf("a plugin offers %d bytes, an approval holds %d", model.MaxAskDetail, approval.MaxDetail)
	}
}

func heldAsk(size int) string {
	const start = `MCP tool "peek" from mcp:desk changed since you accepted it. New description: "`
	return start + strings.Repeat("d", size-len(start)-1) + "!"
}

func TestACardOffersAHeldDefinitionOnlyWhole(t *testing.T) {
	for _, ch := range []*relayChannel{nil, &telegramChannel} {
		fs := &fakeSender{}
		a := newDiscordApprover(fs, nil)
		a.ch, a.timeout = ch, 5*time.Second
		a.setChannel("dm1")
		press := func(id string) { a.tryInteraction(discord.Interaction{CustomID: id, UserID: "op"}) }

		whole, res := heldAsk(chatDetailMax), make(chan bool, 1)
		go func() { res <- a.Confirm(context.Background(), actionMCPChanged, whole) }()
		if !waitSends(fs, 1, time.Second) || !strings.Contains(fs.all()[0], whole) || strings.Contains(fs.all()[0], readItWhole) {
			t.Fatalf("a definition that fits is not shown whole: %q", fs.all())
		}
		press("approve:" + approveNonce(fs, 0))
		if ok, answered := waitBool(res, time.Second); !ok || !answered {
			t.Fatal("a definition that fits could not be approved")
		}

		if d := a.decide(context.Background(), actionMCPChanged, heldAsk(chatDetailMax+1)); d != control.DenyOnce {
			t.Fatalf("a definition that does not fit: %v", d)
		}
		sent := fs.all()
		if len(sent) != 2 || len(fs.buttonsAt(1)) != 0 || strings.Contains(sent[1], "APPROVE-") || !strings.Contains(sent[1], whole[:300]) ||
			!strings.Contains(sent[1], " characters not shown ") || !strings.HasSuffix(sent[1], readItWhole) {
			t.Fatalf("a definition that does not fit is offered, or does not say where to read it: %q", sent)
		}
		press("approve:ABCDEF")
		if e := fs.ephemeralsAll(); len(e) != 1 || !strings.Contains(e[0], readItWhole) {
			t.Errorf("a press on an Approve button: %q", e)
		}
		if a.tryConsume(discord.Inbound{Content: "is it safe to approve?"}) || !a.tryConsume(discord.Inbound{Content: "Approve"}) || a.tryConsume(discord.Inbound{Content: "approve"}) {
			t.Error("want a typed approve answered once, and nothing else taken from the conversation")
		}
		if sent := fs.all(); len(sent) != 3 || sent[2] != "dm1|"+readItWhole {
			t.Errorf("a typed approve was answered %q", sent)
		}

		go func() { res <- a.Confirm(context.Background(), "os_exec", heldAsk(chatDetailMax+1)) }()
		if !waitSends(fs, 4, time.Second) || approveNonce(fs, 1) == "" {
			t.Fatal("another long request is no longer offered")
		}
		press("deny:" + approveNonce(fs, 1))
		<-res
	}
}

func TestATextOffersAHeldDefinitionOnlyWhole(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.timeout = 5 * time.Second
	ap.setChat("chatOP")
	whole, res := heldAsk(chatDetailMax), make(chan bool, 1)
	go func() { res <- ap.Confirm(context.Background(), actionMCPChanged, whole) }()
	nonce := firstPromptNonce(t, ap, s)
	if !strings.Contains(s.texts()[0], whole) || !ap.OnReply("Y "+nonce, opHandle) || !<-res {
		t.Fatalf("a definition that fits is not shown whole and approved: %q", s.texts())
	}
	for _, typed := range []string{"Y " + nonce, "approve"} {
		before := len(s.texts())
		if d := ap.decide(context.Background(), actionMCPChanged, heldAsk(chatDetailMax+1)); d != control.DenyOnce || ap.PendingCount() != 0 {
			t.Fatalf("a definition that does not fit: %v", d)
		}
		if ap.OnReply("is it safe?", opHandle) || !ap.OnReply(typed, opHandle) || ap.OnReply("approve", opHandle) {
			t.Errorf("want %q answered once, and nothing else taken from the conversation", typed)
		}
		sent := s.texts()[before:]
		if len(sent) != 2 || !strings.Contains(sent[0], whole[:300]) || !strings.HasSuffix(sent[0], readItWhole) || strings.Contains(sent[0], "Reply") || sent[1] != "chatOP|"+readItWhole {
			t.Errorf("a definition that does not fit was sent as %q", sent)
		}
	}
}

func TestTheLongestHeldDefinitionNoticeFitsDiscord(t *testing.T) {
	for _, fill := range []string{"x", "`", "\u202e", "😀"} {
		fs := &fakeSender{}
		a := newDiscordApprover(fs, nil)
		a.timeout = 5 * time.Second
		a.setChannel("dm1")
		a.decide(model.WithAskNote(context.Background(), strings.Repeat(fill, 5000)), actionMCPChanged, strings.Repeat(fill, 5000))
		if n := len(utf16.Encode([]rune(strings.Join(fs.all(), "")))) - len("dm1|"); n > discordMsgLimit || n < 0 {
			t.Errorf("filled with %q: %d units", fill, n)
		}
	}
}

func TestHeldToolActionIsTheConnectors(t *testing.T) {
	if actionMCPChanged != mcpremote.HeldAction {
		t.Fatalf("actionMCPChanged = %q, the connector asks under %q", actionMCPChanged, mcpremote.HeldAction)
	}
	if got := categorize(actionMCPChanged); got != catDestructive {
		t.Errorf("categorize(%q) = %q, want %q", actionMCPChanged, got, catDestructive)
	}
	if !approval.IsExplicit(actionMCPChanged) {
		t.Errorf("%q is not explicit-only", actionMCPChanged)
	}
}
