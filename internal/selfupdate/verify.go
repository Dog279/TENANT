package selfupdate

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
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
