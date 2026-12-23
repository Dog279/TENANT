package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/plugins/wiki"
)

type fakeWikiEmbedder struct{}

func (fakeWikiEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0, 0}
	}
	return out, nil
}

func newTestWiki(t *testing.T) (*wiki.Index, string) {
	t.Helper()
	root := t.TempDir()
	side := filepath.Join(t.TempDir(), "idx.json")
	ix, err := wiki.New(root, side, "fake/4", fakeWikiEmbedder{})
	if err != nil {
		t.Fatalf("wiki.New: %v", err)
	}
	return ix, root
}

func saveCall(t *testing.T, d *wikiSaveDispatcher, file, content string, overwrite bool) (string, bool, error) {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"file": file, "content": content, "overwrite": overwrite})
	return d.Dispatch(context.Background(), model.ToolCall{Name: "wiki_save", Arguments: args})
}

func TestWikiSave_WriteReindexAndGuards(t *testing.T) {
	ix, root := newTestWiki(t)
	var confirmed []string
	confirm := func(_ context.Context, action, detail string) bool {
		confirmed = append(confirmed, action+":"+detail)
		return true
	}
	d := newWikiSaveDispatcher(root, ix, confirm, nil)

	out, isErr, err := saveCall(t, d, "milk.md", "# Milk\nnutrient notes", false)
	if err != nil || isErr {
		t.Fatalf("save failed: %q isErr=%v err=%v", out, isErr, err)
	}
	if b, e := os.ReadFile(filepath.Join(root, "milk.md")); e != nil || !strings.Contains(string(b), "nutrient notes") {
		t.Errorf("note not written: %v", e)
	}
	indexed := false
	for _, f := range ix.List() {
		if f == "milk.md" {
			indexed = true
		}
	}
	if !indexed {
		t.Error("saved note should be reindexed (in List)")
	}
	if len(confirmed) != 1 {
		t.Errorf("save must be gated through confirm exactly once, got %d", len(confirmed))
	}

	out, isErr, _ = saveCall(t, d, "milk.md", "new body", false)
	if !isErr || !strings.Contains(out, "already exists") {
		t.Errorf("existing note should be refused without overwrite: %q", out)
	}

	if _, isErr, _ := saveCall(t, d, "milk.md", "replaced body", true); isErr {
		t.Error("overwrite=true should succeed")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "milk.md")); !strings.Contains(string(b), "replaced body") {
		t.Error("overwrite did not replace content")
	}

	if _, isErr, _ := saveCall(t, d, "soy", "soy notes", false); isErr {
		t.Error("save 'soy' should succeed")
	}
	if _, e := os.Stat(filepath.Join(root, "soy.md")); e != nil {
		t.Error("missing extension should default to soy.md")
	}

	out, isErr, _ = saveCall(t, d, "../escape.md", "x", false)
	if !isErr || !strings.Contains(out, "outside the wiki") {
		t.Errorf("traversal must be refused: %q", out)
	}
	if _, e := os.Stat(filepath.Join(filepath.Dir(root), "escape.md")); e == nil {
		t.Error("traversal WROTE outside the wiki root")
	}

	if out, isErr, _ := saveCall(t, d, "empty.md", "   ", false); !isErr || !strings.Contains(out, "content is required") {
		t.Errorf("empty content should be refused: %q", out)
	}
}

func TestWikiSave_RefusesFinalComponentSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require admin on Windows")
	}
	ix, root := newTestWiki(t)
	d := newWikiSaveDispatcher(root, ix, nil, nil)

	outside := t.TempDir()
	target := filepath.Join(outside, "pwned.md")
	if err := os.Symlink(target, filepath.Join(root, "evil.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	out, isErr, _ := saveCall(t, d, "evil.md", "owned", true)
	if !isErr || !strings.Contains(out, "symlink") {
		t.Errorf("writing through a symlink must be refused: %q", out)
	}
	if _, e := os.Stat(target); e == nil {
		t.Error("write escaped the wiki root through a final-component symlink")
	}
}

func mkJunction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

func TestWikiSave_RootBehindJunctionStillWrites(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("directory junctions are Windows-specific")
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "wiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	mkJunction(t, filepath.Join(base, "j"), real)
	root := filepath.Join(base, "j", "wiki")

	d := newWikiSaveDispatcher(root, nil, nil, nil)
	out, isErr, err := saveCall(t, d, "sub/note.md", "body", false)
	if err != nil || isErr {
		t.Fatalf("save under a junction-reached root must succeed: %q isErr=%v err=%v", out, isErr, err)
	}
	if _, e := os.Stat(filepath.Join(real, "wiki", "sub", "note.md")); e != nil {
		t.Errorf("note not written through the junction-reached root: %v", e)
	}
}

func TestWikiSave_RefusesJunctionSubdirEscape(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("directory junctions are Windows-specific")
	}
	ix, root := newTestWiki(t)
	outside := t.TempDir()
	mkJunction(t, filepath.Join(root, "evil"), outside)

	d := newWikiSaveDispatcher(root, ix, nil, nil)
	out, isErr, _ := saveCall(t, d, "evil/pwn.md", "owned", true)
	if !isErr || !strings.Contains(out, "wiki root") {
		t.Errorf("write through an in-root junction must be refused: %q", out)
	}
	if _, e := os.Stat(filepath.Join(outside, "pwn.md")); e == nil {
		t.Error("write escaped the wiki root through an in-root junction")
	}
}

