package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tenant/internal/mcp"
)

func code(err error) int {
	var e *mcp.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

func TestChildClipsResults(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	id := k.mach.ID
	big := func(n int, fill string) Result {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"N": n, "Fill": fill})
		res, err := r.call(t, id, "big", string(args))
		if err != nil {
			t.Fatalf("a result of %d x %q: %v", n, fill, err)
		}
		if !utf8.ValidString(res.Text) {
			t.Errorf("a result of %d x %q came back as something that is not text", n, fill)
		}
		return res
	}
	if res := big(maxResultText, "a"); len(res.Text) != maxResultText || res.Clipped {
		t.Errorf("a result at the limit: %d bytes, clipped=%v", len(res.Text), res.Clipped)
	}
	if res := big(6<<20, "a"); len(res.Text) != maxResultText || !res.Clipped {
		t.Errorf("a result over the limit: %d bytes, clipped=%v", len(res.Text), res.Clipped)
	}
	if res := big(maxResultText, "\x01"); len(res.Text) != maxResultText/2 || !res.Clipped {
		t.Errorf("a result that grows in JSON: %d bytes, clipped=%v", len(res.Text), res.Clipped)
	}
	if res := big(maxResultText, "é"); len(res.Text) != maxResultText || !res.Clipped || !strings.HasSuffix(res.Text, "é") {
		t.Errorf("a result of two-byte characters: %d bytes, clipped=%v", len(res.Text), res.Clipped)
	}
	if res, err := r.call(t, id, "bytes", `{}`); err != nil || res.Text != "a"+repl+"b" || res.Clipped {
		t.Errorf("a result that is not UTF-8: %q, %v", res.Text, err)
	}
	res := big(3<<20, "b")
	again, err := r.mgr.Result(ctxFor(t), id, res.CallID)
	if err != nil || !reflect.DeepEqual(again, res) {
		t.Errorf("the kept result: %d bytes, clipped=%v, %v", len(again.Text), again.Clipped, err)
	}
	r.echo(t, id)

	for _, tc := range []struct {
		in    string
		n     int
		want  string
		short bool
	}{
		{"abc", 3, "abc", false}, {"abc", 2, "ab", true}, {"aé", 2, "a", true}, {"é", 1, "", true}, {"", 0, "", false},
		{"a\xffb", 9, "a" + repl + "b", false}, {"\xff\xff", 3, repl, false}, {"\xffa", 3, repl, true},
	} {
		if got, short := cut(tc.in, tc.n); got != tc.want || short != tc.short {
			t.Errorf("cut(%q, %d) = %q, %v", tc.in, tc.n, got, short)
		}
	}
	if res, raw := fit(callResult{Text: "abc"}, 10); string(raw) != `{}` || res.Text != "" || !res.Clipped {
		t.Errorf("fit into no room = %+v, %s", res, raw)
	}
}

func TestChildFitsASmallFrame(t *testing.T) {
	const frame = 64 << 10
	r := newRig(t, func(m *Manager) { m.ws.MaxFrameSize = frame })
	k := r.kid(t, "box", StateConfirmed)
	k.c.ws.MaxFrameSize = frame
	for i := range 600 {
		k.tools.fns[fmt.Sprintf("tool-%03d-%s", i, strings.Repeat("x", 100))] = k.tools.fns["echo"]
	}
	k.start()
	id := k.mach.ID
	r.awaitOnline(t, id, true)

	res, err := r.call(t, id, "big", `{"N":200000,"Fill":"a"}`)
	if err != nil || !res.Clipped || len(res.Text) != 50000 {
		t.Fatalf("a result four times the frame: %d bytes, clipped=%v, %v", len(res.Text), res.Clipped, err)
	}
	if _, err := r.mgr.Tools(ctxFor(t), id); err == nil || !strings.Contains(err.Error(), "does not fit in a frame") {
		t.Errorf("a tool list larger than a frame = %v", err)
	}
	if _, err := r.call(t, id, "echo", `"`+strings.Repeat("a", frame)+`"`); err == nil || errors.Is(err, ErrOutcomeUnknown) || !strings.Contains(err.Error(), "was not sent") {
		t.Errorf("a call larger than a frame = %v", err)
	}
	r.echo(t, id)
}

func TestChildSurvivesAFrameTooLarge(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	k.c.ws.MaxFrameSize = 64 << 10
	k.start()
	id := k.mach.ID
	r.awaitOnline(t, id, true)
	first := r.link(t, id)
	_ = first.sess.Notify(ctxFor(t), "x", json.RawMessage(`"`+strings.Repeat("a", 100<<10)+`"`))
	r.awaitNewLink(t, id, first)
	k.await(LinkConnected)
	r.echo(t, id)
}

