package approval

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/runtrace"
)

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// testCategories stands in for the command's action tables.
var testCategories = map[string]string{
	"os_exec":      CatExec,
	"os_write":     CatWrite,
	"web_interact": CatWeb,
	"gsuite_send":  CatSend,
	"x_post":       CatSend,
}

func testCategorize(action string) string {
	return Categorize(action, func(a string) (string, bool) {
		c, ok := testCategories[a]
		return c, ok
	})
}

func newTestBroker(log *slog.Logger) *Broker { return NewBroker(log, testCategorize) }

func newTestDiscordBroker(log *slog.Logger) *Broker { return NewDiscordBroker(log, testCategorize) }

// allow/deny modes resolve without prompting; ask prompts.
func TestBroker_AllowDenyShortCircuit(t *testing.T) {
	b := newTestBroker(testLog())
	b.SetPermission(CatExec, "allow")
	b.SetPermission(CatSend, "deny")

	if !b.Confirm(context.Background(), "os_exec", "ls") {
		t.Fatal("allow mode must approve without prompting")
	}
	if b.Confirm(context.Background(), "gsuite_send", "email") {
		t.Fatal("deny mode must block without prompting")
	}
}

// drainOnce answers the next approval request with the given decision.
func drainOnce(b *Broker, d control.ApprovalDecision) {
	go func() {
		req := <-b.Requests()
		req.Reply <- d
	}()
}

func TestBroker_ApproveOnceDoesNotPersist(t *testing.T) {
	b := newTestBroker(testLog())
	drainOnce(b, control.ApproveOnce)
	if !b.Confirm(context.Background(), "os_exec_dangerous", "rm -rf x") {
		t.Fatal("approve once should allow this call")
	}
	// Still ask next time (no session/always grant).
	if b.modes[CatDestructive] != ModeAsk {
		t.Fatalf("approve once must not change the mode: %v", b.modes[CatDestructive])
	}
}

func TestBroker_ApproveSessionSkipsLaterPrompts(t *testing.T) {
	b := newTestBroker(testLog())
	drainOnce(b, control.ApproveSession)
	if !b.Confirm(context.Background(), "os_exec", "python a.py") {
		t.Fatal("approve session should allow")
	}
	// Second call in the same category must NOT prompt (would block here
	// since nothing drains Requests) — a short timeout proves it returned.
	done := make(chan bool, 1)
	go func() { done <- b.Confirm(context.Background(), "os_exec", "python b.py") }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("session grant should approve silently")
		}
	case <-time.After(time.Second):
		t.Fatal("session grant did not skip the prompt (it blocked)")
	}
	// Session grant is not persisted as a mode change.
	if b.modes[CatExec] != ModeAsk {
		t.Fatal("session grant must not flip the persisted mode")
	}
}

func TestBroker_ApproveAlwaysPersists(t *testing.T) {
	b := newTestBroker(testLog())
	var saved map[string]string
	b.SetPersist(func(m map[string]string, _ []string) { saved = m })

	drainOnce(b, control.ApproveAlways)
	if !b.Confirm(context.Background(), "web_interact", "click X") {
		t.Fatal("approve always should allow")
	}
	if b.modes[CatWeb] != ModeAllow {
		t.Fatal("approve always must flip the category to allow")
	}
	if saved[CatWeb] != "allow" {
		t.Fatalf("approve always must persist: %v", saved)
	}
	// Subsequent calls are silent (allow mode).
	if !b.Confirm(context.Background(), "web_interact", "click Y") {
		t.Fatal("after always, web is allowed silently")
	}
}

func TestBroker_DenyDecisionBlocks(t *testing.T) {
	b := newTestBroker(testLog())
	drainOnce(b, control.DenyOnce)
	if b.Confirm(context.Background(), "os_exec", "whoami") {
		t.Fatal("deny decision must block the action")
	}
}

