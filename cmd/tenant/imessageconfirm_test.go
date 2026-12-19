package main

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/plugins/imessage"
	"tenant/internal/tui"
)

type fakeApproveSender struct {
	mu   sync.Mutex
	sent []string
	err  error
}

func (f *fakeApproveSender) SendText(_ context.Context, chatGUID, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.sent = append(f.sent, chatGUID+"|"+text)
	return "ok", nil
}

func (f *fakeApproveSender) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.sent))
	copy(out, f.sent)
	return out
}

func promptNonces(s *fakeApproveSender) []string {
	var out []string
	for _, line := range s.texts() {
		if i := strings.Index(line, "Reply  Y "); i >= 0 {
			fields := strings.Fields(line[i+len("Reply  Y "):])
			if len(fields) > 0 {
				out = append(out, fields[0])
			}
		}
	}
	return out
}

func firstPromptNonce(t *testing.T, ap *imessageApprover, s *fakeApproveSender) string {
	t.Helper()
	return waitForNonce(t, s, 1)
}

func waitForNonce(t *testing.T, s *fakeApproveSender, want int) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ns := promptNonces(s); len(ns) >= want {
			return ns[want-1]
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("prompt #%d was never sent: %v", want, s.texts())
	return ""
}

const opHandle = "+1 (555) 010-0000"

func TestIMessageApprover_NoOperatorIsNil(t *testing.T) {
	if ap := newIMessageApprover(&fakeApproveSender{}, "", nil); ap != nil {
		t.Fatal("empty operator must yield a nil approver (Phase-1 default)")
	}
	if ap := newIMessageApprover(&fakeApproveSender{}, "   ", nil); ap != nil {
		t.Fatal("whitespace operator must yield a nil approver")
	}
	if ap := newIMessageApprover(nil, opHandle, nil); ap != nil {
		t.Fatal("nil sender must yield a nil approver (cannot prompt ⇒ no Phase-2)")
	}
}

func TestIMessageApprover_NilApproverSafe(t *testing.T) {
	var ap *imessageApprover
	if ap.OnReply("Y abc123", opHandle) {
		t.Fatal("nil approver OnReply must return false (not handled)")
	}
	if ap.PendingCount() != 0 {
		t.Fatal("nil approver PendingCount must be 0")
	}
}

func TestIMessageApprover_ConfirmDeniesWithoutChat(t *testing.T) {
	ap := newIMessageApprover(&fakeApproveSender{}, opHandle, nil)
	if ap.Confirm(context.Background(), "os_exec", "rm -rf /") {
		t.Fatal("Confirm must deny when no chat is pinned (cannot prompt)")
	}
	if ap.PendingCount() != 0 {
		t.Fatal("a denied-before-register Confirm must leave no pending entry")
	}
}

func TestIMessageApprover_OperatorApproves(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "ls -la") }()

	nonce := firstPromptNonce(t, ap, s)
	if !ap.OnReply("Y "+nonce, opHandle) {
		t.Fatal("operator 'Y <nonce>' must be handled")
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("operator Y must APPROVE the action")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return after approval")
	}
	if ap.PendingCount() != 0 {
		t.Fatal("the pending entry must be gone after resolve (single-use)")
	}
}

func TestIMessageApprover_OperatorDenies(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "ls") }()
	nonce := firstPromptNonce(t, ap, s)

	if !ap.OnReply("deny "+nonce, opHandle) {
		t.Fatal("operator 'deny <nonce>' must be handled")
	}
	select {
	case ok := <-done:
		if ok {
			t.Fatal("operator deny must DENY the action")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return after denial")
	}
}

func TestIMessageApprover_StrangerCannotApprove(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "danger") }()
	nonce := firstPromptNonce(t, ap, s)

	if ap.OnReply("Y "+nonce, "+15559999999") {
		t.Fatal("a non-operator reply must NOT be handled")
	}
	if ap.OnReply("yes "+nonce, "stranger@evil.com") {
		t.Fatal("a non-operator email reply must NOT be handled")
	}
	if ap.PendingCount() != 1 {
		t.Fatalf("stranger replies must not resolve the pending action, count=%d", ap.PendingCount())
	}

	if !ap.OnReply("Y "+nonce, opHandle) {
		t.Fatal("operator reply (same nonce) must still work after stranger attempts")
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("operator must approve after stranger attempts failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return")
	}
}

