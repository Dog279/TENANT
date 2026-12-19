//go:build !windows

package procprotect

import "os"

func exit(code int) { os.Exit(code) }

func helperIfAsked() {}

func victimBefore() {}

func squat() {}
