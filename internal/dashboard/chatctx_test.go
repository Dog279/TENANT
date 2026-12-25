package dashboard

import (
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
)

type gateRunner struct {
	clearRunner
	active atomic.Bool
}

func (g *gateRunner) ActiveTurn() (bool, time.Duration) { return g.active.Load(), 0 }

func fullReport() agent.ContextReport {
	return agent.ContextReport{
		Known: true, Exact: true, Limit: 64000, Used: 12345,
		Conversation: 5000, Tools: 4000, System: 1500, Soul: 300, Skills: 700, Facts: 500, Episodes: 345,
		Reply: 8000, Free: 43655, CompactAt: 22000, CompactLeft: 17000,
		Compacted: time.Date(2026, 3, 4, 15, 6, 0, 0, time.Local),
	}
}

func chatPageWith(t *testing.T, run AgentRunner, r agent.ContextReport) string {
	t.Helper()
	s := New(Config{}, run, &fakeTools{}, nil, nil, nil)
	s.SetChat(ChatControl{Context: func() agent.ContextReport { return r }})
	return get(t, s, "/chat").Body.String()
}

func says(t *testing.T, what, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		at := strings.Index(page, w)
		if at < 0 {
			t.Fatalf("%s: %q is missing, or is out of order", what, w)
		}
		page = page[at+len(w):]
	}
}

func saysNot(t *testing.T, what, page string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(page, w) {
			t.Errorf("%s: the page has %q", what, w)
		}
	}
}

const (
	idleShown  = `<span class="ctx-idle" data-show="!$_busy">`
	idleHidden = `<span class="ctx-idle" style="display:none" data-show="!$_busy">`
	heldShown  = `<span class="ctx-held" data-show="$_busy">`
	heldHidden = `<span class="ctx-held" style="display:none" data-show="$_busy">`
	noneSent   = "Nothing has been sent to your main model yet."
)

func TestChatPage_MeterAndPopup(t *testing.T) {
	page := chatPageWith(t, &clearRunner{}, fullReport())
	says(t, "an exact report", page,
		`data-signals:_busy="false"`,
		`id="ctx-meter"`, `popovertarget="ctx-pop"`, `aria-label="Context: 19% used"`, `style="--p:19%">19%</button>`,
		`id="ctx-pop"`, `popover>`, `<div class="ctx-total">12,345 of 64,000 tokens · 19%</div>`,
		`aria-label="Conversation 5,000, Tools 4,000, Instructions 1,500, Personality 300, Skills 700, Facts 500, Past conversations 345, Kept for the answer 8,000, Free 43,655"`,
		`<span class="p-conv" style="flex-grow:5000"></span>`,
		"Conversation</dt><dd>5,000<", "Tools</dt><dd>4,000<", "Instructions</dt><dd>1,500<", "Personality</dt><dd>300<",
		"Skills</dt><dd>700<", "Facts</dt><dd>500<", "Past conversations</dt><dd>345<", "Kept for the answer</dt><dd>8,000<", "Free</dt><dd>43,655<",
		"Compacts itself when the conversation reaches 22,000 · 17,000 to go", "Last compacted Mar 4 15:06",
		`action="/chat/compact"`, ` disabled>Compact</button>`,
		idleShown, `<span class="c-open">New conversation</span>`, `action="/chat/clear"`, "Yes, new conversation",
		heldHidden, ">Close</button>")
	s := New(Config{}, &clearRunner{}, &fakeTools{}, nil, nil, nil)
	s.SetChat(ChatControl{Context: fullReport, Commands: newFakeHost().commands()})
	says(t, "a host that can compact", get(t, s, "/chat").Body.String(),
		`action="/chat/compact"`, `@post('/chat/compact',`, `<button type="submit" class="btn sm" data-attr:disabled="$_busy">Compact</button>`)
	saysNot(t, "an exact report", page, "About 12,345", "Not compacted yet", ">Clear<", "Yes, clear")
}

func TestChatPage_NewConversationNeverSaysForget(t *testing.T) {
	page := chatPageWith(t, &clearRunner{}, fullReport())
	const kept = "This page is emptied and your agent starts a new conversation. It may still recall this one from memory."
	if n := strings.Count(page, kept); n != 2 {
		t.Errorf("the page and the popup say it %d times, want 2", n)
	}
	if strings.Contains(strings.ToLower(page), "forget") {
		t.Error("the Chat page says the agent forgets")
	}
}

