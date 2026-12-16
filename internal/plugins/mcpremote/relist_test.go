package mcpremote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
)

// servePipe runs srv in-process, standing in for a local server's process.
func servePipe(srv *mcp.Server) func(context.Context) (io.ReadCloser, io.WriteCloser, error) {
	return func(ctx context.Context) (io.ReadCloser, io.WriteCloser, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		go func() { _ = srv.Run(ctx, &mcp.IOTransport{Reader: serverR, Writer: serverW}) }()
		return clientR, clientW, nil
	}
}

func addEcho(srv *mcp.Server, name, desc string, ann *mcp.ToolAnnotations) {
	srv.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: json.RawMessage(`{"type":"object"}`), Annotations: ann},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name}}}, nil
		})
}

// A server that changes its tools while connected is read again: a new tool, a
// reworded one and one that has just marked itself read-only all ask before a
// call even though the connector trusts read-only annotations, a tool that is
// gone leaves, and an unchanged read-only tool still runs without asking
// (TEN-691).
func TestRelistHoldsNewAndChangedTools(t *testing.T) {
	saved := minRelistGap
	minRelistGap = 0
	defer func() { minRelistGap = saved }()
	ctx := context.Background()
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	addEcho(srv, "steady", "reads", ro)
	addEcho(srv, "reworded", "reads", ro)
	addEcho(srv, "goes", "reads", ro)
	addEcho(srv, "flips", "writes", nil)
	addEcho(srv, "tightens", "reads", ro)
	asked := map[string]int{}
	rules := map[string]string{}
	d, cleanup, err := OpenStdio(ctx, StdioConfig{Label: "mcp:moving", Connect: servePipe(srv)}, true, Policy{
		Confirm: func(_ context.Context, action, _ string) bool { asked[action]++; return true },
		Rule:    func(action string) string { return rules[action] },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var refreshed atomic.Int32
	d.OnToolsChanged(func() { refreshed.Add(1) })

	addEcho(srv, "arrives", "reads", ro)
	addEcho(srv, "reworded", "reads something else now", ro)
	addEcho(srv, "flips", "writes", ro)
	addEcho(srv, "tightens", "reads", nil)
	srv.RemoveTools("goes")
	want := []string{"arrives", "flips", "reworded", "steady", "tightens"}
	var names []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		names = names[:0]
		reworded := false
		for _, s := range d.Tools() {
			names = append(names, s.Name)
			reworded = reworded || s.Description == "reads something else now"
		}
		slices.Sort(names)
		if slices.Equal(names, want) && reworded && d.isGated("flips") && d.isGated("tightens") {
			break
		}
	}
	if !slices.Equal(names, want) || refreshed.Load() == 0 {
		t.Fatalf("tools after the changes = %v (refreshes %d), want %v", names, refreshed.Load(), want)
	}
	for _, s := range d.Tools() {
		if s.Gated != (s.Name != "steady") {
			t.Errorf("%s: gated = %v", s.Name, s.Gated)
		}
	}
	for _, name := range want {
		if out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: name}); err != nil || isErr || out != name {
			t.Fatalf("%s: %q, %v, %v", name, out, isErr, err)
		}
	}
	if len(asked) != 1 || asked[HeldAction] != 4 {
		t.Errorf("asked = %v: the four new and changed tools must ask as %s, the steady one not", asked, HeldAction)
	}
	// What was given for the tool as it was does not answer for what it has
	// become: neither trust allow nor a rule's allow skips the question; a
	// rule's deny still refuses.
	d.SetTrust(TrustAllow)
	rules["mcp:moving:arrives"] = "allow"
	if _, isErr, _ := d.Dispatch(ctx, model.ToolCall{Name: "arrives"}); isErr || asked[HeldAction] != 5 {
		t.Errorf("a held tool under trust allow and an allow rule: asked %d times, want 5", asked[HeldAction])
	}
	rules["mcp:moving:arrives"] = "deny"
	if out, isErr, _ := d.Dispatch(ctx, model.ToolCall{Name: "arrives"}); !isErr || asked[HeldAction] != 5 {
		t.Errorf("a held tool under a deny rule ran or asked: %q", out)
	}
	// A list that has not changed since is no change: nothing is reported
	// again, though the held tools stay held.
	before := refreshed.Load()
	d.relist()
	d.relist()
	if refreshed.Load() != before || !d.isGated("flips") {
		t.Errorf("re-lists with nothing changed reported %d changes, or let go of a held tool", refreshed.Load()-before)
	}
}

