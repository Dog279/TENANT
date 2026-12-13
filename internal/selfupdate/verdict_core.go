// +gobra

package selfupdate

// verdict_core.go (TEN-636): whether a binary may be swapped in, as a verified
// core (docs/VERIFIED-CORES.md). The two drivers of an update, `tenant update`
// (cmd/tenant/update.go) and a fleet machine's (cmd/tenant/childupdate.go),
// have signatures and hashes checked through checks.go, which alone records
// in a Checked what held; this file decides, and Swap installs nothing
// without its verdict.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on them are in verdict_claims.gobra.
//
// What the proof takes as given: what a Checked says. That a signature that
// verified was made with the key (Ed25519), that a hash names one file
// (SHA-256), and that a driver set each flag only where its check passed are
// outside it; the ordinary tests hold the drivers to the last. Nor does it say
// that the binary swapped in is the one the checks were of: a driver unpacks
// the binary from the archive it checked, and a test holds that too.

// The rules a binary is swapped in under.
const (
	// RuleRelease: the release's own word, checked on this machine. It is
	// `tenant update`'s, and a fleet machine's by default.
	RuleRelease = "release"
	// RuleMaster: the SHA-256 its master named, for a fleet machine set to
	// `updates master`. It verifies no release: it is the owner's choice to
	// trust the master, a build of their own included.
	RuleMaster = "master"
)

// Checked is what an update found of the archive a binary came from. Its
// fields are this package's own: each is set only in checks.go, by the check
// it names, so a driver cannot say a check passed that it did not run.
type Checked struct {
	rule   string // RuleRelease or RuleMaster: the rule the checks were made under
	keys   int    // how many project keys this build carries (version.ReleaseKeys)
	signed bool   // the checksums in sums verified with one of those keys (VerifyProject)
	listed bool   // sums lists the archive, with the SHA-256 in held
	hashed bool   // the archive's own bytes hash to held
	sums   string // the release's checksums the archive is found in: signed, or fetched by this machine itself
	held   string // the SHA-256 the archive is held to: the one sums lists, or under the master rule the one its master named
}

// MasterChecks starts the checks of a fleet machine's update under `updates
// master`: the archive is held to sha, the SHA-256 its master named, and
// nothing else is checked. Which rule applies is the machine's own word, in
// its child.json: only the fleet machine's update, which reads it there, may
// call this (internal/archtest). It is here, in the core, so that the
// architecture test can hold it to that caller.
//
// @ ensures res.rule == RuleMaster && res.held == sha && res.keys == 0
// @ ensures !res.signed && !res.listed && !res.hashed && res.sums == ""
// @ decreases
func MasterChecks(sha string) (res Checked) {
	return Checked{rule: RuleMaster, held: sha}
}

// The cases in which a binary may be swapped in, as a verdict records them.
const (
	bySignature = 1 // a release whose project signature verified with a key this build carries
	byChecksums = 2 // a build that carries no project key, and a release whose checksums list the archive (TEN-600)
	byMaster    = 3 // a fleet machine on `updates master`, and the archive its master named
)

/*@
// signedCase: the release rule, a build that carries a key, a signature that
// verified with it, checksums that list the archive, and the archive's bytes
// that hash to what they list.
ghost
decreases
pure func signedCase(c Checked) bool {
	return c.rule == RuleRelease && c.keys > 0 && c.signed && c.listed && c.hashed
}

// checksumCase: the release rule, a build that carries no key, so no
// signature it could have verified, checksums that list the archive, and the
// archive's bytes that hash to what they list.
ghost
decreases
pure func checksumCase(c Checked) bool {
	return c.rule == RuleRelease && c.keys == 0 && !c.signed && c.listed && c.hashed
}

// masterCase: the master rule, and the archive its master named.
ghost
decreases
pure func masterCase(c Checked) bool {
	return c.rule == RuleMaster && c.hashed
}

// legit: one of the three held. Nothing else is: a rule that is neither word,
// a count of keys below zero, a signature said to have verified with no key.
ghost
decreases
pure func legit(c Checked) bool {
	return signedCase(c) || checksumCase(c) || masterCase(c)
}
@*/

// verdict is evidence that a binary may be swapped in: one of the cases held.
// Only Decide makes one, and Swap takes nothing without it.
type verdict struct{ basis int }

// Decide gives the verdict for what a driver checked, nil when no case held.
// A build that carries a key takes a release only with its signature, never
// on checksums alone; and under the master rule only the master's hash
// counts.
//
// claim: the result is evidence exactly when legit(c), and it names the case
// that held. Checked by Gobra.
//
// @ ensures v != nil ==> acc(v) && legit(c)
// @ ensures v != nil ==> (v.basis == bySignature) == signedCase(c)
// @ ensures v != nil ==> (v.basis == byChecksums) == checksumCase(c)
// @ ensures v != nil ==> (v.basis == byMaster) == masterCase(c)
// @ ensures v == nil ==> !legit(c)
// @ decreases
func Decide(c Checked) (v *verdict) {
	if !c.hashed {
		return nil // whatever vouches for a hash, the archive's own bytes must have it
	}
	if c.rule == RuleMaster {
		return &verdict{basis: byMaster}
	}
	if c.rule != RuleRelease || !c.listed {
		return nil
	}
	if c.keys > 0 && c.signed {
		return &verdict{basis: bySignature}
	}
	if c.keys == 0 && !c.signed {
		return &verdict{basis: byChecksums}
	}
	return nil
}
