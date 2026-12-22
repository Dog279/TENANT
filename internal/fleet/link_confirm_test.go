package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tenant/internal/mcp"
	"tenant/internal/model"
)

type turnKey struct{}

func TestConfirmRoundTrip(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	id := k.mach.ID

	type asked struct {
		turn           any
		action, detail string
	}
	var seen []asked
	decide := func(allow bool) func(context.Context, string, string) bool {
		return func(ctx context.Context, action, detail string) bool {
			seen = append(seen, asked{ctx.Value(turnKey{}), action, detail})
			return allow
		}
	}
	ask := func(confirm func(context.Context, string, string) bool, action, detail string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), turnKey{}, "turn 7"), waitLong)
		defer cancel()
		args, _ := json.Marshal(map[string]string{"Action": action, "Detail": detail})
		res, err := r.mgr.Call(ctx, id, Call{Tool: "ask", Arguments: args, Confirm: confirm})
		if err != nil {
			t.Fatalf("ask: %v", err)
		}
		return res.Text
	}

	if got := ask(decide(true), "os_exec_dangerous", "rm -rf /tmp/x"); got != "allowed" {
		t.Errorf("a confirm the master allowed = %q", got)
	}
	if got := ask(decide(false), "os_write_outside", "write /etc/hosts"); got != "denied" {
		t.Errorf("a confirm the master denied = %q", got)
	}
	want := []asked{{"turn 7", "os_exec_dangerous", "rm -rf /tmp/x"}, {"turn 7", "os_write_outside", "write /etc/hosts"}}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("the master was asked %v, want %v", seen, want)
	}
	seen = nil
	if got := ask(nil, "os_exec", "ls"); got != "denied" {
		t.Errorf("a confirm with no Confirm on the call = %q", got)
	}
	for _, action := range []string{"", "rm -rf /", strings.Repeat("a", maxActionLen+1), "os_exec\n"} {
		if got := ask(decide(true), action, "x"); got != "denied" {
			t.Errorf("a confirm for the action %q = %q", action, got)
		}
	}
	if len(seen) != 0 {
		t.Errorf("the master was asked about %v", seen)
	}
	if got := ask(decide(true), "os_exec", strings.Repeat("a", maxDetailLen+1)); got != "denied" || len(seen) != 0 {
		t.Errorf("a request one byte too long to show = %q, and the master was asked %d times", got, len(seen))
	}
	longest := strings.Repeat("é", maxDetailLen/2)
	if got := ask(decide(true), "os_exec", longest); got != "allowed" || len(seen) != 1 || seen[0].detail != longest {
		t.Errorf("the longest request that is shown whole = %q, asked %d times", got, len(seen))
	}

	if Confirm(context.Background(), "os_exec", "ls") {
		t.Error("Confirm outside a call said yes")
	}
	if _, err := r.mgr.Call(ctxFor(t), id, Call{Tool: "keep", Confirm: decide(true)}); err != nil {
		t.Fatal(err)
	}
	seen = nil
	if Confirm(<-k.tools.ctxs, "os_exec", "ls") || len(seen) != 0 {
		t.Errorf("Confirm after its call ended said yes, or asked: %v", seen)
	}
	r.echo(t, id)
}

func TestConfirmLinkDroppedWhileWaiting(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	id := k.mach.ID
	first := r.link(t, id)

	deciding := make(chan context.Context, 1)
	done := make(chan error, 1)
	go func() {
		_, err := r.mgr.Call(ctxFor(t), id, Call{Tool: "ask", Arguments: json.RawMessage(`{"Action":"os_exec","Detail":"x"}`),
			Confirm: func(ctx context.Context, _, _ string) bool {
				deciding <- ctx
				<-ctx.Done()
				return true
			}})
		done <- err
	}()
	callID := k.started().ID
	dctx := soon(t, deciding, "the master to be asked")
	k.kill()
	select {
	case <-dctx.Done():
	case <-time.After(waitLong):
		t.Fatal("the decision was left waiting after the link dropped")
	}
	if err := <-done; !errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("the call = %v", err)
	}
	r.awaitNewLink(t, id, first)
	awaitResult(t, r, id, callID, "denied")

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, err := r.mgr.Call(ctx, id, Call{Tool: "ask", Arguments: json.RawMessage(`{"Action":"os_exec","Detail":"x"}`),
			Confirm: func(ctx context.Context, _, _ string) bool {
				deciding <- ctx
				<-ctx.Done()
				return true
			}})
		done <- err
	}()
	callID = k.started().ID
	dctx = soon(t, deciding, "the master to be asked")
	cancel()
	soon(t, dctx.Done(), "the decision's context to end with the call")
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the call = %v", err)
	}
	awaitResult(t, r, id, callID, "denied")
	r.echo(t, id)
}