func TestChildLimitsCallsInFlight(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	k.c.inFlight = 2
	k.start()
	id := k.mach.ID
	r.awaitOnline(t, id, true)

	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := r.call(t, id, "hold", `{}`)
			done <- err
		}()
	}
	k.started()
	k.started()
	_, err := r.call(t, id, "echo", `1`)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "this machine already runs 2 calls") {
		t.Errorf("a third call = %v, want the child's ErrBusy", err)
	}
	if _, err := r.mgr.Tools(ctxFor(t), id); err != nil {
		t.Errorf("the tool list while busy: %v", err)
	}
	k.tools.release()
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	r.echo(t, id)
}

func TestChildRefusesACallIDTwice(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	l := r.link(t, k.mach.ID)
	call := func(tool string) (callResult, error) {
		var res callResult
		err := l.request(ctxFor(t), 0, methodToolsCall, callParams{CallID: "same", Name: tool, TimeoutMS: 20000}, &res)
		return res, err
	}
	first := make(chan error, 1)
	go func() {
		_, err := call("hold")
		first <- err
	}()
	k.started()
	if _, err := call("echo"); err == nil || !strings.Contains(err.Error(), "seen that call id") {
		t.Errorf("a call id in use = %v", err)
	}
	k.tools.release()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := call("echo"); err == nil || !strings.Contains(err.Error(), "seen that call id") {
		t.Errorf("a call id whose result is kept = %v", err)
	}
	if len(k.tools.started) != 0 {
		t.Error("a second call ran under the id")
	}
}

func TestChildEndsACallAtItsDeadlineWithoutTheLink(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	k.c.runCtx = context.Background()
	call := func(l *childLink, reqCtx context.Context, callID string) (string, time.Duration) {
		t.Helper()
		start := time.Now()
		raw, err := l.HandleRequest(reqCtx, methodToolsCall, json.RawMessage(`{"call_id":"`+callID+`","name":"wait","timeout_ms":100}`))
		var res callResult
		if err != nil || json.Unmarshal(raw, &res) != nil {
			t.Fatalf("call %s = %s, %v", callID, raw, err)
		}
		return res.Text, time.Since(start)
	}
	link := func() *childLink {
		l := &childLink{c: k.c}
		l.sess = mcp.NewSession(nowhere{}, l)
		l.master.Store(LinkVersion)
		return l
	}

	gone := link()
	reqCtx, drop := context.WithCancel(context.Background())
	_ = gone.sess.Close()
	drop()
	if text, took := call(gone, reqCtx, "linkgone"); text != "stopped: context deadline exceeded" || took < 100*time.Millisecond+callGrace {
		t.Errorf("a call whose link is gone ended after %v with %q", took, text)
	}
	givenUp := func() context.Context {
		ctx, give := context.WithCancelCause(context.Background())
		give(mcp.ErrPeerCancelled)
		return ctx
	}
	if text, _ := call(link(), givenUp(), "givenup"); text != "stopped: context canceled" {
		t.Errorf("a call the master gave up ended with %q", text)
	}
	both := link()
	reqCtx = givenUp()
	_ = both.sess.Close()
	if text, _ := call(both, reqCtx, "givenupthengone"); text != "stopped: context canceled" {
		t.Errorf("a call the master gave up, its link gone right behind, ended with %q", text)
	}
	if text, _ := call(link(), context.Background(), "deadline"); text != "stopped: context deadline exceeded" {
		t.Errorf("a call left to its deadline ended with %q", text)
	}
}

