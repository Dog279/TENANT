package dashboard

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
)

type pastChat struct {
	liveChat
	rows    []ChatSession
	err     error
	renamed []string
	running atomic.Bool
}

func (p *pastChat) Sessions() ([]ChatSession, error) { return p.rows, p.err }

func (p *pastChat) Rename(id, title string) error {
	p.renamed = append(p.renamed, id+"|"+title)
	return p.err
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

func inPlace(r *http.Request) { r.Header.Set("Datastar-Request", "true") }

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
	if !strings.Contains(rows[0], `<span class="dim">2026-12-22 21:14 · 42 messages · about 18K tokens</span>`) {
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
	body := picker(t, s, func(r *http.Request) { signedIn(r); inPlace(r) })
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 3 || strings.Contains(body, "<html") {
		t.Errorf("%d patches, want 3 and no page:\n%s", n, body)
	}
	for _, want := range []string{`id="toast"`, `id="ui-status"`, `<div id="chat-sessions">`, "sess_02"} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer lacks %q:\n%s", want, body)
		}
	}
	if body := picker(t, s, inPlace); !strings.Contains(body, closedPicker) || strings.Contains(body, "sess_0") || strings.Contains(body, "<html") {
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