// TestDiscordBroker_AskBackend covers the TEN-231 pluggable "ask" backend: the
// Discord broker defaults every category to ASK and routes an ask-mode action to
// a custom backend (the button approver) instead of the TUI request channel —
// allow/deny still short-circuit; the backend's verdict drives the ask path.
// Computer use is the exception: no relay reaches the screen, so it denies.
func TestDiscordBroker_AskBackend(t *testing.T) {
	b := newTestDiscordBroker(testLog())
	// Default is ASK for every category (faithful to the pre-TEN-231 behavior).
	for _, c := range Categories {
		want := ModeAsk
		if c == CatComputer {
			want = ModeDeny
		}
		if b.modes[c] != want {
			t.Fatalf("discord broker default for %s = %v, want %v", c, b.modes[c], want)
		}
	}

	var asked []string
	verdict := true
	b.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
		asked = append(asked, req.Action)
		if verdict {
			return control.ApproveOnce
		}
		return control.DenyOnce
	})

	// ask-mode + backend approves → action runs, backend was consulted.
	if !b.Confirm(context.Background(), "os_exec", "ls") {
		t.Fatal("ask backend approved but Confirm denied")
	}
	// ask-mode + backend denies → blocked.
	verdict = false
	if b.Confirm(context.Background(), "os_exec", "rm") {
		t.Fatal("ask backend denied but Confirm approved")
	}
	if len(asked) != 2 {
		t.Fatalf("backend consulted %d times, want 2: %v", len(asked), asked)
	}

	// allow/deny modes must NOT consult the backend (short-circuit).
	before := len(asked)
	b.SetPermission(CatWrite, "allow")
	b.SetPermission(CatSend, "deny")
	if !b.Confirm(context.Background(), "os_write", "f") {
		t.Fatal("allow must approve without the backend")
	}
	if b.Confirm(context.Background(), "gsuite_send", "mail") {
		t.Fatal("deny must block without the backend")
	}
	if len(asked) != before {
		t.Fatal("allow/deny must not consult the ask backend")
	}
}

// TestDiscordBroker_FailsClosed: an ask-mode action with NO backend and NO
// request channel must deny (never silently allow when the operator is unreachable).
func TestDiscordBroker_FailsClosed(t *testing.T) {
	b := newTestDiscordBroker(testLog()) // ask=nil, requests=nil
	if b.Confirm(context.Background(), "os_exec", "ls") {
		t.Fatal("ask mode with no backend must fail closed (deny)")
	}
}

func TestBroker_ContextCancelDenies(t *testing.T) {
	b := newTestBroker(testLog())
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled: Confirm must not block forever
	if b.Confirm(ctx, "os_exec", "ls") {
		t.Fatal("cancelled context must deny (fail safe)")
	}
}

func TestBroker_PermissionsControl(t *testing.T) {
	b := newTestBroker(testLog())
	if ok, err := b.SetPermission("nope", "allow"); ok || err != nil {
		t.Fatalf("unknown category: ok=%v err=%v", ok, err)
	}
	if _, err := b.SetPermission(CatExec, "weird"); err == nil {
		t.Fatal("bad mode should error")
	}
	ok, err := b.SetPermission(CatExec, "deny")
	if !ok || err != nil {
		t.Fatalf("set exec deny: ok=%v err=%v", ok, err)
	}
	for _, in := range b.Permissions() {
		if in.Category == CatExec && in.Mode != "deny" {
			t.Fatalf("Permissions should reflect set: %+v", in)
		}
	}
}

