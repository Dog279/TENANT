// +gobra

package approval

// glob_core.go: whether a tool rule written with wildcards matches an action,
// as a verified core (docs/VERIFIED-CORES.md). rules.go finds the rule that
// wins and what it says; this file answers one question for it: does this
// pattern match this action.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on this function are in glob_claims.gobra.
//
// What matching means is matchesFrom, below: the definition a reader would
// write down, one case for each kind of byte, in terms of itself. It is the
// specification and is never run. globMatch is what runs: two loops and no
// recursion. The proof is that the two always agree. The lemmas between them
// are the steps of that proof and say nothing a reader has to take on trust.
//
// What the proof assumes and leaves out:
//
//   - That matchesFrom is the meaning wanted. That is for a reader to judge,
//     and it is four lines. Matching is by byte: '?' is one byte, not one
//     character, and nothing is folded to one case.
//   - What matchRank (rules.go) does around the answer. A rule with no
//     wildcard never comes here: it is matched as an exact id or a bare
//     tool name. A rule with no ':' is tried a second time with "*:" in
//     front. Which rule wins, what it says, and the command rules are all
//     decided elsewhere.
//   - How long the strings are. A rule is at most 200 bytes
//     (validRulePattern); nothing here limits an action's name.
//   - That the annotations are only annotations. Gobra reads them as code
//     and Go reads them as comments. Here they state, assert and call
//     lemmas: none changes pattern, s, p, i, star or mark, and none
//     returns. Gobra does not check that; internal/archtest does, for every
//     core (TestCoreAnnotations).

/*@
// matchesFrom says whether p[i:] matches s[j:]. At the end of the pattern
// only the end of s matches. A '*' matches no byte (go on in the pattern) or
// one more (go on in s). A '?' matches any one byte, and any other byte
// matches itself.
ghost
pure
requires 0 <= i && i <= len(p) && 0 <= j && j <= len(s)
decreases len(p) - i + len(s) - j
func matchesFrom(p, s string, i, j int) bool {
	return i == len(p) ? j == len(s) :
		(p[i] == '*' ? (matchesFrom(p, s, i+1, j) || (j < len(s) && matchesFrom(p, s, i, j+1))) :
		(j < len(s) && (p[i] == '?' || p[i] == s[j]) && matchesFrom(p, s, i+1, j+1)))
}

// anyFrom says whether p[q:] matches s from k or from somewhere after k.
ghost
pure
requires 0 <= q && q <= len(p) && 0 <= k
decreases len(s) + 1 - k
func anyFrom(p, s string, q, k int) bool {
	return k <= len(s) && (matchesFrom(p, s, q, k) || anyFrom(p, s, q, k+1))
}

// lemma: a '*' matches from j exactly when what follows it matches from j or
// from somewhere after.
ghost
requires 0 <= i && i < len(p) && p[i] == '*' && 0 <= j && j <= len(s)
ensures matchesFrom(p, s, i, j) == anyFrom(p, s, i+1, j)
decreases len(s) - j
func lemmaStar(p, s string, i, j int) {
	if j < len(s) {
		lemmaStar(p, s, i, j+1)
		assert anyFrom(p, s, i+1, j) == (matchesFrom(p, s, i+1, j) || anyFrom(p, s, i+1, j+1))
	} else {
		assert !anyFrom(p, s, i+1, j+1)
		assert anyFrom(p, s, i+1, j) == matchesFrom(p, s, i+1, j)
	}
}

// lemma: a stretch of the pattern with no '*' in it takes as many bytes of s
// as it is long, and what follows it has to match what is left.
ghost
requires 0 <= q && q <= e && e <= len(p) && 0 <= k && k <= len(s)
requires forall t int :: q <= t && t < e ==> p[t] != '*'
requires matchesFrom(p, s, q, k)
ensures k + (e - q) <= len(s) && matchesFrom(p, s, e, k + (e - q))
decreases e - q
func lemmaSeg(p, s string, q, e, k int) {
	if q < e {
		assert p[q] != '*'
		lemmaSeg(p, s, q+1, e, k+1)
	}
}

// lemma: a '*' that matches from a later place in s matches from an earlier
// one too, by taking the bytes between.
ghost
requires 0 <= i && i < len(p) && p[i] == '*' && 0 <= j1 && j1 <= j2 && j2 <= len(s)
requires matchesFrom(p, s, i, j2)
ensures matchesFrom(p, s, i, j1)
decreases j2 - j1
func lemmaStarBack(p, s string, i, j1, j2 int) {
	if j1 < j2 {
		lemmaStarBack(p, s, i, j1+1, j2)
	}
}

// lemma: why the loop need remember only the last '*'. When it reaches a new
// '*' at e, having matched the stretch q..e since the '*' before, any match
// the older '*' could still give by taking more bytes is one the new '*'
// gives from here.
ghost
requires 0 <= q && q <= e && e < len(p) && p[e] == '*' && 0 <= k && 0 <= i && i <= len(s)
requires forall t int :: q <= t && t < e ==> p[t] != '*'
requires i <= k + (e - q)
ensures anyFrom(p, s, q, k) ==> matchesFrom(p, s, e, i)
decreases len(s) + 1 - k
func lemmaGreedy(p, s string, q, e, k, i int) {
	if k <= len(s) {
		if matchesFrom(p, s, q, k) {
			lemmaSeg(p, s, q, e, k)
			lemmaStarBack(p, s, e, i, k+(e-q))
		} else {
			lemmaGreedy(p, s, q, e, k+1, i)
		}
	}
}

// lemma: a stretch with no '*' in it that is longer than what is left of s
// matches nowhere in it.
ghost
requires 0 <= q && q <= e && e <= len(p) && 0 <= k
requires forall t int :: q <= t && t < e ==> p[t] != '*'
requires k + (e - q) > len(s)
ensures !anyFrom(p, s, q, k)
decreases len(s) + 1 - k
func lemmaNoRoom(p, s string, q, e, k int) {
	if k <= len(s) {
		if matchesFrom(p, s, q, k) {
			lemmaSeg(p, s, q, e, k)
		}
		lemmaNoRoom(p, s, q, e, k+1)
	}
}
@*/

