//go:build ignore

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
