package dashboard

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
)

func talk(question, answer string) []working.Message {
	return []working.Message{{Role: "user", Content: question}, {Role: "assistant", Content: answer}}
}

func drawnAs(conv string, msgs []working.Message) string {
	return string(patchElements("#chat-log:not(:has(#conv-"+conv+"))", "inner", chatLog(conv, msgs)))
}

func TestChatSwitchReachesEveryOpenPage(t *testing.T) {
	s, l := liveChatServer()
	l.show("a", talk("first question", "first answer")...)
	one, two := openEvents(t, s, "/events"), openEvents(t, s, "/events")
	only := openEvents(t, s, "/events?only=approvals")
	pages := []*syncResponse{one, two}
	for _, page := range pages {
		streamed(t, page, "the first conversation", func(out string) bool { return strings.Contains(out, "first answer") }, nil)
	}
	streamed(t, only, "the queue", func(out string) bool { return strings.Contains(out, "approval-queue") }, nil)

	opened := talk("second <question>", "second answer")
	l.show("b", opened...)
	want := drawnAs("b", opened)
	if !strings.Contains(want, "data: mode inner\ndata: selector #chat-log:not(:has(#conv-b))\n") ||
		!strings.Contains(want, "second &lt;question&gt;") || !strings.Contains(want, "second answer") {
		t.Fatalf("the patch does not hold the opened conversation:\n%s", want)
	}
	for _, page := range pages {
		streamed(t, page, "the opened conversation", func(out string) bool { return strings.Contains(out, want) }, nil)
	}
	late := openEvents(t, s, "/events")
	streamed(t, late, "the opened conversation to a page opened later", func(out string) bool { return strings.Contains(out, "second answer") }, nil)
	time.Sleep(3 * streamEvery)
	for i, page := range pages {
		out := page.String()
		if n := strings.Count(out, "mode inner"); n != 2 {
			t.Errorf("page %d: the log was drawn %d times, want once as it opened and once for the switch", i, n)
		}
		if strings.Contains(out, "New conversation") {
			t.Errorf("page %d: an opened conversation is announced as a new one:\n%s", i, out)
		}
	}
	if out := late.String(); strings.Count(out, "mode inner") != 1 || strings.Contains(out, "first answer") {
		t.Errorf("the page opened later:\n%s", out)
	}
	if strings.Contains(only.String(), "#chat-log") {
		t.Error("the approvals-only stream touches the chat")
	}
	if page := get(t, s, "/chat").Body.String(); !strings.Contains(page, `<span id="conv-b" hidden></span>`) || !strings.Contains(page, "second answer") {
		t.Error("a page loaded after the switch does not show the opened conversation")
	}
}

func TestChatSwitchAndBack(t *testing.T) {
	s, l := liveChatServer()
	a, b := talk("question a", "answer a"), talk("question b", "answer b")
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	tick := func() string { return string(bytes.Join(s.chatTick(cs, ch), nil)) }
	l.show("start")
	s.openChat(cs, ch, "")
	tick()
	for _, step := range []struct {
		conv string
		msgs []working.Message
	}{{"a", a}, {"b", b}, {"a", a}} {
		l.show(step.conv, step.msgs...)
		if out := tick(); strings.Count(out, "mode inner") != 1 || !strings.Contains(out, drawnAs(step.conv, step.msgs)) {
			t.Errorf("the switch to %s: %s", step.conv, out)
		}
		if out := tick(); out != "" {
			t.Errorf("%s is sent again: %s", step.conv, out)
		}
	}
}

func TestChatSwitchKeepsTheOldConversationsLateEventsOff(t *testing.T) {
	s, l := liveChatServer()
	l.show("a", talk("question a", "answer a")...)
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	send := func(ev agent.Event) string { return string(bytes.Join(s.chatEvent(cs, ch, ev), nil)) }
	send(agent.Event{Kind: agent.EventTurnStart})
	send(agent.Event{Kind: agent.EventThinking})
	ch <- agent.Event{Kind: chatCommandDone, Text: "queued before the switch"}
	l.show("b", talk("question b", "answer b")...)

	if out := send(agent.Event{Kind: agent.EventThought, Text: "late thought"}); !strings.Contains(out, "answer b") || strings.Contains(out, "selector #chat-log:has(") {
		t.Errorf("the switch: %s", out)
	}
	for _, ev := range []agent.Event{
		<-ch,
		{Kind: agent.EventToken, Text: "late"},
		{Kind: agent.EventFinal, Text: "late words"},
		{Kind: agent.EventTurnEnd, Duration: time.Second, Tools: time.Second},
	} {
		if out := send(ev); strings.Contains(out, "#chat-") {
			t.Errorf("%s of the conversation left is drawn on the opened one: %s", ev.Kind, out)
		}
	}
	const onto = "mode append\ndata: selector #chat-log:has(#conv-b)\n"
	if out := send(agent.Event{Kind: chatCommandDone, Text: "Compacted."}); !strings.Contains(out, "Compacted.") || !strings.Contains(out, onto) {
		t.Errorf("a command's result after the switch is dropped: %s", out)
	}
	send(agent.Event{Kind: agent.EventTurnStart})
	if out := send(agent.Event{Kind: agent.EventFinal, Text: "new words"}); !strings.Contains(out, "new words") || !strings.Contains(out, onto) {
		t.Errorf("the opened conversation's next answer: %s", out)
	}
}

