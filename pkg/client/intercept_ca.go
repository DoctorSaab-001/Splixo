package client

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	interceptCACertFileName = "splixo-ca.crt"
	interceptCAKeyFileName  = "splixo-ca.key"
)

// interceptCADirectory stores the per-install local Root CA outside the
// repository, under %APPDATA%\Splixo\ca on Windows.
func interceptCADirectory() string {
	return filepath.Join(splixoStateDir(), "ca")
}

// interceptCA implements go-mitmproxy's cert.CA interface with a unique
// per-install Root CA persisted in the Splixo state directory.
type interceptCA struct {
	key     *rsa.PrivateKey
	cert    *x509.Certificate
	certPEM []byte

	certPath string
	keyPath  string

	mu    sync.Mutex
	cache map[string]*tls.Certificate
	now   func() time.Time
}

func (c *interceptCA) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func randomSerialNumber() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if serial.Sign() <= 0 {
		serial.Add(serial, big.NewInt(1))
	}
	return serial, nil
}

func randomHex(bytes int) (string, error) {
	buffer := make([]byte, bytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func certificateThumbprint(cert *x509.Certificate) string {
	sum := sha1.Sum(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func generateInterceptCA(certPath, keyPath string) (*interceptCA, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate local CA key: %w", err)
	}
	serial, err := randomSerialNumber()
	if err != nil {
		return nil, fmt.Errorf("generate local CA serial: %w", err)
	}
	suffix, err := randomHex(4)
	if err != nil {
		return nil, fmt.Errorf("generate local CA name: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         "Splixo Local Intercept CA " + suffix,
			Organization:       []string{"Splixo"},
			OrganizationalUnit: []string{"Local HTTPS Intercept"},
		},
		NotBefore:             now.Add(-48 * time.Hour),
		NotAfter:              now.AddDate(5, 0, 0),
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create local CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse local CA certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode local CA key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := atomicWriteFile(keyPath, keyPEM, 0600); err != nil {
		return nil, fmt.Errorf("write local CA key: %w", err)
	}
	if err := atomicWriteFile(certPath, certPEM, 0644); err != nil {
		return nil, fmt.Errorf("write local CA certificate: %w", err)
	}
	return &interceptCA{
		key:      key,
		cert:     cert,
		certPEM:  certPEM,
		certPath: certPath,
		keyPath:  keyPath,
		cache:    make(map[string]*tls.Certificate),
	}, nil
}

func loadInterceptCA(certPath, keyPath string) (*interceptCA, error) {
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	certData, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	keyBlock, _ := pem.Decode(keyData)
	if keyBlock == nil {
		return nil, errors.New("local CA key is not PEM encoded")
	}
	certBlock, _ := pem.Decode(certData)
	if certBlock == nil {
		return nil, errors.New("local CA certificate is not PEM encoded")
	}
	parsedKey, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		if rsaKey, rsaErr := x509.ParsePKCS1PrivateKey(keyBlock.Bytes); rsaErr == nil {
			parsedKey = rsaKey
		} else {
			return nil, fmt.Errorf("parse local CA key: %w", err)
		}
	}
	key, ok := parsedKey.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("local CA key is not RSA")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse local CA certificate: %w", err)
	}
	if !cert.IsCA {
		return nil, errors.New("local CA certificate is not a CA")
	}
	publicKey, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || publicKey.N.Cmp(key.N) != 0 || publicKey.E != key.E {
		return nil, errors.New("local CA certificate does not match its key")
	}
	now := time.Now()
	if now.After(cert.NotAfter) {
		return nil, errors.New("local CA certificate has expired")
	}
	return &interceptCA{
		key:      key,
		cert:     cert,
		certPEM:  certData,
		certPath: certPath,
		keyPath:  keyPath,
		cache:    make(map[string]*tls.Certificate),
	}, nil
}

// loadOrCreateInterceptCA loads the persisted Root CA or generates a fresh
// unique one. Corrupt or incomplete pairs are replaced.
func loadOrCreateInterceptCA(dir string) (*interceptCA, error) {
	if strings.TrimSpace(dir) == "" {
		dir = interceptCADirectory()
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create local CA directory: %w", err)
	}
	certPath := filepath.Join(dir, interceptCACertFileName)
	keyPath := filepath.Join(dir, interceptCAKeyFileName)
	ca, err := loadInterceptCA(certPath, keyPath)
	if err == nil {
		return ca, nil
	}
	if !os.IsNotExist(err) {
		// Corrupt or mismatched pair: replace both files below.
		_ = os.Remove(certPath)
		_ = os.Remove(keyPath)
	}
	return generateInterceptCA(certPath, keyPath)
}

func removeInterceptCAFiles(dir string) error {
	if strings.TrimSpace(dir) == "" {
		dir = interceptCADirectory()
	}
	var firstErr error
	for _, name := range []string{interceptCACertFileName, interceptCAKeyFileName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (c *interceptCA) GetRootCA() *x509.Certificate {
	return c.cert
}

// GetCert returns a cached leaf certificate for commonName, signed by this
// Root CA with a proper SAN for the requested hostname or IP address.
func (c *interceptCA) GetCert(commonName string) (*tls.Certificate, error) {
	commonName = strings.TrimSpace(strings.TrimSuffix(commonName, "."))
	if commonName == "" {
		commonName = "localhost"
	}
	c.mu.Lock()
	if cached, ok := c.cache[commonName]; ok {
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	serial, err := randomSerialNumber()
	if err != nil {
		return nil, err
	}
	now := c.currentTime()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"Splixo"},
		},
		NotBefore:             now.Add(-2 * time.Hour),
		NotAfter:              now.AddDate(1, 0, 0),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	if ip := net.ParseIP(strings.Trim(commonName, "[]")); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{commonName}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, c.cert, &c.key.PublicKey, c.key)
	if err != nil {
		return nil, fmt.Errorf("sign leaf certificate for %q: %w", commonName, err)
	}
	leaf := &tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  c.key,
	}
	c.mu.Lock()
	if existing, ok := c.cache[commonName]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	c.cache[commonName] = leaf
	c.mu.Unlock()
	return leaf, nil
}