func TestChildRefusesBadRequests(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	ctx := context.Background()
	k.c.runCtx = ctx

	early := &childLink{c: k.c}
	for _, method := range []string{methodToolsList, methodToolsCall, methodResult} {
		_, err := early.HandleRequest(ctx, method, json.RawMessage(`{"call_id":"a","name":"echo"}`))
		if code(err) != codeIncompatible || !strings.Contains(err.Error(), "no hello yet") {
			t.Errorf("%s before the hello = %v", method, err)
		}
	}
	for _, params := range []string{``, `{}`, `[]`, `{"link":0}`, `{"link":-1}`, `{"link":"1"}`, `{"link":1048577}`} {
		if _, err := early.HandleRequest(ctx, methodHello, json.RawMessage(params)); code(err) != mcp.ErrInvalidParams {
			t.Errorf("hello %s = %v", params, err)
		}
	}
	if early.master.Load() != 0 {
		t.Error("a bad hello was taken")
	}

	l := &childLink{c: k.c}
	if _, err := l.HandleRequest(ctx, methodHello, json.RawMessage(`{"link":1}`)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, params string
		want           int
	}{
		{"initialize", `{}`, mcp.ErrMethodNotFound},
		{methodConfirm, `{"call_id":"a","action":"os_exec"}`, mcp.ErrMethodNotFound},
		{noticeRevoked, ``, mcp.ErrMethodNotFound},
		{"", ``, mcp.ErrMethodNotFound},
		{methodToolsCall, ``, mcp.ErrInvalidParams},
		{methodToolsCall, `{"name":"echo"}`, mcp.ErrInvalidParams},
		{methodToolsCall, `{"call_id":"a b","name":"echo"}`, mcp.ErrInvalidParams},
		{methodToolsCall, `{"call_id":"a"}`, mcp.ErrInvalidParams},
		{methodToolsCall, `{"call_id":"a","name":"two words"}`, mcp.ErrInvalidParams},
		{methodToolsCall, `{"call_id":"a","name":"` + strings.Repeat("n", maxToolLen+1) + `"}`, mcp.ErrInvalidParams},
		{methodToolsCall, `{"call_id":7,"name":"echo"}`, mcp.ErrInvalidParams},
		{methodResult, ``, mcp.ErrInvalidParams},
		{methodResult, `{"call_id":""}`, mcp.ErrInvalidParams},
		{methodResult, `{"call_id":"../x"}`, mcp.ErrInvalidParams},
		{methodUpdate, ``, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"zz","size":1,"offset":0,"data":"AA=="}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"","sha256":"` + fuzzSum + `","size":1,"offset":0,"data":"AA=="}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"` + fuzzSum + `","size":0,"offset":0}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"` + fuzzSum + `","size":1,"offset":-1,"data":"AA=="}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"` + fuzzSum + `","size":1,"offset":1,"data":"AA=="}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"` + fuzzSum + `","size":2000000000,"offset":0}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1\n2","sha256":"` + fuzzSum + `","size":1,"offset":0}`, mcp.ErrInvalidParams},
		{methodUpdate, `{"version":"1","sha256":"` + fuzzSum + `","size":1,"offset":0,"data":"not base64!"}`, mcp.ErrInvalidParams},
	} {
		if _, err := l.HandleRequest(ctx, tc.method, json.RawMessage(tc.params)); code(err) != tc.want {
			t.Errorf("%s %s = %v, want code %d", tc.method, tc.params, err, tc.want)
		}
	}
	if len(k.tools.started) != 0 {
		t.Error("a bad request ran a tool")
	}
	for _, ms := range []string{"0", "-5", "1", "4611686018427387904"} {
		raw, err := l.HandleRequest(ctx, methodToolsCall, json.RawMessage(`{"call_id":"t`+strings.TrimPrefix(ms, "-")+`","name":"echo","arguments":7,"timeout_ms":`+ms+`}`))
		if err != nil || string(raw) != `{"text":"7"}` {
			t.Errorf("a call with timeout_ms %s = %s, %v", ms, raw, err)
		}
	}

	if (Update{Version: "1", SHA256: fuzzSum, Size: MaxUpdateChunk + 1, Data: make([]byte, MaxUpdateChunk+1)}).validate() == nil {
		t.Error("a piece over the chunk limit is valid")
	}
	piece := `{"version":"1","sha256":"` + fuzzSum + `","size":1,"offset":0,"data":"AA=="}`
	k.c.cfg.Update = func(context.Context, Update) (UpdateAck, error) { return UpdateAck{}, errors.New("disk full") }
	if _, err := l.HandleRequest(ctx, methodUpdate, json.RawMessage(piece)); code(err) != codeUnavailable || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("an update that fails = %v", err)
	}
	k.c.cfg.Update = nil
	if _, err := l.HandleRequest(ctx, methodUpdate, json.RawMessage(piece)); code(err) != codeUnavailable || !strings.Contains(err.Error(), "cannot be updated over the link") {
		t.Errorf("an update with no updater = %v", err)
	}
	if _, err := l.HandleRequest(ctx, methodUpdate, json.RawMessage(`garbage`)); code(err) != codeUnavailable {
		t.Errorf("garbage with no updater = %v", err)
	}

	k.c.stopped = true
	if _, err := l.HandleRequest(ctx, methodToolsCall, json.RawMessage(`{"call_id":"z","name":"echo"}`)); code(err) != codeUnavailable {
		t.Errorf("a call to a stopping child = %v", err)
	}
	if _, err := r.mgr.Update(ctx, k.mach.ID, Update{}); err == nil || errors.Is(err, ErrOffline) {
		t.Errorf("an empty update = %v", err)
	}
}

