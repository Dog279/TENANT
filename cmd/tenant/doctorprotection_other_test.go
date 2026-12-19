//go:build !windows && !linux

package main

import "testing"

const doneByDoctorItself = ""

func undoFromOutside(*testing.T, string) (env []string, undo func(t *testing.T, pid int), found string) {
	return nil, nil, ""
}

func removeTestExclusion(*testing.T, string) {}