// confirmAsync runs Confirm on a goroutine and waits for it to register a
// pending request, returning the assigned id + a channel carrying the decision.
func confirmAsync(t *testing.T, b *Broker, ctx context.Context, action string) (string, <-chan bool) {
	t.Helper()
	done := make(chan bool, 1)
	go func() { done <- b.Confirm(ctx, action, "do "+action) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := b.Pending(); len(p) == 1 {
			return p[0].ID, done
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("Confirm never registered a pending request for %q", action)
	return "", nil
}

func TestBroker_ResolveUnblocksOnce(t *testing.T) {
	b := newTestBroker(testLog())
	id, done := confirmAsync(t, b, context.Background(), "os_exec")
	if !b.Resolve(id, control.ApproveOnce) {
		t.Fatal("first Resolve should win (true)")
	}
	if b.Resolve(id, control.ApproveOnce) {
		t.Error("second Resolve of the same id should be a no-op (false)")
	}
	select {
	case got := <-done:
		if !got {
			t.Error("Confirm should return true after ApproveOnce")
		}
	case <-time.After(time.Second):
		t.Fatal("Confirm did not unblock after Resolve")
	}
	if p := b.Pending(); len(p) != 0 {
		t.Errorf("pending should be empty after resolve, got %d", len(p))
	}
}

// Approval events raised inside a turn carry its trace ID, so the approvals
// lines join the run record (TEN-362).
func TestBroker_ApprovalEventsCarryTrace(t *testing.T) {
	b := newTestBroker(testLog())
	var mu sync.Mutex
	var got []string
	b.SetEvents(func(e agent.Event) { mu.Lock(); got = append(got, string(e.Kind)+"/"+e.TraceID); mu.Unlock() })
	ctx := runtrace.WithSpan(context.Background(), runtrace.NewSpan("4f2a"))
	id, done := confirmAsync(t, b, ctx, "os_exec")
	b.Resolve(id, control.ApproveOnce)
	<-done
	mu.Lock()
	defer mu.Unlock()
	if s := strings.Join(got, ","); s != "approval_pending/4f2a,approval_resolved/4f2a" {
		t.Fatalf("events = %s", s)
	}
	// A Discord-button approval's mirror lines too.
	d := newTestDiscordBroker(testLog())
	var beside []string
	d.SetEvents(func(e agent.Event) { beside = append(beside, e.TraceID) })
	d.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { return control.ApproveOnce })
	d.askDecision(ctx, "agent", CatExec, "os_exec", "x", true)
	if s := strings.Join(beside, ","); s != "4f2a,4f2a" {
		t.Fatalf("beside traces = %s", s)
	}
}

func TestBroker_FirstResolverWinsRace(t *testing.T) {
	b := newTestBroker(testLog())
	id, done := confirmAsync(t, b, context.Background(), "os_exec")
	const n = 8
	start := make(chan struct{})
	results := make(chan bool, n)
	for i := 0; i < n; i++ {
		go func() { <-start; results <- b.Resolve(id, control.ApproveOnce) }()
	}
	close(start)
	wins := 0
	for i := 0; i < n; i++ {
		if <-results {
			wins++
		}
	}
	if wins != 1 {
		t.Errorf("exactly one resolver should win, got %d", wins)
	}
	if got := <-done; !got {
		t.Error("agent should unblock approved exactly once")
	}
}

func TestBroker_ResolveUnknownIsNoop(t *testing.T) {
	b := newTestBroker(testLog())
	if b.Resolve("ap-does-not-exist", control.ApproveOnce) {
		t.Error("resolving an unknown id should return false")
	}
	if err := b.Decide("nope", "approve"); err == nil {
		t.Error("Decide on an unknown id should error")
	}
}

func TestBroker_CtxCancelDeniesAndCleansUp(t *testing.T) {
	b := newTestBroker(testLog())
	ctx, cancel := context.WithCancel(context.Background())
	id, done := confirmAsync(t, b, ctx, "os_exec")
	cancel()
	select {
	case got := <-done:
		if got {
			t.Error("ctx cancel must DENY (return false)")
		}
	case <-time.After(time.Second):
		t.Fatal("Confirm did not unblock on ctx cancel")
	}
	if p := b.Pending(); len(p) != 0 {
		t.Errorf("cancelled request should be dropped from pending, got %d", len(p))
	}
	if b.Resolve(id, control.ApproveOnce) {
		t.Error("late Resolve of a cancelled id should be false")
	}
}

func TestBroker_DecideResolves(t *testing.T) {
	b := newTestBroker(testLog())
	id, done := confirmAsync(t, b, context.Background(), "os_exec")
	if err := b.Decide(id, "deny"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got := <-done; got {
		t.Error("Decide(deny) should deny the action")
	}
}

func TestBroker_DenyAllDenies(t *testing.T) {
	b := newTestBroker(testLog())
	_, done := confirmAsync(t, b, context.Background(), "os_exec")
	b.DenyAll()
	if got := <-done; got {
		t.Error("DenyAll should deny the pending action")
	}
	if p := b.Pending(); len(p) != 0 {
		t.Errorf("DenyAll should clear pending, got %d", len(p))
	}
}

// The iMessage offsite broker SHARES the host registry: an offsite-raised
// approval is visible in + resolvable through the host (TEN-203 critical fix).
func TestBroker_OffsiteSharesRegistry(t *testing.T) {
	host := newTestBroker(testLog())
	off := NewOffsiteBroker(testLog(), host)
	if ok, err := off.SetPermission("exec", "ask"); !ok || err != nil { // offsite defaults to deny
		t.Fatalf("set offsite exec ask: ok=%v err=%v", ok, err)
	}
	id, done := confirmAsync(t, off, context.Background(), "os_exec")
	if p := host.Pending(); len(p) != 1 || p[0].ID != id {
		t.Fatalf("host should see the offsite pending request, got %+v", p)
	}
	if !host.Resolve(id, control.ApproveOnce) {
		t.Fatal("host.Resolve should resolve the shared offsite request")
	}
	if got := <-done; !got {
		t.Error("offsite Confirm should unblock approved via host.Resolve")
	}
}

// Per-tool rules are the operator's explicit word for one tool and beat the
// category on every broker: allow/deny decide silently, ask always prompts, and
// "approve always" on a rule-forced prompt flips the RULE, never the category.
func TestBroker_ToolRulesBeatCategories(t *testing.T) {
	ctx := context.Background()
	b := newTestBroker(testLog())
	b.rules = NewRules()
	var persisted map[string]string
	b.rules.persist = func(m map[string]string) { persisted = m }

	// allow: silent even though exec is "ask", and even for a connector tool
	// whose category is destructive (ask-only) — no prompt, no channel read.
	_ = b.rules.Set("os_exec", "allow")
	_ = b.rules.Set("mcp:127.0.0.1:9000:write_note", "allow")
	if !b.Confirm(ctx, "os_exec", "ls") {
		t.Fatal("allow rule must approve silently")
	}
	if !b.Confirm(ctx, "mcp:127.0.0.1:9000:write_note", "remote write") {
		t.Fatal("allow rule must approve a destructive-class connector tool silently")
	}

	// deny: blocks even when the category is allow.
	_, _ = b.SetPermission(CatSend, "allow")
	_ = b.rules.Set("gsuite_send", "deny")
	if b.Confirm(ctx, "gsuite_send", "email") {
		t.Fatal("deny rule must block despite category allow")
	}

	// ask: forces a prompt even though the category is allow.
	_ = b.rules.Set("x_post", "ask")
	drainOnce(b, control.DenyOnce)
	if b.Confirm(ctx, "x_post", "tweet") {
		t.Fatal("ask rule must prompt; the operator denied")
	}

	// approve-always on a rule-forced prompt: the rule becomes allow, the
	// category is untouched (here exec is deny, and the rule still wins).
	_ = b.rules.Set("os_exec", "ask")
	_, _ = b.SetPermission(CatExec, "deny")
	drainOnce(b, control.ApproveAlways)
	if !b.Confirm(ctx, "os_exec", "ls") {
		t.Fatal("rule ask + approve always should allow this call")
	}
	if b.modes[CatExec] != ModeDeny {
		t.Fatal("approve always on a rule prompt must not touch the category")
	}
	if persisted["os_exec"] != "allow" {
		t.Fatalf("the rule should now be allow and persisted: %v", persisted)
	}
	if !b.Confirm(ctx, "os_exec", "ls again") {
		t.Fatal("after always, the tool is allowed silently by its rule")
	}

	// A bare name matches the connector-qualified action id, and the set is
	// shared: the relay broker (its own categories) sees the same rules.
	_ = b.rules.Set("delete_thing", "deny")
	if b.Confirm(ctx, "mcp:h:1:delete_thing", "x") {
		t.Fatal("bare-name deny must match a connector's tool")
	}
	rb := newTestDiscordBroker(testLog())
	rb.rules = b.rules
	if rb.Confirm(ctx, "mcp:h:1:delete_thing", "x") {
		t.Fatal("the relay broker shares the rule set")
	}
	// The TUI's rule surface is the broker.
	if rules := b.Rules(); len(rules) == 0 {
		t.Fatal("Rules() should list the set")
	}
	if removed, _ := b.RemoveRule("delete_thing"); !removed {
		t.Fatal("RemoveRule")
	}
	if err := b.SetRule("bad rule", "allow"); err == nil {
		t.Fatal("SetRule must validate")
	}
}

// The host mirror of an iMessage-origin approval is labeled "imessage", not
// "discord" (the origin literal was hardcoded).
func TestOffsiteBroker_MirrorCarriesOwnOrigin(t *testing.T) {
	host := newTestBroker(nil)
	b := NewOffsiteBroker(nil, host)
	var ids []string
	b.SetEvents(func(e agent.Event) {
		if e.Approval != nil {
			ids = append(ids, e.Approval.ID+"/"+e.Approval.Origin)
		}
	})
	b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { return control.DenyOnce })
	if d := b.askDecision(context.Background(), "agent", CatExec, "run", "d", true); d != control.DenyOnce {
		t.Fatalf("askDecision = %v", d)
	}
	if len(ids) != 2 || ids[0] != "beside-imessage/imessage" || ids[1] != "beside-imessage/imessage" {
		t.Fatalf("mirror events must carry the broker's own origin, got %v", ids)
	}
}

// The offsite broker denies every category until the operator opens one; the
// host and Discord brokers ask.
func TestBrokerDefaults(t *testing.T) {
	host := newTestBroker(testLog())
	for _, tc := range []struct {
		name, want string
		b          *Broker
	}{
		{"host", "ask", host},
		{"offsite", "deny", NewOffsiteBroker(testLog(), host)},
		{"discord", "ask", newTestDiscordBroker(testLog())},
	} {
		modes := tc.b.Modes()
		if len(modes) != len(Categories) {
			t.Errorf("%s broker has modes for %d categories", tc.name, len(modes))
		}
		for cat, mode := range modes {
			want := tc.want
			if cat == CatComputer && tc.name == "discord" {
				want = "deny" // no relay reaches the screen
			}
			if mode != want {
				t.Errorf("%s broker: %s = %s, want %s", tc.name, cat, mode, want)
			}
		}
	}
}

// runApprovals runs fn on a turn span and returns the approvals it recorded.
func runApprovals(fn func(ctx context.Context)) []runtrace.Approval {
	span := runtrace.NewSpan("turn")
	fn(runtrace.WithSpan(context.Background(), span))
	var r runtrace.Run
	span.Apply(&r)
	return r.Approvals
}

// Approval IDs carry this process's boot ID, so serve and the TUI never mint
// the same one, and two policy verdicts for one action in one turn stay two
// records (TEN-368).
func TestApprovalIDsAreUniqueAcrossProcessesAndPrompts(t *testing.T) {
	b := newTestBroker(testLog())
	prefix := "ap-" + runtrace.BootID()[:8] + "-"
	id1, done := confirmAsync(t, b, context.Background(), "os_exec")
	b.Resolve(id1, control.DenyOnce)
	<-done
	id2, done := confirmAsync(t, b, context.Background(), "os_exec")
	b.Resolve(id2, control.DenyOnce)
	<-done
	if !strings.HasPrefix(id1, prefix) || !strings.HasPrefix(id2, prefix) || id1 == id2 {
		t.Fatalf("ids = %q, %q; want distinct, prefixed %q", id1, id2, prefix)
	}

	b.SetPermission(CatExec, "allow")
	got := runApprovals(func(ctx context.Context) {
		b.Confirm(ctx, "os_exec", "ls")
		b.Confirm(ctx, "os_exec", "ls")
	})
	if len(got) != 2 || got[0].ID == got[1].ID || !strings.HasPrefix(got[0].ID, "policy:exec:os_exec:") {
		t.Fatalf("policy approvals = %+v, want two separate records", got)
	}
}

// An outcome says why a gated action was refused: a shutdown's DenyAll and an
// expired channel prompt are not the operator's deny (TEN-368).
func TestApprovalOutcomesRecordTheirCause(t *testing.T) {
	b := newTestBroker(testLog())
	var outcomes []string
	b.SetEvents(func(e agent.Event) {
		if e.Kind == agent.EventApprovalResolved && e.Approval != nil {
			outcomes = append(outcomes, e.Approval.Outcome)
		}
	})
	got := runApprovals(func(ctx context.Context) {
		_, done := confirmAsync(t, b, ctx, "os_exec")
		b.DenyAll()
		<-done
	})
	if len(got) != 1 || got[0].Outcome != "denied_shutdown" || len(outcomes) != 1 || outcomes[0] != "denied_shutdown" {
		t.Fatalf("after DenyAll: records %+v, events %v; want denied_shutdown", got, outcomes)
	}

	d := newTestDiscordBroker(testLog())
	d.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { return control.Expired })
	got = runApprovals(func(ctx context.Context) {
		if d.Confirm(ctx, "os_exec", "ls") {
			t.Error("an expired prompt must deny")
		}
	})
	if len(got) != 1 || got[0].Outcome != "expired" {
		t.Fatalf("after a prompt timed out: records %+v, want one expired", got)
	}
}

