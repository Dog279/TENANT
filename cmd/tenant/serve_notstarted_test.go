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

// closedAddr is a loopback address nothing listens on.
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

// notStartedIn is what `tenant logs query` finds of event id in f's log
// book: "" when it has none, or no logbook.db at all.
func notStartedIn(t *testing.T, f gateFixture, id string) string {
	t.Helper()
	root := filepath.Join(f.c.dataDir, "logs")
	if _, err := os.Stat(filepath.Join(root, "logbook.db")); err != nil {
		return "" // without one the query would ask a dashboard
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

// A serve that fails before its log book is open, with nobody at a terminal,
// says why in the log book (system 3011) and in the system's log. As a
// Windows service it used to end with no word anywhere: the reason went to a
// stderr no one reads (Windows Server 2025, 2026-12-07). At a terminal the
// error is printed there and nothing is written.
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
		// The record is the one line, not the banner a terminal gets.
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

	// A process protection's refusal is startGate's record (3030): one, not two.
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

// A console that --hidden takes off the screen is no terminal to read an
// error at, whatever it is attached to.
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

// The record of a refusal over the embedding server is one line that names
// the server, the model and the way to start without it.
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
