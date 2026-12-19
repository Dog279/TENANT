package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReconnectMonitor_ReportsReconnect(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	lc := &launchConfig{
		Provider:  "vllm",
		Providers: map[string]*providerConfig{"vllm": {Kind: "vllm", Endpoint: srv.URL, Model: "m"}},
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}

	feed := make(chan string, 16)
	rm := &reconnectMonitor{cfgDir: dir, feed: feed, ctx: context.Background(), fastEvery: 5 * time.Millisecond}

	rm.OnGenerationDown()
	rm.OnGenerationDown()

	deadline := time.After(2 * time.Second)
	reconnected := false
	for !reconnected {
		select {
		case line := <-feed:
			if strings.Contains(line, "reconnected") {
				reconnected = true
			}
		case <-deadline:
			t.Fatal("monitor never reported a reconnect")
		}
	}
	time.Sleep(20 * time.Millisecond)
	if rm.running.Load() {
		t.Fatal("monitor should stop after reconnecting")
	}
}

func TestReconnectMonitor_NoActiveProvider(t *testing.T) {
	dir := t.TempDir()
	(&launchConfig{}).Save(dir)
	feed := make(chan string, 16)
	rm := &reconnectMonitor{cfgDir: dir, feed: feed, ctx: context.Background(), fastEvery: 5 * time.Millisecond}
	rm.OnGenerationDown()

	deadline := time.After(2 * time.Second)
	for {
		select {
		case line := <-feed:
			if strings.Contains(line, "no active model") {
				return
			}
		case <-deadline:
			t.Fatal("monitor did not stop on missing provider")
		}
	}
}

func TestReconnectMonitor_SkipsNonHTTPEndpoint(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{
		Provider:  "claudecode",
		Providers: map[string]*providerConfig{"claudecode": {Kind: "claudecode", Endpoint: "claudecode://auto"}},
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	feed := make(chan string, 16)
	rm := &reconnectMonitor{cfgDir: dir, feed: feed, ctx: context.Background(), fastEvery: 5 * time.Millisecond}
	rm.OnGenerationDown()
	if rm.running.Load() || len(feed) != 0 {
		t.Fatal("monitor should not poll a claudecode:// endpoint")
	}
}
