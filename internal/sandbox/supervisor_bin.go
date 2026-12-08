package sandbox

// supervisor_bin.go: the container job supervisor (./supervisor) travels in
// Tenant (TEN-575). For each job Tenant writes it to its cache folder, checks
// its SHA-256, and mounts that one file read-only into the container as
// process 1. A Tenant update brings its own supervisor, so the image is never
// rebuilt for it.

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:generate go run gen_supervisor.go

//go:embed supbin
var supervisorFS embed.FS

// supervisorInContainer is where the supervisor is mounted.
const supervisorInContainer = "/tenant-supervisor"

// engineArch is the Go name of an engine's architecture as `docker info`
// reports it, "" for one there is no supervisor for.
func engineArch(reported string) string {
	switch reported {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}

// supervisorBinary is the embedded supervisor for arch.
func supervisorBinary(arch string) ([]byte, error) {
	b, err := supervisorFS.ReadFile("supbin/supervisor-linux-" + arch)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("this Tenant was built without its container job supervisor for linux/%s, so it cannot run a background job in the container sandbox: build it with `go generate ./internal/sandbox` before `go build`", arch)
	}
	return b, nil
}

// supervisorPath is the supervisor for arch as a file in this user's cache
// folder, written there if it is missing or its contents are not exactly the
// embedded ones: a file changed on disk is replaced, never mounted.
func supervisorPath(arch string) (string, error) {
	data, err := supervisorBinary(arch)
	if err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("container: no cache folder for the job supervisor: %w", err)
	}
	return writeSupervisor(filepath.Join(cache, "tenant", "supervisor"), data, arch)
}

// writeSupervisor makes dir/supervisor-linux-<arch>-<hash> hold exactly data:
// read-only, executable, and checked again after it is written.
func writeSupervisor(dir string, data []byte, arch string) (string, error) {
	sum := sha256.Sum256(data)
	// Readable and executable by the container's user, writable by nobody.
	path, err := writeExactFile(dir, fmt.Sprintf("supervisor-linux-%s-%x", arch, sum[:8]), data, 0o555)
	if err != nil {
		return "", fmt.Errorf("container: write the job supervisor: %w", err)
	}
	return path, nil
}
