package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/version"
)

// keysOf sets the project keys this build carries for one test.
func keysOf(t *testing.T, keys string) {
	t.Helper()
	was := version.ReleaseKeys
	version.ReleaseKeys = keys
	t.Cleanup(func() { version.ReleaseKeys = was })
}

// archiveFile writes an archive and returns its path and SHA-256.
func archiveFile(t *testing.T, body string) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tenant_9.9.9_linux_x86_64.tar.gz")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, err := SHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, sha
}

// The checks record only what they ran (TEN-636). On a build that carries a
// key: the signature with that key, the archive found in the checksums it
// signed, and the archive's bytes hashed to what they list, and then a
// verdict on the signature. Checksums that were not signed count for nothing
// there.
func TestChecksOnABuildThatCarriesAKey(t *testing.T) {
	priv, pub := testKey(7)
	keysOf(t, pub)
	path, sha := archiveFile(t, "the genuine archive")
	asset := filepath.Base(path)
	sums := []byte(sha + "  " + asset + "\n")

	c, err := ReleaseChecks()
	if err != nil || c.Keys() != 1 {
		t.Fatalf("ReleaseChecks = %s, %v; want one key", c, err)
	}
	if _, err := c.Signed(sums, sign(priv, []byte("other checksums"))); err == nil {
		t.Error("a signature over other checksums was taken")
	}
	if _, err := c.Published(sums).Lists(asset, ""); err == nil {
		t.Error("a build that carries a key took checksums nobody signed")
	}
	if c, err = c.Signed(sums, sign(priv, sums)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Lists(asset, strings.Repeat("0", 64)); err == nil {
		t.Error("checksums that list another SHA-256 than the one named were taken")
	}
	if c, err = c.Lists(asset, sha); err != nil {
		t.Fatal(err)
	}
	if Decide(c) != nil {
		t.Errorf("a verdict before the archive was hashed: %s", c)
	}
	if err := os.WriteFile(path, []byte("a tampered archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hashed(path); !errors.Is(err, ErrMismatch) {
		t.Errorf("a tampered archive hashed = %v, want ErrMismatch", err)
	}
	if err := os.WriteFile(path, []byte("the genuine archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err = c.Hashed(path); err != nil {
		t.Fatal(err)
	}
	if v := Decide(c); v == nil || v.basis != bySignature {
		t.Errorf("Decide(%s) = %v, want a verdict on the signature", c, v)
	}
}

// On a build with no key: no signature can be checked, and checksums the
// machine fetched itself stand in for one; under `updates master`, the
// master's hash.
func TestChecksOnABuildWithNoKeyAndUnderTheMasterRule(t *testing.T) {
	keysOf(t, "")
	path, sha := archiveFile(t, "an archive")
	asset := filepath.Base(path)
	c, err := ReleaseChecks()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Signed([]byte("sums"), []byte("sig")); err == nil {
		t.Error("a build with no key recorded a signature")
	}
	if _, err := c.Lists(asset, ""); err == nil {
		t.Error("an archive was found in checksums nobody gave")
	}
	if c, err = c.Published([]byte(sha+"  "+asset+"\n")).Lists(asset, ""); err != nil {
		t.Fatal(err)
	}
	if c, err = c.Hashed(path); err != nil {
		t.Fatal(err)
	}
	if v := Decide(c); v == nil || v.basis != byChecksums {
		t.Errorf("Decide(%s) = %v, want a verdict on the checksums", c, v)
	}

	m := MasterChecks(sha)
	if Decide(m) != nil {
		t.Error("the master's word gave a verdict before the archive was hashed")
	}
	if m, err = m.Hashed(path); err != nil {
		t.Fatal(err)
	}
	if v := Decide(m); v == nil || v.basis != byMaster {
		t.Errorf("Decide(%s) = %v, want a verdict on the master's hash", m, v)
	}
	if _, err := (Checked{}).Hashed(path); err == nil {
		t.Error("an archive was hashed to nothing")
	}
}
