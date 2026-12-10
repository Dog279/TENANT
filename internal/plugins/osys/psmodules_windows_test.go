package osys

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command Tenant runs through Windows PowerShell never loads a module from
// a folder named by a relative entry of the module search path. PowerShell
// looks a relative entry up from the directory the command runs in, which the
// model chooses, so a module planted there ran as whoever Tenant runs as: as
// SYSTEM for a service, whose search path PowerShell itself starts with a
// relative entry (TEN-642).
func TestPowerShellChildLoadsNoModuleFromARelativeFolder(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "planted", "Modules", "TenantProbe")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "function tenant-probe-command { 'PLANTED-MODULE-RAN' }\r\nExport-ModuleMember -Function tenant-probe-command\r\n"
	if err := os.WriteFile(filepath.Join(mod, "TenantProbe.psm1"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// What a service's PowerShell is given: a relative entry in front of the
	// machine's own folders.
	t.Setenv("PSModulePath", `planted\Modules;`+os.Getenv("PSModulePath"))

	out, _ := realRunner(WithWorkDir(context.Background(), dir), "$env:PSModulePath; tenant-probe-command", time.Minute)
	if strings.Contains(out, "PLANTED-MODULE-RAN") {
		t.Fatalf("a module planted in the command's directory ran:\n%s", out)
	}
	path, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	path = strings.TrimSpace(path)
	if path == "" {
		t.Fatalf("the command printed no module search path:\n%s", out)
	}
	for _, entry := range strings.Split(path, ";") {
		// The path ends with one ; more than its folders (procprotect.PowerShell).
		if entry != "" && !filepath.IsAbs(entry) {
			t.Errorf("the module search path still has the relative entry %q: %s", entry, path)
		}
	}
}
