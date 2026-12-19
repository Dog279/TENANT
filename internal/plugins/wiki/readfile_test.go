package wiki_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadFileStaysInTheWikiAndAsksTheCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	ix, root, _ := mkIndex(t)
	outside := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(outside, []byte("PRIVATE KEY MATERIAL"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "leak.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "away")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "milk.md"), []byte("milk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data.csv"), []byte("a,b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("milk.md", filepath.Join(root, "alias.md")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"leak.md", "away/id_rsa"} {
		if body, err := ix.ReadFile(rel); err == nil || strings.Contains(body, "PRIVATE") {
			t.Errorf("%s leads out of the wiki and must be refused: %q %v", rel, body, err)
		}
	}
	for rel, want := range map[string]string{"milk.md": "milk", "data.csv": "a,b", "alias.md": "milk"} {
		if body, err := ix.ReadFile(rel); err != nil || body != want {
			t.Errorf("%s must stay readable: %q %v", rel, body, err)
		}
	}
	var asked string
	ix.SetReadCheck(func(p string, opened fs.FileInfo) error {
		asked = p
		return errors.New("refused: holds secrets")
	})
	if body, err := ix.ReadFile("milk.md"); err == nil || body != "" || !strings.Contains(err.Error(), "holds secrets") {
		t.Errorf("the check refused, the read must too: %q %v", body, err)
	}
	if want, _ := filepath.EvalSymlinks(filepath.Join(root, "milk.md")); asked != want {
		t.Errorf("the check was asked about %q, want the resolved %q", asked, want)
	}
}

func TestReadFileChecksTheOpenedFileToo(t *testing.T) {
	ix, root, _ := mkIndex(t)
	if err := os.WriteFile(filepath.Join(root, "milk.md"), []byte("milk"), 0o644); err != nil {
		t.Fatal(err)
	}
	var paths, opened int
	ix.SetReadCheck(func(p string, info fs.FileInfo) error {
		if info == nil {
			paths++
			return nil
		}
		opened++
		return errors.New("refused: holds secrets")
	})
	if body, err := ix.ReadFile("milk.md"); err == nil || body != "" {
		t.Errorf("the check refused the opened file, the read must fail: %q %v", body, err)
	}
	if paths != 1 || opened != 1 {
		t.Errorf("the check ran %d time(s) on the path and %d on the opened file, want 1 and 1", paths, opened)
	}
}

func TestReadFileErrorsNameOnlyTheWikiPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	ix, root, _ := mkIndex(t)
	hidden := filepath.Join(t.TempDir(), "elsewhere", "probe-target.txt")
	if err := os.Symlink(hidden, filepath.Join(root, "dangling.md")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"dangling.md", "missing.md"} {
		_, err := ix.ReadFile(rel)
		if err == nil || strings.Contains(err.Error(), "probe-target") || strings.Contains(err.Error(), "elsewhere") || strings.Contains(err.Error(), root) {
			t.Errorf("%s: the error must name only the wiki path: %v", rel, err)
		}
	}
}

func TestRefusedNotesAreNotSharedOrIndexed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	ix, root, _ := mkIndex(t)
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(private, "secret.md")
	if err := os.WriteFile(secret, []byte("# Key\nSECRETVALUE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "leak.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "milk.md"), []byte("# Milk\nmilk body"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(secret)
	if _, _, err := ix.Reindex(context.Background()); err != nil {
		t.Fatal(err)
	}
	ix.SetReadCheck(func(p string, info fs.FileInfo) error {
		if r, _ := filepath.EvalSymlinks(p); r == resolved {
			return errors.New("refused: holds secrets")
		}
		return nil
	})
	if body, err := ix.ReadSharedNote("leak.md"); err == nil || strings.Contains(body, "SECRETVALUE") {
		t.Errorf("a note indexed before the check was set must still be refused to a peer: %q %v", body, err)
	}
	ix.SetReadCheck(func(p string, info fs.FileInfo) error {
		if r, _ := filepath.EvalSymlinks(p); r == resolved {
			return errors.New("refused: holds secrets")
		}
		return nil
	})
	if _, _, err := ix.Reindex(context.Background()); err != nil {
		t.Fatalf("a refused note must not fail the reindex: %v", err)
	}
	for _, f := range ix.List() {
		if f == "leak.md" || f == "private/secret.md" {
			t.Errorf("a refused note was indexed: %s", f)
		}
	}
	hits, _ := ix.Search(context.Background(), "SECRETVALUE", 5)
	for _, h := range hits {
		if strings.Contains(h.Snippet, "SECRETVALUE") {
			t.Errorf("a refused note reached search: %q", h.Snippet)
		}
	}
	for _, rel := range []string{"leak.md", "private/secret.md"} {
		if body, err := ix.ReadSharedNote(rel); err == nil || strings.Contains(body, "SECRETVALUE") {
			t.Errorf("a peer read of %s must be refused: %q %v", rel, body, err)
		}
	}
	if body, err := ix.ReadSharedNote("milk.md"); err != nil || !strings.Contains(body, "milk body") {
		t.Errorf("an ordinary note must still be shared: %q %v", body, err)
	}
}
