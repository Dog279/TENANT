//go:build !windows

package sandbox

import "context"

func probeWSLOS(context.Context) (wsl, kernel string) { return "", "" }
