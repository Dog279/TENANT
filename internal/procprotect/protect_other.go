//go:build !linux && !windows && !darwin

package procprotect

func protect() []Control { return nil }

func system() []string { return nil }

const systemIsOfTheProcess = false

func reread(string) (found string, whole bool) { return "", false }
