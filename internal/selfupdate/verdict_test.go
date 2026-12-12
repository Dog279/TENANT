package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// vouched is a verdict for the tests of what Swap does with one.
func vouched() *verdict {
	return Decide(Checked{rule: RuleRelease, keys: 1, signed: true, listed: true, hashed: true})
}

// The decision table of the verified core (verdict_claims.gobra proves it for
// every input; this runs the compiled function on each kind of input).
func TestDecide(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    Checked
		want int // 0: no verdict
	}{
		{"a signed release, checked with the key this build carries", Checked{rule: RuleRelease, keys: 1, signed: true, listed: true, hashed: true}, bySignature},
		{"the same with the most keys a build carries", Checked{rule: RuleRelease, keys: MaxKeys, signed: true, listed: true, hashed: true}, bySignature},
		{"a build with no key, and checksums that list the archive", Checked{rule: RuleRelease, listed: true, hashed: true}, byChecksums},
		{"a fleet machine on updates master, and the master's hash", Checked{rule: RuleMaster, hashed: true}, byMaster},
		{"the master rule needs nothing else", Checked{rule: RuleMaster, keys: 1, hashed: true}, byMaster},

		{"a build with a key is not talked down to checksums", Checked{rule: RuleRelease, keys: 1, listed: true, hashed: true}, 0},
		{"a signed release whose archive was not found to hash to what it lists", Checked{rule: RuleRelease, keys: 1, signed: true, listed: true}, 0},
		{"no key, checksums that list it, and an archive not found to hash to that", Checked{rule: RuleRelease, listed: true}, 0},
		{"a signature said to verify with no key", Checked{rule: RuleRelease, signed: true, listed: true, hashed: true}, 0},
		{"a signature, and checksums that do not list the archive", Checked{rule: RuleRelease, keys: 1, signed: true, hashed: true}, 0},
		{"no key, and checksums that do not list the archive", Checked{rule: RuleRelease, hashed: true}, 0},
		{"a count of keys below zero", Checked{rule: RuleRelease, keys: -1, signed: true, listed: true, hashed: true}, 0},
		{"the master's hash under the release rule", Checked{rule: RuleRelease, keys: 1, hashed: true}, 0},
		{"the master rule without the master's hash", Checked{rule: RuleMaster, keys: 1, signed: true, listed: true}, 0},
		{"no rule", Checked{keys: 1, signed: true, listed: true, hashed: true}, 0},
		{"a rule that is neither word", Checked{rule: "Release", keys: 1, signed: true, listed: true, hashed: true}, 0},
		{"nothing at all", Checked{}, 0},
	} {
		v := Decide(tc.c)
		switch {
		case tc.want == 0 && v != nil:
			t.Errorf("%s: %+v gives a verdict (%d), want none", tc.name, tc.c, v.basis)
		case tc.want != 0 && v == nil:
			t.Errorf("%s: %+v gives no verdict, want case %d", tc.name, tc.c, tc.want)
		case v != nil && v.basis != tc.want:
			t.Errorf("%s: %+v gives case %d, want %d", tc.name, tc.c, v.basis, tc.want)
		}
	}
}

// Swap installs nothing without a verdict: the binary, the staged file and
// the rollback point stay as they were.
func TestSwapRefusesWithoutAVerdict(t *testing.T) {
	dir := t.TempDir()
	exe, staged := filepath.Join(dir, "tenant"), filepath.Join(dir, "staged")
	prev := PrevPath(exe)
	for path, body := range map[string]string{exe: "old", staged: "new", prev: "older"} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	unverified := Decide(Checked{rule: RuleRelease, keys: 1, listed: true}) // a key, and no signature
	if _, err := Swap(exe, staged, unverified); !errors.Is(err, ErrUnverified) {
		t.Fatalf("Swap with no verdict = %v, want ErrUnverified", err)
	}
	for path, want := range map[string]string{exe: "old", staged: "new", prev: "older"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Errorf("%s holds %q (%v) after a refused swap, want %q", filepath.Base(path), b, err, want)
		}
	}
	// A zero verdict, as Go's type inference can make one in another package
	// (new(T) with T taken from Swap's signature), names no case.
	if _, err := Swap(exe, staged, new(verdict)); !errors.Is(err, ErrUnverified) {
		t.Fatalf("Swap with a zero verdict made without Decide = %v, want ErrUnverified", err)
	}
	if _, err := Swap(exe, staged, vouched()); err != nil {
		t.Fatalf("Swap with a verdict: %v", err)
	}
}
