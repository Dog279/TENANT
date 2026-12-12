// +gobra

package store

// chainwalk_core.go: whether the next line of the Security log keeps its
// chain, as a verified core (docs/VERIFIED-CORES.md). verify.go reads the
// archives, the database's rows and a bundle, decodes each line, checks its
// content against its data hash and computes its link; this file decides,
// for every entry point: Verify and VerifyBundle.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments,
// and the Gobra verifier checks them against the code beside them for every
// input. The claims built on these functions are in chainwalk_claims.gobra.
//
// A record's link is HMAC-SHA256 over the link of the record before it, its
// header and the hash of its data (chain.go). The caller computes it: here a
// link is a string of hex, and the proof is told nothing about it but that
// two are equal or not. So what is proven is that a record is taken only
// when the link the caller computed from the right link before it is the
// hash the line states. What the proof assumes and leaves out:
//
//   - That HMAC-SHA256 and SHA-256 tell two inputs apart, and that the caller
//     computed the link over this record's header and data hash with the
//     link it names in from, and the content verdict from its salt and data.
//   - What the caller remembers: the links it passes as prior and twin are
//     the ones it kept of the records taken from the source before (the
//     archive that overlaps it). The claims show what follows when they are.
//   - That the walk reads every source, in order (Store.walk), and that a
//     line that cannot be read stops it; and the anchor and the witness,
//     which find truncation and rollback (checker.finish). The chain alone
//     cannot: a prefix of it verifies.
//
// The functions require inRange, which is only what an int64 is: Go's type
// keeps it at every call. Gobra counts without limit, so no sum here may
// pass maxRec: no record follows maxRec, where Go's head+1 would wrap.

// genesisLink is the link record 1 chains from: the hex of 32 zero bytes.
const genesisLink = "0000000000000000000000000000000000000000000000000000000000000000"

// maxRec is the largest record number.
const maxRec int64 = 1<<63 - 1

// minRec is the smallest int64.
const minRec int64 = -1 << 63

// chainState is where a walk of the chain stands.
type chainState struct {
	rec    int64  // the head: the last record taken as new
	hash   string // the head's hash as its line states it
	link   string // the head's link, in lowercase hex: what the next record chains from
	file   bool   // the source being read is an archive or a bundle, not the database
	closed bool   // that source's last line so far is a closing (rec, hash) line
}

// chainContent is what the caller found of a record's salt and data hash.
type chainContent int

const (
	contentSalted  chainContent = iota // salted, and the data hash is of the salt and the content
	contentTomb                        // a privacy tombstone: no salt, the fixed message, no data
	contentNoHash                      // the data hash is missing or malformed
	contentChanged                     // salted, and the data hash is not of the content
	contentNoSalt                      // no salt, and not a tombstone
)

// chainRecord is one line, as the caller read it.
type chainRecord struct {
	fresh    bool         // the first line of a source
	file     bool         // its source is an archive or a bundle
	bare     bool         // it names no log: in an archive or a bundle, a closing (rec, hash) line
	chained  bool         // it has a record number
	rec      int64        // the record number; 0 when it has none
	hash     string       // the hash the line states
	content  chainContent // its salt and data hash
	prior    string       // the link kept of record rec-1, when hasPrior
	hasPrior bool
	twin     string // the link kept of record rec, when hasTwin
	hasTwin  bool
	from     string // the link the caller computed this record's link from
	link     string // that link, in hex, which the caller computed
}

// chainVerdict is what chainStep found of a line. The first three take it;
// every other is a break, and the walk stops there.
type chainVerdict int

const (
	chainNew        chainVerdict = iota // the next record of the chain
	chainAgain                          // a record taken before, read again where an archive overlaps what follows it
	chainClosing                        // an archive's or a bundle's closing line, naming a record the chain has
	chainCutShort                       // the archive or bundle read before has no closing line
	chainBadClosing                     // a closing line naming a hash the chain does not have
	chainUnchained                      // a record with no number: never chained
	chainOutOfOrder                     // a record taken before, of which no copy is kept
	chainMissing                        // a record after a gap
	chainInvalid                        // a record number that is none of the above
	chainNoHash                         // its data hash is missing or malformed
	chainChanged                        // its message or data was changed
	chainNoSalt                         // no salt, and not a tombstone
	chainBadLink                        // its hash is not the link computed from the right link before it
	chainNotTwin                        // read again, and not the copy taken before
)

/*@
// inRange says what int64 the numbers are. Go's type keeps it at every call.
ghost
decreases
pure func inRange(s chainState, r chainRecord) bool {
	return minRec <= s.rec && s.rec <= maxRec && minRec <= r.rec && r.rec <= maxRec
}

// takesNext says that record rec is the one after the head.
ghost
decreases
pure func takesNext(s chainState, rec int64) bool {
	return rec == s.rec+1
}

// comesAgain says that record rec is at or before the head.
ghost
decreases
pure func comesAgain(s chainState, rec int64) bool {
	return 1 <= rec && rec <= s.rec
}

// cutShort says that r starts a source while the file read before it has
// not closed.
ghost
decreases
pure func cutShort(s chainState, r chainRecord) bool {
	return r.fresh && s.file && !s.closed
}

// closingLine says that r is a closing line: a line with no log in an
// archive or a bundle.
ghost
decreases
pure func closingLine(s chainState, r chainRecord) bool {
	return r.bare && (r.fresh ? r.file : s.file)
}

// contentOK says that the record's content is what its data hash says, or
// that it is a tombstone.
ghost
decreases
pure func contentOK(r chainRecord) bool {
	return r.content == contentSalted || r.content == contentTomb
}

// kept says that the links the record needs to come again are kept: its own
// and, unless it is record 1, the one before it.
ghost
decreases
pure func kept(r chainRecord) bool {
	return r.hasTwin && (r.rec == 1 || r.hasPrior)
}

// chainsFrom is the link record r must chain from: the head's for the next
// record; for one that comes again, genesisLink for record 1 and the link
// kept of the record before it for any other.
ghost
decreases
pure func chainsFrom(s chainState, r chainRecord) string {
	return takesNext(s, r.rec) ? s.link : (r.rec == 1 ? genesisLink : r.prior)
}
@*/

