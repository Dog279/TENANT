//go:build !windows && !linux

package secrets

func noDump([]byte) error { return nil }
