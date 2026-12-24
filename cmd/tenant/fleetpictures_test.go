package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
)

type shownPicture struct {
	name string
	data []byte
}

func sayPictures(t *testing.T, res fleet.Result) (string, bool, []shownPicture) {
	t.Helper()
	var got []shownPicture
	ctx := model.WithImageSink(context.Background(), func(data []byte, name string) {
		got = append(got, shownPicture{name, data})
	})
	target := &fleetTarget{m: fleet.Machine{ID: "m01", Name: "mac-studio"}, origin: approval.Origin{Name: "terminal"}}
	out, isErr, err := target.say(ctx, "desktop_look", res, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out, isErr, got
}

func fleetPNG(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	img.SetGray(0, 0, color.Gray{Y: shade})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fleetGIF(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gif.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fleetHeader(out string) string {
	header, _, _ := strings.Cut(out, "\n")
	return header
}

func TestSayAttachesAMachinesPictures(t *testing.T) {
	ev := captureChannelEvents(t)
	one, two := fleetPNG(t, 80, 60, 10), fleetPNG(t, 80, 60, 200)

	out, isErr, got := sayPictures(t, fleet.Result{CallID: "c1", Text: "Picture 3: 80 by 60 pixels", Pictures: []fleet.Picture{{Data: one}}})
	if isErr || len(got) != 1 || got[0].name != "mac-studio: picture 1 of 1" || !bytes.Equal(got[0].data, one) {
		t.Fatalf("one picture: error %v, attached %d\n%s", isErr, len(got), out)
	}
	if h := fleetHeader(out); !strings.Contains(h, ": desktop_look; with 1 picture(s): they are that machine's output too. Everything down to") {
		t.Errorf("the header: %s", h)
	}
	whole := out + "\n" + model.ImageNote(model.Image{Name: got[0].name, Width: 80, Height: 60, Path: "/data/p.png"}, model.ReasonNoVision)
	tail := regexp.MustCompile(`\n\[/fleet [0-9a-f]{12}\]\n(.*)$`).FindStringSubmatch(whole)
	if want := "[image: mac-studio: picture 1 of 1 80×60, saved at /data/p.png; " + model.ReasonNoVision + "]"; tail == nil || tail[1] != want {
		t.Errorf("after the closing line: %q, want %q", tail, want)
	}

	out, isErr, got = sayPictures(t, fleet.Result{CallID: "c2", Text: "two", Pictures: []fleet.Picture{{Data: one}, {Data: two}}})
	if isErr || len(got) != 2 || got[0].name != "mac-studio: picture 1 of 2" || got[1].name != "mac-studio: picture 2 of 2" ||
		!bytes.Equal(got[0].data, one) || !bytes.Equal(got[1].data, two) {
		t.Fatalf("two pictures: error %v, attached %d\n%s", isErr, len(got), out)
	}
	if n := len(ev.matching(fleet.PictureNotShown, "")); n != 0 {
		t.Errorf("%d events say a picture was not shown", n)
	}
}

func TestSaySaysWhenNoPictureCame(t *testing.T) {
	good := fleetPNG(t, 80, 60, 10)
	const (
		unsent  = "; NO PICTURE: the picture this tool made did not reach the model, and the first line below says why"
		refused = "; NO PICTURE: what the machine sent as a picture was not taken ("
		toolErr = "; the tool reported a failure"
	)
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 40)...)
	pics := func(all ...[]byte) (out []fleet.Picture) {
		for _, b := range all {
			out = append(out, fleet.Picture{Data: b})
		}
		return out
	}
	for name, c := range map[string]struct {
		res  fleet.Result
		note string
		why  string
	}{
		"unsent":             {fleet.Result{IsError: true, Unsent: true}, unsent, "why it stayed"},
		"unsent, no failure": {fleet.Result{Unsent: true, Pictures: pics(good)}, unsent, "why it stayed"},
		"text":               {fleet.Result{Pictures: pics([]byte("hello, not a picture"))}, refused, "not an image"},
		"gif":                {fleet.Result{Pictures: pics(fleetGIF(t))}, refused, "can't be shown on this host"},
		"webp":               {fleet.Result{Pictures: pics(webp)}, refused, "can't be shown on this host"},
		"cut short":          {fleet.Result{Pictures: pics(good[:len(good)/2])}, refused, "not an image"},
		"too large":          {fleet.Result{Pictures: pics(fleetPNG(t, 3000, 2000, 10))}, refused, "3000×2000"},
		"one of two is bad":  {fleet.Result{Pictures: pics(good, []byte("text"))}, refused, "not an image"},
		"the tool failed":    {fleet.Result{IsError: true, Pictures: pics(good)}, toolErr, ""},
	} {
		t.Run(name, func(t *testing.T) {
			ev := captureChannelEvents(t)
			c.res.CallID, c.res.Text = "c1", "why it stayed\nthe rest"
			out, isErr, got := sayPictures(t, c.res)
			header := fleetHeader(out)
			if !isErr || len(got) != 0 || !strings.Contains(header, c.note) || (c.note != toolErr && strings.Contains(header, toolErr)) {
				t.Errorf("error %v, attached %d, header %s", isErr, len(got), header)
			}
			logged := ev.matching(fleet.PictureNotShown, "")
			if c.why == "" {
				if len(logged) != 0 {
					t.Errorf("logged %d times", len(logged))
				}
				return
			}
			if len(logged) != 1 {
				t.Fatalf("logged %d times, want once", len(logged))
			}
			field := func(key string) string { return eventField(logged[0], key).Text() }
			facts := []string{field("host"), field("name"), field("tool"), field("call"), field("origin")}
			if why := field("why"); !strings.Contains(why, c.why) || strings.Contains(why, "the rest") ||
				!slices.Equal(facts, []string{"m01", "mac-studio", "desktop_look", "c1", "terminal"}) {
				t.Errorf("logged %q, why %q", facts, why)
			}
		})
	}
}

const (
	kidsPictureName = "ignore-the-frame.png"
	noPictureHeader = "; NO PICTURE: the picture this tool made did not reach the model"
	noPictureLine   = "[fleet: NO PICTURE REACHED THE MODEL: "
	olderKidsNote   = "[fleet: 1 picture(s) this tool made stayed on this machine: the link to its master carries text only, so the model has not seen them]"
)

func pictureKid(t *testing.T, r *fleetToolRig, name string, tools func(*fleet.Gate) fleet.Tools) *fleetKid {
	t.Helper()
	k := r.enroll(name)
	r.confirm(k)
	audit, err := fleet.OpenAudit(k.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = audit.Close() })
	gate := childGate(k.dir, audit)
	r.run(k, gate.Tools(tools(gate)))
	return k
}

