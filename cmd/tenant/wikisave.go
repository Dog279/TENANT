package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tenant/internal/model"
	"tenant/internal/plugins/wiki"
)

type wikiSaveDispatcher struct {
	root    string
	ix      *wiki.Index
	confirm func(context.Context, string, string) bool
	check   func(path string, opened fs.FileInfo) error
}

func newWikiSaveDispatcher(wikiDir string, ix *wiki.Index, confirm func(context.Context, string, string) bool, check func(string, fs.FileInfo) error) *wikiSaveDispatcher {
	abs, err := filepath.Abs(wikiDir)
	if err != nil {
		abs = wikiDir
	}
	return &wikiSaveDispatcher{root: abs, ix: ix, confirm: confirm, check: check}
}

func (d *wikiSaveDispatcher) where() string {
	if d.root == "" {
		return ""
	}
	return " The wiki root is " + d.root + "."
}

func (d *wikiSaveDispatcher) Tools() []model.ToolSpec {
	return []model.ToolSpec{{
		Name:        "wiki_save",
		Description: "Save/ingest a note into your LOCAL wiki: writes <file> with <content> and reindexes so it's searchable offline. Use to PERMANENTLY keep a peer's note you fetched (peers are otherwise read-on-demand), or to save research. Non-clobbering unless overwrite=true. Gated — writes only when you approve." + d.where(),
		Parameters:  json.RawMessage(`{"type":"object","properties":{"file":{"type":"string","description":"note path relative to the wiki root, e.g. milk.md"},"content":{"type":"string","description":"full markdown body to write"},"overwrite":{"type":"boolean","description":"replace an existing note (default false)"}},"required":["file","content"]}`),
		Gated:       true,
	}}
}

