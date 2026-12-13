// +gobra

package fleet

// auditchain_core.go: whether the next line of a fleet machine's audit log
// keeps its chain, as a verified core (docs/VERIFIED-CORES.md). audit.go
// reads the files, parses each line and hashes it; this file decides.
//
// The file has no imports. The lines that start with "// @" are
// specifications: Go reads them as comments, and the Gobra verifier checks
// them against the code beside them for every input. The claims built on
// auditStep are in auditchain_claims.gobra.
//
// What the proof assumes and leaves out. A hash here is a string the caller
// computed (the SHA-256 of a line, in hex): the proof is told nothing about
// it but that two hashes are equal or not. So it does not say that SHA-256
// tells two lines apart, that the caller hashed the line it parsed, that a
// line it calls a record is one (parseAuditRecord), or that the files read
// are the log's, all of them and in order (VerifyAudit). Nor does it say
// what the chain cannot show: records cut off the end, or a log written new
// from the start by whoever can write the file.

// auditStart is the prev of the first record ever written: 64 zeros, the
// hex of a SHA-256 that is all zero bytes.
const auditStart = "0000000000000000000000000000000000000000000000000000000000000000"

// maxAuditSeq is the largest record number. No record follows it: Go's
// last+1 would wrap to 0 there, and Gobra counts without limit, so the
// code does not add past it.
const maxAuditSeq uint64 = 1<<64 - 1

// auditState is where a check of the chain stands.
type auditState struct {
	prev string // the hash of the line before; "" before the first line
	last uint64 // the number of the last record; 0 before the first
}

// auditLine is one line of the log, as the caller read it.
type auditLine struct {
	record bool   // the line is a record; otherwise it is torn, a write a crash cut short
	num    uint64 // a record's number, which is never 0
	prev   string // the hash a record names of the line before it
	hash   string // the line's own hash, which the caller computed
}

// auditVerdict is what auditStep found of a line.
type auditVerdict int

const (
	auditTorn      auditVerdict = iota // not a record: chained through, and counted
	auditNext                          // the record keeps the chain
	auditNoStart                       // the log's first line is record 1, and it does not name auditStart
	auditNotFollow                     // the record does not name the hash of the line before it
	auditNotNext                       // the record's number is not one more than the last record's
)

// nextSeq reports whether num is the number after last. It adds only below
// maxAuditSeq: Go's last+1 wraps to 0 there, and the assert holds the code
// to that, since Gobra's own numbers do not wrap.
//
// @ requires 0 <= last && last <= maxAuditSeq && 0 <= num && num <= maxAuditSeq
// @ ensures res == (num == last+1)
// @ decreases
func nextSeq(last uint64, num uint64) (res bool) {
	if last == maxAuditSeq {
		return false
	}
	// @ assert last+1 <= maxAuditSeq
	return num == last+1
}

// auditStep takes the next line of a log. A line that is not a record is
// chained to like any other, so the record after it tells whether it was
// there when that record was written. The start value is asked only of a
// record 1 that is the log's first line: a log whose oldest files were
// removed starts at a later record, which names a line nobody has.
//
// claim: a record is taken exactly when it names the hash of the line before
// it (auditStart, for record 1 as the first line), and its number is one
// more than the last record's (any, for the first record). A line that is
// not a record is always taken, and moves the chain to its hash. What is not
// taken leaves the state as it was, and says which test it failed. Checked
// by Gobra. The two ranges it requires are what a uint64 is: Go's type
// keeps them at every call.
//
// @ requires 0 <= s.last && s.last <= maxAuditSeq && 0 <= l.num && l.num <= maxAuditSeq
// @ ensures (v == auditTorn) == !l.record
// @ ensures !l.record ==> next.prev == l.hash && next.last == s.last
// @ ensures l.record ==> (v == auditNext) == ((s.prev == "" && l.num == 1 ==> l.prev == auditStart) && (s.prev != "" ==> l.prev == s.prev) && (s.last != 0 ==> l.num == s.last+1))
// @ ensures v == auditNext ==> next.prev == l.hash && next.last == l.num
// @ ensures v != auditTorn && v != auditNext ==> next == s
// @ ensures v == auditNoStart ==> s.prev == "" && l.num == 1 && l.prev != auditStart
// @ ensures v == auditNotFollow ==> s.prev != "" && l.prev != s.prev
// @ ensures v == auditNotNext ==> s.last != 0 && l.num != s.last+1
// @ decreases
func auditStep(s auditState, l auditLine) (next auditState, v auditVerdict) {
	if !l.record {
		return auditState{prev: l.hash, last: s.last}, auditTorn
	}
	switch {
	case s.prev == "" && l.num == 1 && l.prev != auditStart:
		return s, auditNoStart
	case s.prev != "" && l.prev != s.prev:
		return s, auditNotFollow
	case s.last != 0 && !nextSeq(s.last, l.num):
		return s, auditNotNext
	}
	return auditState{prev: l.hash, last: l.num}, auditNext
}