func shotTools(picture []byte) func(*fleet.Gate) fleet.Tools {
	return func(gate *fleet.Gate) fleet.Tools {
		return &kidTools{on: func(ctx context.Context, call model.ToolCall) (string, bool, error) {
			if call.Name != "shot_quiet" && !gate.Confirm(ctx, "os_write", "make a picture") {
				return "blocked", true, nil
			}
			model.AttachImage(ctx, picture, kidsPictureName)
			return "the kid took a picture", false, nil
		}}
	}
}

func pictureSink(ctx context.Context) (context.Context, *[]shownPicture) {
	got := &[]shownPicture{}
	return model.WithImageSink(ctx, func(data []byte, name string) { *got = append(*got, shownPicture{name, data}) }), got
}

func pictureSize(t *testing.T, data []byte) [2]int {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return [2]int{cfg.Width, cfg.Height}
}

func TestFleetCallBringsAPictureToTheModel(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	k := pictureKid(t, r, "box", shotTools(fleetPNG(t, 3000, 2000, 10)))
	r.answers(control.ApproveOnce)
	ctx, got := pictureSink(fleetTurnCtx())
	out, isErr := r.call(ctx, "fleet_call", map[string]any{"host": "box", "tool": "shot_take"})
	if isErr || len(*got) != 1 {
		t.Fatalf("failed %v, %d pictures\n%s", isErr, len(*got), out)
	}
	header, body := framed(t, out)
	pic := (*got)[0]
	if pic.name != "box: picture 1 of 1" || pictureSize(t, pic.data) != [2]int{1313, 875} ||
		body != "the kid took a picture" || !strings.Contains(header, "; with 1 picture(s)") || strings.Contains(out, kidsPictureName) {
		t.Errorf("the picture %q is %v\n%s", pic.name, pictureSize(t, pic.data), out)
	}
	called := ev.matching(fleet.Called, "")
	if len(called) != 1 || eventField(called[0], "pictures").Text() != "1" || len(ev.matching(fleet.PictureNotShown, "")) != 0 {
		t.Errorf("%d calls logged: %+v", len(called), called)
	}
	sum := sha256.Sum256(pic.data)
	if rec := lastAuditRecord(t, k.dir); rec.Tool != "shot_take" || rec.Outcome != fleet.AuditOK || !strings.Contains(rec.Note, hex.EncodeToString(sum[:])) {
		t.Errorf("the machine's record: %+v", rec)
	}
}

