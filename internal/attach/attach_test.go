package attach

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
)

func pngOf(t *testing.T, w, h int, fill func(x, y int) color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, fill(x, y))
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func solid(c color.Color) func(int, int) color.Color { return func(int, int) color.Color { return c } }

func newStore(t *testing.T) *Store {
	t.Helper()
	old := now
	now = func() time.Time { return time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = old })
	return NewStore(t.TempDir())
}

func TestSniff(t *testing.T) {
	var jpg, gf bytes.Buffer
	_ = jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil)
	_ = gif.Encode(&gf, image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White}), nil)
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 20)...)
	heic := ftyp("heic", "mif1", "heic")
	heifOnly := ftyp("mif1", "mif1", "miaf")
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"png":       {pngOf(t, 4, 4, solid(color.White)), "image/png"},
		"jpeg":      {jpg.Bytes(), "image/jpeg"},
		"gif":       {gf.Bytes(), "image/gif"},
		"webp":      {webp, "image/webp"},
		"heic":      {heic, "image/heic"},
		"mif1 only": {heifOnly, ""},
		"text":      {[]byte("hello, not an image"), ""},
	} {
		if got := Sniff(c.b); got != c.want {
			t.Errorf("%s: Sniff = %q, want %q", name, got, c.want)
		}
	}
}

func ftyp(major string, compat ...string) []byte {
	box := []byte("\x00\x00\x00\x00ftyp" + major + "\x00\x00\x00\x00")
	for _, c := range compat {
		box = append(box, c...)
	}
	binary.BigEndian.PutUint32(box, uint32(len(box)))
	return append(box, make([]byte, 16)...)
}

func TestAdd_RefusesPixelBomb(t *testing.T) {
	header := pngOf(t, 1, 1, solid(color.White))
	binary.BigEndian.PutUint32(header[16:], 100_000)
	binary.BigEndian.PutUint32(header[20:], 100_000)
	binary.BigEndian.PutUint32(header[29:], crc32.ChecksumIEEE(header[12:29]))
	_, err := newStore(t).Add(context.Background(), header, "bomb.png")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestAdd_ScalesLargeImages(t *testing.T) {
	src := pngOf(t, 4000, 3000, func(x, y int) color.Color { return color.RGBA{uint8(x), uint8(y), 80, 255} })
	img, err := newStore(t).Add(context.Background(), src, "big.png")
	if err != nil {
		t.Fatal(err)
	}
	if max(img.Width, img.Height) > MaxLongEdge || img.Width*img.Height > MaxArea {
		t.Fatalf("scaled to %d×%d, over %d px or %d px²", img.Width, img.Height, MaxLongEdge, MaxArea)
	}
	if img.Width*3 != img.Height*4 && abs(img.Width*3-img.Height*4) > 4 {
		t.Errorf("aspect not kept: %d×%d", img.Width, img.Height)
	}
	cfg, _, err := image.DecodeConfig(mustRead(t, img.Path))
	if err != nil || cfg.Width != img.Width || cfg.Height != img.Height {
		t.Fatalf("saved file is %v (%v), reference says %d×%d", cfg, err, img.Width, img.Height)
	}
	if !strings.HasPrefix(img.Path, filepath.Join(filepath.Dir(filepath.Dir(img.Path)), "2026-10")) {
		t.Errorf("path %s not under YYYY-MM", img.Path)
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func mustRead(t *testing.T, p string) *bytes.Reader {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

func TestAdd_KeepsSmallImagesAsIs(t *testing.T) {
	var gf bytes.Buffer
	pal := color.Palette{color.Black, color.White}
	anim := &gif.GIF{Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 8, 8), pal), image.NewPaletted(image.Rect(0, 0, 8, 8), pal)}, Delay: []int{10, 10}}
	if err := gif.EncodeAll(&gf, anim); err != nil {
		t.Fatal(err)
	}
	img, err := newStore(t).Add(context.Background(), gf.Bytes(), "anim.gif")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(img.Path)
	if !bytes.Equal(got, gf.Bytes()) || img.MIME != "image/gif" || filepath.Ext(img.Path) != ".gif" {
		t.Fatalf("small gif changed: %d bytes → %d, %s %s", gf.Len(), len(got), img.MIME, img.Path)
	}
}

func TestAdd_BigPNGBecomesJPEGOnWhite(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	src := pngOf(t, 2000, 1500, func(x, y int) color.Color {
		if x < 200 {
			return color.RGBA{}
		}
		return color.RGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255}
	})
	img, err := newStore(t).Add(context.Background(), src, "noise.png")
	if err != nil {
		t.Fatal(err)
	}
	if img.MIME != "image/jpeg" {
		t.Fatalf("mime = %s, want image/jpeg", img.MIME)
	}
	dec, err := jpeg.Decode(mustRead(t, img.Path))
	if err != nil {
		t.Fatal(err)
	}
	r8, g8, b8, _ := dec.At(5, 5).RGBA()
	if r8>>8 < 240 || g8>>8 < 240 || b8>>8 < 240 {
		t.Errorf("transparent area came out %d,%d,%d, want white", r8>>8, g8>>8, b8>>8)
	}
}

