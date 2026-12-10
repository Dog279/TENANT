package sandbox

import (
	"testing"

	"tenant/internal/procprotect"
)

// The host backend, the Windows sandbox and background jobs all start
// PowerShell with the argv ShellArgv builds. Its script is the one
// procprotect.PowerShell returns, which keeps a module planted in the
// command's directory from being loaded (TEN-642).
func TestShellArgvTakesRelativeModuleFoldersOut(t *testing.T) {
	argv := ShellArgv("Get-Date")
	if got, want := argv[len(argv)-1], procprotect.PowerShell("Get-Date"); got != want || argv[0] != "powershell.exe" {
		t.Fatalf("ShellArgv = %q; want powershell.exe running %q", argv, want)
	}
}