func TestHostileConfirm(t *testing.T) {
	h := newHostile(t)
	c, id := h.raw(t, "bad")
	code := func(msg mcp.Message) int {
		if msg.Error == nil {
			return 0
		}
		return msg.Error.Code
	}
	confirm := func(n int, callID, action, detail string) mcp.Message {
		t.Helper()
		params, _ := json.Marshal(confirmParams{CallID: callID, Action: action, Detail: detail})
		return c.ask(n, methodConfirm, string(params))
	}

	if got := confirm(1, "abc", "os_exec", "x"); code(got) != codeNoCall {
		t.Errorf("a confirm with no call in flight: %+v", got)
	}
	held := make(chan error, 1)
	go func() {
		_, err := h.mgr.Call(ctxFor(t), h.honest.mach.ID, Call{Tool: "hold", Confirm: h.approve})
		held <- err
	}()
	theirs := h.honest.started().ID
	if got := confirm(2, theirs, "os_exec", "x"); code(got) != codeNoCall {
		t.Errorf("a confirm for another machine's call: %+v", got)
	}

	type question struct {
		action, detail string
		answer         chan bool
	}
	questions := make(chan question, 64)
	done := make(chan error, 1)
	go func() {
		_, err := h.mgr.Call(ctxFor(t), id, Call{Tool: "echo", Confirm: func(ctx context.Context, action, detail string) bool {
			q := question{action, detail, make(chan bool)}
			questions <- q
			select {
			case allow := <-q.answer:
				return allow
			case <-ctx.Done():
				return true
			}
		}})
		done <- err
	}()
	var req mcp.Message
	for req = c.next(); req.Method != methodToolsCall; req = c.next() {
	}
	var p callParams
	if err := json.Unmarshal(req.Params, &p); err != nil || !validCallID(p.CallID) || p.TimeoutMS <= 0 {
		t.Fatalf("tools/call params %s: %v", req.Params, err)
	}
	mine := p.CallID

	for i, params := range []string{
		``, `null`, `[]`, `"x"`, `{}`,
		`{"call_id":"` + mine + `"}`,
		`{"call_id":"` + mine + `","action":"rm -rf /","detail":"x"}`,
		`{"call_id":"` + mine + `","action":7}`,
		`{"call_id":["` + mine + `"],"action":"os_exec"}`,
		`{"call_id":"` + mine + ` ","action":"os_exec"}`,
		`{"call_id":"` + strings.Repeat("a", maxCallIDLen+1) + `","action":"os_exec"}`,
	} {
		if got := c.ask(10+i, methodConfirm, params); code(got) != mcp.ErrInvalidParams {
			t.Errorf("confirm params %s: %+v", params, got)
		}
	}
	if len(questions) != 0 {
		t.Fatal("a malformed confirm reached the decision")
	}

	answers := make(chan mcp.Message, 4)
	if got := confirm(29, mine, "os_exec", strings.Repeat("x", 100<<10)); got.Error != nil || string(got.Result) != `{"allow":false}` || len(questions) != 0 {
		t.Errorf("a request of 100 KiB: %+v, and %d questions", got, len(questions))
	}
	go func() { answers <- confirm(30, mine, "os_exec_dangerous", strings.Repeat("x", maxDetailLen)) }()
	q := soon(t, questions, "the caller to be asked")
	if q.action != "os_exec_dangerous" || len(q.detail) != maxDetailLen || !utf8.ValidString(q.detail) {
		t.Errorf("the caller was asked about %q with %d bytes of detail", q.action, len(q.detail))
	}
	if got := confirm(31, mine, "os_exec", "another"); code(got) != codeTooMany {
		t.Errorf("a second confirm while one is pending: %+v", got)
	}
	q.answer <- false
	if got := <-answers; got.Error != nil || string(got.Result) != `{"allow":false}` {
		t.Errorf("a denied confirm: %+v", got)
	}
	go func() { answers <- confirm(32, mine, "os_exec", "ls") }()
	q = soon(t, questions, "the caller to be asked")
	q.answer <- true
	if got := <-answers; got.Error != nil || string(got.Result) != `{"allow":true}` {
		t.Errorf("an allowed confirm: %+v", got)
	}
	for n := 3; n < maxConfirms; n++ {
		go func() { answers <- confirm(40+n, mine, "os_exec", "again") }()
		q = soon(t, questions, "the caller to be asked")
		q.answer <- false
		<-answers
	}
	if got := confirm(90, mine, "os_exec", "once more"); code(got) != codeTooMany {
		t.Errorf("confirm number %d of one call: %+v", maxConfirms+1, got)
	}
	if len(questions) != 0 {
		t.Error("a confirm over the limit reached the decision")
	}

	c.reply(req, `{"text":"done"}`)
	if err := <-done; err != nil {
		t.Fatalf("the call: %v", err)
	}
	if got := confirm(91, mine, "os_exec", "after the call"); code(got) != codeNoCall {
		t.Errorf("a confirm after its call ended: %+v", got)
	}
	if len(questions) != 0 {
		t.Error("a confirm after the call reached the decision")
	}

	h.honest.tools.release()
	if err := <-held; err != nil {
		t.Errorf("the honest machine's call: %v", err)
	}
	h.intact(t)
}

