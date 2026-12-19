package backup

import (
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const FormatVersion = 1

const manifestName = "MANIFEST.json"

const maxManifestBytes = 16 << 20

type Kind string

const (
	KindSQLite Kind = "sqlite"
	KindLog    Kind = "log"
	KindSecret Kind = "secret"
	KindFile   Kind = "file"
)

const (
	RootConfig = "config"
	RootData   = "data"
)

type Manifest struct {
	Format        int       `json:"format"`
	TenantVersion string    `json:"tenant_version"`
	CreatedAt     time.Time `json:"created_at"`
	Platform      string    `json:"platform"`
	Encrypted     bool      `json:"encrypted"`
	Secrets       bool      `json:"secrets"`
	Entries       []Entry   `json:"entries"`
	Skipped       []Skipped `json:"skipped,omitempty"`
}

type Entry struct {
	Path   string `json:"path"`
	Kind   Kind   `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

func (m *Manifest) validate() error {
	if m.Format < 1 {
		return fmt.Errorf("backup: manifest has no format version")
	}
	if m.Format > FormatVersion {
		return fmt.Errorf("backup: format %d is newer than this Tenant supports (%d); upgrade Tenant to read it", m.Format, FormatVersion)
	}
	seen := make(map[string]bool, len(m.Entries))
	folded := make(map[string]string, len(m.Entries))
	for i, e := range m.Entries {
		if err := validEntryPath(e.Path); err != nil {
			return fmt.Errorf("backup: entry %d: %w", i, err)
		}
		if seen[e.Path] {
			return fmt.Errorf("backup: entry %q appears twice", e.Path)
		}
		seen[e.Path] = true
		key := strings.ToLower(e.Path)
		if other, ok := folded[key]; ok {
			return fmt.Errorf("backup: entries %q and %q differ only in case", other, e.Path)
		}
		folded[key] = e.Path
		switch e.Kind {
		case KindSQLite, KindLog, KindFile:
		case KindSecret:
			if !m.Secrets {
				return fmt.Errorf("backup: entry %q is a secret but the manifest says secrets are not included", e.Path)
			}
		default:
			return fmt.Errorf("backup: entry %q has unknown kind %q", e.Path, e.Kind)
		}
		if e.Size < 0 {
			return fmt.Errorf("backup: entry %q has a negative size", e.Path)
		}
		if len(e.SHA256) != 64 {
			return fmt.Errorf("backup: entry %q has a malformed SHA-256", e.Path)
		}
		if _, err := hex.DecodeString(e.SHA256); err != nil {
			return fmt.Errorf("backup: entry %q has a malformed SHA-256", e.Path)
		}
	}
	return nil
}

func validEntryPath(p string) error {
	if p == "" {
		return fmt.Errorf("empty path")
	}
	if strings.ContainsAny(p, "\\:\x00") {
		return fmt.Errorf("path %q contains a backslash, colon or NUL", p)
	}
	if path.Clean(p) != p || path.IsAbs(p) {
		return fmt.Errorf("path %q is not clean and relative", p)
	}
	root, rest, ok := strings.Cut(p, "/")
	if !ok || rest == "" {
		return fmt.Errorf("path %q names no file under a root", p)
	}
	if root != RootConfig && root != RootData {
		return fmt.Errorf("path %q is outside the config and data roots", p)
	}
	if !filepath.IsLocal(filepath.FromSlash(rest)) {
		return fmt.Errorf("path %q is not a local name on this system", p)
	}
	return nil
}

func (m *Manifest) Count(k Kind) int {
	n := 0
	for _, e := range m.Entries {
		if e.Kind == k {
			n++
		}
	}
	return n
}

func (m *Manifest) TotalSize() int64 {
	var n int64
	for _, e := range m.Entries {
		n += e.Size
	}
	return n
}
