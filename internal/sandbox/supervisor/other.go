//go:build !linux

package main

import "os"

// The supervisor runs only inside a Linux container (main.go); this file
// makes the package exist on every system, so tools that list packages agree
// across them. Run anywhere else, it fails closed.
func main() { os.Exit(125) }
