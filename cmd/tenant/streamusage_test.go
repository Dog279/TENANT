package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/backend/vllm"
	"tenant/internal/runtrace"

	usagestore "tenant/internal/memory/usage"
)

// A streamed turn on an OpenAI-compatible server leaves its token counts in
// the run record (runs.db) and in the usage ledger (usage.db), as serve wires
// them. The server is one that sends a stream's counts only when the request
// asked for them, which is what vLLM and Ollama do: before TEN-626 the
// request did not ask, and both recorded zero tokens for every such turn.
func TestStreamedTurnRecordsItsTokens(t *testing.T) {
	asked := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/tokenize":
			_, _ = io.WriteString(w, `{"count":7}`)
		case "/v1/chat/completions":
			var req struct {
				Stream        bool `json:"stream"`
				StreamOptions *struct {
					IncludeUsage bool `json:"include_usage"`
				} `json:"stream_options"`
			}
			_ = json.Unmarshal(body, &req)
			if !req.Stream {
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}`+"\n\n")
			if req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
				asked++
				_, _ = io.WriteString(w, `data: {"choices":[],"usage":{"prompt_tokens":33,"completion_tokens":24,"total_tokens":57}}`+"\n\n")
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	data := t.TempDir()
	c := &commonFlags{backend: "vllm", vllmModel: "test-model", agent: "main", dataDir: data, cfgDir: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	reg := model.NewEmptyRegistry()
	for _, p := range vllmGenProfiles(genProfileOpts{endpoint: ts.URL, model: c.vllmModel, toolFmt: "openai"}) {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range echoProfiles() {
		if p.Role == model.RoleEmbedder {
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	router := model.NewRouter(reg, testLog())
	router.RegisterBackend("vllm", vllm.New)
	router.RegisterBackend("echo", echo.New)

	runs, err := runtrace.Open(filepath.Join(data, "runs.db"), effectiveRunTraceConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	ledger, err := usagestore.Open(filepath.Join(data, "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()

	tools := composite{shared: newToolMux(), local: newToolMux(), agentID: c.agent}
	ag, err := agent.New(agent.Config{
		AgentID: c.agent, Router: router, Working: working.New(), Runs: runs, Tools: tools, Dispatcher: tools, Logger: testLog(),
		Stream: true, // as serve and the terminal UI run their agent
		Observer: func(e agent.Event) { // serve's observeMain
			if e.Kind == agent.EventUsage {
				recordUsage(ctx, ledger, c, e.PromptTokens, e.CompletionTokens, e.TraceID)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := newTurnGateConfigured(ag, turnSchedulerConfig{}).Turn(ctx, agent.TurnRequest{UserQuery: "say hello", RouteSurface: agent.RouteSurfaceDashboard})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response != "hello" || asked == 0 {
		t.Fatalf("the turn answered %q, and %d streamed requests asked for their counts", res.Response, asked)
	}

	run, err := runs.Get(ctx, res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if run.PromptTokens != 33*asked || run.CompletionTokens != 24*asked {
		t.Errorf("runs.db has %d prompt and %d completion tokens for the turn, want %d and %d",
			run.PromptTokens, run.CompletionTokens, 33*asked, 24*asked)
	}
	var in, out, rows int
	if err := ledger.DB().QueryRowContext(ctx,
		`SELECT count(*), coalesce(sum(tokens_in), 0), coalesce(sum(tokens_out), 0) FROM token_usage WHERE trace_id = ? AND model = ?`,
		res.TraceID, c.vllmModel).Scan(&rows, &in, &out); err != nil {
		t.Fatal(err)
	}
	if rows != asked || in != 33*asked || out != 24*asked {
		t.Errorf("usage.db has %d rows with %d in and %d out for the turn, want %d rows with %d and %d", rows, in, out, asked, 33*asked, 24*asked)
	}
}
