package fleet

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCurrentHolder(t *testing.T) {
	m := newMaster(t)
	if entries, _ := os.ReadDir(m.dir); len(entries) > 3 {
		t.Fatalf("unexpected files before anything held the fleet: %v", entries)
	}
	if h, held := CurrentHolder(m.dir); held {
		t.Fatalf("a fleet nobody started is held by %+v", h)
	}
	if _, err := os.Stat(filepath.Join(m.dir, holderFileName+".lock")); err == nil {
		t.Fatal("asking who holds the fleet left a lock file behind")
	}

	mgr, err := StartManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0", Role: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	h, held := CurrentHolder(m.dir)
	if !held || h.PID != os.Getpid() || h.Role != "serve" || h.Address != mgr.Addr().String() {
		t.Fatalf("the holder: %+v %v", h, held)
	}
	if _, err := StartManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0"}); err == nil {
		t.Fatal("a second manager took a fleet that is held")
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if h, held := CurrentHolder(m.dir); held {
		t.Fatalf("a released fleet is held by %+v", h)
	}

	if err := os.WriteFile(filepath.Join(m.dir, holderFileName), []byte(`{"pid":4242,"role":"serve","address":"127.0.0.1:1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, held := CurrentHolder(m.dir); held {
		t.Fatalf("a dead holder's file passes for a holder: %+v", h)
	}
	mgr, err = StartManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0", Role: "tui"})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if h, held := CurrentHolder(m.dir); !held || h.Role != "tui" {
		t.Fatalf("the holder after the takeover: %+v %v", h, held)
	}

	for _, want := range []string{storeFileName, masterIdentityFile, holderFileName} {
		if !slices.Contains(AtRestPaths(m.dir), filepath.Join(m.dir, want)) {
			t.Errorf("AtRestPaths lacks %s", want)
		}
	}
	for _, want := range []string{storeFileName + ".lock", holderFileName + ".lock"} {
		if !slices.Contains(LockPaths(m.dir), filepath.Join(m.dir, want)) {
			t.Errorf("LockPaths lacks %s", want)
		}
		if _, err := os.Stat(filepath.Join(m.dir, want)); err != nil {
			t.Errorf("%s: %v", want, err)
		}
	}
}
