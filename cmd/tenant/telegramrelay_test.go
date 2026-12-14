package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/plugins/telegram"
)

// fakeBot is a Bot API over httptest: it queues updates for getUpdates,
// confirms them by offset as Telegram does, and records every other call.
type fakeBot struct {
	srv *httptest.Server

	mu         sync.Mutex
	queue      []map[string]any // updates not yet confirmed
	nextUpdate int64
	nextMsg    int64
	calls      []botCall
	conflicts  int               // getUpdates answers 409 this many times
	failCards  bool              // sendMessage with a keyboard fails
	files      map[string][]byte // file_id → content
}

type botCall struct {
	method string
	params map[string]any
}

func newFakeBot(t *testing.T) *fakeBot {
	t.Helper()
	fb := &fakeBot{files: map[string][]byte{}, nextMsg: 100}
	fb.srv = httptest.NewServer(http.HandlerFunc(fb.serve))
	t.Cleanup(fb.srv.Close)
	return fb
}

const fakeBotToken = "123456:test-token"

func (fb *fakeBot) client(t *testing.T) *telegram.Client {
	t.Helper()
	c, err := telegram.New(telegram.Config{Token: fakeBotToken, BaseURL: fb.srv.URL, PollTimeout: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (fb *fakeBot) serve(w http.ResponseWriter, r *http.Request) {
	if path, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+fakeBotToken+"/"); ok {
		fb.mu.Lock()
		data, found := fb.files[path]
		fb.mu.Unlock()
		if !found {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, "/bot"+fakeBotToken+"/")
	var params map[string]any
	_ = json.NewDecoder(r.Body).Decode(&params)
	if method == "getUpdates" {
		fb.getUpdates(w, params)
		return
	}
	fb.mu.Lock()
	fb.calls = append(fb.calls, botCall{method, params})
	result, status := fb.answer(method, params)
	fb.mu.Unlock()
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": status == 200, "result": result, "description": "refused by the fake"})
}

// answer is a recorded call's result; fb.mu is held.
func (fb *fakeBot) answer(method string, params map[string]any) (any, int) {
	switch method {
	case "sendMessage":
		if fb.failCards && params["reply_markup"] != nil {
			return nil, http.StatusBadRequest
		}
		fb.nextMsg++
		return map[string]any{"message_id": fb.nextMsg, "chat": map[string]any{"id": params["chat_id"], "type": "private"}}, 200
	case "getFile":
		id, _ := params["file_id"].(string)
		return map[string]any{"file_id": id, "file_path": "documents/" + id, "file_size": len(fb.files["documents/"+id])}, 200
	}
	return true, 200
}

func (fb *fakeBot) getUpdates(w http.ResponseWriter, params map[string]any) {
	offset, _ := params["offset"].(float64)
	fb.mu.Lock()
	if fb.conflicts > 0 {
		fb.conflicts--
		fb.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 409, "description": "Conflict: terminated by other getUpdates request"})
		return
	}
	kept := fb.queue[:0]
	for _, u := range fb.queue {
		if u["update_id"].(int64) >= int64(offset) {
			kept = append(kept, u)
		}
	}
	fb.queue = kept
	out := append([]map[string]any(nil), kept...)
	fb.mu.Unlock()
	if len(out) == 0 {
		time.Sleep(5 * time.Millisecond) // a long poll that came back empty
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out})
}

// push queues an update (a "message" or "callback_query" body).
func (fb *fakeBot) push(kind string, body map[string]any) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.nextUpdate++
	fb.queue = append(fb.queue, map[string]any{"update_id": fb.nextUpdate, kind: body})
}

// dm is a private message from user to the bot.
func dm(user, msgID int64, text string) map[string]any {
	return map[string]any{"message_id": msgID, "from": map[string]any{"id": user}, "chat": map[string]any{"id": user, "type": "private"}, "text": text}
}