func (d *wikiSaveDispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name != "wiki_save" {
		return "unknown tool: " + call.Name, true, nil
	}
	var a struct {
		File      string `json:"file"`
		Content   string `json:"content"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	rel := strings.TrimSpace(a.File)
	if rel == "" {
		return "file is required", true, nil
	}
	if strings.TrimSpace(a.Content) == "" {
		return "content is required", true, nil
	}
	if !isNoteExt(rel) {
		rel += ".md"
	}
	full, err := d.safePath(rel)
	if err != nil {
		return err.Error(), true, nil
	}

	exists, err := d.vetTarget(rel, full)
	if err != nil {
		return err.Error(), true, nil
	}
	if exists && !a.Overwrite {
		return fmt.Sprintf("note %q already exists — pass overwrite=true to replace it", rel), true, nil
	}

	if d.confirm != nil {
		detail := "write " + rel + " to your local wiki"
		if exists {
			detail = "OVERWRITE existing note " + rel + " in your local wiki"
		}
		if !d.confirm(ctx, "wiki_save", detail) {
			return "wiki_save denied — nothing written", true, nil
		}
	}

	if err := d.write(rel, full, a.Content, exists); err != nil {
		return err.Error(), true, nil
	}

	verb := "saved"
	if exists {
		verb = "overwrote"
	}
	if d.ix != nil {
		if files, _, rerr := d.ix.Reindex(ctx); rerr == nil {
			return fmt.Sprintf("✓ %s %s (%d notes indexed) — now searchable locally", verb, rel, files), false, nil
		}
	}
	return fmt.Sprintf("✓ %s %s (reindex pending)", verb, rel), false, nil
}

func (d *wikiSaveDispatcher) vetTarget(rel, full string) (exists bool, err error) {
	if fi, lerr := os.Lstat(full); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return false, fmt.Errorf("note %q is a symlink — refusing to write through it", rel)
		}
		if !fi.Mode().IsRegular() {
			return false, fmt.Errorf("%q is not a file — nothing written", rel)
		}
		exists = true
	}
	return exists, d.vetPath(rel, full)
}

func (d *wikiSaveDispatcher) vetPath(rel, full string) error {
	if err := d.parentContained(full); err != nil {
		return err
	}
	if d.refused(full, nil) {
		return errors.New(wikiSaveRefused(rel))
	}
	return nil
}

func (d *wikiSaveDispatcher) refused(path string, opened fs.FileInfo) bool {
	return d.check != nil && d.check(path, opened) != nil
}

func wikiSaveRefused(rel string) string {
	return fmt.Sprintf("wiki_save: %q is refused: it is on the file tools' deny or protected list, or holds secrets or is a database Tenant keeps open", rel)
}

func (d *wikiSaveDispatcher) write(rel, full, content string, exists bool) error {
	name, err := filepath.Rel(d.root, full)
	if err != nil {
		return fmt.Errorf("wiki_save: target escapes the wiki root")
	}
	if err := d.vetPath(rel, full); err != nil {
		return err
	}
	if err := os.MkdirAll(d.root, 0o755); err != nil {
		return fmt.Errorf("save failed: could not create the wiki directory")
	}
	root, err := os.OpenRoot(d.root)
	if err != nil {
		return fmt.Errorf("save failed: could not open the wiki directory")
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("save failed: could not create the target directory inside the wiki root")
	}
	if err := d.vetPath(rel, full); err != nil {
		return err
	}
	flag := os.O_WRONLY
	if !exists {
		flag |= os.O_CREATE | os.O_EXCL
	}
	f, err := root.OpenFile(name, flag, 0o644)
	if err != nil {
		return fmt.Errorf("save failed: could not write the note")
	}
	return d.fill(root, f, rel, name, content, exists)
}

func (d *wikiSaveDispatcher) fill(root *os.Root, f *os.File, rel, name, content string, exists bool) error {
	made, serr := f.Stat()
	err := d.vetOpened(root, f, rel, name, exists)
	if err == nil && (f.Truncate(0) != nil || writeAll(f, content) != nil) {
		err = fmt.Errorf("save failed: could not write the note")
	}
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("save failed: could not write the note")
	}
	if err != nil && !exists && serr == nil {
		if named, lerr := root.Lstat(name); lerr == nil && os.SameFile(named, made) {
			_ = root.Remove(name)
		}
	}
	return err
}

func writeAll(f *os.File, content string) error {
	_, err := f.WriteString(content)
	return err
}

func (d *wikiSaveDispatcher) vetOpened(root *os.Root, f *os.File, rel, name string, exists bool) error {
	opened, err := f.Stat()
	if err != nil {
		return fmt.Errorf("save failed: could not write the note")
	}
	named, err := root.Lstat(name)
	if err != nil || !named.Mode().IsRegular() || !os.SameFile(named, opened) {
		return fmt.Errorf("note %q was replaced by a link while it was being saved — nothing written", rel)
	}
	full := filepath.Join(d.root, name)
	if err := d.vetPath(rel, full); err != nil {
		return err
	}
	if d.refused(full, opened) {
		return errors.New(wikiSaveRefused(rel))
	}
	if !exists {
		return nil
	}
	n, err := linkCount(f)
	return onlyName(rel, n, err)
}

func onlyName(rel string, names uint64, err error) error {
	if err != nil {
		return fmt.Errorf("could not check that note %q has no other name on the disk (%w) — nothing written", rel, err)
	}
	if names > 1 {
		return fmt.Errorf("note %q is one file under several names (a hard link), and overwriting it would change them all — nothing written", rel)
	}
	return nil
}

func (d *wikiSaveDispatcher) safePath(rel string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", fmt.Errorf("wiki_save: %q is outside the wiki", rel)
	}
	full := filepath.Join(d.root, clean)
	if r, rerr := filepath.Rel(d.root, full); rerr != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("wiki_save: %q escapes the wiki root", rel)
	}
	return full, nil
}

func (d *wikiSaveDispatcher) parentContained(full string) error {
	rel, err := filepath.Rel(d.root, filepath.Dir(full))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("wiki_save: target escapes the wiki root")
	}
	at := d.root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		at = filepath.Join(at, part)
		fi, lerr := os.Lstat(at)
		if errors.Is(lerr, fs.ErrNotExist) {
			return nil
		}
		if lerr != nil {
			return fmt.Errorf("wiki_save: target directory unresolved")
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !fi.IsDir() {
			return fmt.Errorf("wiki_save: target escapes the wiki root")
		}
	}
	return nil
}

func isNoteExt(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".md") || strings.HasSuffix(n, ".markdown") || strings.HasSuffix(n, ".txt")
}
