package fleet

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/model"
)

const (
	toolSaid     = "looked at the screen"
	whyUnasked   = "nothing in this call was approved by the machine's master (a tool that only reads asks for nothing), and a picture leaves a machine only with a call that was approved"
	whyOldMaster = "this machine's master did not ask for pictures, as a master on an older Tenant never does. Update Tenant on the master"
	whyNotKept   = "a picture is sent only with a call's first answer, and the machine does not keep it. If you did not get it, look again"
	whyNoFrame   = "the picture does not fit in one frame of the link"
	whyOlderKid  = "the machine runs an older Tenant, whose link carries text only, so the picture stayed there. Update Tenant on that machine (tenant fleet update)"
	whyTooMany   = "the machine sent more pictures than this master asked for, so none was taken"
	olderKidSaid = "[fleet: 1 picture(s) this tool made stayed on this machine: the link to its master carries text only, so the model has not seen them]"
)

func pictureNotice(why string) string {
	return "[fleet: NO PICTURE REACHED THE MODEL: " + why + ". What the rest of this result says was done on the machine was done, but the picture was not seen: do not describe it or pick a position in it.]"
}

func pictureRig(t *testing.T) *gateRig {
	t.Helper()
	r := newGateRig(t, nil)
	r.g.Fit = func(_ context.Context, data []byte, _ int) ([]byte, error) {
		return append([]byte("sized:"), data...), nil
	}
	return r
}

func attaches(ctx context.Context, n int) {
	for i := range n {
		model.AttachImage(ctx, fmt.Appendf(nil, "raw-picture-%d", i+1), "the machine's own name.png")
	}
}

func asksThenAttaches(g *Gate, n int) toolFunc {
	return func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		if !g.Confirm(ctx, "os_write", "make a picture") {
			return "blocked", true, nil
		}
		attaches(ctx, n)
		return toolSaid, false, nil
	}
}

func (r *gateRig) shoot(tool toolFunc, ask *asker) (string, bool, AuditRecord) {
	r.t.Helper()
	ctx := context.Background()
	if ask != nil {
		ctx = context.WithValue(ctx, askKey{}, ask)
	}
	text, failed, err := r.g.Tools(tool).Dispatch(ctx, model.ToolCall{ID: "c1", Name: "shots"})
	if err != nil {
		r.t.Fatal(err)
	}
	recs := r.records()
	return text, failed, recs[len(recs)-1]
}

func (r *gateRig) wantLost(why, text string, failed bool, rec AuditRecord, ask *asker) {
	r.t.Helper()
	if want := pictureNotice(why) + "\n" + toolSaid; !failed || text != want {
		r.t.Errorf("failed %v, %q\nwant %q", failed, text, want)
	}
	if ask != nil && (!ask.unsent || len(ask.pictures) != 0) {
		r.t.Errorf("the answer carries %d pictures, unsent %v", len(ask.pictures), ask.unsent)
	}
	if rec.Outcome != AuditError || rec.Note != "pictures not in the answer: "+why ||
		rec.ResultBytes != len(text) || rec.ResultSHA256 != sum256([]byte(text)) {
		r.t.Errorf("the record: %+v", rec)
	}
}

func TestGateSendsAToolsPictures(t *testing.T) {
	r := pictureRig(t)
	ask := &asker{id: "c1", room: 1000}
	text, failed, rec := r.shoot(asksThenAttaches(r.g, 2), ask)
	if failed || text != toolSaid {
		t.Errorf("failed %v, %q", failed, text)
	}
	one, two := []byte("sized:raw-picture-1"), []byte("sized:raw-picture-2")
	if want := []Picture{{Data: one}, {Data: two}}; ask.unsent || !reflect.DeepEqual(ask.pictures, want) {
		t.Errorf("the answer carries %q, unsent %v", ask.pictures, ask.unsent)
	}
	note := fmt.Sprintf("pictures in the answer: 2 (%d bytes, sha256 %s; %d bytes, sha256 %s)", len(one), sum256(one), len(two), sum256(two))
	if rec.Outcome != AuditOK || rec.Note != note {
		t.Errorf("the record: %+v\nwant the note %q", rec, note)
	}
	file := bytes.Join(readLines(t, r.dir), nil)
	for _, never := range []string{"raw-picture", base64.StdEncoding.EncodeToString(one), base64.StdEncoding.EncodeToString([]byte("raw-picture-1")), "own name"} {
		if bytes.Contains(file, []byte(never)) {
			t.Errorf("the audit file holds %q", never)
		}
	}
	if _, err := VerifyAudit(r.dir); err != nil {
		t.Error(err)
	}
}

