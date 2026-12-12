// +gobra

package fleet

// refuse_core.go: what the master does with a link when fleet.json no longer
// says its machine is confirmed, as a verified core (docs/VERIFIED-CORES.md).
// manager.go asks fleet.json, takes the one step on the link's told flag,
// sends the notice and closes the session; this file decides.
//
// The file has no imports. The lines that start with "// @" are
// specifications: Go reads them as comments, and the Gobra verifier checks
// them against the code beside them for every input. The claims built on
// these functions are in refuse_claims.gobra.
//
// What the proof assumes and leaves out. Each function here is one decision,
// taken on values its caller read a moment before: the proof says what is
// decided for those values, and nothing about when. It does not say that
// the caller hands over what fleet.json said, or does what is answered
// (manager.go is not verified: tests hold it); that fleet.json still reads
// the same when the decision is acted on; that link.told changes in one step
// (that is sync/atomic's CompareAndSwap, in link.refuse); in what order the
// goroutines of a link send, wait and close; or that a link's end is
// recorded once (sync.Once, in guard.Close).

// frameAct is what the guard does with one frame it has read from a machine.
type frameAct int

const (
	// frameDrop: not passed on, and the link is not ended. While
	// fleet.json cannot be read, the guard takes from a dropped frame which
	// request of the master's it answers, and answers that request itself;
	// and a machine's ask for a decision (fleet/confirm) it answers no
	// (guard.unread, in manager.go): nothing of the frame reaches the session.
	frameDrop frameAct = iota
	frameRead          // the machine is confirmed: the frame goes on to the guard's other checks
	frameTell          // not passed on, and the machine is handed to refuse (link.tell)
	frameEnd           // not passed on, and the link is ended at once
)

// frameStep decides what the guard does with a frame. The first three
// arguments are the tests the guard makes of what Store.Check answered for
// the machine, taken in this order: confirmed (no error), unreadable
// (ErrUnreadable), gone (ErrRevoked or ErrUnknown). With none of them the
// machine is paused or pending, or the answer is an error of another kind.
// told is link.told as the guard read it.
//
// claim: a frame is read only when the machine is confirmed. While fleet.json
// cannot be read the frame is dropped and the link is not ended. A gone
// machine's frame is dropped too, and its link is never ended here: it is
// handed to refuse while told is false, and left to the call that is telling
// it after. Everything else ends the link at once. Checked by Gobra.
//
// @ ensures (a == frameRead) == confirmed
// @ ensures !confirmed && unreadable ==> a == frameDrop
// @ ensures !confirmed && !unreadable && gone ==> (told ==> a == frameDrop) && (!told ==> a == frameTell)
// @ ensures !confirmed && !unreadable && !gone ==> a == frameEnd
// @ decreases
func frameStep(confirmed, unreadable, gone, told bool) (a frameAct) {
	switch {
	case confirmed:
		return frameRead
	case unreadable:
		return frameDrop
	case gone:
		if told {
			return frameDrop
		}
		return frameTell
	}
	return frameEnd
}

// owesNotice reports whether a machine that is refused its link is owed the
// "revoked" notice. gone is as for frameStep. wipe says the machine's record
// marks it as removed by the operator: that one dials again and is told
// "removed" instead. link.refuse also passes wipe for a record it cannot
// read at that moment, which may be such a one.
//
// claim: the notice is owed exactly when the machine is gone and wipe is
// false. Checked by Gobra.
//
// @ ensures owed == (gone && !wipe)
// @ decreases
func owesNotice(gone, wipe bool) (owed bool) {
	return gone && !wipe
}

// refuseAct is what one call of link.refuse does to the link.
type refuseAct int

const (
	refuseEnd   refuseAct = iota // the machine is not told: the link is ended at once
	refuseLeave                  // another call is telling the machine, and that call ends the link
	refuseTell                   // this call tells the machine, gives it its second, and ends the link
)

// refuseStep decides what one call of link.refuse does. won says that this
// call took link.told from false to true, which refuse tries only for a
// machine that owesNotice.
//
// claim: a call tells exactly when the machine is owed the notice and the
// call won told. One that is owed the notice and did not win leaves the
// link alone. A machine that is not owed the notice has its link ended at
// once, whatever won says. Checked by Gobra.
//
// @ ensures (r == refuseTell) == (gone && !wipe && won)
// @ ensures (r == refuseLeave) == (gone && !wipe && !won)
// @ ensures (r == refuseEnd) == !(gone && !wipe)
// @ decreases
func refuseStep(gone, wipe, won bool) (r refuseAct) {
	switch {
	case !owesNotice(gone, wipe):
		return refuseEnd
	case won:
		return refuseTell
	}
	return refuseLeave
}
