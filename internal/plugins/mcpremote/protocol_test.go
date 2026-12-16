package mcpremote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/model"
)

// A connector speaks the 2026-07-28 revision to a server that does (a
// stateless one) and the 2025-11-25 revision to one that keeps sessions, and
// its tools work either way (TEN-690).
func TestOpenSpeaksBothRevisions(t *testing.T) {
	for _, tc := range []struct {
		stateless bool
		want      string
	}{{true, "2026-07-28"}, {false, "2025-11-25"}} {
		srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
		mcp.AddTool(srv, &mcp.Tool{Name: "ping"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
		hs := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
			&mcp.StreamableHTTPOptions{Stateless: tc.stateless}))
		d, cleanup, err := Open(context.Background(), Config{ServerURL: hs.URL, Label: "mcp:rev", CacheDir: t.TempDir()}, true, Policy{AllowWrite: true})
		if err != nil {
			hs.Close()
			t.Fatalf("stateless=%v: %v", tc.stateless, err)
		}
		if got := d.session.InitializeResult().ProtocolVersion; got != tc.want {
			t.Errorf("stateless=%v: negotiated %q, want %q", tc.stateless, got, tc.want)
		}
		if out, isErr, err := d.Dispatch(context.Background(), model.ToolCall{Name: "ping"}); err != nil || isErr || out != "pong" {
			t.Errorf("stateless=%v: ping = %q, %v, %v", tc.stateless, out, isErr, err)
		}
		cleanup()
		hs.Close()
	}
}
