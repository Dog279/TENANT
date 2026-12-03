package fleet

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"tenant/internal/cnsa"
	"tenant/internal/secrets"
)

const (
	masterIdentityFile = "fleet-identity.pem"
	childIdentityFile  = "child-identity.pem"
	// What a Tenant up to 0.4.0-beta.3 could leave beside them, while it
	// moved a fleet from the certificates it had before the cnsa profile: the
	// master's old identity, and the identity a child was moving to. Nothing
	// reads or writes either any more. Each holds a private key, so one that
	// is still there is deleted when its side starts (LoadMasterIdentity,
	// NewClient), and guarded until then (AtRestPaths, and the child's in
	// cmd/tenant/secretpaths.go).
	masterOldIdentityFile = "fleet-identity-legacy.pem"
	childNextIdentityFile = "child-identity-next.pem"

	// What a child puts in the handshake's server-name field. Nothing
	// resolves these; the name only tells the master, which serves two
	// handshake rules on one port, which of them the connection asks for.
	linkServerName   = "link.cnsa.fleet.invalid"
	enrollServerName = "enroll.cnsa.fleet.invalid"
)

// ErrNoCertificate is returned for a connection that presented no
// certificate, or is not a TLS connection at all.
var ErrNoCertificate = errors.New("fleet: the connection presented no certificate")

// ErrOldIdentity is returned for an identity file from before the cnsa
// profile: an ECDSA certificate. The last Tenant that read one, and moved a
// fleet off them, was 0.4.0-beta.3.
var ErrOldIdentity = errors.New("it is from before the ML-DSA-87 profile, and this Tenant makes no connection with it")

// Identity is one machine's fleet key pair and self-signed certificate.
type Identity struct {
	Certificate tls.Certificate
	// Fingerprint is the lowercase hex SHA-384 of the certificate: what the
	// other side pins.
	Fingerprint string
}

// MasterIdentityPath is where a master keeps its fleet identity under its
// config dir.
func MasterIdentityPath(dir string) string { return filepath.Join(dir, masterIdentityFile) }

// MasterOldIdentityPath is where a master up to 0.4.0-beta.3 kept the
// identity it had before the cnsa profile. LoadMasterIdentity deletes it.
func MasterOldIdentityPath(dir string) string {
	return filepath.Join(dir, masterOldIdentityFile)
}

// ChildIdentityPath is where a child keeps its identity, beside child.json.
func ChildIdentityPath(dir string) string { return filepath.Join(dir, childIdentityFile) }

// ChildNextIdentityPath is where a child up to 0.4.0-beta.3 kept an identity
// it was moving to. NewClient deletes it.
func ChildNextIdentityPath(dir string) string { return filepath.Join(dir, childNextIdentityFile) }

// MintIdentity makes a new ML-DSA-87 key pair and a self-signed certificate
// valid for server and client use for ten years, and writes both to path as
// one owner-only file, replacing what was there. The private key exists
// nowhere else. A machine whose identity is replaced has to be enrolled
// again.
func MintIdentity(path string) (Identity, error) {
	now := time.Now()
	// The hour back is for a clock that runs a little behind this one.
	pemBytes, err := mintPEM(now.Add(-time.Hour), now.AddDate(10, 0, 0))
	if err != nil {
		return Identity{}, err
	}
	if err := writePrivate(path, pemBytes); err != nil {
		return Identity{}, fmt.Errorf("fleet: save identity: %w", err)
	}
	return parseIdentity(pemBytes)
}

// LoadIdentity reads the identity MintIdentity wrote. A missing file is
// reported with fs.ErrNotExist, and is never replaced by a new identity:
// a new key is a machine nobody has enrolled.
func LoadIdentity(path string) (Identity, error) {
	pemBytes, err := secrets.ReadFile(path)
	if err != nil {
		return Identity{}, fmt.Errorf("fleet: read identity: %w", err)
	}
	id, err := parseIdentity(pemBytes)
	if err != nil {
		return Identity{}, err
	}
	if leaf := id.Certificate.Leaf; time.Now().After(leaf.NotAfter) {
		return Identity{}, fmt.Errorf("fleet: this machine's certificate expired on %s; it has to be enrolled again",
			leaf.NotAfter.Format(time.DateOnly))
	}
	return id, nil
}

