//go:build linux || darwin

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

var realUnitDir = unitDir

func unitNames() (homeEnv, unitFile string) {
	if runtime.GOOS == "darwin" {
		return "HOME", "com.tenant.serve.plist"
	}
	return "XDG_CONFIG_HOME", "tenant.service"
}

func init() {
	unitDir = func() string { return filepath.Join(os.TempDir(), "tenant-test-no-units") }
}

func useRealUnitDir(t *testing.T) {
	t.Helper()
	prev := unitDir
	unitDir = realUnitDir
	t.Cleanup(func() { unitDir = prev })
}

func TestDoctorFixLeavesTheAccountsOwnUnitAlone(t *testing.T) {
	homeEnv, unitFile := unitNames()
	t.Setenv(homeEnv, t.TempDir())
	own := filepath.Join(realUnitDir(), unitFile)
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	const mine = "the developer's own unit\n"
	if err := os.WriteFile(own, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if spec, err := specFor(runtime.GOOS, "/opt/tenant/tenant", t.TempDir(), t.TempDir(), false); err != nil {
		t.Fatal(err)
	} else if ok, where := spec.installed(context.Background()); ok {
		t.Errorf("a test sees a unit installed at %s without asking for the real unit dir", where)
	}
	runDoctorJSON(t, "--config", t.TempDir(), "--data", t.TempDir(), "--fix")
	if b, err := os.ReadFile(own); err != nil || string(b) != mine {
		t.Errorf("doctor --fix under test changed the account's own unit: %q, %v", b, err)
	}
}
