package vllm_test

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

	"tenant/internal/logs/event"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
	"tenant/internal/model/backend/vllm"
)

const testSchema = `{"type":"object","properties":{"merge":{"type":"boolean"},"fact":{"type":"string"}},"required":["merge"]}`

const wireFormat = `{"type":"json_schema","json_schema":{"name":"reply","schema":` + testSchema + `}}`

const proseReply = "Sure, here it is: {\"merge\":false} Anything else?"

type schemaServer struct {
	mu         sync.Mutex
	bodies     []map[string]json.RawMessage
	status     int
	message    string
	schemaOnly bool
	bareStatus int
}

func (s *schemaServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.bodies = append(s.bodies, body)
	status, message, schemaOnly := s.status, s.message, s.schemaOnly
	if body["response_format"] == nil && s.bareStatus != 0 {
		status = s.bareStatus
	}
	s.mu.Unlock()
	how := "without"
	if body["response_format"] != nil {
		how = "with"
	}
	if status != 0 && (how == "with" || !schemaOnly) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"`+message+`, sent `+how+` the field"}}`)
		return
	}
	if string(body["stream"]) == "true" {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		return
	}
	reply, _ := json.Marshal(proseReply)
	_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":`+string(reply)+`},"finish_reason":"stop"}]}`)
}

func (s *schemaServer) formats() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.bodies))
	for i, b := range s.bodies {
		out[i] = string(b["response_format"])
		if b["guided_json"] != nil {
			out[i] += " guided_json"
		}
	}
	return out
}

func wantFormats(t *testing.T, s *schemaServer, want ...string) {
	t.Helper()
	got := s.formats()
	if strings.Join(got, "\n") != strings.Join(want, "\n") || len(got) != len(want) {
		t.Fatalf("response_format per request = %q, want %q", got, want)
	}
}

func startSchemaServer(t *testing.T, s *schemaServer) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return ts
}

func newGrammarBackend(t *testing.T, ts *httptest.Server) model.LLM {
	t.Helper()
	b, err := vllm.New(context.Background(), model.Profile{
		ID:              "test",
		Backend:         "vllm",
		Endpoint:        ts.URL,
		Model:           "test-model",
		ProviderKind:    "vllm",
		SupportsGrammar: true,
	}, nil)
	if err != nil {
		t.Fatalf("vllm.New: %v", err)
	}
	return b.(model.LLM)
}

func schemaRequest() model.GenerateRequest {
	return model.GenerateRequest{
		Messages:   []model.Message{{Role: "user", Content: "Reply with JSON only."}},
		JSONSchema: json.RawMessage(testSchema),
	}
}

func refusals(rec *eventtest.Recorder) []*event.Event {
	var out []*event.Event
	for _, e := range rec.Events() {
		if e.Provider == "model" && e.ID == 2015 {
			out = append(out, e)
		}
	}
	return out
}

func TestVLLM_GenerateAsksForTheSchemaInResponseFormat(t *testing.T) {
	plain := schemaRequest()
	plain.JSONSchema = nil
	for _, tc := range []struct {
		name    string
		backend func(*testing.T, *httptest.Server) model.LLM
		req     model.GenerateRequest
		want    string
	}{
		{"self-hosted, a schema", newGrammarBackend, schemaRequest(), wireFormat},
		{"self-hosted, no schema", newGrammarBackend, plain, ""},
		{"no grammar support, a schema", newBackend, schemaRequest(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &schemaServer{}
			resp, err := tc.backend(t, startSchemaServer(t, srv)).Generate(context.Background(), tc.req)
			if err != nil || resp.Text != proseReply {
				t.Fatalf("Generate: %+v, %v", resp, err)
			}
			wantFormats(t, srv, tc.want)
		})
	}
}