func TestWikiSave_DenialBlocksWrite(t *testing.T) {
	ix, root := newTestWiki(t)
	d := newWikiSaveDispatcher(root, ix, func(context.Context, string, string) bool { return false }, nil)

	out, isErr, _ := saveCall(t, d, "secret.md", "x", false)
	if !isErr || !strings.Contains(out, "denied") {
		t.Errorf("a denied save should report denial: %q", out)
	}
	if _, e := os.Stat(filepath.Join(root, "secret.md")); e == nil {
		t.Error("a denied save MUST NOT write the file")
	}
}

func TestWikiSave_HeadlessNoBrokerStillWrites(t *testing.T) {
	ix, root := newTestWiki(t)
	d := newWikiSaveDispatcher(root, ix, nil, nil)

	if _, isErr, err := saveCall(t, d, "note.md", "body", false); err != nil || isErr {
		t.Fatalf("headless save should proceed (operator-launched): isErr=%v err=%v", isErr, err)
	}
	if _, e := os.Stat(filepath.Join(root, "note.md")); e != nil {
		t.Error("headless save should write the note")
	}
}

func treeOf(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(p)
		if e.Type().IsRegular() {
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			b.WriteString("=" + string(body))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWikiSave_PlantedFolderLinkCreatesNothingOutside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "away")); err != nil {
		t.Fatal(err)
	}
	asked := 0
	d := newWikiSaveDispatcher(root, nil, func(context.Context, string, string) bool { asked++; return true }, nil)
	before := treeOf(t, outside)
	for _, file := range []string{"away/pwn.md", "away/new/deep/pwn.md"} {
		out, isErr, _ := saveCall(t, d, file, "owned", false)
		if !isErr || !strings.Contains(out, "wiki root") {
			t.Errorf("%s must be refused: %q", file, out)
		}
	}
	if after := treeOf(t, outside); after != before {
		t.Errorf("wiki_save reached outside the wiki:\n%s", after)
	}
	if asked != 0 {
		t.Errorf("a save that is always refused asked for approval %d time(s)", asked)
	}
}

