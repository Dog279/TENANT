package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"tenant/internal/model"
)

// sendFake answers sendMessage and keeps every request it got, in order.
type sendFake struct {
	mu   sync.Mutex
	sent []textParams
}

func newSendFake(t *testing.T) (*sendFake, *Client) {
	t.Helper()
	f := &sendFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p textParams
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &p)
		f.mu.Lock()
		f.sent = append(f.sent, p)
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":42,"type":"private"}}}`)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{Token: testToken, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *sendFake) messages() []textParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]textParams(nil), f.sent...)
}

func operator(id string) func() (string, error) { return func() (string, error) { return id, nil } }

func call(text string) model.ToolCall {
	args, _ := json.Marshal(map[string]string{"text": text})
	return model.ToolCall{Name: "telegram_send_message", Arguments: args}
}

func TestSendGoesToTheOperatorInChunks(t *testing.T) {
	f, c := newSendFake(t)
	d := NewDispatcher(c, operator("42"), Policy{AllowSend: true})
	text := strings.Repeat("é", chunkRunes) + strings.Repeat("😀", 10) // the emoji take two UTF-16 units each
	out, isErr, err := d.Dispatch(context.Background(), call(text))
	if err != nil || isErr {
		t.Fatalf("Dispatch = %q, %v, %v", out, isErr, err)
	}
	got := f.messages()
	if len(got) != 2 || got[0].ChatID != 42 || got[1].ChatID != 42 {
		t.Fatalf("sent %+v, want two messages to chat 42", got)
	}
	if got[0].Text+got[1].Text != text || utf8.RuneCountInString(got[0].Text) != chunkRunes {
		t.Errorf("the chunks do not rebuild the text at %d runes each", chunkRunes)
	}
}

func TestSendIsGated(t *testing.T) {
	f, c := newSendFake(t)
	var asked string
	deny := Policy{Confirm: func(_ context.Context, action, _ string) bool { asked = action; return false }}
	out, isErr, _ := NewDispatcher(c, operator("42"), deny).Dispatch(context.Background(), call("hi"))
	if !isErr || !strings.Contains(out, "blocked") || asked != ActionSendMessage {
		t.Errorf("denied send = %q (isErr %v), asked %q", out, isErr, asked)
	}
	if _, isErr, _ = NewDispatcher(c, operator("42"), Policy{}).Dispatch(context.Background(), call("hi")); !isErr {
		t.Error("no AllowSend and no Confirm must deny")
	}
	if n := len(f.messages()); n != 0 {
		t.Errorf("a denied send reached Telegram %d time(s)", n)
	}
	approve := Policy{Confirm: func(context.Context, string, string) bool { return true }}
	if out, isErr, _ := NewDispatcher(c, operator("42"), approve).Dispatch(context.Background(), call("hi")); isErr {
		t.Errorf("approved send failed: %s", out)
	}
}

func TestSendRefusals(t *testing.T) {
	f, c := newSendFake(t)
	allow := Policy{AllowSend: true}
	broken := func() (string, error) { return "", errors.New("config.json unreadable") }
	for name, tc := range map[string]struct {
		d    *Dispatcher
		text string
		want string
	}{
		"no operator":    {NewDispatcher(c, operator(""), allow), "hi", "no Telegram operator"},
		"nil operator":   {NewDispatcher(c, nil, allow), "hi", "no Telegram operator"},
		"bad operator":   {NewDispatcher(c, operator("@me"), allow), "hi", "not a user id"},
		"unreadable":     {NewDispatcher(c, broken, allow), "hi", "unreadable"},
		"empty text":     {NewDispatcher(c, operator("42"), allow), "  \n", "empty"},
		"too long":       {NewDispatcher(c, operator("42"), allow), strings.Repeat("a", maxChunks*chunkRunes+1), "too long"},
		"not configured": {NewDispatcher(nil, operator("42"), allow), "hi", "not configured"},
		"unknown tool":   {NewDispatcher(c, operator("42"), allow), "", "unknown"},
	} {
		cl := call(tc.text)
		if name == "unknown tool" {
			cl.Name = "telegram_nope"
		}
		out, isErr, err := tc.d.Dispatch(context.Background(), cl)
		if err != nil || !isErr || !strings.Contains(out, tc.want) {
			t.Errorf("%s: %q (isErr %v, err %v), want an error result with %q", name, out, isErr, err, tc.want)
		}
	}
	if n := len(f.messages()); n != 0 {
		t.Errorf("a refused send reached Telegram %d time(s)", n)
	}
}

func TestTheStubListsTheTool(t *testing.T) {
	tools := NewDispatcher(nil, nil, Policy{}).Tools()
	if len(tools) != 1 || tools[0].Name != "telegram_send_message" || !tools[0].Gated || !tools[0].Outbound {
		t.Errorf("tools = %+v", tools)
	}
	if !json.Valid(tools[0].Parameters) {
		t.Error("the parameter schema is not JSON")
	}
}
