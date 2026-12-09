package vllm_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"tenant/internal/model"
)

// usageServer streams as vLLM 0.30 and Ollama 0.40 do (tried 2026-12-08): the
// token counts come in one more frame, with no choices, and only when the
// request's stream_options asked for them. all counts the chat requests it
// got and asked the ones that carried stream_options.
type usageServer struct {
	// refuse answers 400 to a request that carries stream_options: a server
	// that takes an unknown field for a bad request.
	refuse bool
	// fail answers 400 to every chat request after the first failAfter.
	fail      bool
	failAfter int32
	// failWith is the message of such a 400; "%s" in it becomes "with" or
	// "without", by whether the request carried stream_options.
	failWith   string
	all, asked atomic.Int32
}

func (s *usageServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stream        bool `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	n := s.all.Add(1)
	how := "without"
	if req.StreamOptions != nil {
		s.asked.Add(1)
		how = "with"
	}
	switch {
	case s.fail && n > s.failAfter:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.ReplaceAll(s.failWith, "%s", how))
		return
	case s.refuse && req.StreamOptions != nil:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"Unrecognized request argument supplied: stream_options","type":"invalid_request_error"}}`)
		return
	case !req.Stream:
		if req.StreamOptions != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"stream_options is only allowed when stream is on"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":33,"completion_tokens":24,"total_tokens":57}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	frames := []string{`{"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}`}
	if req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
		frames = append(frames, `{"choices":[],"usage":{"prompt_tokens":33,"completion_tokens":24,"total_tokens":57}}`)
	}
	for _, f := range append(frames, "[DONE]") {
		_, _ = io.WriteString(w, "data: "+f+"\n\n")
	}
}

// streamed takes one streamed reply whole: its text and the usage its last
// chunk carried.
func streamed(t *testing.T, llm model.LLM) (text string, usage *model.Usage, err error) {
	t.Helper()
	ch, err := llm.GenerateStream(context.Background(), model.GenerateRequest{Messages: []model.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		return "", nil, err
	}
	for c := range ch {
		if c.Error != nil {
			return text, nil, c.Error
		}
		text += c.Delta
		if c.Usage != nil {
			usage = c.Usage
		}
	}
	return text, usage, nil
}

// A streamed reply carries its token counts only when the request asked, so
// the request asks (TEN-626: every streamed turn was recorded with zero
// tokens). A request that is not streamed does not carry the field.
func TestVLLM_GenerateStreamAsksForTokenCounts(t *testing.T) {
	srv := &usageServer{}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	llm := newBackend(t, ts)

	text, usage, err := streamed(t, llm)
	if err != nil || text != "hello" {
		t.Fatalf("the stream: %q, %v", text, err)
	}
	if usage == nil || usage.PromptTokens != 33 || usage.CompletionTokens != 24 || usage.TotalTokens != 57 {
		t.Fatalf("usage = %+v, want the server's 33 prompt and 24 completion tokens", usage)
	}
	if srv.all.Load() != 1 || srv.asked.Load() != 1 {
		t.Errorf("%d requests, %d with stream_options; want one request that asks", srv.all.Load(), srv.asked.Load())
	}

	resp, err := llm.Generate(context.Background(), model.GenerateRequest{Messages: []model.Message{{Role: "user", Content: "hi"}}})
	if err != nil || resp.Usage.TotalTokens != 57 {
		t.Fatalf("a request that is not streamed: %+v, %v", resp, err)
	}
	if srv.asked.Load() != 1 {
		t.Error("a request that is not streamed carried stream_options")
	}
}

// A server that refuses a request for its stream_options is asked once more
// without, and not sent the field again: the turn is answered, without
// counts, and at the cost of one request.
func TestVLLM_GenerateStreamServerRefusesStreamOptions(t *testing.T) {
	srv := &usageServer{refuse: true}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	llm := newBackend(t, ts)

	text, usage, err := streamed(t, llm)
	if err != nil || text != "hello" || usage != nil {
		t.Fatalf("the first stream: %q, usage %+v, %v; want the answer, without counts", text, usage, err)
	}
	if srv.all.Load() != 2 || srv.asked.Load() != 1 {
		t.Fatalf("%d requests, %d with stream_options; want the refused one and one without", srv.all.Load(), srv.asked.Load())
	}
	if text, _, err := streamed(t, llm); err != nil || text != "hello" {
		t.Fatalf("the second stream: %q, %v", text, err)
	}
	if srv.all.Load() != 3 || srv.asked.Load() != 1 {
		t.Errorf("after the second stream: %d requests, %d with stream_options; want the field not sent again", srv.all.Load(), srv.asked.Load())
	}
}

// A refusal is the request's own when the server refuses it without the
// field too: the caller gets the first refusal, and the next request asks
// again.
func TestVLLM_GenerateStreamRefusalOfTheRequestItself(t *testing.T) {
	srv := &usageServer{fail: true, failWith: `{"error":{"message":"bad request, sent %s the field"}}`}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	llm := newBackend(t, ts)

	_, _, err := streamed(t, llm)
	if !errors.Is(err, model.ErrInvalidRequest) || !strings.Contains(err.Error(), "sent with the field") {
		t.Fatalf("err = %v, want the first refusal as an invalid request", err)
	}
	if srv.all.Load() != 2 || srv.asked.Load() != 1 {
		t.Fatalf("%d requests, %d with stream_options; want one of each", srv.all.Load(), srv.asked.Load())
	}
	if _, _, err := streamed(t, llm); err == nil {
		t.Fatal("the second request was answered")
	}
	if srv.asked.Load() != 2 {
		t.Errorf("%d requests with stream_options, want 2: nothing says yet that the server refuses the field", srv.asked.Load())
	}
}

// Once the server has answered a request that carried the field, a 400 is
// about the request and costs one request, as before.
func TestVLLM_GenerateStreamRefusalAfterAnAnswerIsNotTriedAgain(t *testing.T) {
	srv := &usageServer{fail: true, failAfter: 1, failWith: `{"error":{"message":"bad request"}}`}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	llm := newBackend(t, ts)

	if _, usage, err := streamed(t, llm); err != nil || usage == nil {
		t.Fatalf("the first stream: usage %+v, %v", usage, err)
	}
	if _, _, err := streamed(t, llm); !errors.Is(err, model.ErrInvalidRequest) {
		t.Fatalf("err = %v, want an invalid request", err)
	}
	if srv.all.Load() != 2 {
		t.Errorf("%d requests, want 2: the refused one was sent again", srv.all.Load())
	}
}

// A context overflow is a 400 too, and is never the field's fault: it goes
// to the caller at once, which compacts and asks again.
func TestVLLM_GenerateStreamOverflowIsNotTriedAgain(t *testing.T) {
	srv := &usageServer{fail: true, failWith: `{"error":{"message":"This model's maximum context length is 4096 tokens"}}`}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	llm := newBackend(t, ts)

	if _, _, err := streamed(t, llm); !errors.Is(err, model.ErrContextOverflow) {
		t.Fatalf("err = %v, want a context overflow", err)
	}
	if srv.all.Load() != 1 {
		t.Errorf("%d requests, want 1", srv.all.Load())
	}
}
