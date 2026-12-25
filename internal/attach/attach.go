package attach

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/model"
	"tenant/internal/procprotect"
)

const (
	MaxSourceBytes = 20 << 20
	MaxImageBytes  = 5 << 20
	MaxLongEdge    = model.MaxImageLongEdge
	MaxArea        = model.MaxImageArea
	MaxPixels      = 40_000_000
	maxJPEGScans   = 100
	keepPNGBytes   = 1 << 20
	jpegQuality    = 85
)

var (
	ErrNotImage    = errors.New("not an image (png, jpeg, gif, webp or HEIC)")
	ErrUnsupported = errors.New("this image format can't be shown on this host")
	ErrTooLarge    = errors.New("image too large")
)

type Store struct{ dir string }

func NewStore(dataDir string) *Store { return &Store{dir: filepath.Join(dataDir, "attachments")} }

func (s *Store) Dir() string { return s.dir }

var (
	goos   = runtime.GOOS
	now    = time.Now
	runCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return procprotect.CombinedOutput(exec.CommandContext(ctx, name, args...))
	}
)

func (s *Store) Add(ctx context.Context, src []byte, name string) (model.Image, error) {
	if len(src) > MaxSourceBytes {
		return model.Image{}, fmt.Errorf("%w: %d MB (the limit is %d MB)", ErrTooLarge, len(src)>>20, MaxSourceBytes>>20)
	}
	out, mime, w, h, err := normalize(ctx, src)
	if err != nil {
		return model.Image{}, err
	}
	path, err := s.save(out, mime)
	if err != nil {
		return model.Image{}, err
	}
	return model.Image{Path: path, MIME: mime, Width: w, Height: h, Name: name}, nil
}

func Fit(ctx context.Context, src []byte, most int) ([]byte, error) {
	if len(src) > MaxSourceBytes {
		return nil, fmt.Errorf("%w: %d MB (the limit is %d MB)", ErrTooLarge, len(src)>>20, MaxSourceBytes>>20)
	}
	if err := fewScans(src); err != nil {
		return nil, err
	}
	out, mime, _, _, err := normalize(ctx, src)
	if err != nil {
		return nil, err
	}
	if mime == "image/gif" || len(out) > most {
		if out, err = asJPEG(out); err != nil {
			return nil, err
		}
		if len(out) > most {
			return nil, fmt.Errorf("%w: %d bytes as a JPEG, and %d fit", ErrTooLarge, len(out), most)
		}
	}
	if err := Fitted(out); err != nil {
		return nil, err
	}
	return out, nil
}

func Fitted(src []byte) error {
	switch Sniff(src) {
	case "image/png", "image/jpeg":
	case "":
		return ErrNotImage
	default:
		return ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotImage, err)
	}
	if w, h := model.FitImage(cfg.Width, cfg.Height); cfg.Width < 1 || cfg.Height < 1 || w != cfg.Width || h != cfg.Height || len(src) > MaxImageBytes {
		return fmt.Errorf("%w: %d×%d pixels in %d bytes, more than a model is given", ErrTooLarge, cfg.Width, cfg.Height, len(src))
	}
	if err := fewScans(src); err != nil {
		return err
	}
	if _, _, err := image.Decode(bytes.NewReader(src)); err != nil {
		return fmt.Errorf("%w: %v", ErrNotImage, err)
	}
	return nil
}

func fewScans(src []byte) error {
	if Sniff(src) != "image/jpeg" {
		return nil
	}
	if n := bytes.Count(src, []byte{0xff, 0xda}); n > maxJPEGScans {
		return fmt.Errorf("%w: a jpeg of %d scans (the limit is %d)", ErrTooLarge, n, maxJPEGScans)
	}
	return nil
}

func asJPEG(src []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	b := img.Bounds()
	out, _, err := encode(scale(img, b.Dx(), b.Dy()), "image/jpeg")
	return out, err
}

func Sniff(b []byte) string {
	if isHEIC(b) {
		return "image/heic"
	}
	switch ct := http.DetectContentType(b); ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return ct
	}
	return ""
}