func TestChildKeepsFewResults(t *testing.T) {
	c := &Client{running: map[string]struct{}{}, inFlight: 1 << 20}
	done := func(id, text string) {
		t.Helper()
		if err := c.begin(id); err != nil {
			t.Fatal(err)
		}
		c.finish(id, callResult{Text: text})
	}
	state := func(id string) string { return c.lookup(id).State }

	for i := range resultsKept + 5 {
		done(fmt.Sprint("n", i), "x")
	}
	if len(c.kept) != resultsKept || state("n4") != callUnknown || state("n5") != callDone || c.keptLen != resultsKept {
		t.Errorf("%d results kept, %d bytes; n4 is %s, n5 is %s", len(c.kept), c.keptLen, state("n4"), state("n5"))
	}
	large := strings.Repeat("y", 600<<10)
	for i := range 5 {
		done(fmt.Sprint("big", i), large)
	}
	if c.keptLen > resultBytesKept || state("big4") != callDone || state("big0") != callUnknown || state("n36") != callUnknown {
		t.Errorf("%d bytes kept in %d results", c.keptLen, len(c.kept))
	}
	sum := 0
	for _, k := range c.kept {
		sum += len(k.res.Text)
	}
	if sum != c.keptLen {
		t.Errorf("the table says %d bytes and holds %d", c.keptLen, sum)
	}
	for i := range c.kept {
		c.kept[i].at = time.Now().Add(-resultKeep - time.Second)
	}
	done("fresh", "z")
	if len(c.kept) != 1 || state("big4") != callUnknown || state("fresh") != callDone {
		t.Errorf("%d results kept after the old ones aged out", len(c.kept))
	}
	c.kept[0].at = time.Now().Add(-resultKeep - time.Second)
	if state("fresh") != callUnknown || len(c.kept) != 0 || c.keptLen != 0 {
		t.Errorf("an aged result is still there: %d kept, %d bytes", len(c.kept), c.keptLen)
	}
	if err := c.begin("now"); err != nil {
		t.Fatal(err)
	}
	if state("now") != callRunning {
		t.Errorf("a running call is %s", state("now"))
	}
	if err := c.begin("now"); code(err) != codeDuplicate {
		t.Errorf("a running call's id again = %v", err)
	}
	c.inFlight = 1
	if err := c.begin("more"); code(err) != codeBusy {
		t.Errorf("a call over the limit = %v", err)
	}
	c.finish("now", callResult{})
}

type accessCall struct{ on, ask bool }

func desktopKid(t *testing.T) (ask func(params string) (map[string]any, error), k *kid, calls *[]accessCall) {
	t.Helper()
	k = newRig(t).kid(t, "box", StateConfirmed)
	k.c.cfg.DesktopBuilt = true
	calls = new([]accessCall)
	k.c.cfg.DesktopAccess = func(_ context.Context, on, ask bool) *DesktopAccess {
		*calls = append(*calls, accessCall{on, ask})
		return &DesktopAccess{Screen: true, Asking: ask}
	}
	l := &childLink{c: k.c}
	return func(params string) (map[string]any, error) {
		t.Helper()
		raw, err := l.HandleRequest(context.Background(), methodDesktop, json.RawMessage(params))
		if err != nil {
			return nil, err
		}
		var res map[string]any
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		return res, nil
	}, k, calls
}

