package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/fleet"
	"tenant/internal/model"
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
