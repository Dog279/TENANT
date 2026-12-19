//go:build !windows && !linux && !darwin

package sandbox

func awaitExit(int) bool { return false }
