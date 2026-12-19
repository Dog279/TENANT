package sandbox

import (
	"strings"
)

func containerDest(hostAbs, goos string) string {
	if goos != "windows" {
		return hostAbs
	}
	if len(hostAbs) >= 2 && hostAbs[1] == ':' && isDriveLetter(hostAbs[0]) {
		drive := strings.ToLower(hostAbs[:1])
		rest := strings.ReplaceAll(hostAbs[2:], `\`, "/")
		if !strings.HasPrefix(rest, "/") {
			rest = "/" + rest
		}
		return "/mnt/" + drive + rest
	}
	return "/mnt/host/" + strings.Trim(strings.ReplaceAll(hostAbs, `\`, "/"), "/")
}

var aliasNever = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/opt", "/proc", "/root", "/run", "/sbin", "/sys", "/usr"}

var aliasNotOver = []string{"/home", "/media", "/mnt", "/srv", "/tmp", "/var", sandboxHome}

func aliasAllowed(a mount) bool {
	if a.ctr == "/" {
		return false
	}
	under := func(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }
	for _, own := range aliasNever {
		if under(a.ctr, own) || under(own, a.ctr) {
			return false
		}
	}
	for _, own := range aliasNotOver {
		if under(own, a.ctr) {
			return false
		}
	}
	return true
}

func isDriveLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func withinHost(p, root string) bool { return within(p, root) }
