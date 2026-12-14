package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "123456:SECRET-tok_en"

// fake serves one handler per Bot API method and records each request body.
// Set answers with answer; mu guards both maps against the server goroutine.
type fake struct {
	t       *testing.T
	mu      sync.Mutex
	srv     *httptest.Server
	bodies  map[string]string
	answers map[string]func(w http.ResponseWriter)
}

func newFake(t *testing.T) (*fake, *Client) {
	t.Helper()
	f := &fake{t: t, bodies: map[string]string{}, answers: map[string]func(http.ResponseWriter){}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	c, err := New(Config{Token: testToken, BaseURL: f.srv.URL, PollTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+testToken+"/")
	if strings.HasPrefix(r.URL.Path, "/file/bot"+testToken+"/") {
		method, ok = "file", true
	}
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	answer := f.answers[method]
	f.bodies[method] = string(b)
	f.mu.Unlock()
	if !ok || answer == nil {
		http.Error(w, `{"ok":false,"error_code":404,"description":"Not Found"}`, http.StatusNotFound)
		return
	}
	answer(w)
}

func (f *fake) answer(method string, h func(http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[method] = h
}

// sent is the raw body a method was last sent.
func (f *fake) sent(method string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[method]
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// body decodes the JSON a method was sent.
func (f *fake) body(method string) map[string]any {
	f.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(f.sent(method)), &m); err != nil {
		f.t.Fatalf("%s body %q: %v", method, f.sent(method), err)
	}
	return m
}

func TestNewRejectsBadTokens(t *testing.T) {
	for _, tok := range []string{"", "12:ab cd", "12:ab/cd", "12:ab\ncd", "12:ab?x"} {
		_, err := New(Config{Token: tok})
		if err == nil {
			t.Errorf("token %q accepted", tok)
		} else if tok != "" && strings.Contains(err.Error(), tok) {
			t.Errorf("error %q prints the token", err)
		}
	}
	if _, err := New(Config{Token: testToken}); err != nil {
		t.Fatal(err)
	}
}

func TestGetMe(t *testing.T) {
	f, c := newFake(t)
	f.answer("getMe", reply(200, `{"ok":true,"result":{"id":42,"is_bot":true,"first_name":"T","username":"tenant_bot"}}`))
	u, err := c.GetMe(context.Background())
	if err != nil || u.ID != 42 || !u.IsBot || u.Username != "tenant_bot" {
		t.Fatalf("GetMe = %+v, %v", u, err)
	}
}

func TestGetUpdates(t *testing.T) {
	f, c := newFake(t)
	f.answer("getUpdates", reply(200, `{"ok":true,"result":[
		{"update_id":7,"message":{"message_id":3,"from":{"id":9,"first_name":"Op"},"chat":{"id":9,"type":"private"},"date":1,"text":"hi",
		 "photo":[{"file_id":"p1","width":90,"height":90,"file_size":100}]}},
		{"update_id":8,"callback_query":{"id":"cb","from":{"id":9},"message":{"message_id":4,"chat":{"id":9,"type":"private"}},"data":"approve:n"}}]}`))
	ups, err := c.GetUpdates(context.Background(), 7)
	if err != nil || len(ups) != 2 {
		t.Fatalf("GetUpdates = %+v, %v", ups, err)
	}
	if m := ups[0].Message; m == nil || m.Text != "hi" || m.From.ID != 9 || m.Chat.Type != "private" || m.Photo[0].FileID != "p1" {
		t.Errorf("message = %+v", ups[0].Message)
	}
	if q := ups[1].CallbackQuery; q == nil || q.Data != "approve:n" || q.From.ID != 9 || q.Message.MessageID != 4 {
		t.Errorf("callback = %+v", ups[1].CallbackQuery)
	}
	b := f.body("getUpdates")
	if b["offset"] != float64(7) || b["timeout"] != float64(0) {
		t.Errorf("offset/timeout = %v/%v", b["offset"], b["timeout"])
	}
	if got, _ := json.Marshal(b["allowed_updates"]); string(got) != `["message","callback_query"]` {
		t.Errorf("allowed_updates = %s", got)
	}
}

func TestGetUpdatesStatuses(t *testing.T) {
	f, c := newFake(t)
	f.answer("getUpdates", reply(409, `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`))
	if _, err := c.GetUpdates(context.Background(), 0); !errors.Is(err, ErrConflict) {
		t.Errorf("409: %v", err)
	}
	f.answer("getUpdates", reply(401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`))
	if _, err := c.GetUpdates(context.Background(), 0); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("401: %v", err)
	}
	f.answer("getUpdates", reply(502, `<html>bad gateway</html>`))
	if _, err := c.GetUpdates(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("502: %v", err)
	}
}

func TestSendMessage(t *testing.T) {
	f, c := newFake(t)
	f.answer("sendMessage", reply(200, `{"ok":true,"result":{"message_id":11,"chat":{"id":5,"type":"private"},"text":"a_b"}}`))
	m, err := c.SendMessage(context.Background(), 5, "a_b `code`", nil)
	if err != nil || m.MessageID != 11 {
		t.Fatalf("SendMessage = %+v, %v", m, err)
	}
	b := f.body("sendMessage")
	if b["chat_id"] != float64(5) || b["text"] != "a_b `code`" {
		t.Errorf("body = %v", b)
	}
	for _, k := range []string{"parse_mode", "reply_markup"} {
		if _, ok := b[k]; ok {
			t.Errorf("%s sent: %v", k, b)
		}
	}

	rows := [][]Button{{{Text: "Approve", Data: "approve:n1"}, {Text: "Deny", Data: "deny:n1"}}}
	if _, err := c.SendMessage(context.Background(), 5, "card", rows); err != nil {
		t.Fatal(err)
	}
	want := `{"chat_id":5,"text":"card","reply_markup":{"inline_keyboard":[[{"text":"Approve","callback_data":"approve:n1"},{"text":"Deny","callback_data":"deny:n1"}]]}}`
	if f.sent("sendMessage") != want {
		t.Errorf("body = %s\nwant   %s", f.sent("sendMessage"), want)
	}

	long := [][]Button{{{Text: "x", Data: strings.Repeat("d", maxCallback+1)}}}
	if _, err := c.SendMessage(context.Background(), 5, "card", long); err == nil {
		t.Error("over-long callback_data accepted")
	}
}

func TestEditMessageText(t *testing.T) {
	f, c := newFake(t)
	f.answer("editMessageText", reply(200, `{"ok":true,"result":true}`))
	if err := c.EditMessageText(context.Background(), 5, 11, "Approved", [][]Button{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.sent("editMessageText"), `"reply_markup":{"inline_keyboard":[]}`) {
		t.Errorf("empty keyboard not sent: %s", f.sent("editMessageText"))
	}
	if b := f.body("editMessageText"); b["message_id"] != float64(11) {
		t.Errorf("body = %v", b)
	}
	if err := c.EditMessageText(context.Background(), 5, 11, "Approved", nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.sent("editMessageText"), "reply_markup") {
		t.Errorf("nil rows sent reply_markup: %s", f.sent("editMessageText"))
	}
}

func TestAnswerCallbackQueryAndGetFile(t *testing.T) {
	f, c := newFake(t)
	f.answer("answerCallbackQuery", reply(200, `{"ok":true,"result":true}`))
	if err := c.AnswerCallbackQuery(context.Background(), "cb1", "Not available"); err != nil {
		t.Fatal(err)
	}
	if b := f.body("answerCallbackQuery"); b["callback_query_id"] != "cb1" || b["text"] != "Not available" {
		t.Errorf("body = %v", b)
	}
	f.answer("getFile", reply(200, `{"ok":true,"result":{"file_id":"f1","file_path":"photos/file_0.jpg","file_size":3}}`))
	file, err := c.GetFile(context.Background(), "f1")
	if err != nil || file.FilePath != "photos/file_0.jpg" || file.FileSize != 3 {
		t.Fatalf("GetFile = %+v, %v", file, err)
	}
	if b := f.body("getFile"); b["file_id"] != "f1" {
		t.Errorf("body = %v", b)
	}
}

func TestDownload(t *testing.T) {
	f, c := newFake(t)
	f.answer("file", reply(200, "0123456789"))
	var buf bytes.Buffer
	if n, err := c.Download(context.Background(), "documents/file_1.pdf", &buf, 10); err != nil || n != 10 || buf.String() != "0123456789" {
		t.Fatalf("Download = %d, %v, %q", n, err, buf.String())
	}
	buf.Reset()
	if _, err := c.Download(context.Background(), "documents/file_1.pdf", &buf, 9); err == nil {
		t.Fatal("a file over the cap downloaded")
	}
	for _, p := range []string{"", "/etc/passwd", "a/../b", "a?b", "a b"} {
		if _, err := c.Download(context.Background(), p, &buf, 10); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
}

func TestRateLimitRetriedOnce(t *testing.T) {
	f, c := newFake(t)
	var calls atomic.Int32
	f.answer("sendMessage", func(w http.ResponseWriter) {
		if calls.Add(1) == 1 {
			reply(429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 0","parameters":{"retry_after":0}}`)(w)
			return
		}
		reply(200, `{"ok":true,"result":{"message_id":12,"chat":{"id":5}}}`)(w)
	})
	m, err := c.SendMessage(context.Background(), 5, "hi", nil)
	if err != nil || m.MessageID != 12 || calls.Load() != 2 {
		t.Fatalf("SendMessage = %+v, %v after %d calls", m, err, calls.Load())
	}

	calls.Store(0)
	f.answer("sendMessage", func(w http.ResponseWriter) {
		calls.Add(1)
		reply(429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 0","parameters":{"retry_after":0}}`)(w)
	})
	if _, err := c.SendMessage(context.Background(), 5, "hi", nil); err == nil || calls.Load() != 2 {
		t.Fatalf("persistent 429: %v after %d calls", err, calls.Load())
	}

	calls.Store(0)
	f.answer("sendMessage", func(w http.ResponseWriter) {
		calls.Add(1)
		reply(429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 600","parameters":{"retry_after":600}}`)(w)
	})
	if _, err := c.SendMessage(context.Background(), 5, "hi", nil); err == nil || calls.Load() != 1 {
		t.Fatalf("long 429: %v after %d calls", err, calls.Load())
	}
}

// The token is in every URL: no error may carry it, whether the transport
// failed (url.Error prints the URL) or the server echoed it.
func TestTokenNeverInErrors(t *testing.T) {
	f, c := newFake(t)
	f.answer("getMe", reply(400, `{"ok":false,"error_code":400,"description":"Bad Request: bot`+testToken+` is odd"}`))
	_, echoErr := c.GetMe(context.Background())
	f.srv.Close()
	_, apiErr := c.GetMe(context.Background())
	_, dlErr := c.Download(context.Background(), "photos/file_0.jpg", io.Discard, 10)
	for name, err := range map[string]error{"echo": echoErr, "api": apiErr, "download": dlErr} {
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s error prints the token: %v", name, err)
		}
	}
}
