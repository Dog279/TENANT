package wiki_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadSharedNote_EgressSafety(t *testing.T) {
	ix, root, _ := mkIndex(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(root, "milk.md"), []byte("# Milk\nfull body text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.env"), []byte("API_KEY=topsecret"), 0o644); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	secret := filepath.Join(outside, "id_rsa")
	if err := os.WriteFile(secret, []byte("PRIVATE KEY MATERIAL"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinks := runtime.GOOS != "windows"
	if symlinks {
		if err := os.Symlink(secret, filepath.Join(root, "leak.md")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}

	if _, _, err := ix.Reindex(ctx); err != nil {
		t.Fatalf("reindex: %v", err)
	}

	body, err := ix.ReadSharedNote("milk.md")
	if err != nil || !strings.Contains(body, "full body text") {
		t.Errorf("indexed note should read: body=%q err=%v", body, err)
	}

	if _, err := ix.ReadSharedNote("secret.env"); err == nil {
		t.Error("non-note file in the wiki dir must be refused")
	}

	if _, err := ix.ReadSharedNote("../../etc/passwd"); err == nil {
		t.Error("path traversal must be refused")
	} else if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "/etc/") {
		t.Errorf("error must not leak filesystem paths: %v", err)
	}

	if symlinks {
		out, err := ix.ReadSharedNote("leak.md")
		if err == nil || strings.Contains(out, "PRIVATE KEY") {
			t.Errorf("symlink escaping the wiki root must be refused; got out=%q err=%v", out, err)
		}
	}
}

func TestReindex_DropsEscapingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require admin on Windows")
	}
	ix, root, _ := mkIndex(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(root, "real.md"), []byte("# Real\nreal note"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real.md"), filepath.Join(root, "inlink.md")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("# Secret\nLEAKED"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, "leak.md")); err != nil {
		t.Fatal(err)
	}

	if _, _, err := ix.Reindex(ctx); err != nil {
		t.Fatalf("reindex: %v", err)
	}

	got := map[string]bool{}
	for _, f := range ix.List() {
		got[f] = true
	}
	if !got["real.md"] {
		t.Error("real note should be indexed")
	}
	if !got["inlink.md"] {
		t.Error("in-root symlink should stay indexed (additive)")
	}
	if got["leak.md"] {
		t.Error("escaping symlink must NOT be indexed (egress at the indexer)")
	}
	hits, _ := ix.Search(ctx, "LEAKED", 5)
	for _, h := range hits {
		if strings.Contains(h.Snippet, "LEAKED") {
			t.Errorf("escaping symlink's content leaked via search: %q", h.Snippet)
		}
	}
}
