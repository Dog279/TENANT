//go:build !windows

package main

import "os/exec"

func killChildrenOnExit() {}

func breakAway(*exec.Cmd) {}