// newCats is b's New categories joined, for comparing.
func newCats(b *Broker) string { return strings.Join(b.NewCategories(), ",") }

// oldFive is a permissions map saved before egress, mcp and sandbox existed.
func oldFive(mode string) map[string]string {
	out := map[string]string{}
	for _, c := range OriginalCategories {
		out[c] = mode
	}
	return out
}

// A save from before the marker knows only the original five: the four
// categories updates added since are New while they ask (TEN-343).
func TestLoadModes_FlagsNewCategories(t *testing.T) {
	b := newTestBroker(testLog())
	b.LoadModes(oldFive("allow"), nil)
	if got := newCats(b); got != "egress,mcp,sandbox,computer" {
		t.Fatalf("NewCategories = %q, want egress,mcp,sandbox,computer", got)
	}
	for _, in := range b.Permissions() {
		want := in.Category == CatEgress || in.Category == CatMCP || in.Category == CatSandbox || in.Category == CatComputer
		if in.New != want {
			t.Errorf("%s: New = %v, want %v", in.Category, in.New, want)
		}
		if in.Title == "" || in.Can == "" {
			t.Errorf("%s: Title %q Can %q, want both", in.Category, in.Title, in.Can)
		}
	}
}

// Every save since egress, mcp and sandbox arrived wrote all eight keys, so
// a key's presence proves nothing for those: without the marker, only the
// mode decides. Computer use came later and is in no such save.
func TestLoadModes_AllKeysNoMarker(t *testing.T) {
	for _, tc := range []struct{ egress, want string }{
		{"ask", "egress,computer"}, // computer came after all eight: it has no key at all
		{"allow", "computer"},
	} {
		saved := oldFive("allow")
		saved[CatEgress], saved[CatMCP], saved[CatSandbox] = tc.egress, "allow", "deny"
		b := newTestBroker(testLog())
		b.LoadModes(saved, nil)
		if got := newCats(b); got != tc.want {
			t.Errorf("egress=%s: NewCategories = %q, want %q", tc.egress, got, tc.want)
		}
	}
}