func TestDesktopAnswersWithAccessOnlyWhenAsked(t *testing.T) {
	ask, k, calls := desktopKid(t)
	for _, params := range []string{``, `{}`, `{"set":false}`, `{"access":false,"ask":false}`} {
		res, err := ask(params)
		if _, has := res["access"]; err != nil || has || res["on"] != false {
			t.Errorf("%q = %v, %v", params, res, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("the machine was asked for its access %d times without a request", len(*calls))
	}
	read := func(on bool) {
		t.Helper()
		*calls = nil
		res, err := ask(`{"access":true}`)
		access, _ := res["access"].(map[string]any)
		if err != nil || res["on"] != on || access["screen"] != true || access["input"] != false {
			t.Errorf("a read with the switch %v = %v, %v", on, res, err)
		}
		if !slices.Equal(*calls, []accessCall{{on: on}}) {
			t.Errorf("a read with the switch %v called %+v", on, *calls)
		}
	}
	read(false)
	if _, err := ask(`{"set":true}`); err != nil {
		t.Fatal(err)
	}
	read(true)

	k.c.cfg.DesktopAccess = func(context.Context, bool, bool) *DesktopAccess { return nil }
	if res, err := ask(`{"access":true}`); err != nil || len(res) != 2 {
		t.Errorf("a machine with nothing of the kind = %v, %v", res, err)
	}
	k.c.cfg.DesktopAccess = nil
	if res, err := ask(`{"access":true,"ask":true}`); err != nil || len(res) != 2 {
		t.Errorf("a machine without the callback = %v, %v", res, err)
	}
}

func TestASwitchOnStillAsksWhenTheMasterHangsUp(t *testing.T) {
	_, k, _ := desktopKid(t)
	for _, step := range []struct {
		params string
		ended  bool
	}{
		{`{"set":true}`, false},
		{`{"access":true}`, true},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		k.c.cfg.DesktopAccess = func(ctx context.Context, _, _ bool) *DesktopAccess {
			calls++
			cancel()
			if ended := ctx.Err() != nil; ended != step.ended {
				t.Errorf("%s: the check ended with the master's request: %v, want %v", step.params, ended, step.ended)
			}
			return nil
		}
		if _, err := (&childLink{c: k.c}).HandleRequest(ctx, methodDesktop, json.RawMessage(step.params)); err != nil || calls != 1 {
			t.Errorf("%s: %d checks, %v", step.params, calls, err)
		}
	}
}

func TestSwitchingOnAsksForAccessOnce(t *testing.T) {
	ask, k, calls := desktopKid(t)
	for i, step := range []struct {
		params string
		asks   bool
	}{
		{`{"set":true}`, true},
		{`{"set":true}`, false},
		{`{"set":false}`, false},
		{`{"set":true}`, true},
	} {
		*calls = nil
		res, err := ask(step.params)
		if err != nil {
			t.Fatal(err)
		}
		access, has := res["access"].(map[string]any)
		var want []accessCall
		if step.asks {
			want = []accessCall{{on: true, ask: true}}
		}
		if !slices.Equal(*calls, want) || has != step.asks || has && access["asking"] != true {
			t.Errorf("step %d, %s: called %+v and answered %v, want asked %v", i, step.params, *calls, res, step.asks)
		}
	}
	if _, err := ask(`{"set":false}`); err != nil {
		t.Fatal(err)
	}
	k.c.cfg.DesktopAccess = func(context.Context, bool, bool) *DesktopAccess {
		if cur, err := LoadChild(ChildPath(k.dir)); err != nil || !cur.Desktop {
			t.Errorf("asked before the switch was saved: %+v, %v", cur, err)
		}
		return nil
	}
	if res, err := ask(`{"set":true}`); err != nil || len(res) != 2 {
		t.Errorf("switching on a machine with nothing to ask for = %v, %v", res, err)
	}
}

func TestDesktopAskIsRefusedWhileTheSwitchIsOff(t *testing.T) {
	ask, k, calls := desktopKid(t)
	for _, params := range []string{`{"ask":true}`, `{"access":true,"ask":true}`} {
		if _, err := ask(params); code(err) != codeUnavailable || !strings.Contains(err.Error(), "switched off") {
			t.Errorf("%s with the switch off = %v", params, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("a refused request reached the machine's system: %+v", *calls)
	}
	want := []accessCall{{on: true, ask: true}}
	res, err := ask(`{"set":true,"ask":true}`)
	if access, _ := res["access"].(map[string]any); err != nil || res["on"] != true || access["asking"] != true {
		t.Errorf("switched on and asked = %v, %v", res, err)
	}
	if !slices.Equal(*calls, want) {
		t.Errorf("switched on and asked called %+v", *calls)
	}
	if cur, err := LoadChild(ChildPath(k.dir)); err != nil || !cur.Desktop {
		t.Errorf("the switch was not saved: %+v, %v", cur, err)
	}
	*calls = nil
	if _, err := ask(`{"ask":true}`); err != nil || !slices.Equal(*calls, want) {
		t.Errorf("a request with the switch on = %v, called %+v", err, *calls)
	}
	*calls = nil
	if _, err := ask(`{"set":false,"ask":true}`); code(err) != codeUnavailable || len(*calls) != 0 {
		t.Errorf("switched off and asked = %v, called %+v", err, *calls)
	}
}

func TestDesktopRefusesParamsItCannotRead(t *testing.T) {
	ask, _, calls := desktopKid(t)
	for _, params := range []string{`{"ask":"yes"}`, `{"access":1}`, `{"set":"on"}`, `[]`} {
		if _, err := ask(params); code(err) != mcp.ErrInvalidParams {
			t.Errorf("%s = %v", params, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("params nobody can read reached the machine's system: %+v", *calls)
	}
}
