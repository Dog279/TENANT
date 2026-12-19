package wiki_test

import (
	"errors"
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
	ix.SetReadCheck(func(p string) error {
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