func TestIMessageApprover_OperatorHandleNormalized(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "x") }()
	nonce := firstPromptNonce(t, ap, s)

	if !ap.OnReply("Y "+nonce, "+15550100000") {
		t.Fatal("an equivalently-normalized operator handle must approve")
	}
	if ok := <-done; !ok {
		t.Fatal("normalized operator reply must approve")
	}
}

func TestIMessageApprover_NonceMismatchDenies(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "x") }()
	_ = firstPromptNonce(t, ap, s)

	if !ap.OnReply("Y WRONGNONCE", opHandle) {
		t.Fatal("an approval-shaped operator reply is consumed even on a bad nonce")
	}
	if ap.PendingCount() != 1 {
		t.Fatalf("a mismatched nonce must NOT resolve the real pending entry, count=%d", ap.PendingCount())
	}
	select {
	case <-done:
		t.Fatal("Confirm must NOT return on a nonce mismatch")
	case <-time.After(50 * time.Millisecond):
	}
	nonce := firstPromptNonce(t, ap, s)
	ap.OnReply("deny "+nonce, opHandle)
	<-done
}

func TestIMessageApprover_NonceSingleUse(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(context.Background(), "os_exec", "x") }()
	nonce := firstPromptNonce(t, ap, s)

	if !ap.OnReply("Y "+nonce, opHandle) {
		t.Fatal("first approval must be handled")
	}
	<-done
	if ap.PendingCount() != 0 {
		t.Fatal("nonce must be deleted after first use")
	}
	_ = ap.OnReply("Y "+nonce, opHandle)
}

func TestIMessageApprover_NonApprovalIsNormalTurn(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")
	go func() { _ = ap.Confirm(context.Background(), "os_exec", "x") }()
	nonce := firstPromptNonce(t, ap, s)

	cases := []string{
		"what's the weather?",
		"Y",
		"yes",
		"Y " + nonce + " now",
		"",
		"   ",
	}
	for _, c := range cases {
		if ap.OnReply(c, opHandle) {
			t.Errorf("non-approval message %q must NOT be handled (it's a normal turn)", c)
		}
	}
	if !ap.OnReply("approve everything", opHandle) {
		t.Error("a 2-field approval-shaped operator reply should be consumed (handled)")
	}
	if ap.PendingCount() != 1 {
		t.Fatalf("a bad-nonce approval must not resolve the real pending action, count=%d", ap.PendingCount())
	}
	ap.OnReply("deny "+nonce, opHandle)
}

func TestIMessageApprover_TimeoutDenies(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.timeout = 30 * time.Millisecond
	ap.setChat("chatOP")

	start := time.Now()
	if d := ap.decide(context.Background(), "os_exec", "x"); d != control.Expired {
		t.Fatalf("no reply before the timeout = %v, want Expired (a deny, recorded as expiry)", d)
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Fatal("Confirm returned before the timeout elapsed")
	}
	if ap.PendingCount() != 0 {
		t.Fatal("the pending entry must be cleaned up after a timeout")
	}
}

func TestIMessageApprover_CtxCancelDenies(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.timeout = 10 * time.Second
	ap.setChat("chatOP")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- ap.Confirm(ctx, "os_exec", "x") }()
	_ = firstPromptNonce(t, ap, s)
	cancel()

	select {
	case ok := <-done:
		if ok {
			t.Fatal("Confirm must DENY on ctx cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return after ctx cancel")
	}
}

func TestIMessageApprover_NonceUnguessableAndUnique(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")
	ap.timeout = 5 * time.Second

	seen := map[string]struct{}{}
	for i := 0; i < 50; i++ {
		go func() { _ = ap.Confirm(context.Background(), "os_exec", "x") }()
		n := waitForNonce(t, s, i+1)
		if len(n) < 6 {
			t.Fatalf("nonce too short to be unguessable: %q", n)
		}
		if _, dup := seen[n]; dup {
			t.Fatalf("nonce collision (not from crypto/rand?): %q", n)
		}
		seen[n] = struct{}{}
	}
	for n := range seen {
		ap.OnReply("deny "+n, opHandle)
	}
}

