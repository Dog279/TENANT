package docrender

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var errTooLarge = errors.New("too large")

type limits struct {
	file  int64
	entry int64
	total int64
	rows  int
}

const partUnread = "part of the file was too large to read"

func Render(path string, maxChars int) (text string, more int, note string, err error) {
	return render(path, maxChars, limits{file: 64 << 20, entry: 64 << 20, total: 256 << 20, rows: 200_000})
}

func render(path string, maxChars int, lim limits) (text string, more int, note string, err error) {
	var write func(*os.File, int64, *output, limits) error
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".xlsx", ".xlsm":
		write = writeWorkbook
	case ".docx":
		write = writeDocument
	case ".csv", ".tsv", ".md", ".txt", ".json", ".yaml", ".yml", ".py", ".html", ".xml", ".log":
		write = writePlain
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, "", fmt.Errorf("docrender: %w", err)
	}
	switch {
	case !info.Mode().IsRegular():
		return "", 0, "not rendered: not a regular file", nil
	case write == nil && ext == "":
		return "", 0, "not rendered: no file extension", nil
	case write == nil:
		return "", 0, "not rendered: " + ext, nil
	case info.Size() > lim.file:
		return "", 0, fmt.Sprintf("not rendered: %d bytes, larger than %d", info.Size(), lim.file), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, "", fmt.Errorf("docrender: %w", err)
	}
	defer f.Close()
	out := &output{keep: max(maxChars, 0), left: lim.total}
	if err := write(f, info.Size(), out, lim); err != nil {
		return "", 0, "not rendered: " + err.Error(), nil
	}
	if out.unread {
		note = partUnread
	}
	return out.b.String(), out.more, note, nil
}

func writePlain(f *os.File, _ int64, out *output, lim limits) error {
	data, err := io.ReadAll(io.LimitReader(f, lim.file))
	if err != nil {
		return err
	}
	return out.add(strings.ToValidUTF8(string(data), "\uFFFD"))
}

type output struct {
	b      strings.Builder
	keep   int
	more   int
	left   int64
	unread bool
}

func (o *output) add(s string) error {
	o.left -= int64(len(s))
	if o.left < 0 {
		return errTooLarge
	}
	text, more := Cut(s, o.keep)
	o.keep -= utf8.RuneCountInString(text)
	o.more += more
	o.b.WriteString(text)
	return nil
}

func (o *output) tooLarge(err error) error {
	if errors.Is(err, errTooLarge) {
		o.unread = true
		return nil
	}
	return err
}
