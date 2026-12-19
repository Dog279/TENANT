package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/logs"
	"tenant/internal/procprotect"
)

func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func notStartedIn(t *testing.T, f gateFixture, id string) string {
	t.Helper()
	root := filepath.Join(f.c.dataDir, "logs")
	if _, err := os.Stat(filepath.Join(root, "logbook.db")); err != nil {
		return ""
	}
	var found bytes.Buffer
	if err := runLogs(context.Background(), []string{"query", "provider:system id:" + id, "--log-dir", root, "--data", f.c.dataDir, "--config", t.TempDir()}, &found); err != nil {
		t.Fatalf("tenant logs query: %v", err)
	}
	if !strings.Contains(found.String(), "did not start") {
		return ""
	}
	return found.String()
}

func TestServeSaysWhyItDidNotStart(t *testing.T) {
	ctx := context.Background()
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev); logs.Install(nil) })
	embed := closedAddr(t)
	run := func(t *testing.T, f gateFixture, config string, extra ...string) error {
		t.Helper()
		t.Setenv("HOME", filepath.Dir(f.c.cfgDir))
		t.Setenv("USERPROFILE", filepath.Dir(f.c.cfgDir))
		if config != "" {
			if err := os.WriteFile(launchConfigPath(f.c.cfgDir), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := serveOnce(ctx, append([]string{"--config", f.c.cfgDir, "--data", f.c.dataDir}, extra...))
		if err == nil {
			t.Fatal("serve started")
		}
		return err
	}
	noEmbedder := []string{"--backend", "vllm", "--vllm-endpoint", "http://" + closedAddr(t), "--vllm-model", "m",
		"--embed-endpoint", "http://" + embed, "--embed-model", "e"}

	t.Run("a config.json that does not load", func(t *testing.T) {
		f := newGateFixture(t, procprotect.Report{}, "", false)
		err := run(t, f, `{not json`)
		book := notStartedIn(t, f, "3011")
		if len(*f.systemLog) != 1 || !strings.Contains((*f.systemLog)[0], "(serve) did not start") || !strings.Contains((*f.systemLog)[0], err.Error()) {
			t.Errorf("the system's log: %q, want one line with %q", *f.systemLog, err)
		}
		if !strings.Contains(book, "serve did not start") || !strings.Contains(book, "config.json") {
			t.Errorf("Tenant's log, for the error %q:\n%s", err, book)
		}
	})

	t.Run("no embedding server", func(t *testing.T) {
		f := newGateFixture(t, procprotect.Report{}, "", false)
		err := run(t, f, "", noEmbedder...)
		if !strings.Contains(err.Error(), "EMBEDDINGS DOWN") {
			t.Fatalf("serve failed on something else: %v", err)
		}
		line := "the embedding server at http://" + embed + " did not answer"
		book := notStartedIn(t, f, "3011")
		if len(*f.systemLog) != 1 {
			t.Fatalf("the system's log got %d lines: %q", len(*f.systemLog), *f.systemLog)
		}
		for name, got := range map[string]string{"the system's log": (*f.systemLog)[0], "Tenant's log": book} {
			if !strings.Contains(got, line) || !strings.Contains(got, "--allow-no-memory") || strings.Contains(got, "EMBEDDINGS DOWN") {
				t.Errorf("%s: want %q and no banner:\n%s", name, line, got)
			}
		}
	})

	t.Run("at a terminal", func(t *testing.T) {
		f := newGateFixture(t, procprotect.Report{}, "", true)
		run(t, f, "", noEmbedder...)
		if len(*f.systemLog) != 0 || notStartedIn(t, f, "3011") != "" {
			t.Errorf("a serve at a terminal wrote its error to a log: system %q, Tenant's:\n%s", *f.systemLog, notStartedIn(t, f, "3011"))
		}
	})

	t.Run("a process protection", func(t *testing.T) {
		f := newGateFixture(t, offReport("test.a", "operation not permitted"), "", false)
		if err := run(t, f, ""); refusal(err) == nil {
			t.Fatalf("serve failed on something else: %v", err)
		}
		if len(*f.systemLog) != 1 || notStartedIn(t, f, "3030") == "" || notStartedIn(t, f, "3011") != "" {
			t.Errorf("want the one record, system 3030: system log %q, 3011:\n%s", *f.systemLog, notStartedIn(t, f, "3011"))
		}
	})
}

func TestStartUnseen(t *testing.T) {
	for _, tc := range []struct{ interactive, hidden, want bool }{
		{true, false, false}, {true, true, true}, {false, false, true}, {false, true, true},
	} {
		newGateFixture(t, procprotect.Report{}, "", tc.interactive)
		if got := startUnseen(tc.hidden); got != tc.want {
			t.Errorf("terminal %v, --hidden %v: unseen = %v, want %v", tc.interactive, tc.hidden, got, tc.want)
		}
	}
}

func TestMemoryDownBrief(t *testing.T) {
	type brief interface{ Brief() string }
	got := memoryDownError(&commonFlags{embedEndpoint: "http://h:11434", embedModel: "nomic"}).(brief).Brief()
	for _, want := range []string{"http://h:11434", "nomic", "--allow-no-memory"} {
		if !strings.Contains(got, want) || strings.Contains(got, "\n") {
			t.Errorf("the line lacks %q or has more than one line: %q", want, got)
		}
	}
	none := memoryDownError(&commonFlags{}).(brief).Brief()
	if !strings.Contains(none, "no embedding endpoint is configured") || strings.Contains(none, "\n") {
		t.Errorf("no endpoint: %q", none)
	}
}
