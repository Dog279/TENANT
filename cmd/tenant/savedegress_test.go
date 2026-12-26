package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
)

func TestAnUnattendedRunObeysTheSavedEgressPermission(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	fromFile := "os_python arguments contain sensitive data from local_file. This check is separate from os_python's own permission."
	fromVault := "memory_search arguments contain sensitive data from vault. This check is separate from memory_search's own permission."
	for _, tc := range []struct {
		name     string
		settings string
		detail   string
		want     bool
	}{
		{"nothing saved: refused", "", fromFile, false},
		{"saved ask: refused", `{"permissions":{"egress":"ask"}}`, fromFile, false},
		{"saved deny: refused", `{"permissions":{"egress":"deny"}}`, fromFile, false},
		{"saved allow: allowed", `{"permissions":{"egress":"allow"}}`, fromFile, true},
		{"another category allowed: refused", `{"permissions":{"exec":"allow"}}`, fromFile, false},
		{"a file that does not parse: refused", `{"permissions":`, fromFile, false},
		{"saved allow, a vault secret into a tool that is not for one: refused", `{"permissions":{"egress":"allow"}}`, fromVault, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgDir := t.TempDir()
			if tc.settings != "" {
				if err := os.WriteFile(settingsPath(cfgDir, "main"), []byte(tc.settings), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			confirm := savedEgressConfirm(cfgDir, "main", "orchestrate", log)
			if got := confirm(context.Background(), "sensitive_egress", tc.detail); got != tc.want {
				t.Fatalf("confirm = %v, want %v", got, tc.want)
			}
		})
	}
}
