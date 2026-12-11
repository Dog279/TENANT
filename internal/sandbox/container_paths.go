package sandbox

// container_paths.go holds the PURE path mapping the container backend uses, so
// container_paths_test.go can pin the Windows mapping on any OS. The actual
// filesystem canonicalisation — which resolves and rejects reparse points, and
// so must make real OS calls — is in the build-tagged container_paths_windows.go
// and container_paths_other.go.

import (
	"strings"
)

// containerDest maps a canonical, absolute HOST path to the container path it is
// mounted at (plan §3.5). On Windows, C:\x\y becomes /mnt/c/x/y, the WSL
// convention the model already knows; the drive is lower-cased. Elsewhere the
// path is used unchanged. It is only ever a DESTINATION: a source is always the
// native host path, never this form (the probe showed /mnt/c as a source lands
// on the wrong disk).
func containerDest(hostAbs, goos string) string {
	if goos != "windows" {
		return hostAbs
	}
	// Parse the drive letter directly rather than with filepath.VolumeName, which
	// only recognises Windows drives when the host itself is Windows — this pure
	// mapping runs cross-OS (tests and the Linux/macOS CI runners).
	if len(hostAbs) >= 2 && hostAbs[1] == ':' && isDriveLetter(hostAbs[0]) {
		drive := strings.ToLower(hostAbs[:1])
		rest := strings.ReplaceAll(hostAbs[2:], `\`, "/")
		if !strings.HasPrefix(rest, "/") {
			rest = "/" + rest
		}
		return "/mnt/" + drive + rest
	}
	// A UNC or driveless path: the caller rejects these before mapping, but map
	// defensively under a distinct prefix so a leak is obvious, never silent.
	return "/mnt/host/" + strings.Trim(strings.ReplaceAll(hostAbs, `\`, "/"), "/")
}

// aliasNever are the image's own software and configuration and the
// kernel's filesystems. A folder is never mounted a second time at one of
// them, above one or inside one: a Mac's /etc is a link, and a grant named
// /etc would otherwise be laid over the container's /etc, where the engine
// then cannot put the hostname and the run does not start; one named
// /etc/ssl would replace the image's certificates with the Mac's.
var aliasNever = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/opt", "/proc", "/root", "/run", "/sbin", "/sys", "/usr"}

// aliasNotOver are the folders of the image and of the backend that a grant
// may sit inside under its second name and may not replace: the two the
// backend mounts a filesystem of its own at (/tmp and the command's home),
// and the image's own. /tmp/demo and /var/folders/… are what the second
// name is for.
var aliasNotOver = []string{"/home", "/media", "/mnt", "/srv", "/tmp", "/var", sandboxHome}

// aliasAllowed reports whether a folder may be mounted a second time at a,
// the name it was granted under (containerAlias). The second name is a
// convenience, so it gives way wherever it could change what the container
// has of its own (aliasNever, aliasNotOver): the folder is then reached at
// its resolved path alone, as before there was a second name, and the run is
// never worse off for it. A container's paths are matched as written; they
// are Linux's.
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

// withinHost reports whether p is root or inside it, both absolute, matched the
// way the host filesystem does: case-insensitively on Windows and macOS. It is
// the deny-root check for a mount source.
func withinHost(p, root string) bool { return within(p, root) }
