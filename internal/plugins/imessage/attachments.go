package imessage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Attachment struct {
	GUID string
	Path string
	MIME string
	Name string
}

func (a Attachment) IsImage() bool {
	if strings.HasPrefix(strings.ToLower(a.MIME), "image/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(firstNonEmptyStr(a.Name, a.Path))) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif":
		return true
	}
	return false
}

var ErrAttachmentMissing = errors.New("not downloaded to this host yet")

const maxAttachmentRead = 20 << 20

func (r *chatReader) attachmentsFor(ctx context.Context, rowIDs []int64) map[int64][]Attachment {
	if len(rowIDs) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(rowIDs)), ",")
	args := make([]any, len(rowIDs))
	for i, id := range rowIDs {
		args[i] = id
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT maj.message_id, a.guid, a.filename, a.mime_type, a.transfer_name
  FROM message_attachment_join maj
  JOIN attachment a ON a.ROWID = maj.attachment_id
 WHERE maj.message_id IN (`+ph+`)
 ORDER BY maj.message_id, a.ROWID`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[int64][]Attachment{}
	home, _ := os.UserHomeDir()
	for rows.Next() {
		var (
			id                       int64
			guid                     string
			filename, mime, transfer sql.NullString
		)
		if rows.Scan(&id, &guid, &filename, &mime, &transfer) != nil {
			continue
		}
		p := filename.String
		if strings.HasPrefix(p, "~/") && home != "" {
			p = filepath.Join(home, p[2:])
		}
		out[id] = append(out[id], Attachment{GUID: guid, Path: p, MIME: mime.String, Name: firstNonEmptyStr(transfer.String, filepath.Base(p))})
	}
	return out
}

func (r *chatReader) AttachmentBytes(_ context.Context, a Attachment) ([]byte, error) {
	if a.Path == "" {
		return nil, ErrAttachmentMissing
	}
	fi, err := os.Lstat(a.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrAttachmentMissing
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	f, err := os.Open(a.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if ofi, err := f.Stat(); err != nil || !os.SameFile(fi, ofi) {
		return nil, fmt.Errorf("the file changed while it was opened")
	}
	return readCapped(f)
}

func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxAttachmentRead+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAttachmentRead {
		return nil, fmt.Errorf("over %d MB", maxAttachmentRead>>20)
	}
	return data, nil
}

func (s *Service) AttachmentBytes(ctx context.Context, a Attachment) ([]byte, error) {
	if a.GUID == "" {
		return nil, ErrAttachmentMissing
	}
	q := url.Values{}
	q.Set("password", s.a.password)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.a.base+"/api/v1/attachment/"+url.PathEscape(a.GUID)+"/download?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("imessage: attachment: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &apiError{Status: resp.StatusCode, Msg: "attachment download failed"}
	}
	return readCapped(resp.Body)
}

func (w *Watcher) AttachmentBytes(ctx context.Context, a Attachment) ([]byte, error) {
	if ar, ok := w.src.(interface {
		AttachmentBytes(context.Context, Attachment) ([]byte, error)
	}); ok {
		return ar.AttachmentBytes(ctx, a)
	}
	return nil, errors.New("this message source can't read attachments")
}

func firstNonEmptyStr(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