func TestGateKeepsAPictureNobodyApproved(t *testing.T) {
	unasked := toolFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		attaches(ctx, 1)
		return toolSaid, false, nil
	})
	t.Run("it asked for nothing", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1", room: 1000}
		text, failed, rec := r.shoot(unasked, ask)
		r.wantLost(whyUnasked, text, failed, rec, ask)
	})
	t.Run("there is no link either", func(t *testing.T) {
		r := pictureRig(t)
		text, failed, rec := r.shoot(unasked, nil)
		r.wantLost(whyUnasked, text, failed, rec, nil)
	})
	t.Run("its one ask was denied", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1", room: 1000}
		r.allow = false
		text, failed, rec := r.shoot(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
			r.g.Confirm(ctx, "os_write", "make a picture")
			attaches(ctx, 1)
			return toolSaid, false, nil
		}, ask)
		if r.asked.Load() != 1 {
			t.Errorf("the master was asked %d times", r.asked.Load())
		}
		r.wantLost(whyUnasked, text, failed, rec, ask)
	})
	t.Run("only its 40th ask was allowed", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1", room: 1000}
		r.g.ask = func(context.Context, string, string) bool { return r.asked.Add(1) == 40 }
		text, failed, rec := r.shoot(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
			for range 40 {
				r.g.Confirm(ctx, "os_write", "make a picture")
			}
			attaches(ctx, 1)
			return toolSaid, false, nil
		}, ask)
		if failed || text != toolSaid || len(ask.pictures) != 1 || rec.AskedMore != 40-maxAuditAsks {
			t.Errorf("failed %v, %q, %d pictures, %d asks past the cap", failed, text, len(ask.pictures), rec.AskedMore)
		}
	})
}

func TestGateFailsPlainlyWhenAPictureCannotGo(t *testing.T) {
	for _, tc := range []struct {
		name string
		made int
		ask  *asker
		fit  func(context.Context, []byte, int) ([]byte, error)
		why  string
	}{
		{"no link", 1, nil, nil, whyOldMaster},
		{"no room asked for", 1, &asker{id: "c1"}, nil, whyOldMaster},
		{"five pictures", 5, &asker{id: "c1", room: 1000}, nil, "the tool made 5 pictures and one answer carries at most 4"},
		{"not a picture", 1, &asker{id: "c1", room: 1000}, func(context.Context, []byte, int) ([]byte, error) {
			return nil, errors.New("not an image\n(png)")
		}, "the picture could not be made ready to send (not an image (png))"},
		{"the second is over the room", 2, &asker{id: "c1", room: 30}, nil, "the picture could not be made ready to send (it is larger than the room that was left)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := pictureRig(t)
			if tc.fit != nil {
				r.g.Fit = tc.fit
			}
			text, failed, rec := r.shoot(asksThenAttaches(r.g, tc.made), tc.ask)
			r.wantLost(tc.why, text, failed, rec, tc.ask)
		})
	}
	t.Run("nothing to size with", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1", room: 1000}
		r.g.Fit = nil
		text, failed, rec := r.shoot(asksThenAttaches(r.g, 1), ask)
		r.wantLost("the picture could not be made ready to send (this Tenant has nothing to size a picture with)", text, failed, rec, ask)
	})
	t.Run("the tool failed", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1", room: 1000}
		text, failed, rec := r.shoot(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
			r.g.Confirm(ctx, "os_write", "make a picture")
			attaches(ctx, 1)
			return "it broke", true, nil
		}, ask)
		if !failed || text != "it broke" || ask.unsent || len(ask.pictures) != 0 || rec.Outcome != AuditError || rec.Note != "" {
			t.Errorf("failed %v, %q, %+v, record %+v", failed, text, ask, rec)
		}
	})
	t.Run("no picture was made", func(t *testing.T) {
		r, ask := pictureRig(t), &asker{id: "c1"}
		text, failed, rec := r.shoot(asksThenAttaches(r.g, 0), ask)
		if failed || text != toolSaid || ask.unsent || rec.Outcome != AuditOK || rec.Note != "" {
			t.Errorf("failed %v, %q, unsent %v, record %+v", failed, text, ask.unsent, rec)
		}
	})
}

