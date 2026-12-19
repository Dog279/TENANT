package gsuite

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	drive "google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

type Drive struct{ svc *drive.Service }

const driveFileFields = "id,name,mimeType,modifiedTime,size,webViewLink,owners(emailAddress,displayName)"

const driveFolderMime = "application/vnd.google-apps.folder"

const driveReadCap = 64 * 1024

type File struct {
	ID, Name, MimeType, WebViewLink string
	Modified                        time.Time
	Size                            int64
	Owner                           string
}

type FileContent struct {
	File
	Body      string
	Truncated bool
}

func (d *Drive) Search(ctx context.Context, query string, max int) ([]File, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("gsuite: drive search query required")
	}
	if len(q) > 1000 {
		return nil, fmt.Errorf("gsuite: drive search query too long (%d > 1000 chars)", len(q))
	}
	return d.list(ctx, q, max)
}

func (d *Drive) List(ctx context.Context, folderID string, max int) ([]File, error) {
	parent := "root"
	if id := strings.TrimSpace(folderID); id != "" {
		parent = strings.ReplaceAll(id, "'", `\'`)
	}
	q := fmt.Sprintf("'%s' in parents and trashed = false", parent)
	return d.list(ctx, q, max)
}

func (d *Drive) list(ctx context.Context, q string, max int) ([]File, error) {
	if max <= 0 {
		max = 10
	}
	if max > 25 {
		max = 25
	}
	resp, err := d.svc.Files.List().Q(q).PageSize(int64(max)).
		OrderBy("modifiedTime desc").
		Fields(googleapi.Field(fmt.Sprintf("files(%s)", driveFileFields))).
		Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := make([]File, 0, len(resp.Files))
	for _, f := range resp.Files {
		out = append(out, normalizeFile(f))
	}
	return out, nil
}

func (d *Drive) Read(ctx context.Context, id string) (*FileContent, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("gsuite: drive file id required")
	}
	df, err := d.svc.Files.Get(id).Fields(googleapi.Field(driveFileFields)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	fc := &FileContent{File: normalizeFile(df)}

	if exportMime, ok := googleExportMime(df.MimeType); ok {
		resp, err := d.svc.Files.Export(id, exportMime).Context(ctx).Download()
		if err != nil {
			return nil, err
		}
		fc.Body, fc.Truncated, err = readCapped(resp)
		if err != nil {
			return nil, err
		}
		return fc, nil
	}
	if isReadableTextMIME(df.MimeType) {
		resp, err := d.svc.Files.Get(id).Context(ctx).Download()
		if err != nil {
			return nil, err
		}
		fc.Body, fc.Truncated, err = readCapped(resp)
		if err != nil {
			return nil, err
		}
		return fc, nil
	}
	link := df.WebViewLink
	if link == "" {
		link = "(no link)"
	}
	fc.Body = fmt.Sprintf("[binary file: mimeType=%s, %d bytes — content not extracted in this MVP. "+
		"Open via %s, or ask the user to paste the relevant text.]",
		df.MimeType, fc.Size, link)
	return fc, nil
}

func (d *Drive) Create(ctx context.Context, name, mimeType, content, folderID string) (*File, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("gsuite: drive create needs a name")
	}
	meta := &drive.File{Name: name}
	if mimeType != "" {
		meta.MimeType = mimeType
	}
	if p := strings.TrimSpace(folderID); p != "" {
		meta.Parents = []string{p}
	}
	created, err := d.svc.Files.Create(meta).
		Media(strings.NewReader(content)).
		Fields(googleapi.Field(driveFileFields)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := normalizeFile(created)
	return &out, nil
}

func (d *Drive) Folder(ctx context.Context, name, parentID string) (*File, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("gsuite: drive folder needs a name")
	}
	meta := &drive.File{Name: name, MimeType: driveFolderMime}
	if p := strings.TrimSpace(parentID); p != "" {
		meta.Parents = []string{p}
	}
	created, err := d.svc.Files.Create(meta).
		Fields(googleapi.Field(driveFileFields)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := normalizeFile(created)
	return &out, nil
}

func (d *Drive) Update(ctx context.Context, id, newName string, content *string) (*File, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("gsuite: drive update needs a file id")
	}
	if newName == "" && content == nil {
		return nil, fmt.Errorf("gsuite: drive update needs a new name or new content")
	}
	meta := &drive.File{}
	if newName != "" {
		meta.Name = newName
	}
	call := d.svc.Files.Update(id, meta).Fields(googleapi.Field(driveFileFields))
	if content != nil {
		call = call.Media(strings.NewReader(*content))
	}
	updated, err := call.Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := normalizeFile(updated)
	return &out, nil
}

func (d *Drive) Trash(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("gsuite: drive trash needs a file id")
	}
	_, err := d.svc.Files.Update(id, &drive.File{
		Trashed:         true,
		ForceSendFields: []string{"Trashed"},
	}).Context(ctx).Do()
	return err
}

func readCapped(resp *http.Response) (string, bool, error) {
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(driveReadCap)+1))
	if err != nil {
		return "", false, err
	}
	truncated := len(b) > driveReadCap
	if truncated {
		b = b[:driveReadCap]
	}
	return string(b), truncated, nil
}

func googleExportMime(m string) (string, bool) {
	switch m {
	case "application/vnd.google-apps.document":
		return "text/plain", true
	case "application/vnd.google-apps.spreadsheet":
		return "text/csv", true
	case "application/vnd.google-apps.presentation":
		return "text/plain", true
	}
	return "", false
}

func isReadableTextMIME(m string) bool {
	if strings.HasPrefix(m, "text/") {
		return true
	}
	switch m {
	case "application/json",
		"application/xml",
		"application/x-yaml",
		"application/yaml",
		"application/javascript",
		"application/typescript",
		"application/sql",
		"application/x-sh",
		"application/x-shellscript":
		return true
	}
	return false
}

func normalizeFile(f *drive.File) File {
	if f == nil {
		return File{}
	}
	out := File{
		ID: f.Id, Name: f.Name, MimeType: f.MimeType, WebViewLink: f.WebViewLink,
		Size: f.Size,
	}
	if t, err := time.Parse(time.RFC3339, f.ModifiedTime); err == nil {
		out.Modified = t
	}
	if len(f.Owners) > 0 {
		out.Owner = f.Owners[0].EmailAddress
		if out.Owner == "" {
			out.Owner = f.Owners[0].DisplayName
		}
	}
	return out
}