func TestWikiSave_LinkPlantedDuringApproval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, file string
		overwrite  bool
		plant      func(t *testing.T, root, outside string)
	}{
		{"folder", "sub/deep/note.md", false, func(t *testing.T, root, outside string) { link(t, outside, filepath.Join(root, "sub")) }},
		{"existing note", "note.md", true, func(t *testing.T, root, outside string) {
			link(t, filepath.Join(outside, "victim.md"), filepath.Join(root, "note.md"))
		}},
		{"existing note, to another note", "note.md", true, func(t *testing.T, root, _ string) { link(t, "other.md", filepath.Join(root, "note.md")) }},
		{"new note, to another note", "fresh.md", false, func(t *testing.T, root, _ string) { link(t, "other.md", filepath.Join(root, "fresh.md")) }},
		{"new note, to nothing", "fresh.md", false, func(t *testing.T, root, _ string) { link(t, "absent.md", filepath.Join(root, "fresh.md")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			for _, p := range []string{filepath.Join(outside, "victim.md"), filepath.Join(root, "note.md"), filepath.Join(root, "other.md")} {
				if err := os.WriteFile(p, []byte("original"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := treeOf(t, outside)
			d := newWikiSaveDispatcher(root, nil, func(context.Context, string, string) bool {
				tc.plant(t, root, outside)
				return true
			}, nil)
			if out, isErr, _ := saveCall(t, d, tc.file, "owned", tc.overwrite); !isErr {
				t.Errorf("the save must fail: %q", out)
			}
			if after := treeOf(t, outside); after != before {
				t.Errorf("wrote outside the wiki:\n%s", after)
			}
			if b, _ := os.ReadFile(filepath.Join(root, "other.md")); string(b) != "original" {
				t.Errorf("wrote through the link to another note: %q", b)
			}
			if _, err := os.Lstat(filepath.Join(root, "absent.md")); err == nil {
				t.Error("created the file a dangling link names")
			}
		})
	}
}

func TestWikiSave_OrdinarySaves(t *testing.T) {
	root := filepath.Join(t.TempDir(), "wiki")
	d := newWikiSaveDispatcher(root, nil, nil, func(string, fs.FileInfo) error { return nil })
	for _, tc := range []struct {
		file, body string
		overwrite  bool
	}{{"new.md", "a long first body", false}, {"a/b/c.md", "deep", false}, {"new.md", "short", true}} {
		if out, isErr, err := saveCall(t, d, tc.file, tc.body, tc.overwrite); err != nil || isErr {
			t.Fatalf("save %s: %q %v", tc.file, out, err)
		}
		if b, err := os.ReadFile(filepath.Join(root, tc.file)); err != nil || string(b) != tc.body {
			t.Errorf("%s holds %q (%v), want %q", tc.file, b, err, tc.body)
		}
	}
}

func TestWikiSave_FolderSwappedForALinkIntoAListedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	for _, overwrite := range []bool{false, true} {
		for at := 1; at <= 5; at++ {
			root := t.TempDir()
			listed := filepath.Join(root, "mcp")
			for _, dir := range []string{filepath.Join(listed, "deep", "er"), filepath.Join(root, "sub", "deep", "er")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "held.md"), []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := treeOf(t, listed)
			check, calls := fileToolSaveCheck(osys.Roots{Secret: []string{listed}}), 0
			d := newWikiSaveDispatcher(root, nil, nil, func(p string, opened fs.FileInfo) error {
				err := check(p, opened)
				if calls++; calls == at {
					if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink("mcp", filepath.Join(root, "sub")); err != nil {
						t.Fatal(err)
					}
				}
				return err
			})
			file := "sub/deep/er/new.md"
			if overwrite {
				file = "sub/deep/er/held.md"
			} else if at == 1 {
				file = "sub/deep/newfolder/new.md"
			}
			out, isErr, _ := saveCall(t, d, file, "owned", overwrite)
			if at < 4 && !isErr {
				t.Errorf("swapped at check %d, overwrite %v: the save must be refused: %q", at, overwrite, out)
			}
			if calls < 5 && at >= 4 {
				t.Errorf("only %d checks were made", calls)
			}
			if after := treeOf(t, listed); after != before {
				t.Errorf("swapped at check %d, overwrite %v: the listed folder changed:\n%s", at, overwrite, after)
			}
		}
	}
}

func TestWikiSave_AnotherSpellingOfAListedFolder(t *testing.T) {
	root := t.TempDir()
	for name, spelled := range map[string]string{"profiles": "pro\ufb01les", "Private": "private"} {
		listed := filepath.Join(root, name)
		if err := os.MkdirAll(listed, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, spelled)); err != nil {
			t.Logf("this file system keeps %q and %q apart", name, spelled)
			continue
		}
		for list, roots := range map[string]osys.Roots{"secret": {Secret: []string{listed}}, "protected": {Protect: []string{listed}}, "denied": {Deny: []string{listed}}} {
			d := newWikiSaveDispatcher(root, nil, nil, fileToolSaveCheck(roots))
			for _, file := range []string{spelled + "/deep/a.md", spelled + "/b.md"} {
				if out, isErr, _ := saveCall(t, d, file, "owned", false); !isErr || !strings.Contains(out, "is refused") {
					t.Errorf("%s: %s must be refused: %q", list, file, out)
				}
			}
		}
		if left, err := os.ReadDir(listed); err != nil || len(left) != 0 {
			t.Errorf("a refusal left %v in %s (%v)", left, name, err)
		}
	}
}

func TestWikiSave_RefusesToOverwriteAHardLink(t *testing.T) {
	root, other := t.TempDir(), filepath.Join(t.TempDir(), "elsewhere.txt")
	if err := os.WriteFile(other, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(root, "note.md")); err != nil {
		t.Skipf("hard links unavailable here: %v", err)
	}
	d := newWikiSaveDispatcher(root, nil, nil, nil)
	if out, isErr, _ := saveCall(t, d, "note.md", "owned", true); !isErr || !strings.Contains(out, "hard link") {
		t.Errorf("overwriting a hard link must be refused: %q", out)
	}
	if b, _ := os.ReadFile(other); string(b) != "original" {
		t.Errorf("the file outside the wiki was changed: %q", b)
	}
}

func TestWikiSave_AFailedLinkCountIsRefusedWithItsReason(t *testing.T) {
	if err := onlyName("note.md", 0, errors.New("no such call")); err == nil || strings.Contains(err.Error(), "hard link") || !strings.Contains(err.Error(), "no such call") {
		t.Errorf("a failed link count: %v", err)
	}
	if err := onlyName("note.md", 2, nil); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Errorf("two names: %v", err)
	}
	if err := onlyName("note.md", 1, nil); err != nil {
		t.Errorf("one name: %v", err)
	}
}

func TestWikiSave_FailedWriteRemovesOnlyANewNote(t *testing.T) {
	dir := t.TempDir()
	d := newWikiSaveDispatcher(dir, nil, nil, nil)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, exists := range []bool{false, true} {
		if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		readOnly, err := root.Open("note.md")
		if err != nil {
			t.Fatal(err)
		}
		if err := d.fill(root, readOnly, "note.md", "note.md", "body", exists); err == nil {
			t.Fatal("a write through a read-only handle succeeded")
		}
		if _, err := os.Lstat(filepath.Join(dir, "note.md")); (err == nil) != exists {
			t.Errorf("note existed before: %v; after the failed write: %v", exists, err)
		}
	}
}