// chainFrom is the link a record must chain from, which the caller computes
// its link with. ok is false for a record out of place, of which chainStep
// takes none.
//
// claim: ok exactly for the record after the head, and for a record at or
// before it whose links are kept; from is chainsFrom's. Checked by Gobra.
//
// @ requires inRange(s, r)
// @ ensures ok == (takesNext(s, r.rec) || (comesAgain(s, r.rec) && kept(r)))
// @ ensures ok ==> from == chainsFrom(s, r)
// @ decreases
func chainFrom(s chainState, r chainRecord) (from string, ok bool) {
	switch {
	case follows(s.rec, r.rec):
		return s.link, true
	case 1 <= r.rec && r.rec <= s.rec && r.hasTwin && r.rec == 1:
		return genesisLink, true
	case 1 <= r.rec && r.rec <= s.rec && r.hasTwin && r.hasPrior:
		return r.prior, true
	}
	return "", false
}

// follows reports whether rec is the number after head. It adds only below
// maxRec: Go's head+1 wraps there, and the assert holds the code to that,
// since Gobra's own numbers do not wrap.
//
// @ requires minRec <= head && head <= maxRec && minRec <= rec && rec <= maxRec
// @ ensures res == (rec == head+1)
// @ decreases
func follows(head int64, rec int64) (res bool) {
	if head == maxRec {
		return false
	}
	// @ assert head+1 <= maxRec
	return rec == head+1
}

// chainOpen reports that the source being read is an archive or a bundle
// whose last line was not its closing line: it was cut short, if nothing
// follows.
//
// @ ensures res == (s.file && !s.closed)
// @ decreases
func chainOpen(s chainState) (res bool) {
	return s.file && !s.closed
}

// chainStep takes the next line of the walk.
//
// claim: a record is taken as new exactly when it has the number after the
// head's, its content is what its data hash says (or it is a tombstone), and
// the link computed from the head's link is the hash it states; the head
// moves to it. A record is taken again exactly when it is at or before the
// head, its content is as above, and the link computed from the link kept of
// the record before it (genesisLink for record 1) is the hash it states and
// the link kept of it; nothing moves. A closing line is taken exactly when
// it names the head, or a record kept with the hash it states. A source that
// starts while the archive or bundle before it has not closed is a break.
// Every other line is a break. Checked by Gobra.
//
// @ requires inRange(s, r)
// @ ensures (v == chainCutShort) == cutShort(s, r)
// @ ensures (v == chainClosing) == (!cutShort(s, r) && closingLine(s, r) && ((r.hasTwin && r.twin == r.hash) || (r.rec == s.rec && r.hash == s.hash)))
// @ ensures (v == chainNew) == (!cutShort(s, r) && !closingLine(s, r) && r.chained && takesNext(s, r.rec) && contentOK(r) && r.from == s.link && r.link == r.hash)
// @ ensures (v == chainAgain) == (!cutShort(s, r) && !closingLine(s, r) && r.chained && comesAgain(s, r.rec) && kept(r) && contentOK(r) && r.from == chainsFrom(s, r) && r.link == r.hash && r.link == r.twin)
// @ ensures v == chainNew ==> next.rec == r.rec && next.hash == r.hash && next.link == r.link && !next.closed
// @ ensures v == chainAgain ==> !next.closed
// @ ensures v == chainClosing ==> next.closed
// @ ensures v != chainNew ==> next.rec == s.rec && next.hash == s.hash && next.link == s.link
// @ ensures v == chainNew || v == chainAgain || v == chainClosing ==> next.file == (r.fresh ? r.file : s.file)
// @ decreases
func chainStep(s chainState, r chainRecord) (next chainState, v chainVerdict) {
	next = s
	if r.fresh {
		if chainOpen(s) {
			return s, chainCutShort
		}
		next.file, next.closed = r.file, false
	}
	if next.file && r.bare {
		if !(r.hasTwin && r.twin == r.hash) && !(r.rec == s.rec && r.hash == s.hash) {
			return next, chainBadClosing
		}
		next.closed = true
		return next, chainClosing
	}
	next.closed = false
	if !r.chained {
		return next, chainUnchained
	}
	from, ok := chainFrom(s, r)
	switch {
	case ok:
	case 1 <= r.rec && r.rec <= s.rec:
		return next, chainOutOfOrder
	case r.rec > s.rec:
		return next, chainMissing
	default:
		return next, chainInvalid
	}
	switch r.content {
	case contentSalted, contentTomb:
	case contentNoHash:
		return next, chainNoHash
	case contentChanged:
		return next, chainChanged
	default:
		return next, chainNoSalt
	}
	if r.from != from || r.link != r.hash {
		return next, chainBadLink
	}
	if r.rec <= s.rec {
		if r.link != r.twin {
			return next, chainNotTwin
		}
		return next, chainAgain
	}
	next.rec, next.hash, next.link = r.rec, r.hash, r.link
	return next, chainNew
}
