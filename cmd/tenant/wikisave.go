package main

import (
	"context"
	"encoding/json"
	"fmt"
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
}

func newWikiSaveDispatcher(wikiDir string, ix *wiki.Index, confirm func(context.Context, string, string) bool) *wikiSaveDispatcher {
	abs, err := filepath.Abs(wikiDir)
	if err != nil {
		abs = wikiDir
	}
	return &wikiSaveDispatcher{root: abs, ix: ix, confirm: confirm}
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

	exists := false
	if fi, lerr := os.Lstat(full); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Sprintf("note %q is a symlink — refusing to write through it", rel), true, nil
		}
		exists = true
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

	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "save failed: could not create the target directory", true, nil
	}
	if err := d.parentContained(full); err != nil {
		return err.Error(), true, nil
	}
	if err := os.WriteFile(full, []byte(a.Content), 0o644); err != nil {
		return "save failed: could not write the note", true, nil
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
