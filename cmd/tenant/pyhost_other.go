//go:build !windows

package main

var hostPythonCandidates = [][]string{{"python3"}, {"python"}}

func notPython(string) bool { return false }
