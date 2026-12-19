package sandbox

import (
	"testing"

	"tenant/internal/procprotect"
)

func TestShellArgvTakesRelativeModuleFoldersOut(t *testing.T) {
	argv := ShellArgv("Get-Date")
	if got, want := argv[len(argv)-1], procprotect.PowerShell("Get-Date"); got != want || argv[0] != "powershell.exe" {
		t.Fatalf("ShellArgv = %q; want powershell.exe running %q", argv, want)
	}
}
