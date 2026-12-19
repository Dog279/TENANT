package selfupdate

import (
	"bytes"
	"errors"
	"fmt"

	"tenant/internal/version"
)

var ErrMismatch = errors.New("sha256 mismatch")

func ReleaseChecks() (Checked, error) {
	keys, err := ParseKeys(version.ReleaseKeys)
	if err != nil {
		return Checked{}, err
	}
	return Checked{rule: RuleRelease, keys: len(keys)}, nil
}

func (c Checked) Keys() int { return c.keys }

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
	c.signed, c.sums, c.listed, c.held, c.hashed = true, string(checksums), false, "", false
	return c, nil
}

func (c Checked) Published(checksums []byte) Checked {
	if c.rule == RuleRelease && c.keys == 0 {
		c.sums, c.listed, c.held, c.hashed = string(checksums), false, "", false
	}
	return c
}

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
	c.listed, c.held, c.hashed = true, got, false
	return c, nil
}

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

func (c Checked) String() string {
	return fmt.Sprintf("rule %q, %d keys, signed %v, listed %v, hashed %v", c.rule, c.keys, c.signed, c.listed, c.hashed)
}
