package userprofile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveReplacesAnExistingProfile(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{"## Identity\n- first", "## Identity\n- second"} {
		p := &Profile{AgentID: "main", Markdown: body}
		if err := p.Save(dir); err != nil {
			t.Fatalf("Save: %v", err)
		}
		b, err := os.ReadFile(Path(dir, "main"))
		if err != nil {
			t.Fatal(err)
		}
		if want := body + "\n"; string(b) != want {
			t.Errorf("the profile on disk is %q, want %q", b, want)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(m) != 0 {
		t.Errorf("temporary files left behind: %v", m)
	}
}