func TestChatSwitchWhileAPageWasAway(t *testing.T) {
	s, l := liveChatServer()
	a := talk("question a", "answer a")
	l.show("a", a...)
	mark := chatMark("a", l.transcript())
	same := openEvents(t, s, "/events", mark)
	if out := streamed(t, same, "the sweep", func(out string) bool { return strings.Contains(out, "selector #chat-thinking") }, nil); strings.Contains(out, "mode inner") {
		t.Fatalf("the position does not name what the page has: %s", out)
	}
	l.show("b", talk("question b", "answer b")...)
	back := openEvents(t, s, "/events", mark)
	out := streamed(t, back, "the opened conversation", func(out string) bool { return strings.Contains(out, "answer b") }, nil)
	if !strings.Contains(out, "mode inner\ndata: selector #chat-log\n") || !strings.Contains(out, `<span id="conv-b" hidden></span>`) {
		t.Errorf("a page that was away does not get the whole log: %s", out)
	}
}

func TestChatSwitchSeenAfterATaskRanDrawsItsAnswerOnce(t *testing.T) {
	s, l := liveChatServer()
	l.show("a", talk("question a", "answer a")...)
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	page := ""
	draw := func(ps [][]byte) {
		for _, p := range ps {
			out := string(p)
			if strings.Contains(out, "data: mode inner\n") {
				page = ""
			}
			page += out
		}
	}
	l.show("b", append(talk("question b", "answer b"), talk("go", "whole answer")...)...)
	ch <- agent.Event{Kind: agent.EventTurnStart, Text: "go"}
	ch <- agent.Event{Kind: agent.EventFinal, Text: "whole answer"}
	ch <- agent.Event{Kind: agent.EventTurnEnd}
	draw(s.chatTick(cs, ch))
	for len(ch) > 0 {
		draw(s.chatEvent(cs, ch, <-ch))
	}
	draw(s.chatTick(cs, ch))
	if n := strings.Count(page, "whole answer"); n != 1 {
		t.Errorf("the answer is on the page %d times:\n%s", n, page)
	}
}

func TestChatBusySignalFollowsTheAgent(t *testing.T) {
	p := &pastChat{rows: pastRows(3), entered: make(chan struct{}), release: make(chan struct{})}
	p.turns = make(chan string)
	s := pastServer(p)
	sent := regexp.MustCompile(`(?m)^data: signals \{"_busy":(true|false)\}$`)
	signals := func(out string) (got []string) {
		for _, m := range sent.FindAllStringSubmatch(out, -1) {
			got = append(got, m[1])
		}
		return got
	}
	pages := []*syncResponse{openEvents(t, s, "/events"), openEvents(t, s, "/events")}
	only := openEvents(t, s, "/events?only=approvals")
	const on, off = "true", "false"
	var want []string
	step := func(what, state string) {
		t.Helper()
		want = append(want, state)
		for _, page := range pages {
			streamed(t, page, what, func(out string) bool { return len(signals(out)) >= len(want) }, nil)
		}
		time.Sleep(3 * streamEvery)
		for i, page := range pages {
			if got := signals(page.String()); !slices.Equal(got, want) {
				t.Fatalf("%s, page %d: sent %q, want %q", what, i, got, want)
			}
		}
		if page := get(t, s, "/chat").Body.String(); !strings.Contains(page, `data-signals:_busy="`+state+`"`) {
			t.Errorf("%s: a page loaded now does not start with $_busy %s", what, state)
		}
	}

	step("the first tick", off)
	if got := s.coord.send("work", nil, true, true); got != sendStarted {
		t.Fatalf("send = %v", got)
	}
	step("a task", on)
	<-p.turns
	step("the task's end", off)

	answered := make(chan string, 1)
	go func() { answered <- pressOpen(s, "sess_02", and(here, datastar)).Body.String() }()
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the load did not start")
	}
	step("a conversation that opens", on)
	p.release <- struct{}{}
	if body := <-answered; !strings.Contains(body, chatSessionOpened) {
		t.Fatalf("the open answers:\n%s", body)
	}
	step("the open's end", off)

	streamed(t, only, "the queue", func(out string) bool { return strings.Contains(out, "approval-queue") }, nil)
	if strings.Contains(only.String(), "_busy") {
		t.Errorf("the approvals-only stream names the signal:\n%s", only.String())
	}
}
