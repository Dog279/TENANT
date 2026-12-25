package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"tenant/internal/attach"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func imageModel(t *testing.T) *model {
	t.Helper()
	m := newModel(context.Background(), Config{Attachments: attach.NewStore(t.TempDir())})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m
}

func fakeMacClipboard(t *testing.T, pic []byte) {
	t.Helper()
	oldOS, oldRun := clipGOOS, runClipboardCmd
	t.Cleanup(func() { clipGOOS, runClipboardCmd = oldOS, oldRun })
	clipGOOS = "darwin"
	runClipboardCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if pic == nil {
			return []byte("none\n"), nil
		}
		return []byte("png\n"), os.WriteFile(args[len(args)-1], pic, 0o600)
	}
}

func TestCtrlV_PastesClipboardImage(t *testing.T) {
	fakeMacClipboard(t, pngBytes(t, 30, 20))
	m := imageModel(t)
	m.ta.SetValue("what is this? ")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if cmd == nil {
		t.Fatal("ctrl+v returned no command")
	}
	msg := cmd()
	if _, ok := msg.(imagesAttachedMsg); !ok {
		t.Fatalf("ctrl+v with an image produced %T", msg)
	}
	m.Update(msg)
	if !strings.Contains(m.ta.Value(), "[image 1: clipboard 30×20]") || len(m.attachments) != 1 {
		t.Fatalf("input = %q, %d attachments", m.ta.Value(), len(m.attachments))
	}
	if imgs := m.takeAttachments(m.ta.Value()); len(imgs) != 1 || m.attachments != nil {
		t.Fatalf("took %d images, left %d", len(imgs), len(m.attachments))
	}
}

func TestCtrlV_NoImageIsTextPaste(t *testing.T) {
	fakeMacClipboard(t, nil)
	m := imageModel(t)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	msg := cmd()
	if _, ok := msg.(imagesAttachedMsg); ok {
		t.Fatal("no image on the clipboard, yet an image was attached")
	}
	if want := textarea.Paste(); reflectType(msg) != reflectType(want) {
		t.Fatalf("got %T, want bubbles' paste message %T", msg, want)
	}
}

func reflectType(v any) string { return fmt.Sprintf("%T", v) }

func TestAltV_WindowsOnly(t *testing.T) {
	old := clipGOOS
	t.Cleanup(func() { clipGOOS = old })
	clipGOOS = "darwin"
	if isImagePasteKey("alt+v") {
		t.Error("alt+v pastes images on macOS")
	}
	clipGOOS = "windows"
	if !isImagePasteKey("alt+v") || !isImagePasteKey("ctrl+v") {
		t.Error("windows should take alt+v and ctrl+v")
	}
}

