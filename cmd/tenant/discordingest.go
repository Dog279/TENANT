package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/discord"
)

var allowedAttachmentExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".heic": true,
	".pdf": true, ".csv": true, ".txt": true, ".mp4": true,
}

const (
	maxAttachmentBytes = 100 << 20

	maxAttachmentsPerMsg = 10

	attachmentIngestTimeout = 90 * time.Second

	relayInboxRetention = 30 * 24 * time.Hour

	relayInboxDirName = "relay-inbox"

	relayInboxDay = "2006-01-02"
)

type savedAttachment struct {
	Path        string
	ContentType string
	Size        int64
}

type attachmentIngestor struct {
	dir       string
	client    *http.Client
	anyHost   bool
	sweepOnce sync.Once
	keep      func() time.Duration
	max       int64
	fetch     func(ctx context.Context, a discord.Attachment, w io.Writer, max int64) (int64, error)
	failEv    *event.Def
}

func (ai *attachmentIngestor) limit() int64 {
	if ai == nil || ai.max <= 0 {
		return maxAttachmentBytes
	}
	return ai.max
}

func newAttachmentIngestor(dataDir string) *attachmentIngestor {
	return &attachmentIngestor{
		dir:    filepath.Join(dataDir, relayInboxDirName),
		client: &http.Client{},
	}
}

func (ai *attachmentIngestor) Ingest(ctx context.Context, atts []discord.Attachment) (saved []savedAttachment, rejected []string) {
	ai.sweepOnce.Do(func() { go ai.sweep() })
	if len(atts) > maxAttachmentsPerMsg {
		atts = atts[:maxAttachmentsPerMsg]
	}
	for _, a := range atts {
		if reason := ai.acceptable(a); reason != "" {
			rejected = append(rejected, fmt.Sprintf("%s — %s", displayFilename(a.Filename), reason))
			continue
		}
		sa, err := ai.download(ctx, a)
		if err != nil {
			failEv := ai.failEv
			if failEv == nil {
				failEv = discord.AttachmentFailed
			}
			failEv.Log(ctx, "file", a.Filename, "err", err)
			rejected = append(rejected, fmt.Sprintf("%s — download failed", displayFilename(a.Filename)))
			continue
		}
		saved = append(saved, sa)
	}
	return saved, rejected
}

func (ai *attachmentIngestor) acceptable(a discord.Attachment) string {
	ext := strings.ToLower(filepath.Ext(a.Filename))
	if !allowedAttachmentExts[ext] {
		return "file type not allowed (png/jpg/heic/pdf/csv/txt/mp4)"
	}
	if a.Size <= 0 {
		return "empty file"
	}
	if a.Size > ai.limit() {
		return fmt.Sprintf("too large (max %d MB)", ai.limit()>>20)
	}
	if !ai.anyHost && ai.fetch == nil {
		u, err := url.Parse(a.URL)
		if err != nil || u.Scheme != "https" || !isDiscordCDNHost(u.Host) {
			return "unexpected download host"
		}
	}
	return ""
}

func isDiscordCDNHost(host string) bool {
	host = strings.ToLower(host)
	return host == "cdn.discordapp.com" || host == "media.discordapp.net" ||
		strings.HasSuffix(host, ".discordapp.com") || strings.HasSuffix(host, ".discordapp.net")
}

func (ai *attachmentIngestor) download(ctx context.Context, a discord.Attachment) (savedAttachment, error) {
	if ai.fetch != nil {
		return ai.save(a, func(w io.Writer) (int64, error) { return ai.fetch(ctx, a, w, ai.limit()) })
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return savedAttachment{}, err
	}
	resp, err := ai.client.Do(req)
	if err != nil {
		return savedAttachment{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return savedAttachment{}, fmt.Errorf("cdn status %d", resp.StatusCode)
	}
	return ai.save(a, func(w io.Writer) (int64, error) {
		return io.Copy(w, io.LimitReader(resp.Body, ai.limit()+1))
	})
}

func (ai *attachmentIngestor) save(a discord.Attachment, fill func(io.Writer) (int64, error)) (savedAttachment, error) {
	dayDir := filepath.Join(ai.dir, time.Now().Format(relayInboxDay))
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		return savedAttachment{}, err
	}
	dest := uniquePath(dayDir, sanitizeAttachmentName(a.Filename))
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return savedAttachment{}, err
	}
	n, err := fill(f)
	if err == nil {
		err = fsperm.Flush(f)
	}
	cerr := f.Close()
	if err != nil || cerr != nil {
		_ = os.Remove(tmp)
		if err == nil {
			err = cerr
		}
		return savedAttachment{}, err
	}
	if n > ai.limit() {
		_ = os.Remove(tmp)
		return savedAttachment{}, fmt.Errorf("body exceeds %d bytes", ai.limit())
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return savedAttachment{}, err
	}
	return savedAttachment{Path: dest, ContentType: a.ContentType, Size: n}, nil
}

func sanitizeAttachmentName(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "attachment"
	}
	return out
}

func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		p = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
	}
}

func (ai *attachmentIngestor) sweep() {
	keep := relayInboxRetention
	if ai.keep != nil {
		keep = ai.keep()
	}
	if keep <= 0 {
		return
	}
	cutoff := time.Now().Add(-keep)
	days, err := os.ReadDir(ai.dir)
	if err != nil {
		if !os.IsNotExist(err) {
			discord.InboxSweepIncomplete.Log(context.Background(), "dir", ai.dir, "err", err)
		}
		return
	}
	var failed int
	var firstErr error
	fail := func(err error) {
		failed++
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, d := range days {
		if !d.IsDir() {
			continue
		}
		dayPath := filepath.Join(ai.dir, d.Name())
		files, err := os.ReadDir(dayPath)
		if err != nil {
			fail(err)
			continue
		}
		remaining := len(files)
		for _, f := range files {
			info, err := f.Info()
			if err != nil || info.IsDir() {
				continue
			}
			if info.ModTime().Before(cutoff) {
				if err := os.Remove(filepath.Join(dayPath, f.Name())); err != nil {
					fail(err)
				} else {
					remaining--
				}
			}
		}
		if remaining == 0 && d.Name() < time.Now().AddDate(0, 0, -1).Format(relayInboxDay) {
			if err := os.Remove(dayPath); err != nil {
				fail(err)
			}
		}
	}
	if failed > 0 {
		discord.InboxSweepIncomplete.Log(context.Background(), "dir", ai.dir, "failures", failed, "err", firstErr)
	}
}

func displayFilename(name string) string {
	name = sanitizeAttachmentName(name)
	if len(name) > 48 {
		name = name[:45] + "..."
	}
	return name
}

func attachmentManifest(saved []savedAttachment, rejected []string) string {
	if len(saved) == 0 && len(rejected) == 0 {
		return ""
	}
	var b strings.Builder
	if len(saved) > 0 {
		b.WriteString("[files received via Discord — saved on the host]\n")
		for _, s := range saved {
			ct := s.ContentType
			if ct == "" {
				ct = "unknown type"
			}
			fmt.Fprintf(&b, "- %s (%s, %s)\n", s.Path, ct, humanBytes(s.Size))
		}
	}
	if len(rejected) > 0 {
		fmt.Fprintf(&b, "(not saved: %s)", strings.Join(rejected, "; "))
	}
	return strings.TrimSpace(b.String())
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