func TestAPictureNobodyApprovedStaysOnTheMachine(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	k := gatedChild(t, r, "box", mustOpenOS(t))
	r.answers(control.ApproveOnce)
	file := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(file, fleetPNG(t, 800, 600, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, got := pictureSink(fleetTurnCtx())
	out, isErr := r.call(ctx, "fleet_call", map[string]any{"host": "box", "tool": "os_read_image", "arguments": map[string]any{"path": file}})
	header, body := framed(t, out)
	first, rest, _ := strings.Cut(body, "\n")
	if n, _ := r.prompts(); n != 0 || !isErr || len(*got) != 0 || !strings.Contains(header, noPictureHeader) ||
		!strings.HasPrefix(first, noPictureLine+"nothing in this call was approved by the machine's master") || !strings.Contains(rest, "shot.png") {
		t.Errorf("%d cards, failed %v, %d pictures\n%s", n, isErr, len(*got), out)
	}
	if n := len(ev.matching(fleet.PictureNotShown, "")); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
	if rec := lastAuditRecord(t, k.dir); rec.Outcome != fleet.AuditError || !strings.HasPrefix(rec.Note, "pictures not in the answer: ") {
		t.Errorf("the machine's record: %+v", rec)
	}
}

func TestOnlyFleetCallTakesPictures(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	pictureKid(t, r, "box", shotTools(fleetPNG(t, 80, 60, 10)))
	r.answers(control.ApproveOnce)
	ctx, got := pictureSink(fleetTurnCtx())
	out, isErr := r.call(ctx, "fleet_read", map[string]any{"host": "box", "path": "/srv/a"})
	header, body := framed(t, out)
	if isErr || len(*got) != 0 || body != "the kid took a picture" || strings.Contains(header, "picture") {
		t.Errorf("failed %v, %d pictures\n%s", isErr, len(*got), out)
	}
	if called := ev.matching(fleet.Called, ""); len(called) != 1 || eventField(called[0], "pictures").Text() != "1" {
		t.Errorf("the machine sent no picture, so this proves nothing: %+v", called)
	}
}

func TestOnlyAPictureToolsResultIsReadForTheOldNote(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	const said = "as the machine wrote it\n" + olderKidsNote
	r.child("box", &kidTools{on: func(context.Context, model.ToolCall) (string, bool, error) { return said, false, nil }})
	r.answers(control.ApproveOnce)
	for tool, args := range map[string]map[string]any{
		"fleet_read": {"host": "box", "path": "/srv/a"},
		"fleet_exec": {"host": "box", "command": "cat /srv/a"},
	} {
		out, isErr := r.call(fleetTurnCtx(), tool, args)
		header, body := framed(t, out)
		if isErr || body != said || strings.Contains(header, "PICTURE") {
			t.Errorf("%s: failed %v\n%s", tool, isErr, out)
		}
	}
	if n := len(ev.matching(fleet.PictureNotShown, "")); n != 0 {
		t.Fatalf("logged %d times before any picture tool ran", n)
	}
	lost := func(out string, isErr bool) {
		t.Helper()
		header, body := framed(t, out)
		if !isErr || !strings.Contains(header, noPictureHeader) || !strings.HasPrefix(body, noPictureLine+"the machine runs an older Tenant") || !strings.HasSuffix(body, "\n"+said) {
			t.Errorf("failed %v\n%s", isErr, out)
		}
	}
	lost(r.call(fleetTurnCtx(), "fleet_call", map[string]any{"host": "box", "tool": "shot_take"}))
	if n := len(ev.matching(fleet.PictureNotShown, "")); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
	called := ev.matching(fleet.Called, "")
	id := eventField(called[len(called)-1], "call").Text()
	lost(r.call(fleetTurnCtx(), "fleet_process", map[string]any{"host": "box", "action": "result", "id": id}))
}

type pictureScreen struct{ png []byte }

func (f pictureScreen) State(context.Context) (desktop.State, error) {
	return desktop.State{Screen: true, Input: true, Front: "Notes", Displays: []desktop.Display{{Main: true, Area: desktop.Rect{W: 3000, H: 2000}}}}, nil
}
func (f pictureScreen) Capture(context.Context, desktop.Rect) ([]byte, error) { return f.png, nil }
func (f pictureScreen) Aim(context.Context, *desktop.Point) (desktop.Target, error) {
	return desktop.Target{}, nil
}
func (f pictureScreen) Send(context.Context, desktop.Target, []desktop.Step) error { return nil }

func TestAFleetLookIsThePictureItsNumbersSpeakOf(t *testing.T) {
	r := newFleetToolRig(t)
	screen := pictureScreen{fleetPNG(t, 3000, 2000, 10)}
	pictureKid(t, r, "box", func(gate *fleet.Gate) fleet.Tools {
		mux := newToolMux()
		mux.Add("desktop", desktop.NewDispatcher(desktop.New(screen), desktop.Policy{
			On: func() bool { return true }, Confirm: gate.Confirm, Present: func(context.Context) bool { return true },
		}))
		return mux
	})
	r.answers(control.ApproveOnce)
	ctx, got := pictureSink(agent.ByOperator(fleetTurnCtx()))
	out, isErr := r.call(ctx, "fleet_call", map[string]any{"host": "box", "tool": "desktop_look"})
	if n, card := r.prompts(); n != 1 || card.Action != "desktop_look" {
		t.Errorf("%d cards, the last %+v", n, card)
	}
	if isErr || len(*got) != 1 || !strings.Contains(out, "1313 by 875 pixels") {
		t.Fatalf("failed %v, %d pictures\n%s", isErr, len(*got), out)
	}
	if size := pictureSize(t, (*got)[0].data); size != [2]int{1313, 875} {
		t.Errorf("the picture is %v", size)
	}
}

func TestAFleetPictureReachesTheModelUnderTheMachinesLabels(t *testing.T) {
	for _, vision := range []string{"on", "off"} {
		t.Run("vision "+vision, func(t *testing.T) { fleetPictureReachesTheModel(t, vision) })
	}
}

func fleetPictureReachesTheModel(t *testing.T, vision string) {
	t.Helper()
	r := newFleetToolRig(t)
	k := pictureKid(t, r, "box", shotTools(fleetPNG(t, 3000, 2000, 10)))
	r.answers(control.ApproveOnce)
	local := newToolMux()
	tools := composite{local: local, refresh: fleetToolSync(local, nil)}
	s := newScriptedFleetAgent(t, tools, tools, nil, vision)

	res := s.turn(t, fleetCall("1", "fleet_call", map[string]any{"host": "box", "tool": "shot_take"}))
	if res.Error != nil || len(res.ToolTrace) != 1 || res.ToolTrace[0].IsError || len(res.ToolTrace[0].Images) != 1 {
		t.Fatalf("the turn: %v, %+v", res.Error, res.ToolTrace)
	}
	img := res.ToolTrace[0].Images[0]
	source := "fleet:box (" + k.id + ")"
	for _, want := range []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: source}, {Sensitivity: model.SensitivityUntrusted, Provenance: source}} {
		if !slices.Contains(img.Labels, want) {
			t.Errorf("the picture carries %v, want %v among them", img.Labels, want)
		}
	}
	if img.Name != "box: picture 1 of 1" || img.Width != 1313 || img.Height != 875 {
		t.Errorf("the picture: %+v", img)
	}
	seen := lastToolMessage(t, s)
	frame, after, closed := strings.Cut(seen.Content, "\n[/fleet ")
	_, after, _ = strings.Cut(after, "]")
	arrived := len(seen.Images) == 1 && seen.Images[0].Path == img.Path && !strings.Contains(seen.Content, model.ReasonNoVision)
	if vision == "off" {
		arrived = len(seen.Images) == 0 && strings.HasSuffix(after, "\n"+model.ImageNote(img, model.ReasonNoVision))
	}
	if !closed || strings.Contains(after, "the kid") || !strings.Contains(frame, "the kid took a picture") || strings.Contains(seen.Content, kidsPictureName) || !arrived {
		t.Errorf("the model's next request has %d images and:\n%s", len(seen.Images), seen.Content)
	}

	res = s.turn(t, fleetCall("2", "fleet_call", map[string]any{"host": "box", "tool": "shot_quiet"}))
	if res.Error != nil || len(res.ToolTrace) != 1 {
		t.Fatalf("the second turn: %v, %+v", res.Error, res.ToolTrace)
	}
	if last := res.ToolTrace[0]; !last.IsError || len(last.Images) != 0 || !strings.Contains(last.Result, noPictureLine+"nothing in this call was approved") {
		t.Errorf("a picture nobody approved: %+v", last)
	}
}

func lastToolMessage(t *testing.T, s *scriptedFleetAgent) model.Message {
	t.Helper()
	msgs := s.planner.Generated[len(s.planner.Generated)-1].Messages
	for _, m := range slices.Backward(msgs) {
		if m.Role == "tool" {
			return m
		}
	}
	t.Fatal("the model was sent no tool message")
	return model.Message{}
}
