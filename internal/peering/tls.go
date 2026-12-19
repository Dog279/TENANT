package peering

import (
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"tenant/internal/cnsa"
	"tenant/internal/secrets"
)

const (
	peerCertFile = "peer-cert.pem"
	peerKeyFile  = "peer-key.pem"
)

func AtRestPaths(cfgDir string) []string {
	return []string{
		PeersPath(cfgDir),
		filepath.Join(cfgDir, peerCertFile),
		filepath.Join(cfgDir, peerKeyFile),
	}
}

func CertFingerprint(der []byte) string { return cnsa.Fingerprint(der) }

func CertPaths(cfgDir string) (cert, key string) {
	return filepath.Join(cfgDir, peerCertFile), filepath.Join(cfgDir, peerKeyFile)
}

func LoadOrMintCert(cfgDir string) (tls.Certificate, string, error) {
	certPath, keyPath := CertPaths(cfgDir)

	certPEM, certErr := secrets.ReadFile(certPath)
	keyPEM, keyErr := secrets.ReadFile(keyPath)
	if certErr == nil && keyErr == nil {
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("peering: load peer cert: %w", err)
		}
		if len(cert.Certificate) == 0 {
			return tls.Certificate{}, "", fmt.Errorf("peering: peer cert file has no certificate")
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("peering: load peer cert: %w", err)
		}
		if cnsa.CheckLeaf(leaf) == nil {
			return cert, CertFingerprint(cert.Certificate[0]), nil
		}
	} else {
		if certErr != nil && !os.IsNotExist(certErr) {
			return tls.Certificate{}, "", fmt.Errorf("peering: read peer cert: %w", certErr)
		}
		if keyErr != nil && !os.IsNotExist(keyErr) {
			return tls.Certificate{}, "", fmt.Errorf("peering: read peer key: %w", keyErr)
		}
	}

	certPEM, keyPEM, err := mintSelfSigned()
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if err := secrets.WriteFile(certPath, certPEM); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := secrets.WriteFile(keyPath, keyPEM); err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("peering: assemble minted cert: %w", err)
	}
	return cert, CertFingerprint(cert.Certificate[0]), nil
}

func mintSelfSigned() (certPEM, keyPEM []byte, err error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("peering: gen serial: %w", err)
	}
	now := time.Now()
	certPEM, keyPEM, err = cnsa.SelfSigned(&x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "tenant-peer"},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"tenant-peer", "localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("peering: %w", err)
	}
	return certPEM, keyPEM, nil
}

func ServerTLSConfig(cert tls.Certificate) *tls.Config {
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, VerifyConnection: cnsa.Check}
	cnsa.Apply(cfg)
	return cfg
}

func checkServer(cs tls.ConnectionState) (string, error) {
	if err := cnsa.Check(cs); err != nil {
		return "", err
	}
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("peering: peer presented no certificate")
	}
	if err := cnsa.CheckLeaf(cs.PeerCertificates[0]); err != nil {
		return "", err
	}
	return CertFingerprint(cs.PeerCertificates[0].Raw), nil
}

func PinnedTLSClientConfig(fingerprint string) *tls.Config {
	if fingerprint == "" {
		return nil
	}
	want := []byte(fingerprint)
	cfg := &tls.Config{
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			got, err := checkServer(cs)
			if err != nil {
				return err
			}
			if subtle.ConstantTimeCompare([]byte(got), want) == 1 {
				return nil
			}
			if len(want) != cnsa.FingerprintLen {
				return fmt.Errorf("peering: this peer was paired before Tenant moved to ML-DSA-87 certificates and SHA-384 pins — pair with it again")
			}
			return fmt.Errorf("peering: peer cert fingerprint mismatch — expected the pinned cert from the invite (possible MITM); got %s", got)
		},
	}
	cnsa.Apply(cfg)
	return cfg
}
