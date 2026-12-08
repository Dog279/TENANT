package selfupdate

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ParseChecksums reads GoReleaser's checksums.txt (sha256sum's
// `<hex>  <name>` lines) into name → lowercase hex. It tolerates the binary
// marker (`*name`), blank lines and names containing spaces; a line it cannot
// read is skipped and then simply matches nothing.
func ParseChecksums(r io.Reader) map[string]string {
	sums := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		sum, name, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		name = strings.TrimPrefix(strings.TrimLeft(name, " "), "*")
		if !ok || name == "" {
			continue
		}
		sums[name] = strings.ToLower(sum)
	}
	return sums
}

// SHA256 is the lowercase hex digest of the file at path.
func SHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Verify checks archivePath against the entry for its base name in
// checksumsPath. A missing entry fails too: an archive the release does not
// list is not one of ours.
func Verify(archivePath, checksumsPath string) error {
	f, err := os.Open(checksumsPath)
	if err != nil {
		return err
	}
	defer f.Close()
	name, list := filepath.Base(archivePath), filepath.Base(checksumsPath)
	want, ok := ParseChecksums(f)[name]
	if !ok {
		return fmt.Errorf("%s lists no checksum for %s", list, name)
	}
	got, err := SHA256(archivePath)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s: sha256 mismatch: %s lists %s, the file hashes to %s", name, list, want, got)
	}
	return nil
}