func TestPastedImagePaths(t *testing.T) {
	old := clipGOOS
	t.Cleanup(func() { clipGOOS = old })
	clipGOOS = runtime.GOOS
	dir := t.TempDir()
	a := filepath.Join(dir, "a b.png")
	c := filepath.Join(dir, "c.png")
	txt := filepath.Join(dir, "notes.txt")
	for _, p := range []string{a, c} {
		if err := os.WriteFile(p, pngBytes(t, 4, 4), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(txt, []byte("hello"), 0o600)
	fileURL := filepath.ToSlash(c)
	if !strings.HasPrefix(fileURL, "/") {
		fileURL = "/" + fileURL
	}
	cases := map[string]struct {
		paste string
		want  int
	}{
		"quoted":          {`'` + a + `'`, 1},
		"two paths":       {`"` + a + `" ` + c, 2},
		"file url":        {"file://" + strings.ReplaceAll(fileURL, " ", "%20"), 1},
		"not an image":    {txt, 0},
		"mixed with text": {"look at " + c, 0},
		"plain text":      {"hello world", 0},
	}
	if runtime.GOOS != "windows" {
		cases["escaped space"] = struct {
			paste string
			want  int
		}{strings.ReplaceAll(a, " ", `\ `), 1}
	}
	for name, c := range cases {
		if got := pastedImagePaths(c.paste); len(got) != c.want {
			t.Errorf("%s: %q → %v, want %d paths", name, c.paste, got, c.want)
		}
	}
}

func TestSplitPastedPaths_Windows(t *testing.T) {
	if got := splitPastedPaths(`"C:\Users\Pat\My Pictures\a.png"`, true); len(got) != 1 || got[0] != `C:\Users\Pat\My Pictures\a.png` {
		t.Fatalf("windows path split = %q", got)
	}
}

func TestTakeAttachments(t *testing.T) {
	m := imageModel(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "x.png")
	_ = os.WriteFile(p, pngBytes(t, 8, 8), 0o600)
	msg := m.attachFilesCmd([]string{p, p})()
	m.Update(msg)
	if len(m.attachments) != 2 {
		t.Fatalf("%d attachments, want 2", len(m.attachments))
	}
	q := placeholder(2, m.attachments[1])
	if got := m.takeAttachments(q); len(got) != 1 {
		t.Fatalf("took %d, want only the image whose placeholder remains", len(got))
	}
}

func TestSlashImage(t *testing.T) {
	m := imageModel(t)
	p := filepath.Join(t.TempDir(), "y.png")
	_ = os.WriteFile(p, pngBytes(t, 8, 8), 0o600)
	cmd := slashImage(m, "/image "+p)
	if cmd == nil {
		t.Fatal("no command")
	}
	m.Update(cmd())
	if len(m.attachments) != 1 || !strings.Contains(m.ta.Value(), "[image 1: y.png 8×8]") {
		t.Fatalf("input %q, %d attachments", m.ta.Value(), len(m.attachments))
	}
}

func TestClipboardImageLinux(t *testing.T) {
	oldOS, oldRun := clipGOOS, runClipboardCmd
	t.Cleanup(func() { clipGOOS, runClipboardCmd = oldOS, oldRun })
	t.Setenv("WAYLAND_DISPLAY", "")
	clipGOOS = "linux"
	runClipboardCmd = func(context.Context, string, ...string) ([]byte, error) { return nil, exec.ErrNotFound }
	if _, err := clipboardImage(context.Background(), t.TempDir()); err != errNoClipboardTool {
		t.Fatalf("no xclip: err = %v, want the install hint", err)
	}
	pic := pngBytes(t, 4, 4)
	runClipboardCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "TARGETS") {
			return []byte("TARGETS\nimage/png\n"), nil
		}
		return pic, nil
	}
	if got, err := clipboardImage(context.Background(), t.TempDir()); err != nil || !bytes.Equal(got, pic) {
		t.Fatalf("xclip image = %d bytes, %v", len(got), err)
	}
}

func TestClipboardImageMacStaysInTheGivenFolder(t *testing.T) {
	oldOS, oldRun := clipGOOS, runClipboardCmd
	t.Cleanup(func() { clipGOOS, runClipboardCmd = oldOS, oldRun })
	clipGOOS = "darwin"
	parent := filepath.Join(t.TempDir(), "attachments")
	pic, at := pngBytes(t, 4, 4), ""
	runClipboardCmd = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		at = args[len(args)-1]
		return []byte("png"), os.WriteFile(at, pic, 0o600)
	}
	if got, err := clipboardImage(context.Background(), parent); err != nil || !bytes.Equal(got, pic) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	if filepath.Dir(filepath.Dir(at)) != parent {
		t.Errorf("the picture was written to %s, not under %s", at, parent)
	}
	if left, err := os.ReadDir(parent); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

func TestPastedFakePNGBecomesANote(t *testing.T) {
	m := imageModel(t)
	fake := filepath.Join(t.TempDir(), "fake.png")
	_ = os.WriteFile(fake, []byte("not a picture"), 0o600)
	if got := pastedImagePaths(fake); len(got) != 1 {
		t.Fatalf("pastedImagePaths(%q) = %v", fake, got)
	}
	msg, ok := m.attachFilesCmd([]string{fake})().(imagesAttachedMsg)
	if !ok || len(msg.imgs) != 0 || len(msg.notes) != 1 {
		t.Fatalf("attach = %+v, want one note and no image", msg)
	}
}

func TestCharLimitComesBack(t *testing.T) {
	m := imageModel(t)
	p := filepath.Join(t.TempDir(), "x.png")
	_ = os.WriteFile(p, pngBytes(t, 8, 8), 0o600)
	m.Update(m.attachFilesCmd([]string{p})())
	if m.ta.CharLimit <= inputCharLimit {
		t.Fatalf("limit %d not raised for the placeholder", m.ta.CharLimit)
	}
	m.takeAttachments("")
	if m.ta.CharLimit != inputCharLimit {
		t.Fatalf("limit %d after send, want %d", m.ta.CharLimit, inputCharLimit)
	}
}