// LoadMasterIdentity is LoadIdentity for a master. It also deletes the
// identity the master had before the cnsa profile, when a Tenant up to
// 0.4.0-beta.3 left its file behind: a private key of no use to this fleet
// any more, only to someone else.
//
// It is deleted only once fleet.json reads. A file that is refused for a
// machine still on its old certificate (parseStore) sends the operator back
// to the Tenant that can move that machine, and that Tenant needs this key
// to do it.
func LoadMasterIdentity(dir string) (Identity, error) {
	id, err := LoadIdentity(MasterIdentityPath(dir))
	if errors.Is(err, ErrOldIdentity) {
		return Identity{}, fmt.Errorf("%w. This master's fleet was never moved to the new certificates: go back to the Tenant that ran here before (0.4.0-beta.3 or older), which moves it; "+
			"or move %s and %s out of the way, run `tenant fleet init`, and enroll the machines again", err, MasterIdentityPath(dir), StorePath(dir))
	}
	if err != nil {
		return Identity{}, err
	}
	if _, err := Open(dir).Machines(); err == nil {
		_ = os.Remove(MasterOldIdentityPath(dir))
	}
	return id, nil
}

// mintPEM returns a certificate and its private key as one PEM text.
func mintPEM(notBefore, notAfter time.Time) ([]byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("fleet: generate serial: %w", err)
	}
	// The other side pins the whole certificate, so nothing in the subject is
	// trusted or needs to say which machine this is.
	certPEM, keyPEM, err := cnsa.SelfSigned(&x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "tenant-fleet"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	})
	if err != nil {
		return nil, fmt.Errorf("fleet: %w", err)
	}
	return append(certPEM, keyPEM...), nil
}

func parseIdentity(pemBytes []byte) (Identity, error) {
	cert, err := tls.X509KeyPair(pemBytes, pemBytes)
	if err != nil {
		return Identity{}, fmt.Errorf("fleet: identity file: %w", err)
	}
	// Parsed here, not left to the runtime setting that decides whether
	// X509KeyPair keeps the parsed certificate.
	if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
		return Identity{}, fmt.Errorf("fleet: identity file: %w", err)
	}
	if err := cnsa.CheckLeaf(cert.Leaf); err != nil {
		return Identity{}, fmt.Errorf("fleet: identity file: %w: %w", err, ErrOldIdentity)
	}
	return Identity{Certificate: cert, Fingerprint: fingerprintOf(cert.Certificate[0])}, nil
}

func fingerprintOf(der []byte) string { return cnsa.Fingerprint(der) }

// sha256Hex is the SHA-256 of b in lowercase hex: what the audit log chains
// its records by and names a call's arguments and result by (audit.go,
// gate.go), and an update's checksum. It is not how a certificate is pinned:
// that is fingerprintOf.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// parseDigest accepts exactly what hex.EncodeToString writes for a digest of
// size bytes: twice as many lowercase hex digits.
func parseDigest(s string, size int) ([]byte, error) {
	if len(s) != 2*size {
		return nil, fmt.Errorf("%d lowercase hex digits are expected, not %d characters", 2*size, len(s))
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, fmt.Errorf("%d lowercase hex digits are expected", 2*size)
		}
	}
	return hex.DecodeString(s)
}

// parseFingerprint accepts exactly what fingerprintOf writes.
func parseFingerprint(s string) ([]byte, error) {
	b, err := parseDigest(s, cnsa.FingerprintLen/2)
	if err != nil {
		return nil, fmt.Errorf("fleet: a certificate fingerprint: %w", err)
	}
	return b, nil
}

// presented is the certificate the other side of a connection proved it
// holds the key of. An expired one is refused: a certificate lasts ten years
// and a machine past that is enrolled again. Its start date is not checked,
// because it says nothing about a pinned certificate and a clock that is
// behind would lock a machine out.
func presented(cs *tls.ConnectionState) (*x509.Certificate, error) {
	if cs == nil || len(cs.PeerCertificates) == 0 {
		return nil, ErrNoCertificate
	}
	leaf := cs.PeerCertificates[0]
	if time.Now().After(leaf.NotAfter) {
		return nil, fmt.Errorf("fleet: the certificate expired on %s", leaf.NotAfter.Format(time.DateOnly))
	}
	return leaf, nil
}

// verified is presented for a connection that also has to be on the cnsa
// profile, with an ML-DSA-87 certificate on the other side. It returns the
// certificate and the digest it is pinned by.
func verified(cs *tls.ConnectionState) (*x509.Certificate, []byte, error) {
	leaf, err := presented(cs)
	if err != nil {
		return nil, nil, err
	}
	if err := cnsa.Check(*cs); err != nil {
		return nil, nil, err
	}
	if err := cnsa.CheckLeaf(leaf); err != nil {
		return nil, nil, err
	}
	sum, _ := hex.DecodeString(fingerprintOf(leaf.Raw))
	return leaf, sum, nil
}

