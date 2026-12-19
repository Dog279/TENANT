package fleet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
)

func oldCertificate(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "tenant-fleet"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	b := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	return must(tls.X509KeyPair(b, b))(t), b
}

type noTools struct{}

func (noTools) All() []model.ToolSpec { return []model.ToolSpec{{Name: "echo"}} }
func (noTools) Dispatch(context.Context, model.ToolCall) (string, bool, error) {
	return "ok", false, nil
}

func oldMachineFile(fingerprint, extra, state string) []byte {
	return []byte(`{"version":1,"machines":{"m00000000000000a1":{"name":"old-box","fingerprint":"` + fingerprint + `"` + extra + `,"state":"` + state +
		`","reported":{"os":"linux","user":"root","version":"0.2.0","sandbox":"host","ceiling":"full"},"enrolled_at":"2026-11-18T18:00:00Z"}}}`)
}

func TestAMachineFromBeforeTheProfileIsRefusedAtTheHandshake(t *testing.T) {
	dir := t.TempDir()
	id := must(MintIdentity(MasterIdentityPath(dir)))(t)
	store := Open(dir)
	if !store.EnrollOpen() {
		t.Fatal("enrollment is closed: the enroll rule would not be reached")
	}
	old, _ := oldCertificate(t)
	child := must(MintIdentity(ChildIdentityPath(t.TempDir())))(t)
	now := time.Now().UTC().Truncate(time.Second)
	err := store.mutate(func(d *fileData) error {
		d.Machines["m00000000000000a1"] = &Machine{Name: "old-box", Fingerprint: fingerprintOf(old.Certificate[0]), State: StateConfirmed, Reported: linuxBox, EnrolledAt: now}
		d.Machines["m00000000000000b2"] = &Machine{Name: "new-box", Fingerprint: child.Fingerprint, State: StateConfirmed, Reported: linuxBox, EnrolledAt: now}
		d.Machines["m00000000000000c3"] = &Machine{Name: "gone-box", Fingerprint: sha256Hex([]byte("a certificate of that time")), State: StateRevoked, Reported: linuxBox, EnrolledAt: now, RevokedAt: now}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	both := must(MasterTLS(id, store))(t)
	for _, name := range []string{"link.fleet.invalid", "enroll.fleet.invalid", linkServerName, enrollServerName} {
		client := &tls.Config{Certificates: []tls.Certificate{old}, ServerName: name, InsecureSkipVerify: true,
			MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"},
			CurvePreferences: []tls.CurveID{tls.MLKEM1024, tls.SecP384r1MLKEM1024, tls.X25519MLKEM768, tls.X25519}}
		state, serverErr, clientErr := handshake(t, both, client)
		if serverErr == nil {
			t.Errorf("an ECDSA certificate that asked for %q got through the master's handshake (the client saw %v): %+v", name, clientErr, state)
		} else if !strings.Contains(serverErr.Error(), "not ML-DSA-87") {
			t.Errorf("an ECDSA certificate that asked for %q was refused, but not for what it is: %v", name, serverErr)
		}
	}
	leaf := must(x509.ParseCertificate(old.Certificate[0]))(t)
	cs := &tls.ConnectionState{Version: tls.VersionTLS13, HandshakeComplete: true, CipherSuite: tls.TLS_AES_256_GCM_SHA384,
		CurveID: tls.MLKEM1024, PeerCertificates: []*x509.Certificate{leaf}}
	if m, err := store.Identify(cs); err == nil || !strings.Contains(err.Error(), "not ML-DSA-87") {
		t.Errorf("Identify for a pinned ECDSA certificate: %+v, %v", m, err)
	}
	state, serverErr, clientErr := handshake(t, both, must(ChildTLS(child, id.Fingerprint))(t))
	if serverErr != nil || clientErr != nil {
		t.Fatalf("a machine on the profile: %v / %v", serverErr, clientErr)
	}
	if m, err := store.Identify(state); err != nil || m.Name != "new-box" {
		t.Errorf("Identify for the machine on the profile: %+v, %v", m, err)
	}
	if m, err := store.Machine("m00000000000000c3"); err != nil || m.State != StateRevoked || len(m.Fingerprint) != oldPinLen {
		t.Errorf("the revoked machine's record: %+v, %v", m, err)
	}
}

func TestFilesFromBeforeTheProfileAreRefusedByName(t *testing.T) {
	old, oldPEM := oldCertificate(t)
	path := filepath.Join(t.TempDir(), "id.pem")
	if err := writePrivate(path, oldPEM); err != nil {
		t.Fatal(err)
	}
	if id, err := LoadIdentity(path); !errors.Is(err, ErrOldIdentity) {
		t.Errorf("an ECDSA identity loaded: %+v, %v", id, err)
	}

	oldPin, next := sha256Hex(old.Certificate[0]), strings.Repeat("ef", 48)
	half := `,"next_fingerprint":"` + next + `"`
	for name, in := range map[string][]byte{
		"an old pin":                        oldMachineFile(oldPin, "", "confirmed"),
		"an old pin, paused":                oldMachineFile(oldPin, "", "paused"),
		"an old pin, not yet confirmed":     oldMachineFile(oldPin, "", "pending"),
		"an old pin, half way to a new one": oldMachineFile(oldPin, half, "confirmed"),
		"a new pin with a move still noted": oldMachineFile(strings.Repeat("ab", 48), half, "confirmed"),
	} {
		d, err := parseStore(in)
		if err == nil || d != nil || !strings.Contains(err.Error(), "old-box") || !strings.Contains(err.Error(), "enroll the machine again") ||
			!strings.Contains(err.Error(), "The Tenant that ran here before") {
			t.Errorf("%s: read as %+v, refused with %v", name, d, err)
		}
	}
	for name, in := range map[string][]byte{
		"a revoked pin that is not hex":      oldMachineFile(strings.Repeat("zz", 32), "", "revoked"),
		"a revoked pin of no known length":   oldMachineFile(strings.Repeat("ab", 40), "", "revoked"),
		"a revoked old pin in capitals":      oldMachineFile(strings.ToUpper(oldPin), "", "revoked"),
		"a second value after the file":      append(oldMachineFile(oldPin, "", "revoked"), '{', '}'),
		"an unknown key beside the old ones": oldMachineFile(oldPin, `,"moved":true`, "revoked"),
	} {
		if d, err := parseStore(in); err == nil || d != nil {
			t.Errorf("%s: read as %+v", name, d)
		}
	}
	d, err := parseStore(oldMachineFile(oldPin, half, "revoked"))
	if err != nil {
		t.Fatalf("a revoked machine's record from before the profile: %v", err)
	}
	if m := d.Machines["m00000000000000a1"]; m == nil || m.Fingerprint != oldPin || m.Next != "" || m.State != StateRevoked {
		t.Errorf("the record was read as %+v", m)
	}
	d, err = parseStore([]byte(`{"version":1,"machines":{},"enrollments":[{"name":"a","secret_sha256":"` + oldPin + `","expires":4102444800},` +
		`{"name":"b","key_sha384":"` + next + `","expires":4102444800}]}`))
	if err != nil || len(d.Enrollments) != 1 || d.Enrollments[0].Name != "b" {
		t.Errorf("enrollment records: %+v, %v", d, err)
	}

	child := Child{ID: "m00000000000000a1", Name: "old-box", MasterAddresses: []string{"10.0.0.1:7443"}, MasterFingerprint: oldPin, Sandbox: "host", Ceiling: CeilingFull}
	if err := child.validate(); err == nil || !strings.Contains(err.Error(), "enroll the machine again") {
		t.Errorf("a child.json with an old pin: %v", err)
	}
}

func TestOldKeyFilesAreDeletedAtStart(t *testing.T) {
	old, oldPEM := oldCertificate(t)
	dir := t.TempDir()
	id := must(MintIdentity(MasterIdentityPath(dir)))(t)
	left := MasterOldIdentityPath(dir)
	if !slices.Contains(AtRestPaths(dir), left) {
		t.Error("AtRestPaths does not guard the master's old identity while it is still on disk")
	}
	if err := writePrivate(left, oldPEM); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(StorePath(dir), oldMachineFile(sha256Hex(old.Certificate[0]), "", "confirmed")); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadMasterIdentity(dir); err != nil || got.Fingerprint != id.Fingerprint {
		t.Fatalf("LoadMasterIdentity: %+v, %v", got, err)
	}
	if _, err := os.Stat(left); err != nil {
		t.Fatalf("the master's old identity was deleted while fleet.json still needs the Tenant that uses it: %v", err)
	}
	if err := writePrivate(StorePath(dir), oldMachineFile(sha256Hex(old.Certificate[0]), "", "revoked")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMasterIdentity(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the master's old identity is still on disk: %v", err)
	}
	if _, err := LoadMasterIdentity(dir); err != nil {
		t.Fatal(err)
	}
	never := t.TempDir()
	if err := writePrivate(MasterIdentityPath(never), oldPEM); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMasterIdentity(never); !errors.Is(err, ErrOldIdentity) || !strings.Contains(err.Error(), MasterIdentityPath(never)) ||
		!strings.Contains(err.Error(), StorePath(never)) || !strings.Contains(err.Error(), "tenant fleet init") {
		t.Errorf("a master on an ECDSA identity: %v", err)
	}

	childDir := t.TempDir()
	must(MintIdentity(ChildIdentityPath(childDir)))(t)
	next := ChildNextIdentityPath(childDir)
	if err := writePrivate(next, oldPEM); err != nil {
		t.Fatal(err)
	}
	saved := Child{ID: "m00000000000000a1", Name: "box", MasterAddresses: []string{"127.0.0.1:7443"},
		MasterFingerprint: id.Fingerprint, Sandbox: "host", Ceiling: CeilingFull}
	if err := SaveChild(ChildPath(childDir), saved); err != nil {
		t.Fatal(err)
	}
	if _, err := NewClient(ClientConfig{Dir: childDir, Tools: noTools{}, Version: "test", User: "tester"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(next); !os.IsNotExist(err) {
		t.Errorf("the identity a child was moving to is still on disk: %v", err)
	}
	halfDir := t.TempDir()
	if err := writePrivate(ChildIdentityPath(halfDir), oldPEM); err != nil {
		t.Fatal(err)
	}
	halfNext := ChildNextIdentityPath(halfDir)
	must(MintIdentity(halfNext))(t)
	if err := SaveChild(ChildPath(halfDir), saved); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(ClientConfig{Dir: halfDir, Tools: noTools{}, Version: "test", User: "tester"})
	if c != nil || !errors.Is(err, ErrOldIdentity) || !strings.Contains(err.Error(), "finishes a move") || !strings.Contains(err.Error(), "enroll the machine again") {
		t.Errorf("a child on an ECDSA identity started: %v", err)
	}
	if _, err := os.Stat(halfNext); err != nil {
		t.Errorf("the identity a half-moved child was moving to was deleted: %v", err)
	}
}

func TestAnAuditLogWithARekeyRecordStillVerifies(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenAudit(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []AuditRecord{
		{Event: AuditRehome, By: "tester", From: strings.Repeat("ab", 32), To: strings.Repeat("cd", 32)},
		{Event: AuditRekey, By: "the master, over the link", From: strings.Repeat("cd", 32), To: strings.Repeat("ef", 48)},
		{Event: AuditUpdates, By: "tester", From: "master", To: "release"},
	} {
		if _, err := log.append(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := VerifyAudit(dir)
	if err != nil || got.Records != 3 {
		t.Fatalf("an audit log with a rekey record: %+v, %v", got, err)
	}
}