func TestVLLM_GenerateServerRefusesTheSchema(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			rec := eventtest.Capture(t)
			srv := &schemaServer{status: status, message: "response_format is not supported", schemaOnly: true}
			llm := newGrammarBackend(t, startSchemaServer(t, srv))

			for range 2 {
				resp, err := llm.Generate(context.Background(), schemaRequest())
				if err != nil || resp.Text != proseReply {
					t.Fatalf("Generate: %+v, %v; want the reply without the field", resp, err)
				}
			}
			wantFormats(t, srv, wireFormat, "", "")

			got := refusals(rec)
			if len(got) != 1 {
				t.Fatalf("%d model/2015 events, want 1", len(got))
			}
			var refusal string
			for _, f := range got[0].Data {
				if f.Key == "err" {
					refusal = f.Text()
				}
			}
			if !strings.Contains(refusal, "response_format is not supported") {
				t.Errorf("err = %q, want the server's refusal", refusal)
			}
		})
	}
}

func TestVLLM_GenerateRefusalOfTheRequestItself(t *testing.T) {
	rec := eventtest.Capture(t)
	srv := &schemaServer{status: http.StatusBadRequest, message: "bad request"}
	llm := newGrammarBackend(t, startSchemaServer(t, srv))

	for range 2 {
		_, err := llm.Generate(context.Background(), schemaRequest())
		if !errors.Is(err, model.ErrInvalidRequest) || !strings.Contains(err.Error(), "sent with the field") {
			t.Fatalf("err = %v, want the first refusal as an invalid request", err)
		}
	}
	wantFormats(t, srv, wireFormat, "", wireFormat, "")
	if got := refusals(rec); len(got) != 0 {
		t.Errorf("%d model/2015 events, want none: nothing says the server refuses the field", len(got))
	}
}

func TestVLLM_GenerateReportsAPassingFailureOfTheSecondRequest(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusTooManyRequests:     model.ErrRateLimited,
		http.StatusInternalServerError: model.ErrInternal,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			rec := eventtest.Capture(t)
			srv := &schemaServer{status: http.StatusBadRequest, message: "no", bareStatus: status}
			llm := newGrammarBackend(t, startSchemaServer(t, srv))
			for range 2 {
				if _, err := llm.Generate(context.Background(), schemaRequest()); !errors.Is(err, want) || !strings.Contains(err.Error(), "sent without the field") {
					t.Fatalf("err = %v, want the second answer, %v", err, want)
				}
			}
			wantFormats(t, srv, wireFormat, "", wireFormat, "")
			if got := refusals(rec); len(got) != 0 {
				t.Errorf("%d model/2015 events, want none", len(got))
			}
		})
	}
}

func TestVLLM_GenerateSchemaIsNotRetriedOnOtherErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		message string
		want    error
	}{
		{"context overflow", http.StatusBadRequest, "This model's maximum context length is 4096 tokens", model.ErrContextOverflow},
		{"bad key", http.StatusUnauthorized, "unauthorized", model.ErrInvalidRequest},
		{"rate limited", http.StatusTooManyRequests, "slow down", model.ErrRateLimited},
		{"server fault", http.StatusInternalServerError, "boom", model.ErrInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &schemaServer{status: tc.status, message: tc.message}
			_, err := newGrammarBackend(t, startSchemaServer(t, srv)).Generate(context.Background(), schemaRequest())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			wantFormats(t, srv, wireFormat)
		})
	}
}

func TestVLLM_GenerateStreamCarriesTheSchema(t *testing.T) {
	eventtest.Capture(t)
	srv := &schemaServer{}
	llm := newGrammarBackend(t, startSchemaServer(t, srv))
	stream := func() {
		t.Helper()
		ch, err := llm.GenerateStream(context.Background(), schemaRequest())
		if err != nil {
			t.Fatalf("GenerateStream: %v", err)
		}
		for c := range ch {
			if c.Error != nil {
				t.Fatalf("stream: %v", c.Error)
			}
		}
	}

	stream()
	wantFormats(t, srv, wireFormat)

	srv.mu.Lock()
	srv.status, srv.message, srv.schemaOnly = http.StatusBadRequest, "response_format is not supported", true
	srv.mu.Unlock()
	if _, err := llm.Generate(context.Background(), schemaRequest()); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	stream()
	wantFormats(t, srv, wireFormat, wireFormat, "", "")
}
