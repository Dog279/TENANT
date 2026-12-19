package fleet

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		run := helperProcess
		if mode == helperChildren {
			run = childrenProcess
		}
		if err := run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var linuxBox = Reported{OS: "linux", User: "root", Version: "1.2.3", Sandbox: "host", Ceiling: "full"}

type master struct {
	dir   string
	id    Identity
	store *Store
}

func newMaster(t *testing.T) *master {
	t.Helper()
	dir := t.TempDir()
	id, err := MintIdentity(MasterIdentityPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	m := &master{dir: dir, id: id, store: Open(dir)}
	if err := m.store.SetAddresses([]string{"127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func newIdentity(t *testing.T) Identity {
	t.Helper()
	id, err := MintIdentity(ChildIdentityPath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sum256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func keyHashOf(t testing.TB, code string) string {
	t.Helper()
	ec, err := parseEnrollCode(code)
	if err != nil {
		t.Fatal(err)
	}
	return hashKey(ec.key().PublicKey().Bytes())
}

func (m *master) add(t *testing.T, name string, state State) (Machine, Identity) {
	t.Helper()
	child := newIdentity(t)
	return m.addIdentity(t, name, state, child), child
}

func (m *master) addIdentity(t *testing.T, name string, state State, child Identity) Machine {
	t.Helper()
	code, err := m.store.CreateEnrollment(m.id.Fingerprint, name, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	mach, err := m.store.enroll(keyHashOf(t, code), child.Fingerprint, linuxBox)
	if err != nil {
		t.Fatal(err)
	}
	if state == StatePending {
		return mach
	}
	if _, err := m.store.Confirm(m.id.Fingerprint, mach.ID, ConfirmCode(m.id.Fingerprint, child.Fingerprint)); err != nil {
		t.Fatal(err)
	}
	switch state {
	case StatePaused:
		err = m.store.Pause(mach.ID)
	case StateRevoked:
		err = m.store.Revoke(mach.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	mach, err = m.store.Machine(mach.ID)
	if err != nil {
		t.Fatal(err)
	}
	return mach
}

func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func handshake(t *testing.T, server, client *tls.Config) (state *tls.ConnectionState, serverErr, clientErr error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	type result struct {
		state *tls.ConnectionState
		err   error
	}
	done := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		sc := tls.Server(c, server)
		if err := sc.Handshake(); err != nil {
			done <- result{err: err}
			return
		}
		cs := sc.ConnectionState()
		_, _ = sc.Write([]byte("ok"))
		done <- result{state: &cs}
	}()
	cc, clientErr := tls.DialWithDialer(&net.Dialer{Timeout: 20 * time.Second}, "tcp", ln.Addr().String(), client)
	if clientErr == nil {
		_ = cc.SetDeadline(time.Now().Add(20 * time.Second))
		_, clientErr = io.ReadFull(cc, make([]byte, 2))
		_ = cc.Close()
	}
	r := <-done
	return r.state, r.err, clientErr
}

func fleetFiles(t *testing.T) []string {
	t.Helper()
	masterDir := filepath.Join(t.TempDir(), "master")
	childDir := filepath.Join(t.TempDir(), "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := must(MintIdentity(MasterIdentityPath(masterDir)))(t)
	s := Open(masterDir)
	if err := s.SetAddresses([]string{"127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	childID := must(MintIdentity(ChildIdentityPath(childDir)))(t)
	code := must(s.CreateEnrollment(id.Fingerprint, "box", 0, ""))(t)
	mach := must(s.enroll(keyHashOf(t, code), childID.Fingerprint, linuxBox))(t)
	must(s.Confirm(id.Fingerprint, mach.ID, ConfirmCode(id.Fingerprint, childID.Fingerprint)))(t)

	c := Child{ID: mach.ID, Name: mach.Name, MasterAddresses: []string{"127.0.0.1:1"}, MasterFingerprint: id.Fingerprint,
		Sandbox: "host", Ceiling: CeilingFull}
	if err := SaveChild(ChildPath(childDir), c); err != nil {
		t.Fatal(err)
	}
	if err := UpdateChild(ChildPath(childDir), func(c *Child) error { c.Ceiling = CeilingReadOnly; return nil }); err != nil {
		t.Fatal(err)
	}
	return []string{StorePath(masterDir), MasterIdentityPath(masterDir), ChildPath(childDir), ChildIdentityPath(childDir)}
}

func underAFile(t *testing.T, name string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, name)
}
