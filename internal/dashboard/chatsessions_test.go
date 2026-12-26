package dashboard

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
)

type pastChat struct {
	liveChat
	rows    []ChatSession
	err     error
	renamed []string
	running atomic.Bool

	renameErr error

	loads    []string
	unmarked int
	loadErr  error
	same     bool
	entered  chan struct{}
	release  chan struct{}
}

func (p *pastChat) loaded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.loads)
}

func (p *pastChat) LoadSession(ctx context.Context, id string) (agent.LoadedSession, error) {
	p.mu.Lock()
	p.loads = append(p.loads, id)
	n := len(p.loads)
	if !agent.FromOperator(ctx) {
		p.unmarked++
	}
	p.mu.Unlock()
	if p.entered != nil {
		p.entered <- struct{}{}
		select {
		case <-p.release:
		case <-ctx.Done():
			return agent.LoadedSession{}, fmt.Errorf("session %s can't be read: %w", id, ctx.Err())
		}
	}
	if p.loadErr != nil || p.same {
		return agent.LoadedSession{SessionID: id, Current: p.same}, p.loadErr
	}
	p.show(fmt.Sprintf("open%d", n), talk("question of "+id, "answer of "+id)...)
	return agent.LoadedSession{SessionID: id, Messages: 2}, nil
}

func (p *pastChat) Sessions() ([]ChatSession, error) { return p.rows, p.err }

func (p *pastChat) Rename(id, title string) error {
	p.renamed = append(p.renamed, id+"|"+title)
	if p.renameErr != nil {
		return p.renameErr
	}
	for i := range p.rows {
		if p.rows[i].ID == id {
			p.rows[i].Title = title
		}
	}
	return nil
}

func (p *pastChat) ActiveTurn() (bool, time.Duration) { return p.running.Load(), 0 }

var pastUsed = time.Date(2026, 12, 22, 21, 14, 0, 0, time.Local)

func pastRows(n int) []ChatSession {
	rows := make([]ChatSession, n)
	for i := range rows {
		rows[i] = ChatSession{ID: fmt.Sprintf("sess_%02d", i), Title: longName(i) + " " + longURL(i), Used: pastUsed.Add(-time.Duration(i) * time.Hour), Messages: 42 + i, Tokens: 18_000, Current: i == 1}
	}
	return rows
}

func init() {
	harnessFakes = append(harnessFakes, func(s *Server, mode fakeMode) {
		p := &pastChat{rows: pastRows(chatSessionsShown + 1)}
		if mode == failing {
			p.rows, p.err = nil, errors.New(rawStoreClosed)
		}
		s.SetChatSessions(p)
	})
	harnessPages = append(harnessPages, "/chat?sessions=1")
}

func pastServer(p *pastChat) *Server {
	s := withSession(New(Config{}, p, &fakeTools{}, nil, agent.NewBroker(0), nil))
	s.SetTranscript(p.transcript)
	s.SetChatSessions(p)
	return s
}