func TestAdd_DedupAndNotImage(t *testing.T) {
	s := newStore(t)
	src := pngOf(t, 10, 10, solid(color.RGBA{200, 10, 10, 255}))
	a, err := s.Add(context.Background(), src, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Add(context.Background(), src, "b.png")
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != b.Path || a.Name != "a.png" || b.Name != "b.png" {
		t.Errorf("same bytes saved twice: %s vs %s (names %s, %s)", a.Path, b.Path, a.Name, b.Name)
	}
	if fi, _ := os.Stat(a.Path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("attachment mode %v, want 0600", fi.Mode().Perm())
	}
	if _, err := s.Add(context.Background(), []byte("not an image at all"), "x"); !errors.Is(err, ErrNotImage) {
		t.Errorf("text: err = %v, want ErrNotImage", err)
	}
	if _, err := s.Add(context.Background(), make([]byte, MaxSourceBytes+1), "huge"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("21 MB: err = %v, want ErrTooLarge", err)
	}
}

func TestAdd_HEICAndWebp(t *testing.T) {
	heic := ftyp("heic", "mif1", "heic")
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 40)...)

	oldOS, oldRun := goos, runCmd
	t.Cleanup(func() { goos, runCmd = oldOS, oldRun })

	goos = "linux"
	if _, err := newStore(t).Add(context.Background(), heic, "IMG_1.HEIC"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("HEIC on linux: err = %v, want ErrUnsupported", err)
	}
	img, err := newStore(t).Add(context.Background(), webp, "x.webp")
	if err != nil || img.MIME != "image/webp" || img.Width != 0 {
		t.Errorf("webp on linux = %+v, %v; want passed through", img, err)
	}

	goos = "darwin"
	var jpg bytes.Buffer
	_ = jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 30, 20)), nil)
	var ran []string
	runCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args[:3], " "))
		return nil, os.WriteFile(args[len(args)-1], jpg.Bytes(), 0o600)
	}
	img, err = newStore(t).Add(context.Background(), heic, "IMG_1.HEIC")
	if err != nil || img.MIME != "image/jpeg" || img.Width != 30 || img.Height != 20 {
		t.Fatalf("HEIC on macOS = %+v, %v; want a 30×20 JPEG", img, err)
	}
	if len(ran) != 1 || ran[0] != "sips -s format jpeg" {
		t.Errorf("ran %q, want sips -s format jpeg", ran)
	}
	runCmd = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("unsupported"), errors.New("exit 13")
	}
	if img, err = newStore(t).Add(context.Background(), webp, "y.webp"); err != nil || img.MIME != "image/webp" {
		t.Errorf("webp when sips fails = %+v, %v; want passed through", img, err)
	}
}

