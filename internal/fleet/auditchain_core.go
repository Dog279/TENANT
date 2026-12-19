// +gobra

package fleet

const auditStart = "0000000000000000000000000000000000000000000000000000000000000000"

const maxAuditSeq uint64 = 1<<64 - 1

type auditState struct {
	prev string
	last uint64
}

type auditLine struct {
	record bool
	num    uint64
	prev   string
	hash   string
}

type auditVerdict int

const (
	auditTorn auditVerdict = iota
	auditNext
	auditNoStart
	auditNotFollow
	auditNotNext
)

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