func picker(t *testing.T, s *Server, set func(*http.Request)) string {
	t.Helper()
	rec := sendForm(s.Handler(), http.MethodGet, "/chat?sessions=1", nil, set)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /chat?sessions=1 = %d:\n%s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func rowsOf(page string) []string { return strings.Split(page, `<div class="row sess-row"`)[1:] }

const (
	closedPicker = `<div id="chat-sessions"></div>`
	pickerOpener = `href="/chat?sessions=1"`
)

func TestChatSessions_OnlyForASignedInBrowser(t *testing.T) {
	p := &pastChat{rows: pastRows(3)}
	s := pastServer(p)
	off := pastServer(p)
	off.SetChatSessions(nil)
	for name, body := range map[string]string{"no control": picker(t, off, signedIn), "no cookie": picker(t, s, nil)} {
		if strings.Contains(body, pickerOpener) || !strings.Contains(body, closedPicker) || !strings.Contains(body, `id="chat-log"`) || strings.Contains(body, "sess_00") {
			t.Errorf("%s: want the plain Chat page:\n%s", name, body)
		}
	}
	body := sendForm(s.Handler(), http.MethodGet, "/chat", nil, signedIn).Body.String()
	if !strings.Contains(body, pickerOpener) || !strings.Contains(body, closedPicker) {
		t.Errorf("signed in: want the button and a closed popup:\n%s", body)
	}
}

func TestChatSessions_States(t *testing.T) {
	c := installCapture(t)
	if body := picker(t, pastServer(&pastChat{}), signedIn); !strings.Contains(body, `<div class="empty">No earlier conversations yet.</div>`) || !strings.Contains(body, `data-show="$_opening">Opening</span>`) {
		t.Errorf("empty:\n%s", body)
	}
	body := picker(t, pastServer(&pastChat{err: errors.New(rawStoreClosed)}), signedIn)
	if !strings.Contains(body, `<div class="banner err" role="alert">`+htmlText(chatSessionsUnread)+`</div>`) || strings.Contains(body, rawStoreClosed) || strings.Contains(body, "No earlier conversations") {
		t.Errorf("a failing list:\n%s", body)
	}
	if !c.has("2201 ", "action=chat sessions list", rawStoreClosed) {
		t.Errorf("the reason isn't in the log: %q", c.lines())
	}

	p := &pastChat{rows: pastRows(chatSessionsShown + 1)}
	p.rows[2].Title, p.rows[2].Messages, p.rows[2].Tokens = " \n", 1, 0
	s := pastServer(p)
	rows := rowsOf(picker(t, s, signedIn))
	if len(rows) != chatSessionsShown {
		t.Fatalf("%d rows, want %d", len(rows), chatSessionsShown)
	}
	for i, row := range rows {
		open := i == 1
		for _, mark := range []string{` aria-current="true"`, `<span class="on-tag">open</span>`, `class="sess-pick" disabled`} {
			if strings.Contains(row, mark) != open {
				t.Errorf("row %d (open %v) and %q:\n%s", i, open, mark, row)
			}
		}
		if strings.Contains(row, `data-attr:disabled="$_busy || $_opening"`) == open {
			t.Errorf("row %d (open %v): only a row that can be opened follows the page's signals:\n%s", i, open, row)
		}
	}
	if !strings.Contains(rows[0], `<span class="dim">2026-12-22 21:14 · 42 messages · about 18K tokens to continue</span>`) {
		t.Errorf("the second line:\n%s", rows[0])
	}
	if !strings.Contains(rows[2], `<span class="nm">Conversation of 2026-12-22 19:14</span>`) || !strings.Contains(rows[2], `<span class="dim">2026-12-22 19:14 · 1 message</span>`) {
		t.Errorf("a row with no title and no size:\n%s", rows[2])
	}
	p.running.Store(true)
	for i, row := range rowsOf(picker(t, s, signedIn)) {
		if !strings.Contains(row, `class="sess-pick" disabled`) {
			t.Errorf("row %d can be pressed during a task:\n%s", i, row)
		}
	}
}

func TestChatSessions_PopupAnswersInPlace(t *testing.T) {
	s := pastServer(&pastChat{rows: pastRows(3)})
	body := picker(t, s, func(r *http.Request) { signedIn(r); datastar(r) })
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 3 || strings.Contains(body, "<html") {
		t.Errorf("%d patches, want 3 and no page:\n%s", n, body)
	}
	for _, want := range []string{`id="toast"`, `id="ui-status"`, `<div id="chat-sessions">`, "sess_02"} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer lacks %q:\n%s", want, body)
		}
	}
	if body := picker(t, s, datastar); !strings.Contains(body, closedPicker) || strings.Contains(body, "sess_0") || strings.Contains(body, "<html") {
		t.Errorf("not signed in:\n%s", body)
	}
}

