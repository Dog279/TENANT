//go:build ignore

// gen_supervisor.go builds the container job supervisor (./supervisor) for
// the two Linux architectures a sandbox engine runs, into supbin/, where
// supervisor_bin.go embeds them (TEN-575). `go generate ./internal/sandbox`
// runs it, and release builds run that first. The build is reproducible: the
// same Go and source give the same bytes, and so the same hash.
package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"tenant/internal/procprotect"
)

func main() {
	for _, arch := range []string{"amd64", "arm64"} {
		out := filepath.Join("supbin", "supervisor-linux-"+arch)
		c := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -buildid=", "-o", out, "./supervisor")
		c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := procprotect.Run(c); err != nil {
			log.Fatalf("build the supervisor for linux/%s: %v", arch, err)
		}
	}
}
