package web

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const maxViewPixels = 40_000_000

func nameByContent(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return path
	}
	head := make([]byte, 512)
	n, _ := f.Read(head)
	f.Close()
	if http.DetectContentType(head[:n]) != "image/jpeg" || !strings.HasSuffix(path, ".png") {
		return path
	}
	jpg := strings.TrimSuffix(path, ".png") + ".jpg"
	if err := os.Rename(path, jpg); err != nil {
		return path
	}
	return jpg
}

func screenshotView(path string) ([]byte, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || int64(cfg.Width)*int64(cfg.Height) > maxViewPixels {
		return nil, false
	}
	if cfg.Height <= 2*cfg.Width {
		return data, true
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	b := img.Bounds()
	top := image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+2*b.Dx())
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return nil, false
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, sub.SubImage(top), &jpeg.Options{Quality: 85}); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}