func TestChatSessions_PopupPassesThePageSweeps(t *testing.T) {
	for _, mode := range []fakeMode{populated, failing} {
		body := picker(t, withSession(harnessServer(t, Config{}, mode, nil)), signedIn)
		if !strings.Contains(body, `id="chat-sessions-head"`) {
			t.Fatalf("mode %v: the popup isn't open:\n%s", mode, body)
		}
		checkPlain(t, "the Conversations popup", visibleWords(body, false), map[string]bool{})
		if strings.Contains(body, ` name="id"`) || strings.Contains(body, rawStoreClosed) {
			t.Errorf("mode %v: a field named id, or the raw error:\n%s", mode, body)
		}
	}
	s := withSession(harnessServer(t, Config{}, populated, nil))
	poison(reflect.ValueOf(&s.chats).Elem(), injection, map[uintptr]bool{})
	body := picker(t, s, signedIn)
	if strings.Count(html.UnescapeString(body), injection) < 2*chatSessionsShown {
		t.Fatalf("the popup doesn't show the injected ids and titles:\n%s", body)
	}
	if bad := injectedExprs(body); len(bad) > 0 {
		t.Errorf("a Datastar expression holds the injection: %q", bad)
	}
}

const sessionOpen = "/chat/sessions/open"

func pressOpen(s *Server, id string, set func(*http.Request)) *httptest.ResponseRecorder {
	return sendForm(s.Handler(), http.MethodPost, sessionOpen, url.Values{"session": {id}}, set)
}

func TestChatSessionOpen(t *testing.T) {
	p := &pastChat{rows: pastRows(chatSessionsShown + 1)}
	s := pastServer(p)
	dropped := 0
	s.SetChat(ChatControl{Drop: func() { dropped++ }})
	p.show("before", talk("old question", "old answer")...)
	body := pressOpen(s, "sess_02", and(here, datastar)).Body.String()
	for _, want := range []string{chatSessionOpened, "data: elements " + closedPicker, drawnAs("open1", p.transcript())} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer lacks %q:\n%s", want, body)
		}
	}
	if !strings.Contains(body, "answer of sess_02") || strings.Contains(body, "old answer") {
		t.Errorf("not the opened conversation's messages:\n%s", body)
	}
	if got := p.loaded(); !slices.Equal(got, []string{"sess_02"}) || p.unmarked != 0 || dropped != 1 {
		t.Errorf("loads %q, %d without the operator's mark, waiting pictures dropped %d times", got, p.unmarked, dropped)
	}

	rec := pressOpen(s, "sess_03", here)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("a plain post = %d", rec.Code)
	}
	page := sendForm(s.Handler(), http.MethodGet, rec.Header().Get("Location"), nil, here).Body.String()
	if !strings.Contains(page, `<div class="banner ok" role="status">`+chatSessionOpened+`</div>`) || !strings.Contains(page, "answer of sess_03") {
		t.Errorf("the page a plain post lands on:\n%s", page)
	}
}

