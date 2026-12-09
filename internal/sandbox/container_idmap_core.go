// +gobra

package sandbox

// container_idmap_core.go: the decision that a command may be uid 0 inside its
// container, as a verified core (docs/VERIFIED-CORES.md). The reasons for
// the rule are in container_idmap.go.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on these functions are in container_idmap_claims.gobra.

// idMapRow is one row of /proc/<pid>/uid_map or gid_map: count ids starting at
// inside are the ids starting at outside in the parent user namespace. The
// kernel writes 32-bit numbers and the fields hold no other, so every sum below
// fits in 64 bits (TEN-645).
type idMapRow struct{ inside, outside, count uint32 }

/*@
// Gobra does not know that an unsigned number is never negative, or where it
// stops. isUint64 and rowOK say it, each function below requires it of its
// inputs, and Go's types keep it at every call.
ghost
decreases
pure func isUint64(x uint64) bool {
	return 0 <= x && x <= 18446744073709551615
}

ghost
decreases
pure func rowOK(r idMapRow) bool {
	return 0 <= r.inside && r.inside <= 4294967295 &&
		0 <= r.outside && r.outside <= 4294967295 &&
		0 <= r.count && r.count <= 4294967295
}

// covers: the row maps id, an id inside the container.
ghost
decreases
pure func covers(r idMapRow, id uint64) bool {
	return id >= uint64(r.inside) && id-uint64(r.inside) < uint64(r.count)
}

// reaches: the row maps some id inside to own, an id outside.
ghost
decreases
pure func reaches(r idMapRow, own uint64) bool {
	return own >= uint64(r.outside) && own-uint64(r.outside) < uint64(r.count)
}

// isRootRow: the row maps id 0 inside to own, and no other id.
ghost
decreases
pure func isRootRow(r idMapRow, own uint64) bool {
	return r.inside == 0 && uint64(r.outside) == own && r.count == 1
}

// onlyRoot is what rootIsOnly promises: own is not 0, one row is the root row
// for own, and no other row covers id 0 inside or reaches own outside.
ghost
requires acc(rows, _)
decreases
pure func onlyRoot(rows []idMapRow, own uint64) bool {
	return own != 0 && exists k int :: 0 <= k && k < len(rows) && isRootRow(rows[k], own) &&
		(forall j int :: 0 <= j && j < len(rows) && j != k ==> !covers(rows[j], 0) && !reaches(rows[j], own))
}
@*/

// outsideID is the id in the parent namespace that id inside a container is,
// by the first row that covers it (the kernel refuses overlapping rows, so
// there is one at most).
//
// claim: ok implies there is a row r with r.inside <= id < r.inside+r.count
// and out == r.outside + (id - r.inside). Checked by Gobra, with more: r is
// the first such row, the sum does not wrap, and without ok no row covers id.
//
// @ preserves acc(rows, 1/4)
// @ requires forall k int :: 0 <= k && k < len(rows) ==> rowOK(rows[k])
// @ requires isUint64(id)
// @ ensures isUint64(out)
// @ ensures ok ==> exists k int :: 0 <= k && k < len(rows) && covers(rows[k], id) && out == uint64(rows[k].outside) + (id - uint64(rows[k].inside)) && (forall j int :: 0 <= j && j < k ==> !covers(rows[j], id))
// @ ensures !ok ==> out == 0 && forall j int :: 0 <= j && j < len(rows) ==> !covers(rows[j], id)
// @ decreases
func outsideID(rows []idMapRow, id uint64) (out uint64, ok bool) {
	// @ invariant acc(rows, 1/4)
	// @ invariant forall k int :: 0 <= k && k < len(rows) ==> rowOK(rows[k])
	// @ invariant forall j int :: 0 <= j && j < i0 && j < len(rows) ==> !covers(rows[j], id)
	// @ decreases len(rows) - i0
	for _, r := range rows /*@ with i0 @*/ {
		if id >= uint64(r.inside) && id-uint64(r.inside) < uint64(r.count) {
			return uint64(r.outside) + (id - uint64(r.inside)), true
		}
	}
	return 0, false
}

