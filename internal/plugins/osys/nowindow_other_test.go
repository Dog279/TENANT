//go:build !windows

package osys

import (
	"os/exec"
	"testing"
)

func checkNoWindow(*testing.T, *exec.Cmd) {}
