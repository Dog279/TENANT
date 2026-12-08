package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs/catalog"
	"tenant/internal/procprotect"
)

// An install says whether the Tenant it started came up: it answers on its
// dashboard, or its log book says why it did not start, or neither yet.
// "installed" used to be all an install said of a service that had refused
// to start (Windows Server 2025, 2026-12-07).
func TestSayStarted(t *testing.T) {
	ctx := context.Background()
	prevWait, prevLast := serviceStartWait, lastNotStarted
	t.Cleanup(func() { serviceStartWait, lastNotStarted = prevWait, prevLast })
	serviceStartWait = 300 * time.Millisecond
	none := func(context.Context, *commonFlags, time.Time) (time.Time, string, bool) {
		return time.Time{}, "", false
	}
	at := func(addr string) *commonFlags {
		c := &commonFlags{lc: &launchConfig{}}
		c.lc.Dashboard.Addr = addr
		return c
	}
	said := func(c *commonFlags, began time.Time) string {
		var out bytes.Buffer
		sayStarted(ctx, &out, c, began)
		return out.String()
	}

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	}))
	defer up.Close()
	addr := strings.TrimPrefix(up.URL, "http://")
	lastNotStarted = none
	if got, want := said(at(addr), time.Now()), "running:   it answers at http://"+addr+"\n"; got != want {
		t.Errorf("a Tenant that answers: %q, want %q", got, want)
	}

	// Nothing answers, and the log book has why: the record counts from when
	// the install began.
	began := time.Now()
	var since time.Time
	lastNotStarted = func(_ context.Context, _ *commonFlags, s time.Time) (time.Time, string, bool) {
		since = s
		return time.Now(), "serve did not start: the embedding server did not answer", true
	}
	down := closedAddr(t)
	if got, want := said(at(down), began), "not running: serve did not start: the embedding server did not answer\nonce that is fixed: tenant service start\n"; got != want {
		t.Errorf("a serve that did not start: %q, want %q", got, want)
	}
	if !since.Equal(began) {
		t.Errorf("asked for records since %v, want since the install began (%v)", since, began)
	}

	// Neither, for the whole wait.
	lastNotStarted = none
	if got := said(at(down), time.Now()); !strings.HasPrefix(got, "not answering yet at http://"+down+" after 300ms") || !strings.Contains(got, "tenant service status") {
		t.Errorf("nothing answers and nothing is recorded: %q", got)
	}

	// A dashboard that config.json turns off is not waited for.
	off := at(down)
	off.lc.Dashboard.Enabled = new(bool)
	if got := said(off, time.Now()); got != "" {
		t.Errorf("no dashboard to ask: %q, want nothing", got)
	}
}

// The record lastNotStarted finds is the newest "did not start" of this log
// book, a process protection's or any other, while nothing started after it.
func TestLastNotStarted(t *testing.T) {
	ctx := context.Background()
	f := newGateFixture(t, procprotect.Report{}, "", false)
	if _, why, ok := lastNotStarted(ctx, f.c, time.Time{}); ok {
		t.Fatalf("no log book, yet %q", why)
	}
	began := time.Now()
	reportNotStarted(ctx, f.c, sysNotStarted, "serve", errors.New("the embedding server did not answer"))
	at, why, ok := lastNotStarted(ctx, f.c, began.Add(-time.Second))
	if !ok || why != "serve did not start: the embedding server did not answer" || at.Before(began.Add(-time.Second)) || at.After(time.Now().Add(time.Second)) {
		t.Fatalf("after a serve that did not start: %v %q %v", at, why, ok)
	}
	if _, _, ok := lastNotStarted(ctx, f.c, time.Now().Add(time.Minute)); ok {
		t.Error("a record from before the install began counted")
	}

	// A start after it: the last thing Tenant did was start.
	time.Sleep(20 * time.Millisecond)
	if err := toLogbook(ctx, f.c, catalog.Started.Build(ctx, "version", "1.0.0", "role", "serve")); err != nil {
		t.Fatal(err)
	}
	if _, why, ok := lastNotStarted(ctx, f.c, time.Time{}); ok {
		t.Errorf("Tenant started since, yet %q", why)
	}

	// And a process protection's refusal after that (system 3030).
	time.Sleep(20 * time.Millisecond)
	reportNotStarted(ctx, f.c, sysNotStartedUnprotected, "serve", errors.New("the test.a control is off"))
	if _, why, ok := lastNotStarted(ctx, f.c, time.Time{}); !ok || why != "serve did not start: the test.a control is off" {
		t.Errorf("after a refusal over a process protection: %q %v", why, ok)
	}
}

// `tenant service status` says why, when Tenant is not running and the last
// thing it did was not start.
func TestServiceStatusSaysWhyTheLastStartFailed(t *testing.T) {
	ctx := context.Background()
	prevLast := lastNotStarted
	t.Cleanup(func() { lastNotStarted = prevLast })
	when := time.Date(2026, 12, 7, 9, 46, 51, 0, time.Local)
	lastNotStarted = func(context.Context, *commonFlags, time.Time) (time.Time, string, bool) {
		return when, "serve did not start: the embedding server did not answer", true
	}
	rec := &cmdRecorder{}
	rec.install(t)
	spec, err := specFor(runtime.GOOS, filepath.Join(t.TempDir(), "tenant"), t.TempDir(), t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	status := func(base string) string {
		var out bytes.Buffer
		if err := serviceStatus(ctx, &out, &commonFlags{}, spec, base, ""); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	want := "last start: 2026-12-07 09:46:51, serve did not start: the embedding server did not answer\n"
	if got := status(gone.URL); !strings.Contains(got, "running:   not reachable at "+gone.URL) || !strings.Contains(got, want) {
		t.Errorf("not running:\n%s\nwant the line %q", got, want)
	}

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"version":"1.0.0"}`) }))
	defer up.Close()
	if got := status(up.URL); !strings.Contains(got, "running:   version 1.0.0") || strings.Contains(got, "last start") {
		t.Errorf("running:\n%s\nwant no last start", got)
	}
}
