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
	masterIdentityFile    = "fleet-identity.pem"
	childIdentityFile     = "child-identity.pem"
	masterOldIdentityFile = "fleet-identity-legacy.pem"
	childNextIdentityFile = "child-identity-next.pem"

	linkServerName   = "link.cnsa.fleet.invalid"
	enrollServerName = "enroll.cnsa.fleet.invalid"
)

var ErrNoCertificate = errors.New("fleet: the connection presented no certificate")

var ErrOldIdentity = errors.New("it is from before the ML-DSA-87 profile, and this Tenant makes no connection with it")

type Identity struct {
	Certificate tls.Certificate
	Fingerprint string
}

func MasterIdentityPath(dir string) string { return filepath.Join(dir, masterIdentityFile) }

func MasterOldIdentityPath(dir string) string {
	return filepath.Join(dir, masterOldIdentityFile)
}

func ChildIdentityPath(dir string) string { return filepath.Join(dir, childIdentityFile) }

func ChildNextIdentityPath(dir string) string { return filepath.Join(dir, childNextIdentityFile) }

func MintIdentity(path string) (Identity, error) {
	now := time.Now()
	pemBytes, err := mintPEM(now.Add(-time.Hour), now.AddDate(10, 0, 0))
	if err != nil {
		return Identity{}, err
	}
	if err := writePrivate(path, pemBytes); err != nil {
		return Identity{}, fmt.Errorf("fleet: save identity: %w", err)
	}
	return parseIdentity(pemBytes)
}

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

func mintPEM(notBefore, notAfter time.Time) ([]byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("fleet: generate serial: %w", err)
	}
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
	if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
		return Identity{}, fmt.Errorf("fleet: identity file: %w", err)
	}
	if err := cnsa.CheckLeaf(cert.Leaf); err != nil {
		return Identity{}, fmt.Errorf("fleet: identity file: %w: %w", err, ErrOldIdentity)
	}
	return Identity{Certificate: cert, Fingerprint: fingerprintOf(cert.Certificate[0])}, nil
}

func fingerprintOf(der []byte) string { return cnsa.Fingerprint(der) }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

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

func parseFingerprint(s string) ([]byte, error) {
	b, err := parseDigest(s, cnsa.FingerprintLen/2)
	if err != nil {
		return nil, fmt.Errorf("fleet: a certificate fingerprint: %w", err)
	}
	return b, nil
}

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

func baseTLS(id Identity) (*tls.Config, error) {
	if len(id.Certificate.Certificate) == 0 || id.Certificate.PrivateKey == nil {
		return nil, errors.New("fleet: no identity: a fleet connection needs this machine's certificate and key")
	}
	cfg := &tls.Config{
		Certificates:           []tls.Certificate{id.Certificate},
		NextProtos:             []string{"http/1.1"},
		SessionTicketsDisabled: true,
	}
	cnsa.Apply(cfg)
	return cfg, nil
}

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

func MasterTLS(id Identity, s *Store) (*tls.Config, error) {
	link, err := MasterLinkTLS(id, s)
	if err != nil {
		return nil, err
	}
	enroll, _ := MasterEnrollTLS(id)
	link.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName == enrollServerName && s.EnrollOpen() {
			return enroll, nil
		}
		return nil, nil
	}
	return link, nil
}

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
	cfg.InsecureSkipVerify = true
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