func TestGateSizesOnePictureAtATime(t *testing.T) {
	r := pictureRig(t)
	var inside, together atomic.Int64
	r.g.Fit = func(_ context.Context, data []byte, _ int) ([]byte, error) {
		if inside.Add(1) > 1 {
			together.Add(1)
		}
		time.Sleep(30 * time.Millisecond)
		inside.Add(-1)
		return data, nil
	}
	var made, over sync.WaitGroup
	made.Add(2)
	tools := r.g.Tools(toolFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		r.g.Confirm(ctx, "os_write", "make a picture")
		attaches(ctx, 1)
		made.Done()
		made.Wait()
		return toolSaid, false, nil
	}))
	asks := [2]*asker{{id: "c1", room: 1000}, {id: "c2", room: 1000}}
	for _, ask := range asks {
		over.Go(func() {
			_, _, _ = tools.Dispatch(context.WithValue(context.Background(), askKey{}, ask), model.ToolCall{ID: ask.id, Name: "shots"})
		})
	}
	over.Wait()
	if together.Load() != 0 || len(asks[0].pictures) != 1 || len(asks[1].pictures) != 1 {
		t.Errorf("%d sizings overlapped; %d and %d pictures", together.Load(), len(asks[0].pictures), len(asks[1].pictures))
	}
}

func TestPictureWireShapes(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{callParams{CallID: "a", Name: "b"}, `{"call_id":"a","name":"b","timeout_ms":0}`},
		{callParams{CallID: "a", Name: "b", Pictures: 5}, `{"call_id":"a","name":"b","timeout_ms":0,"pictures":5}`},
		{callResult{Text: "t"}, `{"text":"t"}`},
		{callResult{Text: "t", Pictures: []Picture{{Data: []byte("hi")}}}, `{"text":"t","pictures":[{"data":"aGk="}]}`},
		{callResult{Text: "t", Unsent: true}, `{"text":"t","pictures_unsent":true}`},
	} {
		if got := string(must(encode(tc.v))(t)); got != tc.want {
			t.Errorf("%+v is sent as %s, want %s", tc.v, got, tc.want)
		}
	}
	var old struct {
		Text   string `json:"text"`
		CallID string `json:"call_id"`
	}
	const params = `{"call_id":"a","name":"b","timeout_ms":0,"pictures":5,"later":[1]}`
	const result = `{"text":"t","pictures":[{"data":"aGk=","name":"x.png"}],"pictures_unsent":true,"later":{}}`
	for _, raw := range []string{params, result} {
		if err := json.Unmarshal([]byte(raw), &old); err != nil {
			t.Errorf("an older peer cannot read %s: %v", raw, err)
		}
	}
	if old.Text != "t" || old.CallID != "a" {
		t.Errorf("an older peer reads %+v", old)
	}
	var p callParams
	if err := json.Unmarshal([]byte(params), &p); err != nil || p.Pictures != 5 {
		t.Errorf("params = %+v, %v", p, err)
	}
	var res callResult
	if err := json.Unmarshal([]byte(result), &res); err != nil ||
		!reflect.DeepEqual(res, callResult{Text: "t", Pictures: []Picture{{Data: []byte("hi")}}, Unsent: true}) {
		t.Errorf("result = %+v, %v", res, err)
	}
}

