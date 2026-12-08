package sandbox

// container_idmap.go: the one place that decides a command may be uid 0 inside
// its container.
//
// Tenant's rule is that a sandboxed command is never root ON THE MACHINE. On
// every engine but one that means it is never uid 0 in the container either.
// The one is rootless Docker: the engine itself runs as an ordinary account,
// inside a user namespace where that account is uid 0 and every other id is a
// number borrowed from /etc/subuid. A folder of the account's is root's in
// there, so no other user can write it, and uid 0 in there is the account and
// nothing more: the kernel checks every file it touches as the account.
//
// So a command may be given `--user 0:0` only with a mappedRoot in hand, and a
// mappedRoot is made only here (proveMappedRoot), from the id maps a container
// of the engine printed, when they say that uid 0 and gid 0 inside are exactly
// Tenant's own uid and gid, which are not 0. Three things hold the rule:
//
//   - this file is pure: no engine, no file, no clock. Its claims are checked
//     for every map of a bounded shape (container_idmap_test.go), and are
//     written so a verifier can take them (the comments marked "claim");
//   - the type is sealed: an architecture test finds every mappedRoot made, and
//     every "0:0" written, in this package and allows these functions only;
//   - the command does not trust any of it. The container starts in
//     mappedRootGuard, a shell line that reads the maps again from inside and
//     runs the command only when they still say the same (container_argv.go).
//     A daemon swapped for a rootful one after the check gets an exit, never a
//     root shell.

import (
	"fmt"
	"strconv"
	"strings"
)

// idMapRow is one row of /proc/<pid>/uid_map or gid_map: count ids starting at
// inside are the ids starting at outside in the parent user namespace.
type idMapRow struct{ inside, outside, count uint64 }

// maxIDMapRows is more rows than the kernel writes (340).
const maxIDMapRows = 512

// parseIDMap reads an id map as the kernel prints it: rows of three plain
// decimal numbers. Anything else is an error, never a guess.
func parseIDMap(text string) ([]idMapRow, error) {
	var rows []idMapRow
	for _, line := range strings.Split(text, "\n") {
		cols := strings.Fields(line)
		if len(cols) == 0 {
			continue
		}
		if len(cols) != 3 {
			return nil, fmt.Errorf("an id map row %q is not three numbers", strings.TrimSpace(line))
		}
		var n [3]uint64
		for i, c := range cols {
			v, err := strconv.ParseUint(c, 10, 32)
			if err != nil || strconv.FormatUint(v, 10) != c {
				return nil, fmt.Errorf("an id map row %q is not three plain numbers", strings.TrimSpace(line))
			}
			n[i] = v
		}
		if len(rows) == maxIDMapRows {
			return nil, fmt.Errorf("an id map of more than %d rows", maxIDMapRows)
		}
		rows = append(rows, idMapRow{inside: n[0], outside: n[1], count: n[2]})
	}
	return rows, nil
}

// outsideID is the id in the parent namespace that id inside a container is,
// by the first row that covers it (the kernel refuses overlapping rows, so
// there is one at most).
//
// claim: ok implies there is a row r with r.inside <= id < r.inside+r.count
// and out == r.outside + (id - r.inside).
func outsideID(rows []idMapRow, id uint64) (out uint64, ok bool) {
	for _, r := range rows {
		if id >= r.inside && id-r.inside < r.count {
			return r.outside + (id - r.inside), true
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
func rootIsOnly(rows []idMapRow, own uint64) bool {
	if own == 0 {
		return false
	}
	found := false
	for _, r := range rows {
		coversRoot := r.inside == 0 && r.count > 0
		coversOwn := own >= r.outside && own-r.outside < r.count
		switch {
		case r.inside == 0 && r.outside == own && r.count == 1:
			if found {
				return false // the same row twice is not a map the kernel writes
			}
			found = true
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

// proveMappedRoot is the only maker of a mappedRoot. uidMap and gidMap are the
// maps a container of the engine printed; ownUID and ownGID are Tenant's own
// (os.Geteuid, os.Getegid), which are -1 on Windows and 0 for root: neither
// has a mapped root.
//
// claim: a non-nil result m has m.uid == ownUID != 0, m.gid == ownGID != 0,
// rootIsOnly(uidMap, m.uid) and rootIsOnly(gidMap, m.gid).
func proveMappedRoot(uidMap, gidMap []idMapRow, ownUID, ownGID int) *mappedRoot {
	if ownUID <= 0 || ownGID <= 0 || int64(ownUID) > 1<<31-1 || int64(ownGID) > 1<<31-1 {
		return nil
	}
	if !rootIsOnly(uidMap, uint64(ownUID)) || !rootIsOnly(gidMap, uint64(ownGID)) {
		return nil
	}
	return &mappedRoot{uid: uint32(ownUID), gid: uint32(ownGID)}
}

// rootUser is the only spelling of root as a run user, and mappedRootUser the
// only place it is taken from: with the evidence, or not at all.
const rootUser = "0:0"

func mappedRootUser(m *mappedRoot) (user string, ok bool) {
	if m == nil || m.uid == 0 || m.gid == 0 {
		return "", false
	}
	return rootUser, true
}

// outside is the account behind the mapped root, in uid:gid form.
func (m *mappedRoot) outside() string {
	return strconv.FormatUint(uint64(m.uid), 10) + ":" + strconv.FormatUint(uint64(m.gid), 10)
}

// mappedRootRefusal is what mappedRootGuard prints when it does not run the
// command, and mappedRootExit what it exits with.
const (
	mappedRootRefusal = "tenant: not started: uid 0 in this container is not the account that runs Tenant"
	mappedRootExit    = 126
)

// mappedRootGuard is the shell line a container given `--user 0:0` starts in.
// Its arguments are the account's uid and gid and then the command's own argv.
// It reads the first row of the container's uid map and gid map, and runs the
// command only when each says: id 0 here, for one id, is that account. On an
// engine where uid 0 is root on the machine the first row is "0 0 4294967295",
// and the command is never started. A map that cannot be read is a refusal.
const mappedRootGuard = `read -r i o n </proc/self/uid_map && [ "$i" = 0 ] && [ "$o" = "$1" ] && [ "$n" = 1 ] && ` +
	`read -r i o n </proc/self/gid_map && [ "$i" = 0 ] && [ "$o" = "$2" ] && [ "$n" = 1 ] || ` +
	`{ echo "` + mappedRootRefusal + ` (uid $1, gid $2)" >&2; exit 126; }; shift 2; exec "$@"`

// mappedRootArgv is the start of such a container's command: the guard, its
// name for $0, and the account's ids. The command's argv follows.
func mappedRootArgv(m *mappedRoot) []string {
	return []string{"sh", "-c", mappedRootGuard, "tenant-mapped-root",
		strconv.FormatUint(uint64(m.uid), 10), strconv.FormatUint(uint64(m.gid), 10)}
}