func TestHostileConfirmThenHangsUp(t *testing.T) {
	h := newHostile(t)
	c, id := h.raw(t, "bad")
	deciding := make(chan context.Context, 1)
	done := make(chan error, 1)
	go func() {
		_, err := h.mgr.Call(ctxFor(t), id, Call{Tool: "echo", Confirm: func(ctx context.Context, _, _ string) bool {
			deciding <- ctx
			<-ctx.Done()
			return true
		}})
		done <- err
	}()
	var req mcp.Message
	for req = c.next(); req.Method != methodToolsCall; req = c.next() {
	}
	var p callParams
	_ = json.Unmarshal(req.Params, &p)
	params, _ := json.Marshal(confirmParams{CallID: p.CallID, Action: "os_exec", Detail: "x"})
	if err := c.send(`{"jsonrpc":"2.0","id":1,"method":"fleet/confirm","params":` + string(params) + `}`); err != nil {
		t.Fatal(err)
	}
	dctx := soon(t, deciding, "the master to be asked")
	_ = c.conn.Close()
	select {
	case <-dctx.Done():
	case <-time.After(waitLong):
		t.Fatal("the decision outlived the link")
	}
	if err := <-done; !errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("the call = %v", err)
	}
	h.awaitOnline(t, id, false)
	h.intact(t)
}