func TestAnOlderMasterIsToldPlainly(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	audit, _ := openAudit(t, k.dir)
	g := NewGate(k.dir, audit, nil)
	g.ask = func(context.Context, string, string) bool { return true }
	room := 0
	g.Fit = func(_ context.Context, data []byte, most int) ([]byte, error) {
		room = most
		return data, nil
	}
	k.c.cfg.Tools = g.Tools(asksThenAttaches(g, 1))
	ctx := context.Background()
	k.c.runCtx = ctx
	l := &childLink{c: k.c}
	if _, err := l.HandleRequest(ctx, methodHello, json.RawMessage(`{"link":1}`)); err != nil {
		t.Fatal(err)
	}
	call := func(id, more string) (string, callResult) {
		t.Helper()
		raw, err := l.HandleRequest(ctx, methodToolsCall, json.RawMessage(`{"call_id":"`+id+`","name":"shots"`+more+`}`))
		var res callResult
		if err != nil || json.Unmarshal(raw, &res) != nil {
			t.Fatalf("%s, %v", raw, err)
		}
		return string(raw), res
	}
	for id, more := range map[string]string{"absent": "", "zero": `,"pictures":0`, "negative": `,"pictures":-5`} {
		raw, res := call(id, more)
		if !res.IsError || !res.Unsent || res.Text != pictureNotice(whyOldMaster)+"\n"+toolSaid || strings.Contains(raw, `"pictures":`) {
			t.Errorf("%s: %s", id, raw)
		}
	}
	raw, res := call("huge", `,"pictures":1073741824`)
	if res.IsError || res.Unsent || res.Text != toolSaid || len(res.Pictures) != 1 || string(res.Pictures[0].Data) != "raw-picture-1" {
		t.Errorf("huge: %s", raw)
	}
	if want := frameMax(k.c.ws) / 8 * 3; room != want {
		t.Errorf("the room was %d bytes, want %d", room, want)
	}
	if again := k.c.lookup("huge"); !again.IsError || !again.Unsent || len(again.Pictures) != 0 || again.Audit != res.Audit ||
		again.Text != pictureNotice(whyNotKept)+"\n"+toolSaid {
		t.Errorf("read again: %+v", again)
	}
}

func TestFitDropsPicturesThatCannotFitAFrame(t *testing.T) {
	res, raw := fit(callResult{Text: "t", Pictures: []Picture{{Data: make([]byte, 4<<10)}}}, 2<<10)
	if len(res.Pictures) != 0 || !res.Unsent || !res.IsError || !res.Clipped || res.Text != pictureNotice(whyNoFrame) || len(raw) > 2<<10-frameReserve {
		t.Errorf("%d pictures, unsent %v, error %v, %q, %d bytes", len(res.Pictures), res.Unsent, res.IsError, res.Text, len(raw))
	}
	if res, raw := fit(callResult{Text: "t", Pictures: []Picture{{Data: make([]byte, 4<<10)}}}, 10); string(raw) != `{}` || len(res.Pictures) != 0 {
		t.Errorf("fit into no room = %d pictures, %s", len(res.Pictures), raw)
	}

	const frame = 4 << 20
	pics := []Picture{{Data: bytes.Repeat([]byte("a"), 1<<20)}, {Data: bytes.Repeat([]byte("b"), 1<<19)}}
	full := callResult{Text: strings.Repeat("\x01", maxResultText), Pictures: pics}
	res, raw = fit(full, frame)
	if !reflect.DeepEqual(res.Pictures, pics) || res.Unsent || res.IsError || !res.Clipped || res.Text == "" || len(raw) > frame-frameReserve {
		t.Errorf("%d pictures, unsent %v, clipped %v, %d bytes of text, %d in all", len(res.Pictures), res.Unsent, res.Clipped, len(res.Text), len(raw))
	}

	c := &Client{running: map[string]struct{}{}, inFlight: 1}
	if err := c.begin("a"); err != nil {
		t.Fatal(err)
	}
	var sent callResult
	if err := json.Unmarshal(c.finish("a", callResult{Text: "t", Pictures: pics}), &sent); err != nil || !reflect.DeepEqual(sent.Pictures, pics) || sent.Text != "t" {
		t.Errorf("the first answer: %d pictures, %.80q, %v", len(sent.Pictures), sent.Text, err)
	}
	want := pictureNotice(whyNotKept) + "\nt"
	if kept := c.lookup("a"); len(kept.Pictures) != 0 || !kept.IsError || !kept.Unsent || kept.Text != want || c.keptLen != len(want) {
		t.Errorf("kept %d pictures, %q; the table says %d bytes", len(kept.Pictures), kept.Text, c.keptLen)
	}
}

