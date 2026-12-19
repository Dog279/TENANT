// +gobra

package selfupdate

const (
	RuleRelease = "release"
	RuleMaster  = "master"
)

type Checked struct {
	rule   string
	keys   int
	signed bool
	listed bool
	hashed bool
	sums   string
	held   string
}

// @ ensures res.rule == RuleMaster && res.held == sha && res.keys == 0
// @ ensures !res.signed && !res.listed && !res.hashed && res.sums == ""
// @ decreases
func MasterChecks(sha string) (res Checked) {
	return Checked{rule: RuleMaster, held: sha}
}

const (
	bySignature = 1
	byChecksums = 2
	byMaster    = 3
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

type verdict struct{ basis int }

// @ ensures v != nil ==> acc(v) && legit(c)
// @ ensures v != nil ==> (v.basis == bySignature) == signedCase(c)
// @ ensures v != nil ==> (v.basis == byChecksums) == checksumCase(c)
// @ ensures v != nil ==> (v.basis == byMaster) == masterCase(c)
// @ ensures v == nil ==> !legit(c)
// @ decreases
func Decide(c Checked) (v *verdict) {
	if !c.hashed {
		return nil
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
