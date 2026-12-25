package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/plugins/osys"
)

func TestTheRealDefaultOnAMacEnforces(t *testing.T) {
	resetExecProfiles(t)
	if backend, why := realBuiltinExec(); backend != "restricted" || why != "" {
		t.Fatalf("the real start check: %s %q", backend, why)
	}
	pinned := builtinExec
	builtinExec = realBuiltinExec
	t.Cleanup(func() { builtinExec = pinned })
	home, sshKey, _ := fakeHome(t)
	c := &commonFlags{agent: "main", cfgDir: t.TempDir(), dataDir: t.TempDir(), lc: &launchConfig{}}
	if _, _, err := loadExecProfilesFromSettings(c, &pluginFlags{}); err != nil {
		t.Fatal(err)
	}
	for _, surface := range execSurfaces {
		if p := resolveExecProfile(surface, c.cfgDir, c.dataDir, ""); p.Backend != "restricted" || !p.Policy.Enforce || p.Fallback != "" {
			t.Errorf("%s: %s enforce=%v %q", surface, p.Backend, p.Policy.Enforce, p.Fallback)
		}
	}
	plain := filepath.Join(home, "plain.txt")
	if err := os.WriteFile(plain, []byte("readable"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := osys.Open(osExecConfig(c.cfgDir, c.dataDir, nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	if out, err := svc.Exec(context.Background(), "cat '"+plain+"'", 30*time.Second); err != nil || !strings.Contains(out, "readable") {
		t.Fatalf("an ordinary file: %q %v", out, err)
	}
	if out, err := svc.Exec(context.Background(), "cat '"+sshKey+"'", 30*time.Second); err == nil || strings.Contains(out, "s3cret") {
		t.Errorf("a file on the secret list was read: %q %v", out, err)
	}
	if out, err := runCronShell(context.Background(), "cat '"+sshKey+"'", c.cfgDir, c.dataDir); err == nil || strings.Contains(out, "s3cret") {
		t.Errorf("a scheduled job read a file on the secret list: %q %v", out, err)
	}
}