func TestPicturesTravelOverTheLink(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	audit, _ := openAudit(t, k.dir)
	g := NewGate(k.dir, audit, nil)
	g.Fit = func(_ context.Context, data []byte, _ int) ([]byte, error) {
		return append([]byte("sized:"), data...), nil
	}
	shot := asksThenAttaches(g, 1)
	k.c.cfg.Tools = g.Tools(toolFunc(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name == "stubborn" {
			g.Confirm(ctx, "os_write", "make a picture")
			attaches(ctx, 1)
			return toolSaid, false, nil
		}
		return shot(ctx, call)
	}))
	k.start()
	k.await(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)
	call := func(tool string, allow bool) Result {
		t.Helper()
		return must(r.mgr.Call(ctxFor(t), k.mach.ID, Call{Tool: tool, Confirm: func(context.Context, string, string) bool { return allow }}))(t)
	}

	res := call("shots", true)
	sized := []byte("sized:raw-picture-1")
	if res.IsError || res.Unsent || res.Text != toolSaid || !reflect.DeepEqual(res.Pictures, []Picture{{Data: sized}}) {
		t.Fatalf("the first answer: %+v", res)
	}
	lines := readLines(t, k.dir)
	done := lines[len(lines)-1]
	if rec := must(parseAuditRecord(done))(t); res.Audit != sum256(done) || rec.Call != res.CallID || rec.Outcome != AuditOK || !strings.Contains(rec.Note, sum256(sized)) {
		t.Errorf("the result carries %q; the record: %+v", res.Audit, rec)
	}
	again := must(r.mgr.Result(ctxFor(t), k.mach.ID, res.CallID))(t)
	if !again.IsError || !again.Unsent || len(again.Pictures) != 0 || again.Text != pictureNotice(whyNotKept)+"\n"+toolSaid {
		t.Errorf("read again: %+v", again)
	}
	denied := call("stubborn", false)
	if !denied.IsError || !denied.Unsent || len(denied.Pictures) != 0 || denied.Text != pictureNotice(whyUnasked)+"\n"+toolSaid {
		t.Errorf("denied: %+v", denied)
	}
}