func normalize(ctx context.Context, src []byte) (out []byte, mime string, w, h int, err error) {
	mime = Sniff(src)
	switch mime {
	case "":
		return nil, "", 0, 0, ErrNotImage
	case "image/heic", "image/webp":
		if goos == "darwin" {
			if jpg, cerr := sipsJPEG(ctx, src, mime); cerr == nil {
				return normalize(ctx, jpg)
			} else if mime == "image/heic" {
				return nil, "", 0, 0, fmt.Errorf("%w: HEIC conversion failed: %v", ErrUnsupported, cerr)
			}
		}
		if mime == "image/heic" {
			return nil, "", 0, 0, fmt.Errorf("%w: HEIC needs macOS to convert", ErrUnsupported)
		}
		if len(src) > MaxImageBytes {
			return nil, "", 0, 0, fmt.Errorf("%w: webp over %d MB", ErrTooLarge, MaxImageBytes>>20)
		}
		return src, mime, 0, 0, nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("%w: %v", ErrNotImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return nil, "", 0, 0, fmt.Errorf("%w: %d×%d pixels (the limit is %d megapixels)", ErrTooLarge, cfg.Width, cfg.Height, MaxPixels/1_000_000)
	}
	tw, th := model.FitImage(cfg.Width, cfg.Height)
	if tw == cfg.Width && th == cfg.Height && len(src) <= MaxImageBytes {
		return src, mime, cfg.Width, cfg.Height, nil
	}
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("%w: %v", ErrNotImage, err)
	}
	scaled := scale(img, tw, th)
	out, mime, err = encode(scaled, mime)
	if err != nil {
		return nil, "", 0, 0, err
	}
	if len(out) > MaxImageBytes {
		return nil, "", 0, 0, fmt.Errorf("%w: %d MB after scaling", ErrTooLarge, len(out)>>20)
	}
	return out, mime, tw, th, nil
}

func scale(img image.Image, tw, th int) *image.RGBA {
	b := img.Bounds()
	src, ok := img.(*image.RGBA)
	if !ok || b.Min != (image.Point{}) {
		src = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if tw == sw && th == sh {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		y0, y1 := y*sh/th, max((y+1)*sh/th, y*sh/th+1)
		for x := 0; x < tw; x++ {
			x0, x1 := x*sw/tw, max((x+1)*sw/tw, x*sw/tw+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					p := row[sx*4 : sx*4+4]
					r += uint64(p[0])
					g += uint64(p[1])
					bl += uint64(p[2])
					a += uint64(p[3])
					n++
				}
			}
			d := dst.Pix[y*dst.Stride+x*4:]
			d[0], d[1], d[2], d[3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n)
		}
	}
	return dst
}

func encode(img *image.RGBA, srcMIME string) ([]byte, string, error) {
	var buf bytes.Buffer
	switch srcMIME {
	case "image/gif":
		if err := gif.Encode(&buf, img, nil); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/gif", nil
	case "image/png":
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		if buf.Len() <= keepPNGBytes {
			return buf.Bytes(), "image/png", nil
		}
		buf.Reset()
	}
	flattenOnWhite(img)
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}

func flattenOnWhite(img *image.RGBA) {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		pad := 255 - img.Pix[i+3]
		img.Pix[i] += pad
		img.Pix[i+1] += pad
		img.Pix[i+2] += pad
		img.Pix[i+3] = 255
	}
}

func isHEIC(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	size := int(binary.BigEndian.Uint32(b[0:4]))
	if size < 16 || size > len(b) {
		size = min(len(b), 64)
	}
	brand := func(s string) bool { return s == "heic" || s == "heix" }
	if brand(string(b[8:12])) {
		return true
	}
	for i := 16; i+4 <= size; i += 4 {
		if brand(string(b[i : i+4])) {
			return true
		}
	}
	return false
}

func sipsJPEG(ctx context.Context, src []byte, mime string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "tenant-attach-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ext := ".heic"
	if mime == "image/webp" {
		ext = ".webp"
	}
	in, out := filepath.Join(dir, "in"+ext), filepath.Join(dir, "out.jpg")
	if err := os.WriteFile(in, src, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if msg, err := runCmd(ctx, "sips", "-s", "format", "jpeg", in, "--out", out); err != nil {
		return nil, fmt.Errorf("sips: %v: %s", err, bytes.TrimSpace(msg))
	}
	jpg, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	if Sniff(jpg) != "image/jpeg" {
		return nil, errors.New("sips produced no JPEG")
	}
	return jpg, nil
}

func (s *Store) save(out []byte, mime string) (string, error) {
	sum := sha256.Sum256(out)
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[mime]
	dir := filepath.Join(s.dir, now().UTC().Format("2006-01"))
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+ext)
	if fi, err := os.Stat(path); err == nil && fi.Size() == int64(len(out)) {
		return path, nil
	}
	if err := fsperm.MkdirAll(dir); err != nil {
		return "", err
	}
	if err := fsperm.WriteFile(path, out); err != nil {
		return "", err
	}
	return path, nil
}
