package procprotect

import (
	"strings"
	"testing"
)

func TestPowerShellKeepsTheScriptWhole(t *testing.T) {
	const script = `Get-ChildItem "C:\Program Files" | Select-Object -First 1`
	got := PowerShell(script)
	if !strings.HasSuffix(got, script) || !strings.HasPrefix(got, "$env:PSModulePath=") {
		t.Fatalf("PowerShell(script) = %q", got)
	}
	head := strings.TrimSuffix(got, script)
	if strings.Contains(head, `"`) || strings.Count(head, "\n") != 1 || !strings.HasSuffix(head, "\n") {
		t.Errorf("the statement before the script is %q: want one line of its own, with no double quote", head)
	}
}