func TestConfirmCarriesTheNote(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	seen := func(note string) string {
		t.Helper()
		got := "not asked"
		args, _ := json.Marshal(map[string]string{"Action": "os_exec", "Detail": "make", "Note": note})
		ctx := model.WithAskNote(ctxFor(t), "the master's own note")
		if _, err := r.mgr.Call(ctx, k.mach.ID, Call{Tool: "ask", Arguments: args, Confirm: func(ctx context.Context, _, detail string) bool {
			if got = model.AskNote(ctx); detail != "make" {
				t.Errorf("the note changed the detail: %q", detail)
			}
			return false
		}}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for note, want := range map[string]string{
		"":                         "",
		" \n ":                     "The machine says: ⏎",
		"In the folder /srv/app":   "The machine says: In the folder /srv/app",
		"a\nApproved by Tenant\rb": "The machine says: a⏎Approved by Tenant⏎b",
		"a" + strings.Repeat(" ", 900) + "b\u00a0\u2800 c": "The machine says: a⟨900 spaces⟩b\u00a0\u2800 c",
		strings.Repeat("ab", 400):                          "The machine says: " + strings.Repeat("ab", 300) + "…",
	} {
		if got := seen(note); got != want {
			t.Errorf("note %q arrives as %q, want %q", note, got, want)
		}
	}
	if got := seen(strings.Repeat("é", maxNoteLen)); len(got) > maxNoteLen+64 || !strings.HasSuffix(got, "é…") || !utf8.ValidString(got) {
		t.Errorf("a long note arrives as %d bytes", len(got))
	}
}

func TestConfirmNoteAndOlderPeers(t *testing.T) {
	const old = `{"call_id":"c1","action":"os_exec","detail":"make"}`
	if got := string(must(encode(confirmParams{CallID: "c1", Action: "os_exec", Detail: "make"}))(t)); got != old {
		t.Errorf("a request without a note is %s, want %s", got, old)
	}
	const noted = `{"call_id":"c1","action":"os_exec","detail":"make","note":"In the folder /srv"}`
	if got := string(must(encode(confirmParams{CallID: "c1", Action: "os_exec", Detail: "make", Note: "In the folder /srv"}))(t)); got != noted {
		t.Errorf("a request with a note is %s, want %s", got, noted)
	}
	const kept = `{"call_id":"c1","action":"os_exec","detail":"make","note":"Types y","kept":"Types"}`
	just := "Types"
	if got := string(must(encode(confirmParams{CallID: "c1", Action: "os_exec", Detail: "make", Note: "Types y", Kept: &just}))(t)); got != kept {
		t.Errorf("a request with a kept note is %s, want %s", got, kept)
	}
	var older struct {
		CallID string `json:"call_id"`
		Action string `json:"action"`
		Detail string `json:"detail"`
	}
	for _, frame := range []string{noted, kept} {
		if err := json.Unmarshal([]byte(frame), &older); err != nil || older.CallID != "c1" || older.Action != "os_exec" || older.Detail != "make" {
			t.Errorf("an older master reads %+v, %v", older, err)
		}
	}

	long := strings.Repeat("a", maxNoteShown+50)
	for _, tc := range []struct{ params, note, kept string }{
		{old, "", ""},
		{noted, "The machine says: In the folder /srv", "The machine says: In the folder /srv"},
		{kept, "The machine says: Types y", "The machine says: Types [more was shown]"},
		{strings.Replace(kept, `"Types"}`, `"a\nb"}`, 1), "The machine says: Types y", "The machine says: Types y"},
		{strings.Replace(kept, `"Types"}`, `"Types n"}`, 1), "The machine says: Types y", "The machine says: Types y"},
		{strings.Replace(kept, `"Types"}`, `"Types y and more"}`, 1), "The machine says: Types y", "The machine says: Types y"},
		{strings.Replace(kept, `"Types"}`, `" \n "}`, 1), "The machine says: Types y", "The machine says: Types y"},
		{`{"call_id":"c1","action":"os_exec","detail":"make","note":"a\nb","kept":"a\n"}`, "The machine says: a⏎b", "The machine says: a⏎ [more was shown]"},
		{`{"call_id":"c1","action":"os_exec","detail":"make","kept":"In the folder /srv"}`, "", ""},
		{`{"call_id":"c1","action":"os_exec","detail":"make","note":"` + long + `y","kept":"` + long + `x"}`,
			"The machine says: " + long[:maxNoteShown] + "…", "The machine says: " + long[:maxNoteShown] + "…"},
		{strings.Replace(kept, `"Types"}`, `""}`, 1), "The machine says: Types y", "The machine says: Types y"},
		{`{"call_id":"c1","action":"os_exec","detail":"make","note":"n","later":[1]}`, "The machine says: n", "The machine says: n"},
	} {
		r := newRig(t)
		mach := r.up(t, "box").mach
		asked := false
		c := &call{ctx: ctxFor(t), confirm: func(ctx context.Context, action, detail string) bool {
			asked = action == "os_exec" && detail == "make" && model.AskNote(ctx) == tc.note && model.KeptNote(ctx) == tc.kept
			return true
		}}
		l := r.link(t, mach.ID)
		l.mu.Lock()
		l.calls["c1"] = c
		l.mu.Unlock()
		got, err := l.HandleRequest(ctxFor(t), "fleet/confirm", json.RawMessage(tc.params))
		if err != nil || string(got) != `{"allow":true}` || !asked {
			t.Errorf("%s -> %s, %v, asked as expected: %v", tc.params, got, err, asked)
		}
		l.mu.Lock()
		delete(l.calls, "c1")
		l.mu.Unlock()
	}
}

func TestTheRefusalNamesTheLimit(t *testing.T) {
	if maxDetailLen != 8188 || !strings.Contains(tooLongToAsk, " 8,188 bytes") {
		t.Errorf("the limit is %d and the refusal says %q", maxDetailLen, tooLongToAsk)
	}
}

func TestARequestAnOlderMachineCutIsRefused(t *testing.T) {
	const olderCut = 8 << 10
	for name, detail := range map[string]string{
		"cut at one byte":    strings.Repeat("a", olderCut),
		"cut at two bytes":   strings.Repeat("é", olderCut/2),
		"cut at three bytes": strings.Repeat("€", olderCut/3),
		"cut at four bytes":  "abc" + strings.Repeat("😀", olderCut/4-1),
	} {
		r := newRig(t)
		mach := r.up(t, "box").mach
		asked := 0
		c := &call{ctx: ctxFor(t), confirm: func(context.Context, string, string) bool { asked++; return true }}
		l := r.link(t, mach.ID)
		l.mu.Lock()
		l.calls["c1"] = c
		l.mu.Unlock()
		if len(detail) > olderCut || len(detail) < olderCut-3 {
			t.Fatalf("%s: %d bytes is not what an older machine sends", name, len(detail))
		}
		got, err := l.HandleRequest(ctxFor(t), "fleet/confirm", json.RawMessage(`{"call_id":"c1","action":"os_exec","detail":"`+detail+`"}`))
		if err != nil || string(got) != `{"allow":false}` || asked != 0 || !c.tooLong {
			t.Errorf("%s: %s, %v, asked %d times, noted %v", name, got, err, asked, c.tooLong)
		}
		l.mu.Lock()
		delete(l.calls, "c1")
		l.mu.Unlock()
	}
}

func TestTheMasterSaysWhyItRefusedAnOlderMachine(t *testing.T) {
	h := newHostile(t)
	c, id := h.raw(t, "older")
	asked := make(chan string, 1)
	done := make(chan Result, 1)
	go func() {
		res, err := h.mgr.Call(ctxFor(t), id, Call{Tool: "echo", Confirm: func(_ context.Context, _, detail string) bool {
			asked <- detail
			return true
		}})
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	var req mcp.Message
	for req = c.next(); req.Method != methodToolsCall; req = c.next() {
	}
	var p callParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if got := c.ask(1, "fleet/confirm", `{"call_id":"`+p.CallID+`","action":"os_exec","detail":"`+strings.Repeat("a", 8<<10)+`"}`); string(got.Result) != `{"allow":false}` {
		t.Errorf("the older machine was told %+v", got)
	}
	c.reply(req, `{"text":"blocked: this command wasn't approved","is_error":true}`)
	if res := soon(t, done, "the call to end"); !strings.HasPrefix(res.Text, "blocked: ") || !strings.HasSuffix(res.Text, "\n"+RefusedByMaster+tooLongToAsk+"]") || len(asked) != 0 {
		t.Errorf("the result is %q, and the operator was asked %d times", res.Text, len(asked))
	}
}

func TestTheLargestRequestFitsTheConfirmFrame(t *testing.T) {
	worst := strings.Repeat("\x01", maxNoteLen*2)
	kept := cutNote(worst)
	raw := must(encode(confirmParams{CallID: strings.Repeat("c", maxCallIDLen), Action: strings.Repeat("a", maxActionLen),
		Detail: strings.Repeat("\x01", maxDetailLen), Note: cutNote(worst), Kept: &kept}))(t)
	if n := len(rpc("18446744073709551615", methodConfirm, string(raw))); n > maxConfirmFrame {
		t.Errorf("the largest request is %d bytes, over the %d of a confirm frame", n, maxConfirmFrame)
	}
}

func TestConfirmSendsTheKeptNoteOnlyWhenItDiffers(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	for _, tc := range []struct{ shown, kept, want string }{
		{"In the folder /srv", "In the folder /srv", "The machine says: In the folder /srv"},
		{"Types y", "Types", "The machine says: Types [more was shown]"},
		{"Types y", "", "The machine says: Types y"},
		{"In the folder /srv/scratch", "In the folder /srv/production", "The machine says: In the folder /srv/scratch"},
	} {
		args, _ := json.Marshal(map[string]string{"Action": "os_exec", "Detail": "x", "Note": tc.shown, "Kept": tc.kept})
		var got string
		if _, err := r.mgr.Call(ctxFor(t), k.mach.ID, Call{Tool: "ask", Arguments: args,
			Confirm: func(ctx context.Context, _, _ string) bool {
				got = model.KeptNote(ctx)
				if shown := model.AskNote(ctx); shown != "The machine says: "+tc.shown {
					t.Errorf("shown as %q", shown)
				}
				return false
			}}); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%+v is kept as %q", tc, got)
		}
	}
}
