package sandbox

import (
	"runtime"
	"strings"
	"sync"
)

var hostZone = sync.OnceValue(func() string {
	if z := systemZone(); validZone(z) {
		return z
	}
	return ""
})

func validZone(z string) bool {
	if z == "" || len(z) > 64 || z == "Etc/Unknown" {
		return false
	}
	for _, part := range strings.Split(z, "/") {
		if part == "" {
			return false
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '+', r == '-':
			default:
				return false
			}
		}
	}
	return true
}

func withHostZone(env []string) []string {
	for _, kv := range env {
		name, _, _ := cut(kv, '=')
		if name == "TZ" || (runtime.GOOS == "windows" && strings.EqualFold(name, "TZ")) {
			return env
		}
	}
	if z := hostZone(); z != "" {
		return append(env, "TZ="+z)
	}
	return env
}