func TestChatSessionOpen_Refusals(t *testing.T) {
	const secret = "/data/archive/2026-12/sess_02.jsonl"
	noLoader := func(p *pastChat) *Server {
		s := withSession(New(Config{}, &chatRunner{}, &fakeTools{}, nil, nil, nil))
		s.SetChatSessions(p)
		return s
	}
	for _, tc := range []struct {
		name, id, want string
		set            func(*pastChat)
		server         func(*pastChat) *Server
		calls          int
		ok, logged     bool
	}{
		{name: "no id", want: chatSessionGone},
		{name: "an unknown id", id: "../sess_02", want: chatSessionGone},
		{name: "an id over 128 bytes", id: strings.Repeat("s", 129), want: chatSessionGone, set: func(p *pastChat) { p.rows[2].ID = strings.Repeat("s", 129) }},
		{name: "the 31st", id: "sess_30", want: chatSessionGone},
		{name: "a list that can't be read", id: "sess_02", want: chatSessionsUnread, logged: true, set: func(p *pastChat) { p.err = errors.New("open " + secret) }},
		{name: "the open row", id: "sess_01", want: chatSessionIsOpen, ok: true},
		{name: "opened meanwhile", id: "sess_02", want: chatSessionIsOpen, ok: true, calls: 1, set: func(p *pastChat) { p.same = true }},
		{name: "a task", id: "sess_02", want: chatSessionBusy, set: func(p *pastChat) { p.running.Store(true) }},
		{name: "busy at the agent", id: "sess_02", want: chatSessionBusyNow, calls: 1, set: func(p *pastChat) { p.loadErr = agent.ErrSessionBusy }},
		{name: "gone at the agent", id: "sess_02", want: chatSessionGone, calls: 1, set: func(p *pastChat) { p.loadErr = agent.ErrSessionNotFound }},
		{name: "too slow", id: "sess_02", want: chatSessionSlow, calls: 1, logged: true, set: func(p *pastChat) { p.loadErr = fmt.Errorf("open %s: %w", secret, context.DeadlineExceeded) }},
		{name: "a read error", id: "sess_02", want: chatSessionFailed, calls: 1, logged: true, set: func(p *pastChat) { p.loadErr = errors.New("open " + secret + ": denied") }},
		{name: "a runner that can't load", id: "sess_02", want: chatSessionsOff, server: noLoader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := installCapture(t)
			p := &pastChat{rows: pastRows(chatSessionsShown + 1)}
			if tc.set != nil {
				tc.set(p)
			}
			if tc.server == nil {
				tc.server = pastServer
			}
			s := tc.server(p)
			dropped := false
			s.SetChat(ChatControl{Drop: func() { dropped = true }})
			body := pressOpen(s, tc.id, and(here, datastar)).Body.String()
			if !strings.Contains(body, htmlText(tc.want)) || strings.Contains(body, chatSessionOpened) {
				t.Errorf("want %q:\n%s", tc.want, body)
			}
			if strings.Contains(body, closedPicker) != tc.ok || strings.Contains(body, "#chat-log") != tc.ok {
				t.Errorf("the popup closes and the log is drawn only when nothing is wrong (%v):\n%s", tc.ok, body)
			}
			if got := p.loaded(); len(got) != tc.calls || dropped {
				t.Errorf("loads %q, want %d; waiting pictures dropped: %v", got, tc.calls, dropped)
			}
			if strings.Contains(body, secret) {
				t.Errorf("the page shows a file's path:\n%s", body)
			}
			if c.has("2201 ", secret) != tc.logged {
				t.Errorf("logged %v, want %v: %q", !tc.logged, tc.logged, c.lines())
			}
		})
	}
	off := withSession(New(Config{}, &pastChat{}, &fakeTools{}, nil, nil, nil))
	if body := pressOpen(off, "sess_02", and(here, datastar)).Body.String(); !strings.Contains(body, htmlText(chatSessionsOff)) {
		t.Errorf("no control:\n%s", body)
	}
}

func TestChatSessionOpen_NotDuringThisPagesTask(t *testing.T) {
	p := &pastChat{rows: pastRows(3)}
	p.turns = make(chan string)
	s := pastServer(p)
	if got := s.coord.send("work", nil, true, true); got != sendStarted {
		t.Fatalf("send = %v", got)
	}
	if body := pressOpen(s, "sess_02", and(here, datastar)).Body.String(); !strings.Contains(body, htmlText(chatSessionBusy)) || len(p.loaded()) != 0 {
		t.Errorf("loads %q:\n%s", p.loaded(), body)
	}
	if s.coord.hold(func() {}) {
		t.Error("the chat is held while a task runs")
	}
	<-p.turns
}