func TestIMessageApprover_OriginIsolation(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	local := newApprovalBroker(nil)
	localDone := make(chan bool, 1)
	go func() {
		localDone <- local.Confirm(context.Background(), "os_exec", "local danger")
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(local.Pending()) == 0 {
		time.Sleep(time.Millisecond)
	}
	if len(local.Pending()) != 1 {
		t.Fatalf("local broker should have 1 pending, got %d", len(local.Pending()))
	}
	localID := local.Pending()[0].ID

	imsgDone := make(chan bool, 1)
	go func() { imsgDone <- ap.Confirm(context.Background(), "os_exec", "phone danger") }()
	nonce := firstPromptNonce(t, ap, s)

	if !ap.OnReply("Y "+nonce, opHandle) {
		t.Fatal("phone Y must resolve the iMessage approval")
	}
	if ok := <-imsgDone; !ok {
		t.Fatal("iMessage approval must be approved by the phone Y")
	}

	if len(local.Pending()) != 1 || local.Pending()[0].ID != localID {
		t.Fatalf("local pending must be untouched by a phone Y, got %v", local.Pending())
	}
	select {
	case <-localDone:
		t.Fatal("the local Confirm must NOT have resolved from a phone reply")
	case <-time.After(50 * time.Millisecond):
	}

	if ap.OnReply(localID, opHandle) {
		t.Fatal("a bare local-registry id must not be a valid iMessage approval reply")
	}
	if len(local.Pending()) != 1 {
		t.Fatalf("local pending still untouched, got %d", len(local.Pending()))
	}

	local.DenyAll()
	<-localDone
}

func TestIMessageResponder_ConsumesApprovalReply(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")
	confirmed := make(chan bool, 1)
	go func() { confirmed <- ap.Confirm(context.Background(), "os_exec", "x") }()
	nonce := firstPromptNonce(t, ap, s)

	p := &fakeIMsgPoller{msgs: []imessage.InboundMessage{fromInbound("chatOP", opHandle, "Y "+nonce)}}
	out := &fakeIMsgSender{}
	r := &fakeIMsgRunner{reply: "should not run"}
	resp := &imessageResponder{allowed: allowAll, poller: p, sender: out, runner: r, confirm: denyAllConfirm, approver: ap}

	resp.drain(context.Background())
	resp.waitIdle()

	if r.turns != 0 {
		t.Fatalf("an approval reply must NOT drive an agent turn, turns=%d", r.turns)
	}
	if ok := <-confirmed; !ok {
		t.Fatal("the pending gated action must be approved by the operator's Y")
	}
	if len(out.sent) != 0 {
		t.Fatalf("the responder should not send its own reply for a consumed approval, got %v", out.sent)
	}
}

func TestIMessageResponder_NonOperatorReplyRunsAsTurn(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")
	go func() { _ = ap.Confirm(context.Background(), "os_exec", "x") }()
	nonce := firstPromptNonce(t, ap, s)

	p := &fakeIMsgPoller{msgs: []imessage.InboundMessage{fromInbound("chatX", "+15557654321", "Y "+nonce)}}
	out := &fakeIMsgSender{}
	r := &fakeIMsgRunner{reply: "answered"}
	resp := &imessageResponder{allowed: allowAll, poller: p, sender: out, runner: r, confirm: denyAllConfirm, approver: ap}

	resp.drain(context.Background())
	resp.waitIdle()

	if r.turns != 1 {
		t.Fatalf("a non-operator 'Y <nonce>' must run as a normal turn, turns=%d", r.turns)
	}
	if ap.PendingCount() != 1 {
		t.Fatalf("the stranger must not have resolved the pending action, count=%d", ap.PendingCount())
	}
}

func fromInbound(chat, from, text string) imessage.InboundMessage {
	m := inbound(chat, text)
	m.From = from
	return m
}

func TestIMessageApprover_BrokerDenyByDefault(t *testing.T) {
	s := &fakeApproveSender{}
	ap := newIMessageApprover(s, opHandle, nil)
	ap.setChat("chatOP")

	host := newApprovalBroker(nil)
	br := newOffsiteApprovalBroker(nil, host)
	br.SetAsk(func(ctx context.Context, req tui.ApprovalRequest) tui.ApprovalDecision {
		if ap.Confirm(ctx, req.Action, req.Detail) {
			return tui.ApproveOnce
		}
		return tui.DenyOnce
	})

	if br.Confirm(context.Background(), "os_exec", "rm -rf /") {
		t.Fatal("a deny-default category must be refused offsite")
	}
	if ap.PendingCount() != 0 || len(s.texts()) != 0 {
		t.Fatalf("deny-default must NOT text the operator: pending=%d sent=%v", ap.PendingCount(), s.texts())
	}

	if _, err := br.SetPermission(catExec, "ask"); err != nil {
		t.Fatalf("SetPermission: %v", err)
	}
	done := make(chan bool, 1)
	go func() { done <- br.Confirm(context.Background(), "os_exec", "ls") }()
	nonce := waitForNonce(t, s, 1)
	if !ap.OnReply("Y "+nonce, opHandle) {
		t.Fatal("operator Y should resolve the ask-routed approval")
	}
	if ok := <-done; !ok {
		t.Fatal("an ask-routed category must approve on operator Y")
	}
}

func TestParseIMsgApprovalReply(t *testing.T) {
	approve := map[string]bool{"y": true, "yes": true, "approve": true}
	deny := map[string]bool{"n": true, "no": true, "deny": true}
	for _, in := range []string{"Y abc", "yes ABC", "APPROVE x9", "n abc", "No abc", "DENY q"} {
		verb, nonce, ok := parseIMsgApprovalReply(in)
		if !ok || nonce == "" {
			t.Fatalf("%q should parse as an approval reply", in)
		}
		if !approve[verb] && !deny[verb] {
			t.Fatalf("%q parsed to an unexpected verb %q", in, verb)
		}
	}
	for _, in := range []string{"", "y", "yes", "hello there", "Y a b", "maybe abc", "  "} {
		if _, _, ok := parseIMsgApprovalReply(in); ok {
			t.Errorf("%q must NOT parse as an approval reply", in)
		}
	}
}

type gatedRunner struct{ verdict chan bool }

func (g *gatedRunner) Turn(ctx context.Context, _ agent.TurnRequest) (*agent.TurnResult, error) {
	ok := false
	if c := offsiteConfirmFrom(ctx); c != nil {
		ok = c(ctx, "run a command", "rm -rf /tmp/x")
	}
	g.verdict <- ok
	if ok {
		return &agent.TurnResult{Response: "done"}, nil
	}
	return &agent.TurnResult{Response: "refused"}, nil
}

func TestIMessageResponder_ApprovalReplyReleasesBlockedTurn(t *testing.T) {
	out := &fakeApproveSender{}
	p := &fakeIMsgPoller{}
	gr := &gatedRunner{verdict: make(chan bool, 4)}
	r := &imessageResponder{allowed: allowAll, poller: p, sender: out, runner: gr}
	ap := newIMessageApprover(r, opHandle, nil)
	ap.timeout = 3 * time.Second
	r.approver, r.confirm = ap, ap.Confirm
	ctx := context.Background()

	r.handle(ctx, fromInbound("chat-A", opHandle, "do the thing"))
	nonce := firstPromptNonce(t, ap, out)

	r.handle(ctx, fromInbound("chat-A", opHandle, "hello?"))
	if got := out.texts(); len(got) != 2 || !strings.Contains(got[1], "still working") {
		t.Fatalf("a text mid-turn must get a busy reply, sends=%v", got)
	}

	r.handle(ctx, fromInbound("chat-A", opHandle, "Y "+nonce))
	select {
	case ok := <-gr.verdict:
		if !ok {
			t.Fatal("the turn must see the approval")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the turn was never released by the reply")
	}
	r.waitIdle()
	if got := out.texts(); !slices.Contains(got, "chat-A|done") {
		t.Errorf("the turn's reply must follow the approval, sends=%v", got)
	}
	if len(p.recsT) != len(out.texts()) {
		t.Errorf("every send (prompt, echo, replies) must reach the echo cache: recorded %v, sent %v", p.recsT, out.texts())
	}
	r.mu.Lock()
	active := r.active
	r.mu.Unlock()
	if active {
		t.Error("responder must be idle after the turn")
	}
}
