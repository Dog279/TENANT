package secrets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func swapRename(t *testing.T, fn func(from, to string) error) {
	t.Helper()
	was := renameFile
	renameFile = fn
	t.Cleanup(func() { renameFile = was })
}

func TestAFileHandedOverMayBeTakenAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "marker")
	var taken []string
	swapRename(t, func(from, to string) error {
		if report := Probe(from); !report.Protected {
			t.Errorf("the file was handed over unprotected: %+v", report)
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		b, err := os.ReadFile(to)
		taken = append(taken, string(b))
		return errors.Join(err, os.Remove(to))
	})
	if err := HandOver(path, []byte("ask")); err != nil || len(taken) != 1 || taken[0] != "ask" {
		t.Errorf("a file taken as soon as it was there: %v, taken %q", err, taken)
	}
	if err := WriteFile(path, []byte("kept")); err == nil {
		t.Error("a file that is meant to stay and is gone passed as written")
	}
	left, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

func TestHandOverRefusesWhatItCannotProtect(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "marker")
	if err := HandOver(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if report := Probe(path); !report.Protected {
		t.Errorf("a file handed over: %+v", report)
	}
	broken := errors.New("no rename")
	swapRename(t, func(string, string) error { return broken })
	if err := HandOver(path, []byte("two")); !errors.Is(err, broken) {
		t.Errorf("a file that never got there: %v", err)
	}
	if err := HandOver("", nil); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("no path: %v", err)
	}
	renameFile = os.Rename
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := HandOver(filepath.Join(link, "marker"), []byte("three")); err == nil || !strings.Contains(err.Error(), "not a real directory") {
		t.Errorf("a folder that is a link: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "one" {
		t.Errorf("the marker holds %q, %v", b, err)
	}
}