func TestChatSessionOpen_HoldsTheChatWhileItOpens(t *testing.T) {
	p := &pastChat{rows: pastRows(4), entered: make(chan struct{}), release: make(chan struct{})}
	p.turns, p.idle = make(chan string, 8), true
	s := pastServer(p)
	images := 0
	s.SetChat(ChatControl{Commands: cmdreg.ChatHost{Image: func(context.Context, string) (string, bool) { images++; return "attached", true }}})
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return sendForm(s.Handler(), http.MethodPost, path, form, and(here, datastar))
	}
	send := func(text string) string { return post("/chat/send", url.Values{"text": {text}}).Body.String() }
	open := func() <-chan string {
		t.Helper()
		done := make(chan string, 1)
		go func() { done <- pressOpen(s, "sess_02", and(here, datastar)).Body.String() }()
		select {
		case <-p.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the load did not start")
		}
		return done
	}
	answers := func(done <-chan string, want string) {
		t.Helper()
		select {
		case body := <-done:
			if !strings.Contains(body, want) || strings.Contains(body, "opening a conversation") {
				t.Errorf("the open answers, want %q and no status of an open:\n%s", want, body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the open did not answer")
		}
	}
	takesMessages := func(after string) {
		t.Helper()
		if body := send("after " + after); !strings.Contains(body, clearChatBox) {
			t.Errorf("after %s, a message is refused:\n%s", after, body)
		}
		select {
		case <-p.turns:
		case <-time.After(5 * time.Second):
			t.Fatalf("after %s, no task starts", after)
		}
		for deadline := time.Now().Add(5 * time.Second); s.turnRunning() && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
	}

	done := open()
	if body := send("for the one on screen"); !strings.Contains(body, htmlText(notSent(sendBusy))) || strings.Contains(body, clearChatBox) {
		t.Errorf("a message while it opens:\n%s", body)
	}
	if body := send("/image /tmp/a.png"); !strings.Contains(body, chatImageOpening) || strings.Contains(body, clearChatBox) || images != 0 {
		t.Errorf("a picture while it opens (%d attached):\n%s", images, body)
	}
	if body := post("/chat/clear", url.Values{"confirm": {"yes"}}).Body.String(); !strings.Contains(body, "Not started: ") || p.cleared != 0 {
		t.Errorf("New conversation while it opens, cleared %d:\n%s", p.cleared, body)
	}
	if rec := post("/chat/interject", url.Values{"text": {"also"}}); rec.Code != http.StatusConflict || len(s.coord.waiting()) != 0 {
		t.Errorf("an added message while it opens = %d, waiting %q", rec.Code, s.coord.waiting())
	}
	if body := pressOpen(s, "sess_03", and(here, datastar)).Body.String(); !strings.Contains(body, htmlText(chatSessionBusy)) || len(p.loaded()) != 1 {
		t.Errorf("a second open, loads %q:\n%s", p.loaded(), body)
	}
	if status := get(t, s, "/ui/status").Body.String(); !strings.Contains(status, "Your agent is opening a conversation") || !strings.Contains(status, `action="/chat/stop"`) {
		t.Errorf("the status:\n%s", status)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	conn := wsDial(t, ts)
	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "from the socket"})
	if ev := readClientEvent(t, conn); ev.Kind != "notice" || ev.Text != "a turn is already running" {
		t.Errorf("the socket's message while it opens: %+v", ev)
	}
	post("/chat/stop", nil)
	answers(done, chatSessionStopped)
	if len(p.turns) != 0 {
		t.Errorf("a task ran while the conversation opened: %q", <-p.turns)
	}
	takesMessages("a stop")

	done = open()
	p.release <- struct{}{}
	answers(done, chatSessionOpened)
	takesMessages("an open")

	p.loadErr = errors.New("unreadable")
	done = open()
	p.release <- struct{}{}
	answers(done, htmlText(chatSessionFailed))
	takesMessages("a failure")
}

func TestChatSessionOpen_OutlivesWriteTimeout(t *testing.T) {
	p := &pastChat{rows: pastRows(4), entered: make(chan struct{}), release: make(chan struct{})}
	s := pastServer(p)
	const timeout = 40 * time.Millisecond
	hs := httptest.NewServer(s.handlerWithWriteTimeout(timeout))
	defer hs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hs.URL+sessionOpen, strings.NewReader(url.Values{"session": {"sess_02"}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	and(here, datastar)(req)
	go func() {
		select {
		case <-p.entered:
			time.Sleep(3 * timeout)
			p.release <- struct{}{}
		case <-ctx.Done():
		}
	}()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("a load longer than the write timeout loses its answer: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(body), chatSessionOpened) || !strings.Contains(string(body), drawnAs("open1", p.transcript())) {
		t.Errorf("a load longer than the write timeout: %d, %v:\n%s", resp.StatusCode, err, body)
	}
}

func TestChatImage_NotIntoAnotherConversation(t *testing.T) {
	p := &pastChat{rows: pastRows(3)}
	p.show("before", talk("old question", "old answer")...)
	s := pastServer(p)
	dropped := 0
	s.SetChat(ChatControl{Drop: func() { dropped++ }, Commands: cmdreg.ChatHost{Image: func(context.Context, string) (string, bool) {
		p.show("after", talk("new question", "new answer")...)
		return "attached", true
	}}})
	body := sendForm(s.Handler(), http.MethodPost, "/chat/send", url.Values{"text": {"/image /tmp/a.png"}}, and(here, datastar)).Body.String()
	if !strings.Contains(body, chatImageMoved) || strings.Contains(body, clearChatBox) || dropped != 1 {
		t.Errorf("the picture stayed (dropped %d times):\n%s", dropped, body)
	}
	if !strings.Contains(body, drawnAs("after", p.transcript())) || strings.Contains(body, "New conversation") {
		t.Errorf("the page isn't given the conversation it is in:\n%s", body)
	}
}

func TestChatClear_SaysWhereTheConversationGoes(t *testing.T) {
	p := &pastChat{rows: pastRows(3)}
	p.idle = true
	s := pastServer(p)
	s.SetChat(ChatControl{Context: func() agent.ContextReport { return agent.ContextReport{} }})
	shows := func(what, body, want, not string, n int) {
		t.Helper()
		if strings.Count(body, want) != n || strings.Contains(body, not) || strings.Contains(strings.ToLower(body), "forget") {
			t.Errorf("%s: want %q %d times:\n%s", what, want, n, body)
		}
	}
	page := func() string { return sendForm(s.Handler(), http.MethodGet, "/chat", nil, here).Body.String() }
	shows("with the list", page(), chatClearListed, chatClearRecalled, 2)
	shows("after a clear", sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}}, and(here, datastar)).Body.String(), chatClearListed, chatClearRecalled, 1)
	s.SetChatSessions(nil)
	shows("without it", page(), chatClearRecalled, chatClearListed, 2)
}

