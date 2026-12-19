// +gobra

package store

const genesisLink = "0000000000000000000000000000000000000000000000000000000000000000"

const maxRec int64 = 1<<63 - 1

const minRec int64 = -1 << 63

type chainState struct {
	rec    int64
	hash   string
	link   string
	file   bool
	closed bool
}

type chainContent int

const (
	contentSalted chainContent = iota
	contentTomb
	contentNoHash
	contentChanged
	contentNoSalt
)

type chainRecord struct {
	fresh    bool
	file     bool
	bare     bool
	chained  bool
	rec      int64
	hash     string
	content  chainContent
	prior    string
	hasPrior bool
	twin     string
	hasTwin  bool
	from     string
	link     string
}

type chainVerdict int

const (
	chainNew chainVerdict = iota
	chainAgain
	chainClosing
	chainCutShort
	chainBadClosing
	chainUnchained
	chainOutOfOrder
	chainMissing
	chainInvalid
	chainNoHash
	chainChanged
	chainNoSalt
	chainBadLink
	chainNotTwin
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

// @ ensures res == (s.file && !s.closed)
// @ decreases
func chainOpen(s chainState) (res bool) {
	return s.file && !s.closed
}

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