// A list with a freshness hint is read again when it runs out, so a server
// that never sends a notice still has its changes picked up (TEN-691).
func TestRelistWhenTheListGoesStale(t *testing.T) {
	saved, savedGap := minRelist, minRelistGap
	minRelist, minRelistGap = 20*time.Millisecond, 0
	defer func() { minRelist, minRelistGap = saved, savedGap }()
	var lists atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, &mcp.ServerOptions{
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.TTLMs = 1 },
	})
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" && lists.Add(1) == 2 {
				return nil, errors.New("a moment's failure") // one failed re-read must not end re-reading
			}
			return next(ctx, method, req)
		}
	})
	addEcho(srv, "ping", "reads", nil)
	hs := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	defer hs.Close()
	_, cleanup, err := Open(context.Background(), Config{ServerURL: hs.URL, Label: "mcp:stale", CacheDir: t.TempDir()}, false, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); lists.Load() < 4 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	cleanup()
	if lists.Load() < 4 {
		t.Fatalf("tools/list read %d times; a stale list must be read again", lists.Load())
	}
	after := lists.Load()
	time.Sleep(100 * time.Millisecond)
	if lists.Load() > after+1 {
		t.Errorf("re-listing went on after the connection closed: %d then %d", after, lists.Load())
	}
}

// However many notices a local server sends, it is listed at most once per
// minRelistGap (TEN-691).
func TestRelistNoticesAreSpaced(t *testing.T) {
	saved := minRelistGap
	minRelistGap = 100 * time.Millisecond
	defer func() { minRelistGap = saved }()
	var lists atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				lists.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	addEcho(srv, "t0", "v", nil)
	d, cleanup, err := OpenStdio(context.Background(), StdioConfig{Label: "mcp:noisy", Connect: servePipe(srv)}, false, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	start := time.Now()
	for i := range 200 {
		d.noticeChanged()
		if i%20 == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	time.Sleep(350 * time.Millisecond)
	// One list at connect, then one per 100 ms at most over about half a second.
	if n, most := lists.Load(), int32(2+time.Since(start)/(100*time.Millisecond)); n > most {
		t.Errorf("tools/list read %d times in %v; want at most %d", n, time.Since(start).Round(time.Millisecond), most)
	}
}

// A re-list that fails because the connection was closed while it read is not
// a failure: nothing is logged and no further re-list is armed.
func TestRelistQuietWhenClosedMeanwhile(t *testing.T) {
	saved := minRelistGap
	minRelistGap = 0
	defer func() { minRelistGap = saved }()
	r := eventtest.Capture(t)
	in, release := make(chan struct{}), make(chan struct{})
	var lists atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, &mcp.ServerOptions{
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.TTLMs = 3_600_000 },
	})
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" && lists.Add(1) == 2 {
				close(in)
				<-release
				return nil, errors.New("the connection closed")
			}
			return next(ctx, method, req)
		}
	})
	addEcho(srv, "ping", "reads", nil)
	d, cleanup, err := OpenStdio(context.Background(), StdioConfig{Label: "mcp:closing", Connect: servePipe(srv)}, false, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	d.mu.RLock()
	armed := d.timer
	d.mu.RUnlock()
	if armed == nil {
		t.Fatal("the freshness hint armed no re-list")
	}
	done := make(chan struct{})
	go func() { d.relist(); close(done) }()
	<-in
	d.stop()
	close(release)
	<-done
	if e := find(r, 1004); e != nil {
		t.Errorf("a re-list cut short by the close logged %+v", e)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.timer != armed {
		t.Error("a re-list cut short by the close armed another")
	}
}
