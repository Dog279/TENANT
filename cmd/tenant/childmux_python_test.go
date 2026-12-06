package main

import "testing"

// A fleet machine is a light agent (TEN-584): it runs commands with os_exec
// in its own shell and never offers os_python, which would need Python on
// every machine.
func TestFleetMachinesOfferNoPythonRunner(t *testing.T) {
	var sawExec bool
	for _, tool := range (childOS{}).Tools() {
		if tool.Name == "os_python" {
			t.Fatal("a fleet machine offers os_python")
		}
		sawExec = sawExec || tool.Name == "os_exec"
	}
	if !sawExec {
		t.Fatal("a fleet machine lost os_exec")
	}
}