func TestChatPage_MeterWithLessToSay(t *testing.T) {
	r := fullReport()
	r.Exact, r.CompactAt, r.CompactLeft, r.Compacted = false, 0, 0, time.Time{}
	page := chatPageWith(t, &clearRunner{}, r)
	says(t, "an estimate", page, "About 12,345 of 64,000 tokens · 19%", "Not compacted yet")
	saysNot(t, "no compaction", page, "Compacts itself", "Last compacted")

	page = chatPageWith(t, &clearRunner{}, agent.ContextReport{})
	says(t, "nothing sent", page, `aria-label="Context" style="--p:0%">Context</button>`, noneSent)
	saysNot(t, "nothing sent", page, "ctx-total", "Not compacted yet")

	r = fullReport()
	r.Limit, r.Free = 0, 0
	page = chatPageWith(t, &clearRunner{}, r)
	says(t, "no window", page, `>Context</button>`, `<div class="ctx-total">12,345 tokens</div>`)

	r = fullReport()
	r.Used = 3
	says(t, "nearly empty", chatPageWith(t, &clearRunner{}, r), ">&lt;1%</button>")
	r.Used = 90000
	says(t, "over the window", chatPageWith(t, &clearRunner{}, r), ">100%</button>")

	page = chatPageWith(t, &chatRunner{}, fullReport())
	says(t, "a runner that cannot clear", page, `<span class="ctx-held"><button type="button" class="btn sm" disabled>New conversation</button>`)
	saysNot(t, "a runner that cannot clear", page, "/chat/clear", "ctx-idle")

	busy := &gateRunner{}
	busy.active.Store(true)
	says(t, "during a task", chatPageWith(t, busy, fullReport()), `data-signals:_busy="true"`, idleHidden, heldShown)

	saysNot(t, "no figures wired", get(t, New(Config{}, &clearRunner{}, &fakeTools{}, nil, nil, nil), "/chat").Body.String(), "ctx-")
}

func TestChatPage_PopupWordsArePlain(t *testing.T) {
	listed := regexp.MustCompile(`<span class="nm">/[a-z]{1,16}</span>`)
	for _, r := range []agent.ContextReport{fullReport(), {}} {
		words := visibleWords(listed.ReplaceAllString(chatPageWith(t, &clearRunner{}, r), ""), false)
		if !strings.Contains(words, "Close") {
			t.Fatal("the popup is not on the page")
		}
		checkPlain(t, "the context popup", words, map[string]bool{})
	}
}

func TestChatStream_TheMeterFollowsTheAgent(t *testing.T) {
	r := fullReport()
	s := New(Config{}, &clearRunner{}, &fakeTools{}, nil, nil, nil)
	s.SetChat(ChatControl{Context: func() agent.ContextReport { return r }})
	cs := newChatStream()
	out := rawTick(s, cs)
	if strings.Count(out, `id="ctx-meter"`) != 1 || strings.Count(out, `id="ctx-body"`) != 1 || !strings.Contains(out, "12,345 of 64,000") {
		t.Errorf("the first tick does not carry the meter and the popup's figures:\n%s", out)
	}
	saysNot(t, "a figures patch", out, "ctx-actions", `id="ctx-pop"`)
	if out := rawTick(s, cs); strings.Contains(out, "ctx-") {
		t.Errorf("the same figures are sent again:\n%s", out)
	}
	r.Used = 23456
	if out := rawTick(s, cs); strings.Count(out, `id="ctx-meter"`) != 1 || !strings.Contains(out, "23,456 of 64,000") {
		t.Errorf("new figures are not sent:\n%s", out)
	}
	s = New(Config{}, &clearRunner{}, &fakeTools{}, nil, nil, nil)
	if out := rawTick(s, newChatStream()); strings.Contains(out, "ctx-") {
		t.Errorf("a meter with nothing wired:\n%s", out)
	}
}

func TestChatStream_BusySignal(t *testing.T) {
	const on, off = "event: datastar-patch-signals\ndata: signals {\"_busy\":true}\n\n", "event: datastar-patch-signals\ndata: signals {\"_busy\":false}\n\n"
	gate := &gateRunner{}
	s := New(Config{}, gate, &fakeTools{}, nil, nil, nil)
	cs := newChatStream()
	step := func(what, want string) {
		t.Helper()
		out := rawTick(s, cs)
		if want == "" && strings.Contains(out, "_busy") || !strings.Contains(out, want) {
			t.Errorf("%s: want %q in:\n%s", what, want, out)
		}
	}
	step("the first tick", off)
	step("still idle", "")
	gate.active.Store(true)
	step("a task elsewhere", on)
	step("still running", "")
	gate.active.Store(false)
	step("after it", off)

	run := newWSFakeRunner()
	s, cs = New(Config{}, run, &fakeTools{}, nil, nil, nil), newChatStream()
	step("before this page's task", off)
	s.coord.send("work", nil, false, true)
	step("this page's task", on)
	close(run.release)
	deadline := time.Now().Add(5 * time.Second)
	for s.turnRunning() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	step("after this page's task", off)
}

func TestEvents_ApprovalsOnlyGetsNoMeter(t *testing.T) {
	s := New(Config{}, &clearRunner{}, &fakeTools{}, nil, nil, nil)
	s.SetChat(ChatControl{Context: fullReport})
	only := openEvents(t, s, "/events?only=approvals")
	all := openEvents(t, s, "/events")
	streamed(t, all, "the meter", func(out string) bool { return strings.Contains(out, `id="ctx-meter"`) }, nil)
	out := streamed(t, only, "the queue", func(out string) bool { return strings.Contains(out, "approval-queue") }, nil)
	time.Sleep(3 * streamEvery)
	if out += only.String(); strings.Contains(out, "ctx-") || strings.Contains(out, "_busy") {
		t.Errorf("the approvals-only stream names the meter:\n%s", out)
	}
}