func TestClipboardImageLinux_JPEGAndFallback(t *testing.T) {
	oldOS, oldRun := clipGOOS, runClipboardCmd
	t.Cleanup(func() { clipGOOS, runClipboardCmd = oldOS, oldRun })
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	clipGOOS = "linux"
	var got []string
	runClipboardCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		got = append(got, call)
		switch {
		case name == "wl-paste":
			return nil, errors.New("no clipboard")
		case strings.Contains(call, "TARGETS"):
			return []byte("TARGETS\nimage/jpeg\n"), nil
		}
		return []byte("jpeg bytes"), nil
	}
	b, err := clipboardImage(context.Background(), t.TempDir())
	if err != nil || string(b) != "jpeg bytes" {
		t.Fatalf("= %q, %v (calls %q)", b, err, got)
	}
	if last := got[len(got)-1]; !strings.Contains(last, "xclip") || !strings.Contains(last, "image/jpeg") {
		t.Fatalf("last call %q, want xclip reading image/jpeg", last)
	}
}

func TestView_NoLineWiderThanTheTerminal(t *testing.T) {
	for _, w := range []int{80, 100, 120, 140, 160} {
		m := imageModel(t)
		m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m.sessionTokIn, m.sessionTokOut, m.sessionTok = 1_234_567, 98_765, 1_333_332
		m.budgetPct, m.budgetUsed, m.budgetCap = 42, 210_000, 500_000
		p := filepath.Join(t.TempDir(), "shot.png")
		_ = os.WriteFile(p, pngBytes(t, 30, 20), 0o600)
		m.Update(m.attachFilesCmd([]string{p, p})())
		for i, line := range strings.Split(m.View(), "\n") {
			if lw := lipgloss.Width(line); lw > w {
				t.Errorf("width %d: line %d is %d wide: %q", w, i, lw, line)
			}
		}
	}
}

func TestBackspaceRemovesAnImageTag(t *testing.T) {
	m := imageModel(t)
	m.ta.InsertString("look at ")
	p := filepath.Join(t.TempDir(), "x.png")
	_ = os.WriteFile(p, pngBytes(t, 8, 8), 0o600)
	m.Update(m.attachFilesCmd([]string{p})())
	if m.pendingImages() != 1 || !strings.Contains(m.View(), "📎 1 attached") {
		t.Fatalf("pending %d, footer hint missing:\n%s", m.pendingImages(), m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.ta.Value(); got != "look at " {
		t.Fatalf("after one Backspace the input is %q, want %q", got, "look at ")
	}
	if m.pendingImages() != 0 || strings.Contains(m.View(), "attached") {
		t.Fatal("the image is still counted after its tag was deleted")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.ta.Value(); got != "look at" {
		t.Fatalf("a plain Backspace gave %q", got)
	}
	if imgs := m.takeAttachments(m.ta.Value()); len(imgs) != 0 {
		t.Fatalf("a deleted image would still be sent: %v", imgs)
	}
}

func TestEmptyPasteReadsTheClipboardImage(t *testing.T) {
	fakeMacClipboard(t, pngBytes(t, 30, 20))
	m := imageModel(t)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Paste: true})
	if cmd == nil {
		t.Fatal("an empty paste did nothing")
	}
	m.Update(cmd())
	if len(m.attachments) != 1 || !strings.Contains(m.ta.Value(), "[image 1:") {
		t.Fatalf("attachments %d, input %q", len(m.attachments), m.ta.Value())
	}
}

func TestFinderNamePasteAttachesTheFile(t *testing.T) {
	old, oldRun := clipGOOS, runClipboardCmd
	t.Cleanup(func() { clipGOOS, runClipboardCmd = old, oldRun })
	clipGOOS = "darwin"
	shot := filepath.Join(t.TempDir(), "Screenshot 1.png")
	_ = os.WriteFile(shot, pngBytes(t, 8, 8), 0o600)
	runClipboardCmd = func(context.Context, string, ...string) ([]byte, error) { return []byte(shot + "\n"), nil }
	for _, c := range []struct {
		paste      string
		wantImages int
		wantText   string
	}{
		{"Screenshot 1.png", 1, ""},
		{"Other.png", 0, "Other.png"},
	} {
		m := imageModel(t)
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(c.paste), Paste: true})
		if cmd == nil {
			t.Fatalf("%q: no command", c.paste)
		}
		m.Update(cmd())
		if len(m.attachments) != c.wantImages || (c.wantText != "" && m.ta.Value() != c.wantText) {
			t.Errorf("%q: %d images, input %q", c.paste, len(m.attachments), m.ta.Value())
		}
	}
}

func TestPastedPathWithSpaces(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Screenshot 2026-10-09 at 5.12.03 PM.png")
	_ = os.WriteFile(p, pngBytes(t, 8, 8), 0o600)
	if got := pastedImagePaths(p); len(got) != 1 || got[0] != p {
		t.Fatalf("pastedImagePaths(%q) = %v", p, got)
	}
	if got := pastedImagePaths("look at " + p); got != nil {
		t.Fatalf("text around a path should stay text: %v", got)
	}
}