func TestFit(t *testing.T) {
	for _, c := range []struct{ w, h, mw, mh int }{
		{800, 600, 800, 600},
		{1568, 700, 1568, 700},
		{3136, 1000, 1568, 500},
	} {
		w, h := model.FitImage(c.w, c.h)
		if w != c.mw || h != c.mh {
			t.Errorf("model.FitImage(%d,%d) = %d,%d, want %d,%d", c.w, c.h, w, h, c.mw, c.mh)
		}
	}
	if w, h := model.FitImage(1500, 1500); w*h > MaxArea {
		t.Errorf("model.FitImage(1500,1500) = %d×%d, over the area cap", w, h)
	}
}

func noise() func(int, int) color.Color {
	r := rand.New(rand.NewSource(1))
	return func(int, int) color.Color {
		return color.RGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255}
	}
}

func jpegOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gifOf(t *testing.T, w, h, frames int) []byte {
	t.Helper()
	r := rand.New(rand.NewSource(1))
	anim := &gif.GIF{}
	for range frames {
		f := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})
		for i := range f.Pix {
			f.Pix[i] = uint8(r.Intn(2))
		}
		anim.Image, anim.Delay = append(anim.Image, f), append(anim.Delay, 10)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, anim); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngHeader(t *testing.T, w, h uint32) []byte {
	t.Helper()
	header := pngOf(t, 1, 1, solid(color.White))[:33]
	binary.BigEndian.PutUint32(header[16:], w)
	binary.BigEndian.PutUint32(header[20:], h)
	binary.BigEndian.PutUint32(header[29:], crc32.ChecksumIEEE(header[12:29]))
	return header
}

func progressiveJPEG(scans int) []byte {
	segment := func(marker byte, payload ...byte) []byte {
		return append([]byte{0xff, marker, 0, byte(len(payload) + 2)}, payload...)
	}
	b := []byte{0xff, 0xd8}
	b = append(b, segment(0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...)...)...)
	b = append(b, segment(0xc2, 8, 0, 64, 0, 64, 1, 1, 0x11, 0)...)
	b = append(b, segment(0xc4, append(append([]byte{0x10, 1}, make([]byte, 15)...), 0x60)...)...)
	scan := append(segment(0xda, 1, 1, 0, 1, 63, 0), 0x01)
	return append(append(b, bytes.Repeat(scan, scans)...), 0xff, 0xd9)
}

func TestAJPEGOfManyScansIsNotDecoded(t *testing.T) {
	few, many := progressiveJPEG(maxJPEGScans), progressiveJPEG(maxJPEGScans+1)
	for name, b := range map[string][]byte{"few": few, "many": many} {
		if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
			t.Fatalf("%s: the decoder refuses it itself, so this proves nothing: %v", name, err)
		}
	}
	if out, err := Fit(context.Background(), few, MaxImageBytes); err != nil || !bytes.Equal(out, few) {
		t.Errorf("%d scans: %d bytes, err = %v, want the same picture", maxJPEGScans, len(out), err)
	}
	for _, most := range []int{MaxImageBytes, len(many) - 1} {
		if out, err := Fit(context.Background(), many, most); out != nil || !errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "scans") {
			t.Errorf("room for %d: %d bytes, err = %v, want ErrTooLarge for its scans", most, len(out), err)
		}
	}
	if err := Fitted(many); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Fitted: err = %v, want ErrTooLarge", err)
	}
}

func wantPicture(t *testing.T, b []byte, mime string, w, h int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || Sniff(b) != mime || cfg.Width != w || cfg.Height != h {
		t.Fatalf("got %s %d×%d (%v), want %s %d×%d", Sniff(b), cfg.Width, cfg.Height, err, mime, w, h)
	}
	if err := Fitted(b); err != nil {
		t.Fatalf("Fitted: %v", err)
	}
}

func TestFitGivesWhatAddSaves(t *testing.T) {
	src := pngOf(t, 3000, 2000, func(x, y int) color.Color { return color.RGBA{uint8(x), uint8(y), 80, 255} })
	out, err := Fit(context.Background(), src, MaxImageBytes)
	if err != nil {
		t.Fatal(err)
	}
	wantPicture(t, out, Sniff(out), 1313, 875)
	img, err := newStore(t).Add(context.Background(), src, "big.png")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(img.Path)
	if err != nil || !bytes.Equal(saved, out) {
		t.Errorf("Add saved %d bytes (%v), Fit gave %d different ones", len(saved), err, len(out))
	}
	small := pngOf(t, 800, 600, solid(color.White))
	if out, err = Fit(context.Background(), small, len(small)); err != nil || !bytes.Equal(out, small) {
		t.Errorf("a picture that fits changed: %d bytes to %d, %v", len(small), len(out), err)
	}
}