// rootIsOnly reports whether id 0 inside is own outside, by a row that maps
// that one id and no other, and whether no other row reaches id 0 inside or
// own outside. The last part is what "and nothing more" means: no second id in
// the container is the account, and id 0 is not also something else.
//
// claim: rootIsOnly(rows, own) implies own != 0, and outsideID(rows, 0) ==
// (own, true), and for every id != 0, outsideID(rows, id) != (own, true).
// Checked by Gobra: onlyRoot here, and claimRootIsOnly in the claims file.
//
// @ preserves acc(rows, 1/4)
// @ requires forall k int :: 0 <= k && k < len(rows) ==> rowOK(rows[k])
// @ requires isUint64(own)
// @ ensures res ==> onlyRoot(rows, own)
// @ decreases
func rootIsOnly(rows []idMapRow, own uint64) (res bool) {
	if own == 0 {
		return false
	}
	found := false
	// @ ghost at := -1
	// @ invariant acc(rows, 1/4)
	// @ invariant forall k int :: 0 <= k && k < len(rows) ==> rowOK(rows[k])
	// @ invariant found ==> 0 <= at && at < i0 && at < len(rows) && isRootRow(rows[at], own)
	// @ invariant forall j int :: 0 <= j && j < i0 && j < len(rows) && (!found || j != at) ==> !covers(rows[j], 0) && !reaches(rows[j], own)
	// @ decreases len(rows) - i0
	for _, r := range rows /*@ with i0 @*/ {
		coversRoot := r.inside == 0 && r.count > 0
		coversOwn := own >= uint64(r.outside) && own-uint64(r.outside) < uint64(r.count)
		switch {
		case r.inside == 0 && uint64(r.outside) == own && r.count == 1:
			if found {
				return false // the same row twice is not a map the kernel writes
			}
			found = true
			// @ at = i0
		case coversRoot || coversOwn:
			return false
		}
	}
	return found
}

// mappedRoot is the evidence that uid 0 and gid 0 inside a container of this
// engine are the account Tenant runs as: uid and gid are that account's, on
// the machine, and neither is 0. Only proveMappedRoot makes one.
type mappedRoot struct{ uid, gid uint32 }

// maxOwnID is the largest uid or gid an account can have for a mapped root. It
// is a named constant because Gobra works out a shift only in one.
const maxOwnID = 1<<31 - 1

// proveMappedRoot is the only maker of a mappedRoot. uidMap and gidMap are the
// maps a container of the engine printed; ownUID and ownGID are Tenant's own
// (os.Geteuid, os.Getegid), which are -1 on Windows and 0 for root: neither
// has a mapped root.
//
// claim: a non-nil result m has m.uid == ownUID != 0, m.gid == ownGID != 0,
// rootIsOnly(uidMap, m.uid) and rootIsOnly(gidMap, m.gid). Checked by Gobra,
// with onlyRoot for what rootIsOnly promises.
//
// @ preserves acc(uidMap, 1/4) && acc(gidMap, 1/4)
// @ requires forall k int :: 0 <= k && k < len(uidMap) ==> rowOK(uidMap[k])
// @ requires forall k int :: 0 <= k && k < len(gidMap) ==> rowOK(gidMap[k])
// @ ensures m != nil ==> acc(m) && 0 < ownUID && ownUID <= maxOwnID && 0 < ownGID && ownGID <= maxOwnID && int(m.uid) == ownUID && int(m.gid) == ownGID
// @ ensures m != nil ==> onlyRoot(uidMap, uint64(m.uid)) && onlyRoot(gidMap, uint64(m.gid))
// @ decreases
func proveMappedRoot(uidMap, gidMap []idMapRow, ownUID, ownGID int) (m *mappedRoot) {
	if ownUID <= 0 || ownGID <= 0 || int64(ownUID) > maxOwnID || int64(ownGID) > maxOwnID {
		return nil
	}
	if !rootIsOnly(uidMap, uint64(ownUID)) || !rootIsOnly(gidMap, uint64(ownGID)) {
		return nil
	}
	return &mappedRoot{uid: uint32(ownUID), gid: uint32(ownGID)}
}