const sessionRename = "/chat/sessions/rename"

func pressRename(s *Server, id, title string, set func(*http.Request)) *httptest.ResponseRecorder {
	return sendForm(s.Handler(), http.MethodPost, sessionRename, url.Values{"session": {id}, "title": {title}}, set)
}

func TestChatSessionRename(t *testing.T) {
	p := &pastChat{rows: pastRows(4)}
	s := pastServer(p)
	saved := func(id, typed, title string) {
		t.Helper()
		p.renamed = nil
		body := pressRename(s, id, typed, and(here, datastar)).Body.String()
		for _, want := range []string{chatRenamed, `id="chat-sessions-head"`, `<span class="nm">` + title + `</span>`, `name="title" class="cinput" maxlength="80" required value="` + title + `"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the answer lacks %q:\n%s", want, body)
			}
		}
		if len(rowsOf(body)) != len(p.rows) || !slices.Equal(p.renamed, []string{id + "|" + title}) {
			t.Errorf("%d rows drawn, saved %q", len(rowsOf(body)), p.renamed)
		}
	}
	saved("sess_02", "  Trip plans\n", "Trip plans")
	saved("sess_01", strings.Repeat("é", 80), strings.Repeat("é", 80))
	p.running.Store(true)
	saved("sess_02", "During a task", "During a task")
	p.running.Store(false)
	if !s.coord.hold(func() {}) {
		t.Fatal("the chat can't be held")
	}
	saved("sess_03", "While one opens", "While one opens")
	s.coord.release()
	if got := p.loaded(); len(got) != 0 {
		t.Errorf("a rename opened %q", got)
	}

	rec := pressRename(s, "sess_02", "Plain post", here)
	at := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(at, "/chat?sessions=1&") {
		t.Fatalf("a plain post = %d to %q", rec.Code, at)
	}
	page := sendForm(s.Handler(), http.MethodGet, at, nil, here).Body.String()
	if !strings.Contains(page, chatRenamed) || !strings.Contains(page, `<span class="nm">Plain post</span>`) {
		t.Errorf("the page a plain post lands on:\n%s", page)
	}
}

func TestChatSessionRename_Refusals(t *testing.T) {
	const secret = "/data/archive/2026-12/sess_02.jsonl"
	for _, tc := range []struct {
		name, id, title, want string
		set                   func(*pastChat)
		calls                 int
		logged                bool
	}{
		{name: "empty", id: "sess_02", title: " \t\n", want: chatTitleBad},
		{name: "nothing that can be saved", id: "sess_02", title: "\x00 \x1b\xff", want: chatTitleBad},
		{name: "81 characters", id: "sess_02", title: strings.Repeat("é", 81), want: chatTitleBad},
		{name: "an unknown id", id: "sess_99", title: "Trip plans", want: chatSessionGone},
		{name: "a list that can't be read", id: "sess_02", title: "Trip plans", want: chatSessionsUnread, logged: true, set: func(p *pastChat) { p.err = errors.New("open " + secret) }},
		{name: "a failure", id: "sess_02", title: "Trip plans", want: chatRenameFailed, calls: 1, logged: true, set: func(p *pastChat) { p.renameErr = errors.New("write " + secret) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := installCapture(t)
			p := &pastChat{rows: pastRows(3)}
			if tc.set != nil {
				tc.set(p)
			}
			body := pressRename(pastServer(p), tc.id, tc.title, and(here, datastar)).Body.String()
			if !strings.Contains(body, htmlText(tc.want)) || strings.Contains(body, chatRenamed) || strings.Contains(body, `id="chat-sessions"`) {
				t.Errorf("want %q and the popup left as it is:\n%s", tc.want, body)
			}
			if len(p.renamed) != tc.calls || strings.Contains(body, secret) || c.has("2201 ", secret) != tc.logged {
				t.Errorf("saved %q, want %d; logged %q, want %v:\n%s", p.renamed, tc.calls, c.lines(), tc.logged, body)
			}
		})
	}
}

func TestChatSessionRoutesTakeASignedInBrowserOnly(t *testing.T) {
	c := installCapture(t)
	for _, tc := range []struct {
		path   string
		form   url.Values
		called func(*pastChat) []string
	}{
		{sessionOpen, url.Values{"session": {"sess_02"}}, (*pastChat).loaded},
		{sessionRename, url.Values{"session": {"sess_02"}, "title": {"Trip plans"}}, func(p *pastChat) []string { return p.renamed }},
	} {
		p := &pastChat{rows: pastRows(3)}
		s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, p, nil, nil, nil, nil))
		s.SetChatSessions(p)
		h := s.served()
		for _, set := range []struct {
			name   string
			set    func(*http.Request)
			code   int
			reason string
		}{
			{"the API key", func(r *http.Request) { r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"; bearer("s3cret")(r) }, http.StatusForbidden, ""},
			{"the API key with the page's Origin", func(r *http.Request) { here(r); r.Header.Del("Cookie"); bearer("s3cret")(r) }, http.StatusForbidden, ""},
			{"the API key beside a stale sign-in", func(r *http.Request) {
				here(r)
				r.Header.Set("Cookie", dashCookieName+"=old")
				bearer("s3cret")(r)
			}, http.StatusForbidden, ""},
			{"signed out", func(r *http.Request) { here(r); r.Header.Del("Cookie") }, http.StatusUnauthorized, "token"},
			{"no Origin", func(r *http.Request) { here(r); r.Header.Del("Origin") }, http.StatusForbidden, "csrf"},
			{"another site", and(here, header("Origin", "http://evil.example")), http.StatusForbidden, "origin"},
		} {
			rec := sendForm(h, http.MethodPost, tc.path, tc.form, set.set)
			if rec.Code != set.code || envelope(rec) != set.reason {
				t.Errorf("%s, %s: %d (refused for %q), want %d for %q", tc.path, set.name, rec.Code, envelope(rec), set.code, set.reason)
			}
			if set.reason == "" && !strings.Contains(rec.Body.String(), chatSessionsSignIn) {
				t.Errorf("%s, %s: the refusal doesn't say where it is done:\n%s", tc.path, set.name, rec.Body.String())
			}
			if got := tc.called(p); len(got) != 0 {
				t.Fatalf("%s, %s went through: %q", tc.path, set.name, got)
			}
		}
		if n := c.countSecurity("reason=chat conversation change without a signed-in browser", "route=POST "+tc.path); n != 3 {
			t.Errorf("%s: %d Security records of the API key's refusals, want 3", tc.path, n)
		}
		if rec := sendForm(h, http.MethodPost, tc.path, tc.form, here); rec.Code != http.StatusSeeOther || len(tc.called(p)) != 1 {
			t.Errorf("%s from the page: %d, calls %q\n%s", tc.path, rec.Code, tc.called(p), rec.Body.String())
		}
	}
}
