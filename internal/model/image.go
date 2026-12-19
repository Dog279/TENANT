package model

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type Image struct {
	Path   string          `json:"path"`
	MIME   string          `json:"mime"`
	Width  int             `json:"w,omitempty"`
	Height int             `json:"h,omitempty"`
	Name   string          `json:"name,omitempty"`
	Labels []InfoFlowLabel `json:"labels,omitempty"`
}

const (
	MaxImageLongEdge = 1568
	MaxImageArea     = 1_150_000
)

func FitImage(w, h int) (int, int) {
	f := 1.0
	if long := max(w, h); long > MaxImageLongEdge {
		f = float64(MaxImageLongEdge) / float64(long)
	}
	if area := float64(w) * float64(h); area*f*f > MaxImageArea {
		f = math.Sqrt(MaxImageArea / area)
	}
	if f >= 1 {
		return w, h
	}
	return max(1, int(float64(w)*f)), max(1, int(float64(h)*f))
}

const maxImageTokens = 1600

func ImageTokens(img Image) int {
	if img.Width <= 0 || img.Height <= 0 {
		return maxImageTokens
	}
	return min((img.Width*img.Height+749)/750, maxImageTokens)
}

func ImagesTokens(imgs []Image) int {
	n := 0
	for _, img := range imgs {
		n += ImageTokens(img)
	}
	return n
}

func (img Image) Label() string {
	name := img.Name
	if name == "" {
		name = filepath.Base(img.Path)
	}
	if img.Width > 0 && img.Height > 0 {
		return fmt.Sprintf("%s %d×%d", name, img.Width, img.Height)
	}
	return name
}

func ImageNote(img Image, reason string) string {
	note := fmt.Sprintf("[image: %s, saved at %s", img.Label(), img.Path)
	if reason != "" {
		note += "; " + reason
	}
	return note + "]"
}

const (
	ReasonNoVision  = "the current model can't see images"
	ReasonAgedOut   = "no longer shown"
	ReasonOverCap   = "not shown: too many images in this request"
	ReasonFileGone  = "the file has since been removed"
	ReasonNoPreview = "this backend can't show images; open the file to look at it"
)

func WithNotes(content string, imgs []Image, reason string) string {
	if len(imgs) == 0 {
		return content
	}
	notes := make([]string, len(imgs))
	for i, img := range imgs {
		notes[i] = ImageNote(img, reason)
	}
	if content == "" {
		return strings.Join(notes, "\n")
	}
	return content + "\n" + strings.Join(notes, "\n")
}

func ImageDataURI(img Image) (string, error) {
	data, err := ImageData(img)
	if err != nil {
		return "", err
	}
	return "data:" + img.MIME + ";base64," + data, nil
}

func ImageData(img Image) (string, error) {
	b, err := os.ReadFile(img.Path)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

type imageSinkKey struct{}

func WithImageSink(ctx context.Context, sink func(data []byte, name string)) context.Context {
	return context.WithValue(ctx, imageSinkKey{}, sink)
}

func AttachImage(ctx context.Context, data []byte, name string) {
	if sink, ok := ctx.Value(imageSinkKey{}).(func(data []byte, name string)); ok && sink != nil && len(data) > 0 {
		sink(data, name)
	}
}

type readSinkKey struct{}

func WithReadSink(ctx context.Context, sink func(text string)) context.Context {
	return context.WithValue(ctx, readSinkKey{}, sink)
}

func NoteRead(ctx context.Context, text string) {
	if sink, ok := ctx.Value(readSinkKey{}).(func(string)); ok && sink != nil && text != "" {
		sink(text)
	}
}
