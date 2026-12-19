package sandbox

import (
	"fmt"
	"strconv"
	"strings"
)

const maxIDMapRows = 512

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
		var n [3]uint32
		for i, c := range cols {
			v, err := strconv.ParseUint(c, 10, 32)
			if err != nil || strconv.FormatUint(v, 10) != c {
				return nil, fmt.Errorf("an id map row %q is not three plain numbers", strings.TrimSpace(line))
			}
			n[i] = uint32(v)
		}
		if len(rows) == maxIDMapRows {
			return nil, fmt.Errorf("an id map of more than %d rows", maxIDMapRows)
		}
		rows = append(rows, idMapRow{inside: n[0], outside: n[1], count: n[2]})
	}
	return rows, nil
}

const rootUser = "0:0"

func mappedRootUser(m *mappedRoot) (user string, ok bool) {
	if m == nil || m.uid == 0 || m.gid == 0 {
		return "", false
	}
	return rootUser, true
}

func (m *mappedRoot) outside() string {
	return strconv.FormatUint(uint64(m.uid), 10) + ":" + strconv.FormatUint(uint64(m.gid), 10)
}

const (
	mappedRootRefusal = "tenant: not started: uid 0 in this container is not the account that runs Tenant"
	mappedRootExit    = 126
)

const mappedRootGuard = `read -r i o n </proc/self/uid_map && [ "$i" = 0 ] && [ "$o" = "$1" ] && [ "$n" = 1 ] && ` +
	`read -r i o n </proc/self/gid_map && [ "$i" = 0 ] && [ "$o" = "$2" ] && [ "$n" = 1 ] || ` +
	`{ echo "` + mappedRootRefusal + ` (uid $1, gid $2)" >&2; exit 126; }; shift 2; exec "$@"`

func mappedRootArgv(m *mappedRoot) []string {
	return []string{"sh", "-c", mappedRootGuard, "tenant-mapped-root",
		strconv.FormatUint(uint64(m.uid), 10), strconv.FormatUint(uint64(m.gid), 10)}
}
