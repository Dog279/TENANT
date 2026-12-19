package sandbox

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

const supervisorInContainer = "/tenant-supervisor"

func engineArch(reported string) string {
	switch reported {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}

func supervisorBinary(arch string) ([]byte, error) {
	b, err := supervisorFS.ReadFile("supbin/supervisor-linux-" + arch)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("this Tenant was built without its container job supervisor for linux/%s, so it cannot run a background job in the container sandbox: build it with `go generate ./internal/sandbox` before `go build`", arch)
	}
	return b, nil
}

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

func writeSupervisor(dir string, data []byte, arch string) (string, error) {
	sum := sha256.Sum256(data)
	path, err := writeExactFile(dir, fmt.Sprintf("supervisor-linux-%s-%x", arch, sum[:8]), data, 0o555)
	if err != nil {
		return "", fmt.Errorf("container: write the job supervisor: %w", err)
	}
	return path, nil
}
