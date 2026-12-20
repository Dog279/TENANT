package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/attach"
	modelpkg "tenant/internal/model"
	"tenant/internal/procprotect"
)

var (
	clipGOOS        = runtime.GOOS
	runClipboardCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return procprotect.Output(exec.CommandContext(ctx, name, args...))
	}
)

const inputCharLimit = 8000

var errNoClipboardTool = errors.New("install wl-clipboard (Wayland) or xclip (X11) to paste images")

type imagesAttachedMsg struct {
	imgs  []modelpkg.Image
	notes []string
	then  tea.Cmd
	text  string
}

func isImagePasteKey(k string) bool {
	return k == "ctrl+v" || (k == "alt+v" && clipGOOS == "windows")
}

func (m *model) attachStore() *attach.Store {
	if m.cfg.Attachments != nil {
		return m.cfg.Attachments
	}
	if m.cfg.Agent == nil {
		return nil
	}
	return m.cfg.Agent.Attachments()
}

func (m *model) pasteImageCmd() tea.Cmd {
	store := m.attachStore()
	ctx := m.ctx
	return func() tea.Msg {
		if store == nil {
			return textarea.Paste()
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		data, err := clipboardImage(cctx)
		if err != nil {
			return imagesAttachedMsg{notes: []string{"image paste: " + err.Error()}, then: textarea.Paste}
		}
		if data == nil {
			return textarea.Paste()
		}
		img, err := store.Add(cctx, data, "clipboard")
		if err != nil {
			return imagesAttachedMsg{notes: []string{"image paste: " + err.Error()}}
		}
		return imagesAttachedMsg{imgs: []modelpkg.Image{img}}
	}
}

func (m *model) attachFilesCmd(paths []string) tea.Cmd {
	store := m.attachStore()
	ctx := m.ctx
	refuse := m.cfg.RefuseAttach
	return func() tea.Msg {
		if store == nil {
			return imagesAttachedMsg{notes: []string{"images can't be attached in this session"}}
		}
		var out imagesAttachedMsg
		for _, p := range paths {
			data, err := readImageFile(p, refuse)
			if err == nil {
				var img modelpkg.Image
				if img, err = store.Add(ctx, data, filepath.Base(p)); err == nil {
					out.imgs = append(out.imgs, img)
					continue
				}
			}
			out.notes = append(out.notes, fmt.Sprintf("%s: %v", filepath.Base(p), err))
		}
		return out
	}
}

func isFinderImageName(s string) bool {
	if clipGOOS != "darwin" || strings.ContainsAny(s, "/\n") || len(s) > 255 {
		return false
	}
	switch strings.ToLower(filepath.Ext(s)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif":
		return true
	}
	return false
}

func (m *model) finderPasteCmd(name string) tea.Cmd {
	files := m.attachFilesCmd
	ctx := m.ctx
	return func() tea.Msg {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := runClipboardCmd(cctx, "osascript", "-e", "POSIX path of (the clipboard as «class furl»)")
		if p := strings.TrimSpace(string(out)); err == nil && filepath.Base(p) == name && isImageFile(p) {
			return files([]string{p})()
		}
		return imagesAttachedMsg{text: name}
	}
}

func readImageFile(p string, refuse func(string) error) ([]byte, error) {
	if refuse != nil {
		if err := refuse(p); err != nil {
			return nil, err
		}
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("not a file")
	}
	if fi.Size() > attach.MaxSourceBytes {
		return nil, attach.ErrTooLarge
	}
	return os.ReadFile(p)
}

func (m *model) addAttachments(imgs []modelpkg.Image) {
	for _, img := range imgs {
		m.attachments = append(m.attachments, img)
		ph := placeholder(len(m.attachments), img)
		m.ta.CharLimit += utf8.RuneCountInString(ph) + 1
		m.ta.InsertString(ph + " ")
	}
}

func placeholder(n int, img modelpkg.Image) string {
	return fmt.Sprintf("[image %d: %s]", n, img.Label())
}

func (m *model) pendingImages() int {
	q, n := m.ta.Value(), 0
	for i, img := range m.attachments {
		if strings.Contains(q, placeholder(i+1, img)) {
			n++
		}
	}
	return n
}

func (m *model) deletePlaceholder() bool {
	if len(m.attachments) == 0 {
		return false
	}
	lines := strings.Split(m.ta.Value(), "\n")
	row := m.ta.Line()
	if row >= len(lines) {
		return false
	}
	li := m.ta.LineInfo()
	line := []rune(lines[row])
	before := string(line[:min(li.StartColumn+li.ColumnOffset, len(line))])
	for i, img := range m.attachments {
		ph := placeholder(i+1, img)
		for _, tag := range []string{ph + " ", ph} {
			if strings.HasSuffix(before, tag) {
				for range utf8.RuneCountInString(tag) {
					m.ta, _ = m.ta.Update(tea.KeyMsg{Type: tea.KeyBackspace})
				}
				return true
			}
		}
	}
	return false
}

func (m *model) takeAttachments(q string) []modelpkg.Image {
	var out []modelpkg.Image
	for i, img := range m.attachments {
		if strings.Contains(q, placeholder(i+1, img)) {
			out = append(out, img)
		}
	}
	m.attachments = nil
	m.ta.CharLimit = inputCharLimit
	return out
}

func pastedImagePaths(s string) []string {
	if p := expandHome(strings.TrimSpace(s)); strings.ContainsAny(p, " \u202f") && isImageFile(p) {
		return []string{p}
	}
	toks := splitPastedPaths(s, clipGOOS == "windows")
	if len(toks) == 0 {
		return nil
	}
	var out []string
	for _, t := range toks {
		if strings.HasPrefix(t, "file://") {
			u, err := url.Parse(t)
			if err != nil {
				return nil
			}
			t = u.Path
			if clipGOOS == "windows" {
				t = strings.TrimPrefix(filepath.FromSlash(t), `\`)
			}
		}
		t = expandHome(t)
		if !isImageFile(t) {
			return nil
		}
		out = append(out, t)
	}
	return out
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func splitPastedPaths(s string, windows bool) []string {
	var toks []string
	var cur strings.Builder
	var quote rune
	inTok := false
	flush := func() {
		if inTok {
			toks = append(toks, cur.String())
		}
		cur.Reset()
		inTok = false
	}
	rs := []rune(strings.TrimSpace(s))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inTok = r, true
		case r == '\\' && !windows && i+1 < len(rs):
			i++
			cur.WriteRune(rs[i])
			inTok = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if quote != 0 {
		return nil
	}
	flush()
	return toks
}

func isImageFile(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif":
	default:
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func clipboardImage(ctx context.Context) ([]byte, error) {
	dir, err := os.MkdirTemp("", "tenant-clip-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	switch clipGOOS {
	case "darwin":
		return clipboardImageMac(ctx, dir)
	case "windows":
		return clipboardImageWindows(ctx, dir)
	default:
		return clipboardImageLinux(ctx)
	}
}

const macClipScript = `on run argv
	set p to POSIX file (item 1 of argv)
	try
		set d to the clipboard as «class PNGf»
		set k to "png"
	on error
		try
			set d to the clipboard as «class TIFF»
			set k to "tiff"
		on error
			return "none"
		end try
	end try
	set f to open for access p with write permission
	set eof f to 0
	write d to f
	close access f
	return k
end run`

func clipboardImageMac(ctx context.Context, dir string) ([]byte, error) {
	out := filepath.Join(dir, "clip")
	res, err := runClipboardCmd(ctx, "osascript", "-e", macClipScript, out)
	if err != nil {
		return nil, fmt.Errorf("osascript: %v", err)
	}
	switch strings.TrimSpace(string(res)) {
	case "png":
		return os.ReadFile(out)
	case "tiff":
		png := filepath.Join(dir, "clip.png")
		if _, err := runClipboardCmd(ctx, "sips", "-s", "format", "png", out, "--out", png); err != nil {
			return nil, fmt.Errorf("sips: %v", err)
		}
		return os.ReadFile(png)
	}
	return nil, nil
}

func clipboardImageWindows(ctx context.Context, dir string) ([]byte, error) {
	out := filepath.Join(dir, "clip.png")
	script := "Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; " +
		"$i = [System.Windows.Forms.Clipboard]::GetImage(); " +
		"if ($i) { $i.Save('" + strings.ReplaceAll(out, "'", "''") + "', [System.Drawing.Imaging.ImageFormat]::Png); 'ok' } else { 'none' }"
	res, err := runClipboardCmd(ctx, "powershell", "-NoProfile", "-STA", "-Command", procprotect.PowerShell(script))
	if err != nil {
		return nil, fmt.Errorf("powershell: %v", err)
	}
	if strings.TrimSpace(string(res)) != "ok" {
		return nil, nil
	}
	return os.ReadFile(out)
}

func clipboardImageLinux(ctx context.Context) ([]byte, error) {
	type tool struct {
		list []string
		get  func(mime string) []string
	}
	var tools []tool
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools, tool{[]string{"wl-paste", "--list-types"},
			func(t string) []string { return []string{"wl-paste", "--type", t} }})
	}
	tools = append(tools, tool{[]string{"xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"},
		func(t string) []string { return []string{"xclip", "-selection", "clipboard", "-t", t, "-o"} }})
	missing := 0
	for _, t := range tools {
		types, err := runClipboardCmd(ctx, t.list[0], t.list[1:]...)
		if errors.Is(err, exec.ErrNotFound) {
			missing++
			continue
		}
		if err != nil {
			continue
		}
		for _, mime := range []string{"image/png", "image/jpeg"} {
			if bytes.Contains(types, []byte(mime)) {
				get := t.get(mime)
				return runClipboardCmd(ctx, get[0], get[1:]...)
			}
		}
		return nil, nil
	}
	if missing == len(tools) {
		return nil, errNoClipboardTool
	}
	return nil, nil
}

func slashImage(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	paths := splitPastedPaths(arg, clipGOOS == "windows")
	if len(paths) == 0 {
		m.sysChat("usage: /image <path>   (or press Ctrl+V to paste an image; Alt+V on Windows)")
		return nil
	}
	m.ta.Reset()
	return m.attachFilesCmd(paths)
}
