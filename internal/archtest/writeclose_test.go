package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No file opened for writing is closed only by defer.
func TestWrittenFilesCheckTheirClose(t *testing.T) {
	root, mod := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range uncheckedCloses(files, mod) {
		t.Error(v)
	}
}

func TestUncheckedClosesOnAFixture(t *testing.T) {
	dir := t.TempDir()
	src := `package p

import (
	"os"

	"m/internal/fsperm"
)

func lost(p string) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString("x")
	return err
}

func appended(p string) error {
	f, err := fsperm.OpenFile(p, os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString("x")
	return err
}

func checked(p string) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() // the backstop
	if _, err := f.WriteString("x"); err != nil {
		return err
	}
	return f.Close()
}

func read(p string) error {
	f, err := os.OpenFile(p, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return nil
}

func inner(p string) func() error {
	f, _ := os.Open(p)
	defer f.Close()
	return func() error {
		g, err := os.Create(p)
		if err != nil {
			return err
		}
		defer g.Close()
		return nil
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := parseTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(uncheckedCloses(files, "m"), "\n")
	for _, want := range []string{"p.go:10: f is opened", "p.go:20: f is opened", "p.go:54: g is opened"} {
		if !strings.Contains(got, want) {
			t.Errorf("uncheckedCloses misses %q:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "\n") + 1; n != 3 {
		t.Errorf("uncheckedCloses found %d, want 3:\n%s", n, got)
	}
}