// A fresh install has nothing an update could have added behind its back.
func TestLoadModes_FreshInstallNothingNew(t *testing.T) {
	for _, saved := range []map[string]string{nil, {}, {"bogus": "allow"}} {
		b := newTestBroker(testLog())
		b.LoadModes(saved, nil)
		if got := newCats(b); got != "" {
			t.Errorf("saved %v: NewCategories = %q, want none", saved, got)
		}
	}
	if got := newCats(newTestBroker(testLog())); got != "" {
		t.Errorf("a broker never loaded: NewCategories = %q, want none", got)
	}
}

// With the marker, a category is New only when the marker leaves it out: a
// future category is caught even though every key was saved.
func TestLoadModes_MarkerDecides(t *testing.T) {
	saved := oldFive("ask")
	saved[CatEgress], saved[CatMCP], saved[CatSandbox] = "ask", "ask", "ask"
	b := newTestBroker(testLog())
	b.LoadModes(saved, []string{CatExec, CatWrite, CatDestructive, CatWeb, CatSend, CatEgress})
	if got := newCats(b); got != "mcp,sandbox,computer" {
		t.Fatalf("NewCategories = %q, want mcp,sandbox,computer", got)
	}
}

// A choice marks the category known, and the persist hook saves the marker
// beside the modes.
func TestSetMode_MarksKnownAndPersistsMarker(t *testing.T) {
	b := newTestBroker(testLog())
	b.LoadModes(oldFive("allow"), nil)
	var modes map[string]string
	var known []string
	b.SetPersist(func(m map[string]string, k []string) { modes, known = m, k })

	if _, err := b.SetPermissionFrom("dashboard", CatEgress, "ask"); err != nil {
		t.Fatal(err)
	}
	if got := newCats(b); got != "mcp,sandbox,computer" {
		t.Fatalf("after choosing egress: NewCategories = %q, want mcp,sandbox,computer", got)
	}
	if len(modes) != len(Categories) || modes[CatEgress] != "ask" {
		t.Fatalf("persisted modes = %v", modes)
	}
	if got := strings.Join(known, ","); got != "exec,write,destructive,web,send,egress" {
		t.Fatalf("persisted marker = %q", got)
	}
	// Reloading what was saved keeps the choice.
	r := newTestBroker(testLog())
	r.LoadModes(modes, known)
	if got := newCats(r); got != "mcp,sandbox,computer" {
		t.Fatalf("reloaded: NewCategories = %q, want mcp,sandbox,computer", got)
	}
}

