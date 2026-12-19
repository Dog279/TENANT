// +gobra

package fleet

type frameAct int

const (
	frameDrop frameAct = iota
	frameRead
	frameTell
	frameEnd
)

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

// @ ensures owed == (gone && !wipe)
// @ decreases
func owesNotice(gone, wipe bool) (owed bool) {
	return gone && !wipe
}

type refuseAct int

const (
	refuseEnd refuseAct = iota
	refuseLeave
	refuseTell
)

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