func (fb *fakeBot) callsOf(method string) []botCall {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	var out []botCall
	for _, c := range fb.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

// texts are the texts sent with method, in order.
func (fb *fakeBot) texts(method string) []string {
	var out []string
	for _, c := range fb.callsOf(method) {
		s, _ := c.params["text"].(string)
		out = append(out, s)
	}
	return out
}

func eventuallyTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func anyContains(ss []string, sub string) bool {
	for _, s := range ss {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

const tgOperator = 42

// tgHarness is a Telegram relay on the seam, polling fb, with a fake agent.
type tgHarness struct {
	fb       *fakeBot
	rl       *relay
	runner   *fakeRunner
	approver *cardApprover
	trouble  chan error
	dataDir  string
}

func newTelegramHarness(t *testing.T, operator string, setup func(*fakeBot)) *tgHarness {
	t.Helper()
	fb := newFakeBot(t)
	if setup != nil {
		setup(fb)
	}
	c := fb.client(t)
	tio := telegramIO{c: c}
	h := &tgHarness{fb: fb, runner: &fakeRunner{turns: make(chan string, 8)}, trouble: make(chan error, 8), dataDir: t.TempDir()}
	h.approver = newDiscordApprover(tio, nil)
	h.approver.ch, h.approver.cardStyle, h.approver.timeout = &telegramChannel, cardStyleLegacy, 2*time.Second
	h.rl = newRelay(h.runner, tio, operator)
	h.rl.ch, h.rl.approver, h.rl.dataDir = &telegramChannel, h.approver, h.dataDir
	h.rl.files = newAttachmentIngestor(h.dataDir)
	h.rl.files.max = telegramChannel.fileCap
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h.rl.Start(ctx)
	telegramDriver{c: c}.serve(ctx, h.rl, relayReport{
		fatal:   func(err error) { t.Errorf("fatal: %v", err) },
		trouble: func(err error) { h.trouble <- err },
	})
	return h
}

func (h *tgHarness) turn(t *testing.T) string {
	t.Helper()
	select {
	case q := <-h.runner.turns:
		return q
	case <-time.After(3 * time.Second):
		t.Fatal("no turn")
		return ""
	}
}

func TestTelegram_OperatorDMDrivesATurn(t *testing.T) {
	h := newTelegramHarness(t, "42", nil)
	h.fb.push("message", dm(tgOperator, 1, "what's on today"))
	if q := h.turn(t); q != "what's on today" {
		t.Fatalf("the turn got %q", q)
	}
	eventuallyTrue(t, "the answer", func() bool { return anyContains(h.fb.texts("sendMessage"), "echo: what's on today") })
	if c := h.fb.callsOf("sendMessage")[0]; c.params["chat_id"].(float64) != tgOperator || c.params["parse_mode"] != nil {
		t.Errorf("the answer went to %v with parse_mode %v; want the operator's chat, plain text", c.params["chat_id"], c.params["parse_mode"])
	}
}

func TestTelegram_StrangersAndTheStartWindow(t *testing.T) {
	// With an operator set, a stranger gets nothing, /start included.
	h := newTelegramHarness(t, "42", nil)
	h.fb.push("message", dm(7, 1, "/start"))
	h.fb.push("message", dm(7, 2, "run something"))
	h.fb.push("message", dm(tgOperator, 3, "hello"))
	if q := h.turn(t); q != "hello" {
		t.Fatalf("the first turn is %q; a stranger's message drove one", q)
	}
	eventuallyTrue(t, "the operator's answer", func() bool { return len(h.fb.texts("sendMessage")) == 1 })
	if got := h.fb.texts("sendMessage"); anyContains(got, "user id") {
		t.Errorf("a stranger was answered while an operator is set: %q", got)
	}

	// With none set (D7), /start is answered with the sender's id, once an
	// hour; anything else is not, and drives nothing.
	h = newTelegramHarness(t, "", nil)
	h.fb.push("message", dm(7, 1, "/start"))
	h.fb.push("message", dm(7, 2, "/start"))
	h.fb.push("message", dm(8, 1, "hello"))
	eventuallyTrue(t, "the /start answer", func() bool { return len(h.fb.texts("sendMessage")) >= 1 })
	time.Sleep(50 * time.Millisecond)
	got := h.fb.texts("sendMessage")
	if len(got) != 1 || !strings.Contains(got[0], "/telegram allow 7") {
		t.Fatalf("want one answer naming /telegram allow 7, got %q", got)
	}
	select {
	case q := <-h.runner.turns:
		t.Fatalf("a relay with no operator drove a turn: %q", q)
	default:
	}
}

func TestTelegram_StopKeyword(t *testing.T) {
	h := newTelegramHarness(t, "42", nil)
	h.runner.block = true
	h.fb.push("message", dm(tgOperator, 1, "a long job"))
	h.turn(t)
	h.fb.push("message", dm(tgOperator, 2, "stop"))
	eventuallyTrue(t, "the stop", func() bool { return anyContains(h.fb.texts("sendMessage"), "stopped the running turn") })
}

// cardNonce is the nonce on the n-th card's Approve button.
func (fb *fakeBot) cardNonce(t *testing.T) (nonce string, msgID float64) {
	t.Helper()
	var calls []botCall
	eventuallyTrue(t, "a card", func() bool {
		calls = nil
		for _, c := range fb.callsOf("sendMessage") {
			if c.params["reply_markup"] != nil {
				calls = append(calls, c)
			}
		}
		return len(calls) > 0
	})
	c := calls[len(calls)-1]
	rows := c.params["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	data := rows[0].([]any)[0].(map[string]any)["callback_data"].(string)
	if strings.Contains(c.params["text"].(string), "**") {
		t.Errorf("a Telegram card carries Markdown: %q", c.params["text"])
	}
	return strings.TrimPrefix(data, "approve:"), float64(fb.nextMsg)
}

func click(from int64, data string, msgID float64) map[string]any {
	return map[string]any{"id": "cb-" + data, "from": map[string]any{"id": from}, "data": data,
		"message": map[string]any{"message_id": msgID, "chat": map[string]any{"id": tgOperator, "type": "private"}}}
}

func (h *tgHarness) confirm() chan bool {
	h.approver.setChannel("42")
	res := make(chan bool, 1)
	go func() { res <- h.approver.Confirm(context.Background(), "run a command", "echo hi") }()
	return res
}

func TestTelegram_ButtonsApproveAndDeny(t *testing.T) {
	for _, tc := range []struct {
		verb, verdict string
		want          bool
	}{{"approve", "Approved by 42", true}, {"deny", "Denied by 42", false}} {
		h := newTelegramHarness(t, "42", nil)
		res := h.confirm()
		nonce, msg := h.fb.cardNonce(t)
		h.fb.push("callback_query", click(tgOperator, tc.verb+":"+nonce, msg))
		if v, ok := waitBool(res, 3*time.Second); !ok || v != tc.want {
			t.Fatalf("%s: Confirm = %v (answered %v)", tc.verb, v, ok)
		}
		eventuallyTrue(t, "the frozen card", func() bool { return len(h.fb.callsOf("editMessageText")) > 0 })
		ed := h.fb.callsOf("editMessageText")[0].params
		if !strings.Contains(ed["text"].(string), tc.verdict) || strings.Contains(ed["text"].(string), "<@") {
			t.Errorf("%s: the card reads %q; want %q and no Discord mention", tc.verb, ed["text"], tc.verdict)
		}
		if kb := ed["reply_markup"].(map[string]any)["inline_keyboard"].([]any); len(kb) != 0 {
			t.Errorf("%s: a resolved card keeps its buttons: %v", tc.verb, kb)
		}
		if len(h.fb.callsOf("answerCallbackQuery")) != 1 {
			t.Errorf("%s: the click must be answered once, got %v", tc.verb, h.fb.callsOf("answerCallbackQuery"))
		}
	}
}

func TestTelegram_OnlyTheOperatorsClickCounts(t *testing.T) {
	h := newTelegramHarness(t, "42", nil)
	h.approver.timeout = 300 * time.Millisecond
	res := h.confirm()
	nonce, msg := h.fb.cardNonce(t)
	h.fb.push("callback_query", click(7, "approve:"+nonce, msg)) // a stranger, the right nonce
	h.fb.push("callback_query", click(7, "approve:WRONG1", msg)) // a stranger, a wrong one
	if v, ok := waitBool(res, 3*time.Second); !ok || v {
		t.Fatalf("a stranger's click approved: %v %v", v, ok)
	}
	answers := h.fb.callsOf("answerCallbackQuery")
	if len(answers) != 2 || answers[0].params["text"] != answers[1].params["text"] || answers[0].params["text"] == "" {
		t.Errorf("a stranger's clicks must get one generic answer whatever the nonce, got %+v", answers)
	}
	// The card expired: frozen in place, its buttons gone.
	eventuallyTrue(t, "the expired card", func() bool { return anyContains(h.fb.texts("editMessageText"), "Expired") })

	// A click on it now, from the operator, is a stale button.
	h.fb.push("callback_query", click(tgOperator, "approve:"+nonce, msg))
	eventuallyTrue(t, "the stale answer", func() bool { return len(h.fb.callsOf("answerCallbackQuery")) == 3 })
	if txt := h.fb.callsOf("answerCallbackQuery")[2].params["text"]; !strings.Contains(txt.(string), "already resolved or expired") {
		t.Errorf("a stale click got %q", txt)
	}
}

func TestTelegram_TextFallback(t *testing.T) {
	h := newTelegramHarness(t, "42", func(fb *fakeBot) { fb.failCards = true })
	res := h.confirm()
	var nonce string
	eventuallyTrue(t, "the text prompt", func() bool {
		for _, s := range h.fb.texts("sendMessage") {
			if _, after, ok := strings.Cut(s, "Reply APPROVE-"); ok {
				nonce, _, _ = strings.Cut(after, " ")
				return true
			}
		}
		return false
	})
	h.fb.push("message", dm(tgOperator, 1, "APPROVE-"+nonce))
	if v, ok := waitBool(res, 3*time.Second); !ok || !v {
		t.Fatalf("the text reply did not approve: %v %v", v, ok)
	}
}

func TestTelegram_Attachments(t *testing.T) {
	h := newTelegramHarness(t, "42", func(fb *fakeBot) { fb.files["documents/doc1"] = []byte("a,b\n1,2\n") })
	h.fb.push("message", map[string]any{"message_id": 1, "from": map[string]any{"id": tgOperator}, "chat": map[string]any{"id": tgOperator, "type": "private"},
		"caption": "read this", "document": map[string]any{"file_id": "doc1", "file_name": "data.csv", "file_size": 8, "mime_type": "text/csv"}})
	q := h.turn(t)
	if !strings.Contains(q, "read this") || !strings.Contains(q, "data.csv") {
		t.Fatalf("the turn does not carry the caption and the saved file: %q", q)
	}
	saved, _ := filepath.Glob(filepath.Join(h.dataDir, relayInboxDirName, "*", "data.csv"))
	if len(saved) != 1 {
		t.Fatalf("the file is not in the inbox: %v", saved)
	}
	if b, _ := os.ReadFile(saved[0]); string(b) != "a,b\n1,2\n" {
		t.Errorf("the saved file holds %q", b)
	}

	// Over the Bot API's 20 MB: refused before any download.
	h.fb.push("message", map[string]any{"message_id": 2, "from": map[string]any{"id": tgOperator}, "chat": map[string]any{"id": tgOperator, "type": "private"},
		"document": map[string]any{"file_id": "big", "file_name": "big.pdf", "file_size": 21 << 20}})
	eventuallyTrue(t, "the refusal", func() bool { return anyContains(h.fb.texts("sendMessage"), "too large (max 20 MB)") })
	for _, c := range h.fb.callsOf("getFile") {
		if c.params["file_id"] == "big" {
			t.Error("a 21 MB file was fetched")
		}
	}
}

func TestTelegram_ReplayedUpdateRoutedOnce(t *testing.T) {
	h := newTelegramHarness(t, "42", func(fb *fakeBot) {
		// Sent while Tenant was down, then redelivered after a crash: the
		// same message under a new update id.
		fb.push("message", dm(tgOperator, 5, "first"))
		fb.push("message", dm(tgOperator, 5, "first"))
	})
	if q := h.turn(t); q != "first" {
		t.Fatalf("got %q", q)
	}
	select {
	case q := <-h.runner.turns:
		t.Fatalf("a replayed message drove a second turn: %q", q)
	case <-time.After(100 * time.Millisecond):
	}
	h.fb.push("message", dm(tgOperator, 6, "second"))
	if q := h.turn(t); q != "second" {
		t.Fatalf("then %q", q)
	}
	if b, err := os.ReadFile(filepath.Join(h.dataDir, "telegram-cursor.json")); err != nil || !strings.Contains(string(b), `"42":"6"`) {
		t.Errorf("the cursor file: %s %v", b, err)
	}
}

func TestTelegram_TokenInUseIsAStatus(t *testing.T) {
	h := newTelegramHarness(t, "42", func(fb *fakeBot) { fb.conflicts = 1 })
	select {
	case err := <-h.trouble:
		if !errors.Is(err, errTokenInUse) {
			t.Fatalf("the first report is %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a 409 was not reported")
	}
}

func TestTelegram_NotifyOperator(t *testing.T) {
	fb := newFakeBot(t)
	c := fb.client(t)
	m := &relayManager{base: context.Background(), ch: &telegramChannel, drv: telegramDriver{c: c}, sender: telegramIO{c: c}, operatorID: "42"}
	if err := m.NotifyOperator("the brief is ready"); err != nil {
		t.Fatal(err)
	}
	if got := fb.callsOf("sendMessage"); len(got) != 1 || got[0].params["chat_id"].(float64) != tgOperator {
		t.Fatalf("want one message to the operator's chat, got %+v", got)
	}
	if err := (&relayManager{ch: &telegramChannel, drv: telegramDriver{c: c}, sender: telegramIO{c: c}, operatorID: "not-a-number"}).NotifyOperator("x"); err == nil {
		t.Error("a non-numeric operator id must not be sent to")
	}
}

func TestTelegram_DiscoveryThenAllowRestarts(t *testing.T) {
	starts := []string{}
	m := &relayManager{base: context.Background(), ch: &telegramChannel, runner: &fakeRunner{},
		start: func(_ context.Context, op string) error { starts = append(starts, op); return nil }}
	if err := m.Enable(); err != nil {
		t.Fatalf("a Telegram relay with no operator must start, listening for /start: %v", err)
	}
	if err := m.SetOperator("42"); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts[0] != "" || starts[1] != "42" {
		t.Fatalf("starts = %q; want the listening start, then one bound to the new operator", starts)
	}
	if err := (&relayManager{base: context.Background(), runner: &fakeRunner{}, start: func(context.Context, string) error { return nil }}).Enable(); err == nil {
		t.Error("a Discord relay with no operator must still refuse to start")
	}
}

func TestTelegramRowsAndLocks(t *testing.T) {
	if rows := telegramRows(approvalButtons("ABC123", true)); rows == nil || len(rows) != 0 {
		t.Errorf("disabled buttons must become an explicit empty keyboard, got %#v", rows)
	}
	rows := telegramRows(approvalButtons("ABC123", false))
	if len(rows) != 1 || len(rows[0]) != 2 || rows[0][0].Data != "approve:ABC123" || rows[0][1].Data != "deny:ABC123" {
		t.Errorf("live buttons: %#v", rows)
	}
	if !telegramChannel.execLocks("discord_send_message", catSend) {
		t.Error("exec mode off must refuse a Discord send from a Telegram turn")
	}
	if telegramChannel.execLocks("web_fetch", "web") {
		t.Error("web is not an exec-mode category")
	}
	for _, s := range []string{"/start", "/start@TenantBot", " /start hello"} {
		if !isTelegramStart(s) {
			t.Errorf("%q is /start", s)
		}
	}
	if isTelegramStart("/started") || isTelegramStart("start") {
		t.Error("only /start is /start")
	}
}
