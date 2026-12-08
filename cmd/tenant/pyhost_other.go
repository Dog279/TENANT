//go:build !windows

package main

// hostPythonCandidates is what os_python runs on the host, first found first.
var hostPythonCandidates = [][]string{{"python3"}, {"python"}}

// notPython rules nothing out here: only Windows has programs named python
// that are not Python (pyhost_windows.go).
func notPython(string) bool { return false }
