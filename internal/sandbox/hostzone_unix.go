//go:build !windows

package sandbox

import (
	"os"
	"strings"
)

// systemZone reads the system's zone where Linux and macOS keep it:
// /etc/localtime is a link into the zone database, whose path ends in the
// zone's name (/usr/share/zoneinfo/Europe/Paris, and
// /var/db/timezone/zoneinfo/Europe/Paris on macOS). Where it is a copy of the
// file instead, Debian and its relatives also write the name to
// /etc/timezone. "" when neither says.
func systemZone() string {
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
			return name
		}
	}
	if b, err := os.ReadFile("/etc/timezone"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}
