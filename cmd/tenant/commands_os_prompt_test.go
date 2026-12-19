package main

import (
	"slices"
	"strings"
	"testing"

	"tenant/internal/plugins/osys"
)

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