func TestFitTurnsToJPEGWhenThePictureIsOverTheRoom(t *testing.T) {
	src := pngOf(t, 800, 600, noise())
	most := len(src) - 1
	out, err := Fit(context.Background(), src, most)
	if err != nil {
		t.Fatal(err)
	}
	wantPicture(t, out, "image/jpeg", 800, 600)
	if len(out) > most {
		t.Errorf("%d bytes, over the %d that fit", len(out), most)
	}
	if out, err := Fit(context.Background(), src, 10); out != nil || !errors.Is(err, ErrTooLarge) {
		t.Errorf("room for 10 bytes: %d bytes, err = %v, want ErrTooLarge", len(out), err)
	}
	if out, err := Fit(context.Background(), make([]byte, MaxSourceBytes+1), MaxImageBytes); out != nil || !errors.Is(err, ErrTooLarge) {
		t.Errorf("21 MB: %d bytes, err = %v, want ErrTooLarge", len(out), err)
	}
}

func TestFitNeverGivesAGIF(t *testing.T) {
	for _, c := range []struct{ w, h, frames, mw, mh int }{
		{64, 64, 3, 64, 64},
		{3000, 2000, 1, 1313, 875},
	} {
		out, err := Fit(context.Background(), gifOf(t, c.w, c.h, c.frames), MaxImageBytes)
		if err != nil {
			t.Fatalf("%d×%d: %v", c.w, c.h, err)
		}
		wantPicture(t, out, "image/jpeg", c.mw, c.mh)
	}
}

func TestFitRefusesAWebpItCannotConvert(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "linux"
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 40)...)
	for _, most := range []int{MaxImageBytes, 10} {
		if out, err := Fit(context.Background(), webp, most); out != nil || !errors.Is(err, ErrUnsupported) {
			t.Errorf("room for %d: %d bytes, err = %v, want ErrUnsupported", most, len(out), err)
		}
	}
}

func TestFittedTakesAWholePictureOfModelSize(t *testing.T) {
	pic, jpg, anim := pngOf(t, 800, 600, noise()), jpegOf(t, 800, 600), gifOf(t, 64, 64, 3)
	cutGIF := anim[:len(anim)/2]
	if _, _, err := image.Decode(bytes.NewReader(cutGIF)); err != nil {
		t.Fatalf("the cut gif has no whole first frame: %v", err)
	}
	if _, err := gif.DecodeAll(bytes.NewReader(cutGIF)); err == nil {
		t.Fatal("the cut gif is whole")
	}
	for name, c := range map[string]struct {
		b    []byte
		want error
	}{
		"png":                     {pic, nil},
		"jpeg":                    {jpg, nil},
		"text":                    {[]byte("hello, not an image"), ErrNotImage},
		"nothing":                 {nil, ErrNotImage},
		"png header":              {pic[:33], ErrNotImage},
		"png cut in the middle":   {pic[:len(pic)/2], ErrNotImage},
		"jpeg cut in the middle":  {jpg[:len(jpg)/2], ErrNotImage},
		"gif":                     {anim, ErrUnsupported},
		"gif cut after one frame": {cutGIF, ErrUnsupported},
		"webp":                    {append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 40)...), ErrUnsupported},
		"heic":                    {ftyp("heic", "mif1", "heic"), ErrUnsupported},
		"png over model size":     {pngOf(t, 3000, 2000, solid(color.White)), ErrTooLarge},
		"header of a pixel bomb":  {pngHeader(t, 30_000, 30_000), ErrTooLarge},
		"png over the byte limit": {append(bytes.Clone(pic), make([]byte, MaxImageBytes)...), ErrTooLarge},
	} {
		if err := Fitted(c.b); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
}
