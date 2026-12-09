package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/selfupdate"
)

// fastRestart shortens the waits of serverestart.go for a test.
func fastRestart(t *testing.T) {
	t.Helper()
	poll, linger, take, retry := serveRestartPoll, serveKeepLinger, serveRestartTake, serveMarkerRetry
	serveRestartPoll, serveKeepLinger, serveRestartTake, serveMarkerRetry = 5*time.Millisecond, 300*time.Millisecond, 200*time.Millisecond, 150*time.Millisecond
	t.Cleanup(func() {
		serveRestartPoll, serveKeepLinger, serveRestartTake, serveMarkerRetry = poll, linger, take, retry
	})
}

// markerRefused makes the first n readings of an update's marker fail, as a
// reading does on Windows in the instant the update replaces the file. Call
// it before the keeper starts: its cleanup then runs after the keeper's.
func markerRefused(t *testing.T, n int32) *atomic.Int32 {
	t.Helper()
	prev := readUpdateState
	var read atomic.Int32
	readUpdateState = func(path string) (selfupdate.State, bool, error) {
		if read.Add(1) <= n {
			return selfupdate.State{}, false, errors.New("the process cannot access the file because it is being used by another process")
		}
		return prev(path)
	}
	t.Cleanup(func() { readUpdateState = prev })
	return &read
}