// globMatch matches s against pattern where '*' is any run of bytes
// (including ':' and '/') and '?' is exactly one. Case-sensitive. It is one
// loop that remembers the last '*', and a second that passes any '*' left
// over at the end.
//
// claim: the answer is matchesFrom's, for every pattern and every s. The
// function always returns and reads no byte outside either string. Checked
// by Gobra.
//
// How long it takes follows from what Gobra checks of the loops, and is for a
// reader to conclude: every pass of the first lowers the pair (len(s)-mark,
// len(pattern)-p), which the invariants keep within (len(s)+1) ×
// (len(pattern)+1) values, and every pass of the second lowers
// len(pattern)-p. There is no third loop and no call. So the time grows no
// faster than the two lengths multiplied, however many '*' the pattern has.
// That is still a second for a megabyte against 200 bytes.
//
// @ ensures res == matchesFrom(pattern, s, 0, 0)
// @ decreases
func globMatch(pattern, s string) (res bool) {
	p, i := 0, 0        // the next byte of pattern, and of s
	star, mark := -1, 0 // the last '*' passed, and where in s its run ends

	// @ invariant 0 <= p && p <= len(pattern) && 0 <= i && i <= len(s)
	// @ invariant -1 <= star && star < p && 0 <= mark && mark <= i
	// @ invariant star >= 0 ==> pattern[star] == '*' && p-(star+1) == i-mark
	// @ invariant star >= 0 ==> forall t int :: star < t && t < p ==> pattern[t] != '*'
	// @ invariant matchesFrom(pattern, s, 0, 0) == (matchesFrom(pattern, s, p, i) || (star >= 0 && anyFrom(pattern, s, star+1, mark+1)))
	// @ decreases len(s) - mark, len(pattern) - p
	for i < len(s) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			/*@
			ghost if star >= 0 {
				lemmaGreedy(pattern, s, star+1, p, mark+1, i)
			}
			lemmaStar(pattern, s, p, i)
			@*/
			star, mark = p, i
			p++
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == s[i]):
			p++
			i++
		case star >= 0: // no match here: the last '*' takes one more byte
			mark++
			p, i = star+1, mark
		default:
			return false
		}
	}
	/*@
	ghost if star >= 0 {
		lemmaNoRoom(pattern, s, star+1, p, mark+1)
	}
	@*/
	// @ invariant 0 <= p && p <= len(pattern) && i == len(s)
	// @ invariant matchesFrom(pattern, s, 0, 0) == matchesFrom(pattern, s, p, i)
	// @ decreases len(pattern) - p
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