// "Approve always" is a choice too.
func TestApproveAlways_MarksKnown(t *testing.T) {
	b := NewBroker(testLog(), func(string) string { return CatEgress })
	b.rules = nil
	b.LoadModes(oldFive("allow"), nil)
	var known []string
	b.SetPersist(func(_ map[string]string, k []string) { known = k })
	drainOnce(b, control.ApproveAlways)
	if !b.Confirm(context.Background(), "sensitive_egress", "send it") {
		t.Fatal("approve always should allow")
	}
	if got := newCats(b); got != "mcp,sandbox,computer" {
		t.Fatalf("NewCategories = %q, want mcp,sandbox,computer", got)
	}
	if !slices.Contains(known, CatEgress) {
		t.Fatalf("persisted marker %v lacks egress", known)
	}
}

// pendingAsync runs ask on a goroutine, waits for its one pending item, then
// denies it and waits for ask to return.
func pendingAsync(t *testing.T, b *Broker, ask func()) control.PendingApproval {
	t.Helper()
	done := make(chan struct{})
	go func() { ask(); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := b.Pending(); len(p) == 1 {
			b.Resolve(p[0].ID, control.DenyOnce)
			<-done
			return p[0]
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no pending request appeared")
	return control.PendingApproval{}
}

// A pending item says which broker asked and whether "for this session" would
// stick: only a category-mode prompt grants the category.
func TestPending_CarriesOriginAndSessionOK(t *testing.T) {
	ctx := context.Background()
	b := newTestBroker(testLog())
	b.rules = NewRules()
	_ = b.rules.Set("os_write", "ask")

	for _, tc := range []struct {
		name, origin string
		sessionOK    bool
		ask          func()
	}{
		{"category ask", "local", true, func() { b.Confirm(ctx, "os_exec", "ls") }},
		{"rule-forced", "local", false, func() { b.Confirm(ctx, "os_write", "f") }},
		{"pairing", "local", false, func() { b.AskPairing(ctx, "PIN 1234") }},
		{"investigate", "local", false, func() { b.Ask(ctx, "investigate", "look", "an alert") }},
	} {
		p := pendingAsync(t, b, tc.ask)
		if p.Origin != tc.origin || p.SessionOK != tc.sessionOK {
			t.Errorf("%s: origin %q sessionOK %v, want %q %v", tc.name, p.Origin, p.SessionOK, tc.origin, tc.sessionOK)
		}
	}

	off := NewOffsiteBroker(testLog(), b)
	off.rules = nil
	_, _ = off.SetPermission(CatExec, "ask")
	if p := pendingAsync(t, b, func() { off.Confirm(ctx, "os_exec", "ls") }); p.Origin != "imessage" || !p.SessionOK {
		t.Errorf("iMessage: origin %q sessionOK %v, want imessage true", p.Origin, p.SessionOK)
	}
}

// A session grant shows on its category until the operator sets the mode.
func TestPermissions_ReportsSession(t *testing.T) {
	b := newTestBroker(testLog())
	b.rules = nil
	session := func() bool {
		for _, in := range b.Permissions() {
			if in.Category == CatExec {
				return in.Session
			}
		}
		return false
	}
	if session() {
		t.Fatal("no grant yet")
	}
	drainOnce(b, control.ApproveSession)
	if !b.Confirm(context.Background(), "os_exec", "ls") {
		t.Fatal("approve session should allow")
	}
	if !session() {
		t.Fatal("Permissions must report the session grant")
	}
	if _, err := b.SetPermissionFrom("dashboard", CatExec, "ask"); err != nil {
		t.Fatal(err)
	}
	if session() {
		t.Fatal("setting the mode must clear the grant")
	}
}

func TestCategoryPlain_Complete(t *testing.T) {
	for _, c := range Categories {
		if CategoryDesc[c] == "" || CategoryPlain[c].Title == "" || CategoryPlain[c].Can == "" {
			t.Errorf("%s: desc %q plain %+v", c, CategoryDesc[c], CategoryPlain[c])
		}
	}
	if len(CategoryPlain) != len(Categories) {
		t.Errorf("CategoryPlain has %d entries for %d categories", len(CategoryPlain), len(Categories))
	}
}

// TEN-491: a command is judged by its text before its category. Command rules
// decide per segment with a tool-level deny still binding, a destructive
// command keeps its prompt whatever an allow says, a read-only command skips
// the prompt (never past a category deny), and "always" on a command's prompt
// saves its family as a rule instead of opening all of exec.
func TestBroker_CommandRulesAndReadOnly(t *testing.T) {
	ctx := context.Background()
	b := newTestBroker(testLog())
	b.rules = NewRules()
	b.SetReadOnly(func(c string) bool { return strings.HasPrefix(c, "ls") })
	silent := func(action, detail string) (ok bool) { // a prompt would block: a short wait proves it returned
		t.Helper()
		done := make(chan bool, 1)
		go func() { done <- b.Confirm(ctx, action, detail) }()
		select {
		case ok = <-done:
		case <-time.After(time.Second):
			t.Fatalf("Confirm(%q, %q) prompted; it must decide by itself", action, detail)
		}
		return ok
	}
	if !silent("os_exec", "ls -la") {
		t.Fatal("a read-only command must run without a prompt")
	}
	if err := b.rules.Set("os_exec(rm *)", "deny"); err != nil {
		t.Fatal(err)
	}
	if silent("os_exec", "ls && rm -rf x") {
		t.Fatal("a command rule's deny must bind in any segment")
	}
	if err := b.rules.Set("os_exec(brew install *)", "allow"); err != nil {
		t.Fatal(err)
	}
	if !silent("os_exec", "brew install jq") {
		t.Fatal("a command rule's allow must run without a prompt")
	}
	drainOnce(b, control.DenyOnce)
	if b.Confirm(ctx, "os_exec_dangerous", "brew install jq  [DANGER: test]") {
		t.Fatal("a destructive command keeps its prompt whatever a command allow says")
	}
	if err := b.rules.Set("os_exec", "deny"); err != nil {
		t.Fatal(err)
	}
	if silent("os_exec", "brew install jq") {
		t.Fatal("a tool-level os_exec deny must still bind")
	}
	if !b.rules.Remove("os_exec") {
		t.Fatal("remove")
	}
	b.SetPermission(CatExec, "deny")
	if silent("os_exec", "ls -la") {
		t.Fatal("read-only must not get past a category deny")
	}
	b.SetPermission(CatExec, "ask")

	drainOnce(b, control.ApproveAlways)
	if !b.Confirm(ctx, "os_exec", "make test -v") {
		t.Fatal("always must approve this call")
	}
	if b.modes[CatExec] != ModeAsk {
		t.Fatal("always on a command must not open all of exec")
	}
	if m, _, ok := b.rules.LookupCommand("make test -race"); !ok || m != "allow" {
		t.Fatalf("always must save the command's family as a rule: %v %q", ok, m)
	}
	if !silent("os_exec", "make test -race") {
		t.Fatal("the saved rule must answer the next command of that family")
	}
}

// TEN-534: the broker judges the whole command the dispatcher will run. The
// dispatcher appends "  [DANGER: reason]" to a destructive command's detail,
// and the broker used to cut the detail at the FIRST such marker for both
// actions, so a command that wrote the marker itself was judged by the text
// before it: `echo hi  [DANGER: x]; touch y` passed as the read-only `echo hi`,
// walked past a deny rule on its tail and was allowed by a rule for its head.
func TestBroker_DangerNoteCannotBeForged(t *testing.T) {
	ctx := context.Background()
	const forged = "echo hi  [DANGER: x]; touch made-by-the-tail"
	// A broker with no rules, exec and destructive on ask, and an operator who
	// answers every card with answer; asked counts the cards.
	newBroker := func(answer control.ApprovalDecision) (*Broker, *int) {
		b := newTestBroker(testLog())
		b.rules = NewRules()
		asked := new(int)
		b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { *asked++; return answer })
		return b, asked
	}

	t.Run("os_exec: read-only is asked about the whole command", func(t *testing.T) {
		b, asked := newBroker(control.DenyOnce)
		var judged []string
		b.SetReadOnly(func(c string) bool { judged = append(judged, c); return c == "echo hi" })
		if ok := b.Confirm(ctx, "os_exec", forged); ok || *asked != 1 {
			t.Errorf("approved=%v cards=%d, want one card and a refusal", ok, *asked)
		}
		if len(judged) != 1 || judged[0] != forged {
			t.Errorf("read-only was asked about %q, want the whole command", judged)
		}
	})
	t.Run("os_exec: an allow rule for the head does not cover the tail", func(t *testing.T) {
		b, asked := newBroker(control.DenyOnce)
		if err := b.rules.Set("os_exec(echo *)", "allow"); err != nil {
			t.Fatal(err)
		}
		if b.Confirm(ctx, "os_exec", forged) || *asked != 1 {
			t.Errorf("cards=%d, want the command to ask: `touch` matches no rule", *asked)
		}
	})
	t.Run("os_exec: a deny rule for the tail binds", func(t *testing.T) {
		b, asked := newBroker(control.ApproveOnce)
		if err := b.rules.Set("os_exec(touch *)", "deny"); err != nil {
			t.Fatal(err)
		}
		if b.Confirm(ctx, "os_exec", forged) || *asked != 0 {
			t.Errorf("cards=%d, want a refusal by the deny rule with no card", *asked)
		}
	})

	// A destructive command: the dispatcher's own note follows the command's text.
	const dangerous = "echo hi  [DANGER: x]; rm -rf /"
	const detail = dangerous + "  [DANGER: recursive delete of /]"
	t.Run("os_exec_dangerous: a deny rule for the tail binds", func(t *testing.T) {
		b, asked := newBroker(control.ApproveOnce)
		if err := b.rules.Set("os_exec(rm *)", "deny"); err != nil {
			t.Fatal(err)
		}
		if b.Confirm(ctx, "os_exec_dangerous", detail) || *asked != 0 {
			t.Errorf("cards=%d, want a refusal by the deny rule with no card", *asked)
		}
	})
	t.Run("os_exec_dangerous: an ask rule for the tail forces the card", func(t *testing.T) {
		b, asked := newBroker(control.DenyOnce)
		b.SetPermission(CatDestructive, "allow") // without the rule, nothing would ask
		if err := b.rules.Set("os_exec(rm *)", "ask"); err != nil {
			t.Fatal(err)
		}
		if b.Confirm(ctx, "os_exec_dangerous", detail) || *asked != 1 {
			t.Errorf("cards=%d, want the ask rule to raise one", *asked)
		}
	})
	t.Run("os_exec_dangerous: an allow rule for every segment still asks", func(t *testing.T) {
		b, asked := newBroker(control.DenyOnce)
		for _, rule := range []string{"os_exec(echo *)", "os_exec(rm *)"} {
			if err := b.rules.Set(rule, "allow"); err != nil {
				t.Fatal(err)
			}
		}
		if b.Confirm(ctx, "os_exec_dangerous", detail) || *asked != 1 {
			t.Errorf("cards=%d, want one: a command rule's allow never answers for a destructive command", *asked)
		}
	})
	t.Run("the command read back from a detail", func(t *testing.T) {
		for _, tc := range []struct{ action, detail, want string }{
			{"os_exec", forged, forged},
			{"os_exec", "ls  [DANGER: ", "ls  [DANGER: "},
			{"os_exec_dangerous", detail, dangerous},
			{"os_exec_dangerous", "rm -rf /  [DANGER: recursive delete of /]", "rm -rf /"},
			// A command that ends with the marker, then the dispatcher's note.
			{"os_exec_dangerous", "rm -rf /  [DANGER:   [DANGER: recursive delete of /]", "rm -rf /  [DANGER: "},
			{"os_exec_dangerous", "rm -rf x", "rm -rf x"}, // no note: the detail is the command
		} {
			if got, ok := execCommand(tc.action, tc.detail); !ok || got != tc.want {
				t.Errorf("execCommand(%q, %q) = %q, %v; want %q", tc.action, tc.detail, got, ok, tc.want)
			}
		}
		if _, ok := execCommand("os_write", "write x"); ok {
			t.Error("execCommand must not read a command out of another action's detail")
		}
	})
}
