package selfupdate

import (
	"bytes"
	"errors"
	"fmt"

	"tenant/internal/version"
)

// checks.go: the only code that sets what a Checked says (TEN-636). Each
// method runs the check it records, on the bytes it is given, so a driver of
// an update (cmd/tenant/update.go, cmd/tenant/childupdate.go) cannot say a
// check passed that it did not run, and Decide (verdict_core.go) is asked only
// about checks that were made. What none of them can check is where the
// bytes came from: the checksums a build with no key fetched for itself, and
// under `updates master` the SHA-256 the master named.

// ErrMismatch is Hashed's answer for an archive that does not hash to the
// SHA-256 it is held to.
var ErrMismatch = errors.New("sha256 mismatch")

// ReleaseChecks starts the checks of an update under the release rule, with
// as many project keys as this build carries. A key list that does not read
// takes no update.
func ReleaseChecks() (Checked, error) {
	keys, err := ParseKeys(version.ReleaseKeys)
	if err != nil {
		return Checked{}, err
	}
	return Checked{rule: RuleRelease, keys: len(keys)}, nil
}

// Keys is how many project keys the build carries, as the checks counted.
func (c Checked) Keys() int { return c.keys }

// Signed verifies a release's checksums against its project signature with
// this build's keys, and keeps those checksums as the ones the archive is to
// be found in.
func (c Checked) Signed(checksums, sig []byte) (Checked, error) {
	keys, err := ParseKeys(version.ReleaseKeys)
	if err != nil {
		return c, err
	}
	if c.rule != RuleRelease || len(keys) != c.keys || len(keys) == 0 {
		return c, fmt.Errorf("a signature is checked only under the release rule, with the keys this build carries")
	}
	if _, err := VerifyProject(checksums, sig, keys); err != nil {
		return c, err
	}
	// New checksums: what was found in any before is found again in these.
	c.signed, c.sums, c.listed, c.held, c.hashed = true, string(checksums), false, "", false
	return c, nil
}

// Published keeps checksums that a build with no key fetched for itself,
// from the release, as the ones the archive is to be found in. A build that
// carries a key has them only signed: Decide gives it nothing on these.
func (c Checked) Published(checksums []byte) Checked {
	if c.rule == RuleRelease && c.keys == 0 {
		c.sums, c.listed, c.held, c.hashed = string(checksums), false, "", false
	}
	return c
}

// Lists finds asset in the checksums kept by Signed or Published, and holds
// the archive to the SHA-256 they give for it. sha, when not "", is the one
// the archive was named with, and the checksums must give that one.
func (c Checked) Lists(asset, sha string) (Checked, error) {
	if c.sums == "" {
		return c, fmt.Errorf("no checksums were checked to find %s in", asset)
	}
	got, ok := ParseChecksums(bytes.NewReader([]byte(c.sums)))[asset]
	switch {
	case !ok:
		return c, fmt.Errorf("the release's checksums list no %s", asset)
	case sha != "" && got != sha:
		return c, fmt.Errorf("the release's checksums list another SHA-256 for %s than the one named with it (%s)", asset, sha)
	}
	c.listed, c.held, c.hashed = true, got, false // an archive held to a new SHA-256 is hashed again
	return c, nil
}

// Hashed hashes the archive at path and records that it is the one the
// checks hold it to.
func (c Checked) Hashed(path string) (Checked, error) {
	if c.held == "" {
		return c, fmt.Errorf("nothing holds %s to a SHA-256 yet", path)
	}
	got, err := SHA256(path)
	if err != nil {
		return c, err
	}
	if got != c.held {
		return c, fmt.Errorf("%w: the archive hashes to %s, and is held to %s", ErrMismatch, got, c.held)
	}
	c.hashed = true
	return c, nil
}

// String says what the checks found, for a message or a test.
func (c Checked) String() string {
	return fmt.Sprintf("rule %q, %d keys, signed %v, listed %v, hashed %v", c.rule, c.keys, c.signed, c.listed, c.hashed)
}
