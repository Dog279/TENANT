package config

import (
	"testing"
)

func TestPersistLaunchConfigPreservesConcurrentWrites(t *testing.T) {
	dir := t.TempDir()

	boot := &Launch{}
	if err := boot.Save(dir); err != nil {
		t.Fatal(err)
	}

	fresh, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Provider = "zai"
	fresh.MCPRemotes = []string{"https://example.com/mcp"}
	if err := fresh.Save(dir); err != nil {
		t.Fatal(err)
	}

	if err := Persist(dir, boot, func(lc *Launch) {
		lc.Relay.Enabled = true
		lc.Relay.OperatorID = "op1"
	}); err != nil {
		t.Fatal(err)
	}

	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "zai" || len(got.MCPRemotes) != 1 {
		t.Fatalf("other writer's fields clobbered: provider=%q remotes=%v", got.Provider, got.MCPRemotes)
	}
	if !got.Relay.Enabled || got.Relay.OperatorID != "op1" {
		t.Fatalf("persisted change missing: %+v", got.Relay)
	}
	if !boot.Relay.Enabled {
		t.Fatal("in-memory copy not updated")
	}
}
