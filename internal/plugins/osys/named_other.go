//go:build !darwin

package osys

func automounted(string) bool { return false }
