package vllm

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"

	"tenant/internal/model"
)

var probeColours = []struct {
	name string
	c    color.RGBA
}{
	{"red", color.RGBA{220, 20, 20, 255}},
	{"green", color.RGBA{20, 160, 20, 255}},
	{"blue", color.RGBA{20, 40, 220, 255}},
	{"yellow", color.RGBA{240, 220, 20, 255}},
}

const (
	probePrompt  = "Name the two colours from left to right, one word each."
	probeMaxToks = 4096
	probeTimeout = 60 * time.Second
)

var probeRetryGap = 5 * time.Minute

var colourWordRe = regexp.MustCompile(`\b(red|green|blue|yellow)\b`)

var imageRefusalRe = regexp.MustCompile(`image|multimodal|multi-modal|vision|mm_|media`)

func (b *Backend) ProbeVision(ctx context.Context) (model.Vision, error) {
	i := rand.IntN(len(probeColours))
	j := (i + 1 + rand.IntN(len(probeColours)-1)) % len(probeColours)
	left, right := probeColours[i], probeColours[j]
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			if x < 32 {
				img.SetRGBA(x, y, left.c)
			} else {
				img.SetRGBA(x, y, right.c)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return model.VisionUnknown, err
	}
	body := chatRequest{
		Model: b.profile.Model,
		Messages: []wireMsg{{Role: "user", Parts: []contentPart{
			{Type: "text", Text: probePrompt},
			{Type: "image_url", ImageURL: &imageURL{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}},
		}}},
		MaxTokens: probeMaxToks,
	}
	b.applyReasoning(&body)
	var resp chatResponse
	if err := b.postJSON(ctx, b.chatPath(), body, &resp); err != nil {
		if errors.Is(err, model.ErrInvalidRequest) && imageRefusalRe.MatchString(strings.ToLower(err.Error())) {
			return model.VisionNo, nil
		}
		return model.VisionUnknown, err
	}
	if len(resp.Choices) == 0 {
		return model.VisionUnknown, errors.New("empty reply")
	}
	text := resp.Choices[0].Message.Content
	if strings.TrimSpace(text) == "" {
		text = resp.Choices[0].Message.Reasoning
	}
	return judgeProbe(text, left.name, right.name)
}

func judgeProbe(text, left, right string) (model.Vision, error) {
	words := colourWordRe.FindAllString(strings.ToLower(text), -1)
	if len(words) < 2 {
		return model.VisionUnknown, errors.New("the reply named no two colours")
	}
	last := words[len(words)-2:]
	if last[0] == left && last[1] == right {
		return model.VisionYes, nil
	}
	return model.VisionNo, nil
}

var (
	probeMu    sync.Mutex
	probeState = map[model.VisionKey]*probeEntry{}
)

type probeEntry struct {
	running chan struct{}
	retryAt time.Time
}

func (b *Backend) probeInBackground() <-chan struct{} {
	key := model.VisionKeyOf(b.profile)
	if model.VisionOf(key) != model.VisionUnknown {
		return nil
	}
	probeMu.Lock()
	e := probeState[key]
	if e == nil {
		e = &probeEntry{}
		probeState[key] = e
	}
	if running := e.running; running != nil {
		probeMu.Unlock()
		return running
	}
	if time.Now().Before(e.retryAt) {
		probeMu.Unlock()
		return nil
	}
	done := make(chan struct{})
	e.running = done
	probeMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		defer cancel()
		v, err := b.ProbeVision(ctx)
		if v != model.VisionUnknown {
			model.SetVision(key, v)
		}
		probeMu.Lock()
		e.running = nil
		if v == model.VisionUnknown {
			e.retryAt = time.Now().Add(probeRetryGap)
		}
		probeMu.Unlock()
		close(done)
		if v == model.VisionUnknown {
			model.VisionInconclusive.Log(ctx, "model", b.profile.Model, "endpoint", key.Endpoint, "err", err)
			time.AfterFunc(probeRetryGap, func() { b.probeInBackground() })
			return
		}
		model.VisionProbed.Log(ctx, "model", b.profile.Model, "endpoint", key.Endpoint, "answer", v.String())
	}()
	return done
}

func (b *Backend) ProbeAtStart(all bool) <-chan struct{} {
	if !model.VisionAuto(b.profile) {
		return nil
	}
	explicit := strings.EqualFold(strings.TrimSpace(b.profile.Vision), "auto")
	if b.profile.APIKey != "" && !explicit && !all {
		return nil
	}
	return b.probeInBackground()
}
