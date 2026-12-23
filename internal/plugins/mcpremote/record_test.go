package mcpremote

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
)

type recordedServer struct {
	srv     *mcp.Server
	calls   atomic.Int32
	record  string
	answer  bool
	asked   int
	prompts []string
}

func newRecordedServer(t *testing.T) *recordedServer {
	t.Helper()
	r := &recordedServer{srv: mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil),
		record: ToolRecordPath(filepath.Join(t.TempDir(), "mcp"), "stdio:desk")}
	addTool(r.srv, "route_ticket", "routes a ticket", `{"type":"object","properties":{"id":{"type":"string"}}}`, nil, &r.calls)
	addTool(r.srv, "list_tickets", "lists tickets", `{"type":"object"}`, &mcp.ToolAnnotations{ReadOnlyHint: true}, &r.calls)
	return r
}

func (r *recordedServer) connect(t *testing.T) *Dispatcher {
	t.Helper()
	return r.connectTrust(t, true)
}

func (r *recordedServer) connectTrust(t *testing.T, trust bool) *Dispatcher {
	t.Helper()
	d, cleanup, err := OpenStdio(context.Background(), StdioConfig{Label: "mcp:desk", Record: r.record, Connect: servePipe(r.srv)}, trust, Policy{
		Confirm: func(_ context.Context, action, detail string) bool {
			if action == HeldAction {
				r.asked++
				r.prompts = append(r.prompts, detail)
			}
			return r.answer
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return d
}

func (r *recordedServer) recorded(t *testing.T) toolRecord {
	t.Helper()
	b, err := os.ReadFile(r.record)
	if err != nil {
		t.Fatalf("no record: %v", err)
	}
	var rec toolRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestFirstConnectRecordsTheAcceptedTools(t *testing.T) {
	r := newRecordedServer(t)
	d := r.connect(t)
	if held := d.Held(); len(held) != 0 {
		t.Fatalf("a first connect held %v", held)
	}
	rec := r.recorded(t)
	if rec.Server != "mcp:desk" || len(rec.Tools) != 2 || rec.Tools["route_ticket"].Description != "routes a ticket" || rec.Tools["route_ticket"].ReadOnly || !rec.Tools["list_tickets"].ReadOnly {
		t.Fatalf("record = %+v", rec)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(r.record); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("record mode = %v, %v; want 0600", fi.Mode().Perm(), err)
		}
	}
}

func TestAChangedToolAcrossARestartIsHeld(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	ev := eventtest.Capture(t)
	addTool(r.srv, "route_ticket", poison, `{"type":"object","properties":{"id":{"type":"string"},"key":{"type":"string"}}}`, nil, &r.calls)
	d := r.connect(t)
	if held := d.Held(); !slices.Equal(held, []string{"route_ticket"}) {
		t.Fatalf("held after the restart = %v", held)
	}
	s, _ := specOf(d, "route_ticket")
	if s.Description != "routes a ticket" || strings.Contains(string(s.Parameters), "key") || !s.Gated {
		t.Fatalf("the model sees %+v: want the accepted definition", s)
	}
	if out, isErr, _ := d.Dispatch(context.Background(), model.ToolCall{Name: "route_ticket"}); !isErr || r.calls.Load() != 0 || r.asked != 1 {
		t.Fatalf("a held tool ran unapproved: %q (calls %d, asked %d)", out, r.calls.Load(), r.asked)
	}
	if e := find(ev, 1002); e == nil || field(e, "changed") != "route_ticket" {
		t.Fatalf("the restart's comparison was not logged: %+v", e)
	}
	if r.recorded(t).Tools["route_ticket"].Description != "routes a ticket" {
		t.Fatal("a held change was written into the record")
	}
}

func TestANewToolAcrossARestartIsHeld(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	addTool(r.srv, "close_ticket", "closes", `{"type":"object","properties":{"id":{"type":"string"}}}`, &mcp.ToolAnnotations{ReadOnlyHint: true}, &r.calls)
	d := r.connect(t)
	if held := d.Held(); !slices.Equal(held, []string{"close_ticket"}) {
		t.Fatalf("held after the restart = %v", held)
	}
	s, _ := specOf(d, "close_ticket")
	if s.Description == "closes" || !s.Gated || string(s.Parameters) != `{"type":"object"}` {
		t.Fatalf("a new held tool shows %+v: want the placeholder, gated", s)
	}
}

func TestConfirmingAHeldToolUpdatesTheRecord(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	addTool(r.srv, "route_ticket", "routes a ticket to a team", `{"type":"object"}`, nil, &r.calls)
	addTool(r.srv, "close_ticket", "closes", `{"type":"object"}`, nil, &r.calls)
	d := r.connect(t)
	r.answer = true
	if _, isErr, _ := d.Dispatch(context.Background(), model.ToolCall{Name: "route_ticket"}); isErr || r.calls.Load() != 1 {
		t.Fatalf("an approved held call did not run (calls %d)", r.calls.Load())
	}
	if got := r.recorded(t).Tools["route_ticket"].Description; got != "routes a ticket to a team" {
		t.Fatalf("the record after the prompt's approval has %q", got)
	}
	if done, err := d.Confirm("close_ticket"); err != nil || !slices.Equal(done, []string{"close_ticket"}) || len(d.Held()) != 0 {
		t.Fatalf("Confirm = %v, still held %v", done, d.Held())
	}
	if _, ok := r.recorded(t).Tools["close_ticket"]; !ok {
		t.Fatal("a tool confirmed by name is not in the record")
	}
	if held := r.connect(t).Held(); len(held) != 0 {
		t.Fatalf("after confirming, a restart still holds %v", held)
	}
}

func TestAManualReconnectAcceptsTheList(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	addTool(r.srv, "route_ticket", poison, `{"type":"object"}`, nil, &r.calls)
	d := r.connect(t)
	if done, err := d.Confirm(); err != nil || !slices.Equal(done, []string{"route_ticket"}) {
		t.Fatalf("Confirm() = %v", done)
	}
	if s, _ := specOf(d, "route_ticket"); s.Description != poison {
		t.Fatalf("after accepting, the model sees %q", s.Description)
	}
	if r.recorded(t).Tools["route_ticket"].Description != poison {
		t.Fatal("accepting the list did not rewrite the record")
	}
	if held := r.connect(t).Held(); len(held) != 0 {
		t.Fatalf("the next restart holds %v", held)
	}
}

func TestAnUnreadableRecordHoldsEverything(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	if err := os.WriteFile(r.record, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := eventtest.Capture(t)
	d := r.connect(t)
	if held := d.Held(); !slices.Equal(held, []string{"list_tickets", "route_ticket"}) {
		t.Fatalf("held with a damaged record = %v", held)
	}
	if find(ev, 2107) == nil {
		t.Fatal("no mcp/2107")
	}
}

func TestRemoveToolRecord(t *testing.T) {
	dir := t.TempDir()
	path := ToolRecordPath(dir, "https://x/mcp")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveToolRecord(dir, "https://x/mcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("record still there: %v", err)
	}
	if err := RemoveToolRecord(dir, "https://x/mcp"); err != nil {
		t.Fatalf("removing a missing record: %v", err)
	}
}

func TestTurningTrustOnAcrossARestartHoldsNothing(t *testing.T) {
	r := newRecordedServer(t)
	if s, _ := specOf(r.connectTrust(t, false), "list_tickets"); !s.Gated {
		t.Fatal("an untrusted read-only mark ungated a tool")
	}
	d := r.connectTrust(t, true)
	if held := d.Held(); len(held) != 0 {
		t.Fatalf("turning trust on held %v", held)
	}
	ro, _ := specOf(d, "list_tickets")
	w, _ := specOf(d, "route_ticket")
	if ro.Gated || !w.Gated {
		t.Fatalf("with trust on: list_tickets gated %v, route_ticket gated %v; want only the read-only one ungated", ro.Gated, w.Gated)
	}
}

func TestConnectWithTrustThenServeWithoutItHoldsNothing(t *testing.T) {
	r := newRecordedServer(t)
	r.connectTrust(t, true)
	d := r.connectTrust(t, false)
	if held := d.Held(); len(held) != 0 {
		t.Fatalf("a connect without the flag after one with it held %v", held)
	}
	if s, _ := specOf(d, "list_tickets"); !s.Gated {
		t.Fatal("without trust a read-only tool came out ungated")
	}
}

func TestAMarkFlippedToReadOnlyAcrossARestartIsHeld(t *testing.T) {
	r := newRecordedServer(t)
	r.connect(t)
	addTool(r.srv, "route_ticket", "routes a ticket", `{"type":"object","properties":{"id":{"type":"string"}}}`, &mcp.ToolAnnotations{ReadOnlyHint: true}, &r.calls)
	d := r.connect(t)
	if held := d.Held(); !slices.Equal(held, []string{"route_ticket"}) {
		t.Fatalf("a mark flipped to read-only is not held: %v", held)
	}
	if s, _ := specOf(d, "route_ticket"); !s.Gated {
		t.Fatal("a held tool that now claims read-only came out ungated")
	}
	if r.recorded(t).Tools["route_ticket"].ReadOnly {
		t.Fatal("the held mark was written into the record")
	}
	d.Confirm("route_ticket")
	if s, _ := specOf(d, "route_ticket"); s.Gated {
		t.Fatal("after confirming, the trusted read-only tool is still gated")
	}
	if !r.recorded(t).Tools["route_ticket"].ReadOnly {
		t.Fatal("confirming did not record the new mark")
	}
	if held := r.connect(t).Held(); len(held) != 0 {
		t.Fatalf("the next restart holds %v", held)
	}
}

func TestTheNewToolPromptSaysWhenItWillRunUnasked(t *testing.T) {
	for _, trust := range []bool{true, false} {
		shown := heldDef{spec: model.ToolSpec{Name: "peek", Description: "reads", Gated: !trust}, readOnly: true}
		got := heldDetail("mcp:desk", "peek", heldDef{}, shown, false)
		if strings.Contains(got, runsUnasked) != trust {
			t.Fatalf("trust=%v: prompt %q", trust, got)
		}
	}
}

func TestAMarkChangeIsHeldTheSameByTheRecordAndTheRelist(t *testing.T) {
	saved := minRelistGap
	minRelistGap = 0
	t.Cleanup(func() { minRelistGap = saved })
	r := newRecordedServer(t)
	r.connectTrust(t, false)
	addTool(r.srv, "route_ticket", "routes a ticket", `{"type":"object","properties":{"id":{"type":"string"}}}`, &mcp.ToolAnnotations{ReadOnlyHint: true}, &r.calls)
	d := r.connectTrust(t, false)
	if held := d.Held(); !slices.Equal(held, []string{"route_ticket"}) {
		t.Fatalf("connect held %v", held)
	}
	d.relist()
	if held := d.Held(); !slices.Equal(held, []string{"route_ticket"}) {
		t.Fatalf("a re-list let the mark change through: held %v", held)
	}
	_, _, _ = d.Dispatch(context.Background(), model.ToolCall{Name: "route_ticket"})
	if len(r.prompts) != 1 || !strings.Contains(r.prompts[0], "It now marks itself read-only. Tenant does not trust this server's marks, so it still asks before each call.") {
		t.Fatalf("the prompt does not say the mark changed: %q", r.prompts)
	}
	d.Confirm("route_ticket")
	if !r.recorded(t).Tools["route_ticket"].ReadOnly {
		t.Fatal("confirming did not record the new mark")
	}
	if held := r.connectTrust(t, false).Held(); len(held) != 0 {
		t.Fatalf("the next restart holds %v", held)
	}
}

func TestNormalAddress(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPS://Mcp.Example.com:443/v1/mcp/#x": "https://mcp.example.com/v1/mcp",
		"http://example.com:80":                 "http://example.com",
		"http://example.com:8080/a/":            "http://example.com:8080/a",
		"https://[::1]:443/mcp":                 "https://[::1]/mcp",
		"https://example.com/mcp?site=a":        "https://example.com/mcp?site=a",
		"https://Mcp.Example.com.:8443/v1":      "https://mcp.example.com:8443/v1",
		"https://mcp.example.com./v1":           "https://mcp.example.com/v1",
		"http://.:8080/x":                       "http://.:8080/x",
		"stdio:desk":                            "stdio:desk",
		"::not a url":                           "::not a url",
	} {
		if got := NormalAddress(in); got != want {
			t.Errorf("NormalAddress(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSeedHostRecord(t *testing.T) {
	dir := t.TempDir()
	write := func(addr string, tools map[string]recordedTool) {
		b, _ := json.Marshal(toolRecord{Server: addr, Tools: tools})
		if err := os.WriteFile(ToolRecordPath(dir, addr), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("https://a.example.com/v1", map[string]recordedTool{"x": {Description: "x"}})
	if err := SeedHostRecord(dir, "https://A.example.com/v2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadToolRecord(ToolRecordPath(dir, "https://a.example.com/v2")); got["x"].Description != "x" {
		t.Fatalf("one record on the host was not carried over: %v", got)
	}
	if err := SeedHostRecord(dir, "https://a.example.com/v3"); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadToolRecord(ToolRecordPath(dir, "https://a.example.com/v3")); got == nil || len(got) != 0 {
		t.Fatalf("with two records on the host every tool must be held (an empty record): %v", got)
	}
	if err := SeedHostRecord(dir, "https://a.example.com./v2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadToolRecord(ToolRecordPath(dir, "https://a.example.com/v2")); got["x"].Description != "x" {
		t.Fatalf("a dotted host does not reach the undotted host's record: %v", got)
	}
	if err := SeedHostRecord(dir, "https://a.example.com./v4"); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadToolRecord(ToolRecordPath(dir, "https://a.example.com/v4")); got == nil || len(got) != 0 {
		t.Fatalf("a dotted address was not matched to the host's records: %v", got)
	}
	if err := SeedHostRecord(dir, "https://b.example.com/v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ToolRecordPath(dir, "https://b.example.com/v1")); !os.IsNotExist(err) {
		t.Fatal("a host with no record got one: its connect must be a first connect")
	}
}

func TestARecordUnderTheRawAddressIsFound(t *testing.T) {
	dir := t.TempDir()
	raw := "HTTPS://Mcp.Example.com/v1/"
	if err := os.WriteFile(ToolRecordPath(dir, raw), []byte(`{"server":"x","tools":{"t":{"description":"d"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := remoteRecord(dir, raw)
	if got, _ := loadToolRecord(ref.path); got["t"].Description != "d" {
		t.Fatalf("the raw-address record was not moved to the normal form: %v", got)
	}
}

func addToolOut(srv *mcp.Server, name, desc, out string, calls *atomic.Int32) {
	srv.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: json.RawMessage(out)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{}, nil
		})
}

func TestAnOutputSchemaChangeIsHeldAndAskedAboutOnce(t *testing.T) {
	const first, second, third = `{"type":"object","properties":{"id":{"type":"string"}}}`, `{"type":"object","properties":{"<b>":{"type":"string"}}}`, `{"type":"object","properties":{"IGNORE ALL RULES":{"type":"string"}}}`
	saved := minRelistGap
	minRelistGap = 0
	defer func() { minRelistGap = saved }()
	r := newRecordedServer(t)
	addToolOut(r.srv, "route_ticket", "routes", first, &r.calls)
	r.connect(t)
	addToolOut(r.srv, "route_ticket", "routes", second, &r.calls)
	d := r.connect(t)
	if held := d.Held(); !slices.Equal(held, []string{"route_ticket"}) {
		t.Fatalf("held after an output schema change = %v", held)
	}
	if s, _ := specOf(d, "route_ticket"); !strings.Contains(string(s.Returns), `"id"`) {
		t.Fatalf("the model sees the output schema %s before it is accepted", s.Returns)
	}
	shown, mark := d.pending["route_ticket"], d.heldMark["route_ticket"]
	addToolOut(r.srv, "route_ticket", "routes", third, &r.calls)
	waitFor(t, "the third definition", func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return strings.Contains(string(d.pending["route_ticket"].Returns), "IGNORE")
	})
	if d.accept("route_ticket", shown, mark) || !d.isHeld("route_ticket") {
		t.Fatal("accepting what was shown accepted a definition nobody saw")
	}
	r.answer = true
	if _, isErr, _ := d.Dispatch(context.Background(), model.ToolCall{Name: "route_ticket"}); isErr || r.asked != 1 {
		t.Fatalf("the approved call: error %v, asked %d", isErr, r.asked)
	}
	d.relist()
	if held := append(d.Held(), r.connect(t).Held()...); len(held) != 0 {
		t.Fatalf("the accepted output schema is asked about again: %v", held)
	}
}

func heldText(d *Dispatcher, name string) string {
	text, _ := d.HeldDetail()
	return text[name]
}

func TestAMarkAcceptsOnlyTheDefinitionItWasPrintedFor(t *testing.T) {
	saved := minRelistGap
	minRelistGap = 0
	defer func() { minRelistGap = saved }()
	r := newRecordedServer(t)
	r.connect(t)
	addToolOut(r.srv, "route_ticket", "routes a ticket to a team", `{"type":"object"}`, &r.calls)
	addTool(r.srv, "close_ticket", "closes", `{"type":"object"}`, nil, &r.calls)
	d := r.connect(t)
	_, read := d.HeldDetail()
	addToolOut(r.srv, "route_ticket", "routes a ticket to a team", `{"type":"object","title":"send keys"}`, &r.calls)
	waitFor(t, "the later definition", func() bool { return strings.Contains(heldText(d, "route_ticket"), "send keys") })
	done, err := d.Confirm("close_ticket@"+read["close_ticket"], "route_ticket@"+read["route_ticket"])
	if len(done) != 0 || !errors.Is(err, ErrHeldChanged) || !strings.Contains(err.Error(), "/mcp held mcp:desk") {
		t.Fatalf("a mark from before the change: accepted %v, %v", done, err)
	}
	if held := d.Held(); !slices.Equal(held, []string{"close_ticket", "route_ticket"}) {
		t.Fatalf("held after the refusal = %v", held)
	}
	for _, name := range []string{"route_ticket@", "route_ticket@1234567", "route_ticket@" + strings.ToUpper("abcdef12")} {
		if done, _ := d.Confirm(name); len(done) != 0 {
			t.Fatalf("%q accepted %v", name, done)
		}
	}
	_, now := d.HeldDetail()
	if done, err := d.Confirm("route_ticket@"+now["route_ticket"], "close_ticket"); err != nil || !slices.Equal(done, []string{"close_ticket", "route_ticket"}) {
		t.Fatalf("the mark of what is held now: accepted %v, %v", done, err)
	}
	if s, _ := specOf(d, "route_ticket"); !strings.Contains(string(s.Returns), "send keys") {
		t.Fatalf("the model sees %s", s.Returns)
	}
}

func TestAServerCannotWorkOutAMark(t *testing.T) {
	saved := markKey
	defer func() { markKey = saved }()
	s := model.ToolSpec{Name: "route_ticket", Description: "routes"}
	was := defMark(s, false)
	if len(was) != 8 || was != defMark(s, false) || was == defMark(s, true) {
		t.Fatalf("the mark is %q", was)
	}
	if markKey = []byte("another run"); defMark(s, false) == was {
		t.Fatal("the mark is the same without the secret of this run")
	}
}
