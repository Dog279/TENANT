//go:build !windows && !linux && !darwin

package sandbox

// awaitExit has no form on this system: an exit is not seen before it is
// reaped, so nothing is known of pid and nothing is done with it.
func awaitExit(int) bool { return false }
