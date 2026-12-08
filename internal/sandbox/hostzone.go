package sandbox

import (
	"runtime"
	"strings"
	"sync"
)

// A container's clock is UTC unless it is told otherwise, so the time a
// command printed in the container sandbox was hours off the time Tenant
// showed beside it (a job's own "started 16:47", its output saying 00:47).
// TZ is on every profile's safe list, but a machine seldom has it set: the
// zone is the system's setting, not a variable. So where TZ is not set, the
// docker CLI is given the system's zone under that name (withHostZone), and a
// profile that forwards TZ carries it in; the image has the zone database.
// A machine whose zone cannot be named leaves the container on UTC, as before.

// hostZone is this machine's time zone as an IANA name ("Europe/Paris"), ""
// when the system does not say. Looked up once. A variable for the tests.
var hostZone = sync.OnceValue(func() string {
	if z := systemZone(); validZone(z) {
		return z
	}
	return ""
})

// validZone reports whether z reads as an IANA zone name: letters, digits and
// "_+-" in parts joined by "/". ICU's name for a zone it cannot tell,
// Etc/Unknown, is not one.
func validZone(z string) bool {
	if z == "" || len(z) > 64 || z == "Etc/Unknown" {
		return false
	}
	for _, part := range strings.Split(z, "/") {
		if part == "" {
			return false
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '+', r == '-':
			default:
				return false
			}
		}
	}
	return true
}

// withHostZone adds TZ, the machine's zone, to env when env has no TZ of its
// own. A TZ that is set, even to nothing, is the operator's and is kept.
func withHostZone(env []string) []string {
	for _, kv := range env {
		name, _, _ := cut(kv, '=')
		if name == "TZ" || (runtime.GOOS == "windows" && strings.EqualFold(name, "TZ")) {
			return env
		}
	}
	if z := hostZone(); z != "" {
		return append(env, "TZ="+z)
	}
	return env
}
