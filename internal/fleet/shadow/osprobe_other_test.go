//go:build !windows && !linux

package shadow

func sqliteTempFiles() (names []string, supported bool) { return nil, false }

func processMemory() (now, peak uint64, ok bool) { return 0, 0, false }
