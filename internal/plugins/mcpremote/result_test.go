package mcpremote

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/model"
)

func TestResultGivesStructuredContentAndNamesDroppedBlocks(t *testing.T) {
	ctx := context.Background()
	results := map[string]*mcp.CallToolResult{
		"structured_only": {StructuredContent: map[string]any{"total": 42, "unit": "EUR"}},
		"mixed": {Content: []mcp.Content{&mcp.TextContent{Text: "The total is in the data."}},
			StructuredContent: map[string]any{"total": 42}},
		"same_twice": {Content: []mcp.Content{&mcp.TextContent{Text: `{"total": 42}`}},
			StructuredContent: map[string]any{"total": 42}},
		"blocks": {Content: []mcp.Content{&mcp.TextContent{Text: "chart attached"},
			&mcp.ImageContent{Data: []byte("png"), MIMEType: "image/png"},
			&mcp.ResourceLink{URI: "file:///report.pdf", Name: "report"}}},
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	for name, res := range results {
		tool := &mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
		if name == "structured_only" {
			tool.OutputSchema = json.RawMessage(`{"type":"object","properties":{"total":{"type":"number"},"unit":{"type":"string"}}}`)
		}
		srv.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return res, nil })
	}
	d, cleanup, err := OpenStdio(ctx, StdioConfig{Label: "mcp:shapes", Connect: func(ctx context.Context) (io.ReadCloser, io.WriteCloser, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		go func() { _ = srv.Run(ctx, &mcp.IOTransport{Reader: serverR, Writer: serverW}) }()
		return clientR, clientW, nil
	}}, true, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	call := func(name string) string {
		out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: name})
		if err != nil || isErr {
			t.Fatalf("%s: %q, %v, %v", name, out, isErr, err)
		}
		return out
	}
	if out := call("structured_only"); out != `{"total":42,"unit":"EUR"}` {
		t.Errorf("structured only = %q", out)
	}
	if out := call("mixed"); out != "The total is in the data.\n{\"total\":42}" {
		t.Errorf("mixed = %q", out)
	}
	if out := call("same_twice"); out != `{"total": 42}` {
		t.Errorf("text that says the same = %q, want it once", out)
	}
	out := call("blocks")
	for _, want := range []string{"chart attached", "[an image (image/png) was returned and is not shown]", "[a link to a resource was returned and not read: report file:///report.pdf]"} {
		if !strings.Contains(out, want) {
			t.Errorf("blocks = %q, missing %q", out, want)
		}
	}
	for _, s := range d.Tools() {
		if got := len(s.Returns) > 0; got != (s.Name == "structured_only") {
			t.Errorf("%s: return shape carried = %v", s.Name, got)
		}
		if b, _ := json.Marshal(s); strings.Contains(string(b), "outputSchema") || strings.Contains(string(b), "Returns") {
			t.Errorf("%s: the return shape reaches the model's tool JSON: %s", s.Name, b)
		}
	}
}

func TestAScriptGetsADeclaredShapeAsJSONAlone(t *testing.T) {
	ctx := context.Background()
	schema := json.RawMessage(`{"type":"object","properties":{"total":{"type":"number"}}}`)
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	add := func(name string, out json.RawMessage, res *mcp.CallToolResult) {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: out,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return res, nil })
	}
	mixed := func() *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "The total is in the data."}}, StructuredContent: map[string]any{"total": 42}}
	}
	add("shaped_mixed", schema, mixed())
	add("plain_mixed", nil, mixed())
	add("shaped_text_only", schema, &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "total: 42"}}})
	d, cleanup, err := OpenStdio(ctx, StdioConfig{Label: "mcp:shapes", Connect: func(ctx context.Context) (io.ReadCloser, io.WriteCloser, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		go func() { _ = srv.Run(ctx, &mcp.IOTransport{Reader: serverR, Writer: serverW}) }()
		return clientR, clientW, nil
	}}, true, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	call := func(ctx context.Context, name string) string {
		out, _, err := d.Dispatch(ctx, model.ToolCall{Name: name})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	script := model.MarkScriptCall(ctx)
	both := "The total is in the data.\n{\"total\":42}"
	for _, c := range []struct{ name, direct, fromScript string }{
		{"shaped_mixed", both, `{"total":42}`},
		{"plain_mixed", both, both},
		{"shaped_text_only", "total: 42", "total: 42"},
	} {
		if got := call(ctx, c.name); got != c.direct {
			t.Errorf("%s directly = %q, want %q", c.name, got, c.direct)
		}
		if got := call(script, c.name); got != c.fromScript {
			t.Errorf("%s from a script = %q, want %q", c.name, got, c.fromScript)
		}
	}
}
