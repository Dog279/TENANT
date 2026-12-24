package attach

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSource(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(p, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSource(p, func(string) error { return errors.New("inside Tenant's data folder") }); err == nil || !strings.Contains(err.Error(), "data folder") {
		t.Errorf("the guard refused, the read must too: %v", err)
	}
	if b, err := ReadSource(p, nil); err != nil || string(b) != "png" {
		t.Errorf("without a guard the read goes ahead: %q %v", b, err)
	}
	if _, err := ReadSource(dir, nil); err == nil || err.Error() != "not a file" {
		t.Errorf("a folder: %v", err)
	}
	if err := os.Truncate(p, MaxSourceBytes+1); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadSource(p, nil); !errors.Is(err, ErrTooLarge) || b != nil {
		t.Errorf("a file over the limit: %d bytes, %v", len(b), err)
	}
}

func TestReadAtMost(t *testing.T) {
	if b, err := readAtMost(strings.NewReader("12345"), 5); err != nil || string(b) != "12345" {
		t.Errorf("exactly the limit: %q %v", b, err)
	}
	if b, err := readAtMost(strings.NewReader("123456"), 5); !errors.Is(err, ErrTooLarge) || b != nil {
		t.Errorf("one byte over: %q %v", b, err)
	}
}
