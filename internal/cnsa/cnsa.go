package cnsa

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	_ "unsafe"
)

//go:linkname defaultCipherSuitesTLS13 crypto/tls.defaultCipherSuitesTLS13
var defaultCipherSuitesTLS13 []uint16

//go:linkname defaultCipherSuitesTLS13NoAES crypto/tls.defaultCipherSuitesTLS13NoAES
var defaultCipherSuitesTLS13NoAES []uint16

func init() {
	only := []uint16{tls.TLS_AES_256_GCM_SHA384}
	defaultCipherSuitesTLS13, defaultCipherSuitesTLS13NoAES = only, only
}

const FingerprintLen = 2 * sha512.Size384

func Apply(cfg *tls.Config) {
	cfg.MinVersion = tls.VersionTLS13
	cfg.CurvePreferences = []tls.CurveID{tls.MLKEM1024}
}

func Check(cs tls.ConnectionState) error {
	if cs.Version != tls.VersionTLS13 {
		return fmt.Errorf("cnsa: the connection is %s, not TLS 1.3", tls.VersionName(cs.Version))
	}
	if cs.CipherSuite != tls.TLS_AES_256_GCM_SHA384 {
		return fmt.Errorf("cnsa: the connection uses %s, not TLS_AES_256_GCM_SHA384", tls.CipherSuiteName(cs.CipherSuite))
	}
	if cs.CurveID != tls.MLKEM1024 {
		return fmt.Errorf("cnsa: the key exchange is %v, not ML-KEM-1024", cs.CurveID)
	}
	return nil
}

func CheckLeaf(c *x509.Certificate) error {
	pub, ok := c.PublicKey.(*mldsa.PublicKey)
	if !ok || pub.Parameters() != mldsa.MLDSA87() || c.SignatureAlgorithm != x509.MLDSA87 {
		return fmt.Errorf("cnsa: the certificate is %v signed with %v, not ML-DSA-87", c.PublicKeyAlgorithm, c.SignatureAlgorithm)
	}
	return nil
}

func Fingerprint(der []byte) string {
	sum := sha512.Sum384(der)
	return hex.EncodeToString(sum[:])
}

func SelfSigned(tmpl *x509.Certificate) (certPEM, keyPEM []byte, err error) {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return nil, nil, fmt.Errorf("cnsa: generate key: %w", err)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return nil, nil, fmt.Errorf("cnsa: create certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, fmt.Errorf("cnsa: encode key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}