// baseTLS is what every fleet connection has on both ends: the cnsa profile
// (TLS 1.3, AES-256-GCM, ML-KEM-1024), this machine's certificate, and no
// resumption, so every connection proves its key and is checked again.
func baseTLS(id Identity) (*tls.Config, error) {
	if len(id.Certificate.Certificate) == 0 || id.Certificate.PrivateKey == nil {
		return nil, errors.New("fleet: no identity: a fleet connection needs this machine's certificate and key")
	}
	cfg := &tls.Config{
		Certificates:           []tls.Certificate{id.Certificate},
		NextProtos:             []string{"http/1.1"}, // the link is a WebSocket
		SessionTicketsDisabled: true,
	}
	cnsa.Apply(cfg)
	return cfg, nil
}

// MasterLinkTLS is the master's configuration for the link endpoint. A child
// must present a certificate, and its fingerprint is looked up in s, in
// constant time, during the handshake: a certificate that is not pinned, or
// belongs to a revoked machine, never reaches an HTTP handler, and neither
// does a connection that is not on the cnsa profile. The one revoked machine
// that does is one the operator removed (Machine.Wipe): the link handler
// answers it "removed" and nothing else (Manager.serveLink). The handler learns
// which machine connected from s.Identify(r.TLS).
func MasterLinkTLS(id Identity, s *Store) (*tls.Config, error) {
	cfg, err := baseTLS(id)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("fleet: the link needs the fleet store to pin certificates against")
	}
	cfg.ClientAuth = tls.RequireAnyClientCert
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		_, err := s.Identify(&cs)
		return err
	}
	return cfg, nil
}

// MasterEnrollTLS is the master's configuration for the enroll endpoint, the
// one place a certificate that is not pinned is let through the handshake: a
// new machine has nothing but its one-time code yet. The enroll handler is
// the only thing that may be served over it.
func MasterEnrollTLS(id Identity) (*tls.Config, error) {
	cfg, err := baseTLS(id)
	if err != nil {
		return nil, err
	}
	cfg.ClientAuth = tls.RequireAnyClientCert
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		_, _, err := verified(&cs)
		return err
	}
	return cfg, nil
}

// MasterTLS serves both rules on one port. A connection gets the link's
// rule unless it asks, by server name, for the enroll endpoint while
// enrollment is switched on (Store.SetEnrollOpen): only then is a
// certificate that is not pinned let through. Behind it the link handler
// still has to call s.Identify, which fails for a connection that was let
// through to enroll. Both rules are the cnsa profile, so a Tenant from
// before it, whatever name it asks for, fails the handshake.
func MasterTLS(id Identity, s *Store) (*tls.Config, error) {
	link, err := MasterLinkTLS(id, s)
	if err != nil {
		return nil, err
	}
	enroll, _ := MasterEnrollTLS(id) // id is the one MasterLinkTLS just accepted
	link.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName == enrollServerName && s.EnrollOpen() {
			return enroll, nil
		}
		return nil, nil // the link's rule
	}
	return link, nil
}

// ChildTLS is a child's configuration for dialing its master's link. The
// master's certificate must have exactly the pinned fingerprint, which
// stands in for the certificate chain and host name a public server would be
// checked by, and the connection must be on the cnsa profile. An empty or
// malformed fingerprint is an error: a child that does not know its master
// does not start.
func ChildTLS(id Identity, masterFingerprint string) (*tls.Config, error) {
	return childTLS(id, masterFingerprint, linkServerName)
}

func childTLS(id Identity, masterFingerprint, serverName string) (*tls.Config, error) {
	want, err := parseFingerprint(masterFingerprint)
	if err != nil {
		return nil, fmt.Errorf("the master's fingerprint: %w", err)
	}
	cfg, err := baseTLS(id)
	if err != nil {
		return nil, err
	}
	cfg.ServerName = serverName
	cfg.InsecureSkipVerify = true // no authority signs fleet certificates; the pin below is the check
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		_, got, err := verified(&cs)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare(got, want) != 1 {
			return fmt.Errorf("fleet: this is not the master this machine was enrolled with: its certificate is %s", hex.EncodeToString(got))
		}
		return nil
	}
	return cfg, nil
}