func closedSoon(ch <-chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

// The request to start again is a file: a serve takes one written after it
// began, and removes one from before, which was meant for a process that is
// gone. Whoever asks is told whether a serve took it, and takes it back when
// none did.
func TestServeRestartRequest(t *testing.T) {
	fastRestart(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("a request from before this serve began is void", func(t *testing.T) {
		dir := t.TempDir()
		path := serveRestartPath(dir)
		for name, content := range map[string]string{
			"made a minute before": `{"asked":"` + time.Now().Add(-time.Minute).Format(time.RFC3339Nano) + `"}`,
			"with no time in it":   `{}`,
			"that does not read":   `restart!`,
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			again := watchServeRestart(ctx, dir, time.Now().Add(-time.Second))
			if closedSoon(again, 100*time.Millisecond) {
				t.Fatalf("a request %s was taken as one for this serve", name)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the void request (%s) was left in place: %v", name, err)
			}
		}
	})

	t.Run("a serve takes a request, and the one who asked hears it", func(t *testing.T) {
		dir := t.TempDir()
		again := watchServeRestart(ctx, dir, time.Now())
		took, err := askServeRestart(ctx, dir, "a test", 5*time.Second)
		if err != nil || !took {
			t.Fatalf("asked a running serve: took %v, %v", took, err)
		}
		if !closedSoon(again, time.Second) {
			t.Fatal("the serve did not hear the request it took")
		}
		if _, err := os.Stat(serveRestartPath(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the request is still there: %v", err)
		}
	})

	t.Run("with no serve the request is taken back", func(t *testing.T) {
		dir := t.TempDir()
		took, err := askServeRestart(ctx, dir, "a test", 60*time.Millisecond)
		if err != nil || took {
			t.Fatalf("asked nobody: took %v, %v", took, err)
		}
		if _, err := os.Stat(serveRestartPath(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a request nobody took was left for the next serve: %v", err)
		}
		// So a serve that starts afterwards finds nothing to act on.
		if closedSoon(watchServeRestart(ctx, dir, time.Now()), 60*time.Millisecond) {
			t.Error("a serve started later acted on a withdrawn request")
		}
	})
}

// fakeKept is a kept serve of a test: it ends with code when the test says,
// or when it is stopped.
type fakeKept struct {
	done    chan struct{}
	once    sync.Once
	exit    int
	stopped bool
}

func newFakeKept() *fakeKept               { return &fakeKept{done: make(chan struct{})} }
func (f *fakeKept) ended() <-chan struct{} { return f.done }
func (f *fakeKept) stop()                  { f.once.Do(func() { f.stopped = true; close(f.done) }) }
func (f *fakeKept) code() int              { return f.exit }
func (f *fakeKept) how() string            { return "it exited" }
func (f *fakeKept) end(code int)           { f.once.Do(func() { f.exit = code; close(f.done) }) }

// keeperRig runs serveKeep on a data folder of its own, with kept serves the
// test hands out one by one.
type keeperRig struct {
	t      *testing.T
	dir    string
	mu     sync.Mutex
	kept   []*fakeKept
	starts chan *fakeKept
	done   chan error
	cancel context.CancelFunc
}

func newKeeperRig(t *testing.T) *keeperRig {
	t.Helper()
	fastRestart(t)
	r := &keeperRig{t: t, dir: t.TempDir(), starts: make(chan *fakeKept, 8), done: make(chan error, 1)}
	prevStart, prevDir, prevEnding := startKeptServe, serveDataDir, serveSessionEnding
	serveDataDir, serveSessionEnding = r.dir, nil
	startKeptServe = func(exe string, args []string) (keptServe, error) {
		if exe != "/x/tenant" || strings.Join(args, " ") != "--hidden --data /d" {
			t.Errorf("the kept serve is %s %q, want the program and the arguments serve was started with", exe, args)
		}
		k := newFakeKept()
		r.mu.Lock()
		r.kept = append(r.kept, k)
		r.mu.Unlock()
		r.starts <- k
		return k, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	t.Cleanup(func() {
		cancel()
		<-r.done
		startKeptServe, serveDataDir, serveSessionEnding = prevStart, prevDir, prevEnding
	})
	go func() { r.done <- serveKeep(ctx, "/x/tenant", []string{"--hidden", "--data", "/d"}) }()
	return r
}

func (r *keeperRig) next() *fakeKept {
	r.t.Helper()
	select {
	case k := <-r.starts:
		return k
	case <-time.After(5 * time.Second):
		r.t.Fatal("the keeper started no serve")
		return nil
	}
}

func (r *keeperRig) ends(want string) error {
	r.t.Helper()
	select {
	case err := <-r.done:
		r.done <- err // for the cleanup
		return err
	case <-time.After(5 * time.Second):
		r.t.Fatalf("the keeper did not end (%s)", want)
		return nil
	}
}

func (r *keeperRig) started() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.kept)
}

// A keeper runs the new serve in the old one's place: it passes a stop on,
// starts the serve again when asked to, and ends as the serve ends. One that
// ends badly in the middle of an update is waited on, for the update to put
// the old version back.
func TestServeKeep(t *testing.T) {
	t.Run("a serve that ends by itself is the keeper's end", func(t *testing.T) {
		r := newKeeperRig(t)
		r.next().end(0)
		if err := r.ends("the serve stopped"); err != nil {
			t.Fatalf("after a clean end: %v", err)
		}
		r = newKeeperRig(t)
		r.next().end(3)
		var exit exitError
		if err := r.ends("the serve failed"); !errors.As(err, &exit) || exit.code != 3 {
			t.Fatalf("after exit code 3 with no update under way: %v, want that code at once", err)
		}
		if r.started() != 1 {
			t.Errorf("started %d serves, want 1", r.started())
		}
	})

	t.Run("a stop is passed on", func(t *testing.T) {
		r := newKeeperRig(t)
		k := r.next()
		r.cancel()
		if err := r.ends("a stop"); err != nil || !k.stopped {
			t.Fatalf("a stop: %v, the serve stopped = %v", err, k.stopped)
		}
	})

	t.Run("asked to start again, it stops the serve and starts the binary that is there now", func(t *testing.T) {
		r := newKeeperRig(t)
		first := r.next()
		took, err := askServeRestart(context.Background(), r.dir, "a test", 5*time.Second)
		if err != nil || !took {
			t.Fatalf("the keeper did not take the request: %v, %v", took, err)
		}
		second := r.next()
		if !first.stopped || second == first {
			t.Fatal("the first serve was not stopped before the second started")
		}
		second.end(0)
		if err := r.ends("the second serve stopped"); err != nil {
			t.Fatal(err)
		}
	})

	updating := func(t *testing.T, dir string) {
		t.Helper()
		if err := selfupdate.WriteState(updateMarker(dir), selfupdate.State{From: "1.0.0", To: "2.0.0", Step: "confirm", Started: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a new version that dies in an update is replaced when the update asks", func(t *testing.T) {
		r := newKeeperRig(t)
		updating(t, r.dir)
		r.next().end(1) // the new version does not come up
		time.Sleep(40 * time.Millisecond)
		if r.started() != 1 {
			t.Fatal("the keeper started the dead version again by itself")
		}
		if took, err := askServeRestart(context.Background(), r.dir, "a rollback", 5*time.Second); err != nil || !took {
			t.Fatalf("the keeper was not there for the rollback's request: %v, %v", took, err)
		}
		r.next().end(0)
		if err := r.ends("the old version stopped"); err != nil {
			t.Fatal(err)
		}
	})

	// The keeper reads the marker in the moment the new version died, which is
	// a moment in which the update may be writing it.
	t.Run("a marker that does not read at once is read again", func(t *testing.T) {
		read := markerRefused(t, 2)
		r := newKeeperRig(t)
		updating(t, r.dir)
		r.next().end(1)
		if took, err := askServeRestart(context.Background(), r.dir, "a rollback", 5*time.Second); err != nil || !took {
			t.Fatalf("the keeper left on a marker it could not read at once: took %v, %v", took, err)
		}
		old := r.next() // started only once the marker has been read
		if n := read.Load(); n != 3 {
			t.Errorf("the marker was read %d times, want 3: twice refused, then read", n)
		}
		old.end(0)
		if err := r.ends("the old version stopped"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a marker that never reads counts as an update under way", func(t *testing.T) {
		markerRefused(t, 1<<30)
		r := newKeeperRig(t)
		r.next().end(1)
		time.Sleep(200 * time.Millisecond) // past the readings, into the wait
		if took, err := askServeRestart(context.Background(), r.dir, "a rollback", 5*time.Second); err != nil || !took {
			t.Fatalf("the keeper left on a marker it could not read: took %v, %v", took, err)
		}
		r.next().end(0)
		if err := r.ends("the old version stopped"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("and when no update asks, the keeper ends with the serve's code", func(t *testing.T) {
		r := newKeeperRig(t)
		updating(t, r.dir)
		r.next().end(4)
		var exit exitError
		if err := r.ends("the wait is over"); !errors.As(err, &exit) || exit.code != 4 {
			t.Fatalf("%v, want exit code 4 after the wait", err)
		}
	})

	t.Run("a program that does not start", func(t *testing.T) {
		fastRestart(t)
		prev := startKeptServe
		startKeptServe = func(string, []string) (keptServe, error) { return nil, errors.New("no such file") }
		t.Cleanup(func() { startKeptServe = prev })
		if err := serveKeep(context.Background(), "/x/tenant", nil); err == nil || !strings.Contains(err.Error(), "did not start") {
			t.Fatalf("%v", err)
		}
	})
}
