package main

import (
	"slices"
	"strings"
	"testing"

	"tenant/internal/plugins/osys"
)

// `tenant os` tells the model what its tools are for. Every tool of the os
// service that runs something is named there: the prompt named os_exec alone
// after os_process and os_python were added, so a model asked to follow a
// background job had to find the tool by its description.
func TestOneShotOSPromptNamesTheToolsThatRunThings(t *testing.T) {
	var tools []string
	for _, sp := range osys.NewDispatcher(nil, osys.Policy{}).Tools() {
		tools = append(tools, sp.Name)
	}
	for _, name := range []string{"os_exec", "os_process", "os_python"} {
		if !slices.Contains(tools, name) {
			t.Errorf("the os service has no tool named %s any more: name what replaced it in the prompt", name)
		}
		if !strings.Contains(oneShotOSPrompt, name) {
			t.Errorf("the prompt does not name %s", name)
		}
	}
}
