package vllm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"tenant/internal/model"
)

func TestVLLM_CachedTokens(t *testing.T) {
	const counts = `"prompt_tokens":100,"completion_tokens":5,"total_tokens":105`
	steps := []struct {
		name     string
		usage    string
		cached   int
		reported bool
	}{
		{"no details, none seen yet", `{` + counts + `}`, 0, false},
		{"null details, none seen yet", `{` + counts + `,"prompt_tokens_details":null}`, 0, false},
		{"null count, none seen yet", `{` + counts + `,"prompt_tokens_details":{"cached_tokens":null}}`, 0, false},
		{"details of another shape", `{` + counts + `,"prompt_tokens_details":"x"}`, 0, false},
		{"a count of another shape", `{` + counts + `,"prompt_tokens_details":{"cached_tokens":"96"}}`, 0, false},
		{"a count", `{` + counts + `,"prompt_tokens_details":{"cached_tokens":96}}`, 96, true},
		{"no details after a count", `{` + counts + `}`, 0, true},
		{"more than the prompt", `{` + counts + `,"prompt_tokens_details":{"cached_tokens":250}}`, 100, true},
		{"below zero", `{` + counts + `,"prompt_tokens_details":{"cached_tokens":-4}}`, 0, true},
	}
	serve := func(t *testing.T) model.LLM {
		var n atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Stream bool `json:"stream"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			i := int(n.Add(1)) - 1
			if i >= len(steps) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if !req.Stream {
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":`+steps[i].usage+`}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, f := range []string{`{"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}`, `{"choices":[],"usage":` + steps[i].usage + `}`, "[DONE]"} {
				_, _ = io.WriteString(w, "data: "+f+"\n\n")
			}
		}))
		t.Cleanup(ts.Close)
		return newBackend(t, ts)
	}
	check := func(t *testing.T, call func() (*model.Usage, error)) {
		for _, s := range steps {
			got, err := call()
			if err != nil || got == nil {
				t.Fatalf("%s: usage %+v, %v", s.name, got, err)
			}
			want := model.Usage{PromptTokens: 100, CompletionTokens: 5, TotalTokens: 105, CachedTokens: s.cached, CacheReported: s.reported}
			if *got != want {
				t.Errorf("%s: usage = %+v, want %+v", s.name, *got, want)
			}
		}
	}

	t.Run("generate", func(t *testing.T) {
		llm := serve(t)
		check(t, func() (*model.Usage, error) {
			resp, err := llm.Generate(context.Background(), model.GenerateRequest{Messages: []model.Message{{Role: "user", Content: "hi"}}})
			if err != nil {
				return nil, err
			}
			return &resp.Usage, nil
		})
	})
	t.Run("stream", func(t *testing.T) {
		llm := serve(t)
		check(t, func() (*model.Usage, error) {
			_, usage, err := streamed(t, llm)
			return usage, err
		})
	})
}
