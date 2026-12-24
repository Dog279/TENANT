package agent_test

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/backend/vllm"
)

const (
	liveFact    = "The code word is heron-42."
	liveLookup  = "Call lookup_code once and tell me the code word it returns."
	liveRecall  = "Which code word did lookup_code return earlier in this conversation? Do not call it again."
	liveNothing = "There is no code word on record."
)

var lookupSpec = model.ToolSpec{
	Name:        "lookup_code",
	Description: "Returns the code word on record. Safe to repeat.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
}

type liveServer struct{ url, model, toolFormat string }

func liveModel(t *testing.T) liveServer {
	t.Helper()
	s := liveServer{os.Getenv("TENANT_LIVE_MODEL_URL"), os.Getenv("TENANT_LIVE_MODEL"), cmp.Or(os.Getenv("TENANT_LIVE_MODEL_TOOL_FORMAT"), "openai")}
	if s.url == "" || s.model == "" {
		t.Skip("set TENANT_LIVE_MODEL_URL=http://host:port and TENANT_LIVE_MODEL=<name> to check against a real model server")
	}
	return s
}

func (s liveServer) router(t *testing.T) *model.Router {
	t.Helper()
	reg := model.NewEmptyRegistry()
	for _, p := range []model.Profile{
		{ID: "live-planner", Role: model.RolePlanner, ReserveSystemPrompt: 2048, ReserveToolDefs: 1024, ReserveResponse: 4096},
		{ID: "live-summarizer", Role: model.RoleSummarizer, ReserveResponse: 4096},
		{ID: "live-embedder", Role: model.RoleEmbedder, Backend: "echo", Endpoint: "echo://local", Model: "echo", EmbedDim: echo.EmbedDim},
	} {
		if p.Backend == "" {
			p.Backend, p.Endpoint, p.Model = "vllm", s.url, s.model
		}
		p.ProviderKind, p.ToolFormat = p.Backend, s.toolFormat
		p.ContextLength, p.OperationalContextBudget = 32000, 25600
		p.EstimateTokensOnly, p.RequestTimeout = true, 2*time.Minute
		p.MaxToolsPerCall, p.MaxParallelTools, p.PlanLoopCeiling = 1, 1, 3
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	r := model.NewRouter(reg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.RegisterBackend("vllm", vllm.New)
	r.RegisterBackend("echo", echo.New)
	return r
}

func (s liveServer) rig(t *testing.T, dir, session, answer string, mutate ...func(*agent.Config)) sessionRig {
	t.Helper()
	live := func(c *agent.Config) {
		c.Router, c.Stream = s.router(t), true
		c.Compactor = &compress.Compressor{Router: c.Router, TailTokens: 1}
	}
	return rig(t, dir, session, []model.ToolSpec{lookupSpec}, dispatchOK(answer), append([]func(*agent.Config){live}, mutate...)...)
}

func liveTurn(t *testing.T, r sessionRig, query string) *agent.TurnResult {
	t.Helper()
	res, err := r.Turn(context.Background(), agent.TurnRequest{UserQuery: query})
	if err != nil {
		t.Fatalf("%.80s: %v", query, err)
	}
	if res.Error != nil {
		t.Fatalf("%.80s: %v", query, res.Error)
	}
	t.Logf("%.80q -> %q after %d tool calls", query, res.Response, len(res.ToolTrace))
	return res
}

func liveNames(t *testing.T, r sessionRig, query string) *agent.TurnResult {
	t.Helper()
	res := liveTurn(t, r, query)
	if !strings.Contains(strings.ToLower(res.Response), "heron-42") {
		t.Errorf("the answer to %.80q does not name the code word: %q", query, res.Response)
	}
	return res
}

func TestLoadSession_LiveModel(t *testing.T) {
	s := liveModel(t)
	t.Run("tool calls", func(t *testing.T) {
		dir := t.TempDir()
		if res := liveNames(t, s.rig(t, dir, "sess-a", liveFact), liveLookup); len(res.ToolTrace) == 0 {
			t.Fatal("the model called no tool, so there is no call to reload")
		}
		b := s.rig(t, dir, "sess-b", liveNothing)
		if got := b.load(t, "sess-a"); got.Messages < 4 || got.Repaired+got.Dropped+got.Skipped+got.Clipped != 0 || got.Compacted {
			t.Errorf("loaded %+v, want the whole session and nothing repaired", got)
		}
		liveNames(t, b, liveRecall)
	})
	t.Run("interrupted", func(t *testing.T) {
		dir := t.TempDir()
		cut := archive.Event{Role: "assistant", ToolCalls: []archive.ToolCall{{ID: "call00001", Name: "lookup_code", Arguments: json.RawMessage(`{}`)}}}
		save(t, dir, "sess-a", said("user", liveLookup), cut)
		b := s.rig(t, dir, "sess-b", liveFact)
		if got := b.load(t, "sess-a"); got.Messages != 3 || got.Repaired != 1 {
			t.Errorf("loaded %+v, want 3 messages, one of them the repaired result", got)
		}
		if res := liveNames(t, b, "Try again"); len(res.ToolTrace) == 0 {
			t.Error("the code word was named without the call being made again")
		}
	})
	t.Run("compaction", func(t *testing.T) { liveCompaction(t, s) })
}

func liveCompaction(t *testing.T, s liveServer) {
	dir, copied := t.TempDir(), t.TempDir()
	a := s.rig(t, dir, "sess-a", liveFact)
	liveNames(t, a, liveLookup+" Ignore this filler: "+strings.Repeat("lorem ipsum ", 500))
	for _, fruit := range []string{"pear", "plum", "fig"} {
		liveTurn(t, a, "Reply with the single word "+fruit+".")
	}
	before, after, _, busy, err := a.CompactNow(context.Background())
	if busy || err != nil || after >= before {
		t.Fatalf("the live session was not compacted: %d to %d messages, busy %v, %v", before, after, busy, err)
	}
	if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	t.Run("comes back in full", func(t *testing.T) {
		b := s.rig(t, dir, "sess-b", liveNothing)
		if got := b.load(t, "sess-a"); got.Messages != before || got.Compacted {
			t.Errorf("loaded %+v, want all %d messages", got, before)
		}
		liveNames(t, b, liveRecall)
	})
	t.Run("compacted on load", func(t *testing.T) {
		b := s.rig(t, copied, "sess-b", liveNothing, budget(t, 3500))
		if got := b.load(t, "sess-a"); got.Messages >= before || !got.Compacted {
			t.Errorf("loaded %+v, want fewer than %d messages", got, before)
		}
		liveNames(t, b, liveRecall)
	})
}