func TestOlderChildKept(t *testing.T) {
	for _, text := range []string{toolSaid + "\n" + olderKidSaid, toolSaid + "\n" + olderKidSaid + "\none more line", olderKidSaid} {
		res := OlderChildKept(Result{CallID: "c", Text: text})
		if !res.IsError || !res.Unsent || res.Clipped || res.CallID != "c" || res.Text != pictureNotice(whyOlderKid)+"\n"+text {
			t.Errorf("%q became %+v", text, res)
		}
	}
	long := OlderChildKept(Result{Text: strings.Repeat("a", maxResultText-len(olderKidSaid)-1) + "\n" + olderKidSaid})
	if !long.Unsent || !long.Clipped || len(long.Text) > maxResultText {
		t.Errorf("a full result: unsent %v, clipped %v, %d bytes", long.Unsent, long.Clipped, len(long.Text))
	}
	noted := toolSaid + "\n" + olderKidSaid
	for name, res := range map[string]Result{
		"empty":            {},
		"no note":          {Text: toolSaid},
		"three lines up":   {Text: noted + "\none\ntwo"},
		"not its own line": {Text: "it said " + olderKidSaid},
		"already unsent":   {Text: noted, Unsent: true, IsError: true},
		"has a picture":    {Text: noted, Pictures: []Picture{{Data: []byte("p")}}},
	} {
		if got := OlderChildKept(res); !reflect.DeepEqual(got, res) {
			t.Errorf("%s: %+v became %+v", name, res, got)
		}
	}

	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	k.c.cfg.Tools = toolFunc(func(context.Context, model.ToolCall) (string, bool, error) { return noted, false, nil })
	k.start()
	k.await(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)
	if res, err := r.call(t, k.mach.ID, "cat", `{}`); err != nil || res.IsError || res.Unsent || res.Text != noted {
		t.Errorf("the manager read the note itself: %+v, %v", res, err)
	}
}

func TestMasterTakesOnlyThePicturesItAskedFor(t *testing.T) {
	pics := func(n, size int) []Picture {
		out := make([]Picture, n)
		for i := range out {
			out[i].Data = bytes.Repeat([]byte("p"), size)
		}
		return out
	}
	for name, tc := range map[string]struct {
		sent callResult
		room int
		text string
	}{
		"five pictures":         {callResult{Text: "t", Pictures: pics(5, 1)}, 100, pictureNotice(whyTooMany) + "\nt"},
		"over the room":         {callResult{Text: "t", Pictures: pics(2, 51)}, 101, pictureNotice(whyTooMany) + "\nt"},
		"none asked for":        {callResult{Text: "t", Pictures: pics(1, 1)}, 0, pictureNotice(whyTooMany) + "\nt"},
		"an empty one, no room": {callResult{Text: "t", Pictures: pics(1, 0)}, 0, pictureNotice(whyTooMany) + "\nt"},
		"unsent with pictures":  {callResult{Text: "its own notice", Pictures: pics(1, 1), Unsent: true}, 100, "its own notice"},
		"unsent, not an error":  {callResult{Text: "its own notice", Unsent: true}, 100, "its own notice"},
		"a full text, unasked":  {callResult{Text: strings.Repeat("a", maxResultText), Pictures: pics(1, 1)}, 0, ""},
		"one over the room":     {callResult{Text: "t", Pictures: pics(1, 101)}, 100, pictureNotice(whyTooMany) + "\nt"},
	} {
		res := tc.sent.result("c", tc.room)
		if !res.IsError || !res.Unsent || len(res.Pictures) != 0 || len(res.Text) > maxResultText {
			t.Errorf("%s: %d pictures, error %v, unsent %v, %d bytes of text", name, len(res.Pictures), res.IsError, res.Unsent, len(res.Text))
		}
		if tc.text == "" {
			if !res.Clipped || !strings.HasPrefix(res.Text, pictureNotice(whyTooMany)+"\n") {
				t.Errorf("%s: clipped %v, %.80q", name, res.Clipped, res.Text)
			}
		} else if res.Text != tc.text || res.Clipped {
			t.Errorf("%s: %q, clipped %v", name, res.Text, res.Clipped)
		}
	}
	two := pics(2, 50)
	if res := (callResult{Text: "t", Pictures: two}).result("c", 100); res.IsError || res.Unsent || res.Clipped || res.Text != "t" || !reflect.DeepEqual(res.Pictures, two) {
		t.Errorf("two good pictures: %+v", res)
	}
}
