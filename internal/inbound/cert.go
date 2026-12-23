package inbound

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxCustomTLSFileSize = 1 << 20 // 1 MiB
	certRenewLeadTime    = 30 * 24 * time.Hour
)

// validateCustomTLSFiles verifies that user-supplied certificate and key paths
// point to regular, bounded files forming a valid TLS keypair before handing
// them to an external sing-box subprocess.
func validateCustomTLSFiles(certPath, keyPath string) error {
	for label, p := range map[string]string{"tls_cert_path": certPath, "tls_key_path": keyPath} {
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("%w: %s is not accessible", ErrInboundInvalid, label)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: %s must be a regular file", ErrInboundInvalid, label)
		}
		if info.Size() == 0 || info.Size() > maxCustomTLSFileSize {
			return fmt.Errorf("%w: %s has invalid size", ErrInboundInvalid, label)
		}
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return fmt.Errorf("%w: invalid TLS certificate/key pair", ErrInboundInvalid)
	}
	return nil
}

// certSnapshot captures the previous self-signed certificate files (if any) so
// a failed sing-box validation/startup or persistence rollback can restore the
// exact original keypair instead of regenerating a different one.
type certSnapshot struct {
	certPath string
	keyPath  string
	dir      string
	existed  bool
	certPEM  []byte
	keyPEM   []byte
}

func (s *certSnapshot) Restore() {
	if s == nil {
		return
	}
	if s.existed {
		_ = writePrivateFileAtomic(s.certPath, s.certPEM)
		_ = writePrivateFileAtomic(s.keyPath, s.keyPEM)
		return
	}
	_ = os.Remove(s.certPath)
	_ = os.Remove(s.keyPath)
	if s.dir != "" {
		_ = os.Remove(s.dir)
	}
}

func restoreCertBackups(backups []*certSnapshot) {
	for i := len(backups) - 1; i >= 0; i-- {
		backups[i].Restore()
	}
}

// ensureTLSFiles returns the certificate and private key paths for an inbound.
// If the user configured explicit paths they are validated and returned;
// otherwise a self-signed ECDSA P-256 certificate is generated and reused
// under dataDir, regenerating automatically if serverName changed or expiry
// is within 30 days.
func ensureTLSFiles(dataDir, inboundID, serverName, certPath, keyPath string) (string, string, error) {
	cPath, kPath, _, err := ensureTLSFilesWithBackup(dataDir, inboundID, serverName, certPath, keyPath)
	return cPath, kPath, err
}

func ensureTLSFilesWithBackup(dataDir, inboundID, serverName, certPath, keyPath string) (string, string, *certSnapshot, error) {
	if certPath != "" && keyPath != "" {
		if err := validateCustomTLSFiles(certPath, keyPath); err != nil {
			return "", "", nil, err
		}
		return certPath, keyPath, nil, nil
	}
	dir := filepath.Join(dataDir, "inbounds", "certs", inboundID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", nil, err
	}
	cPath := filepath.Join(dir, "cert.pem")
	kPath := filepath.Join(dir, "key.pem")
	if certMatchesAndFresh(cPath, kPath, serverName) {
		return cPath, kPath, nil, nil
	}
	snap := &certSnapshot{
		certPath: cPath,
		keyPath:  kPath,
		dir:      dir,
	}
	if prevCert, err1 := os.ReadFile(cPath); err1 == nil {
		if prevKey, err2 := os.ReadFile(kPath); err2 == nil {
			snap.existed = true
			snap.certPEM = prevCert
			snap.keyPEM = prevKey
		}
	}
	if err := generateSelfSignedCert(cPath, kPath, serverName); err != nil {
		snap.Restore()
		return "", "", nil, err
	}
	return cPath, kPath, snap, nil
}

func removeSelfSignedCertDir(dataDir, inboundID string) {
	if dataDir == "" || !validInboundID(inboundID) {
		return
	}
	_ = os.RemoveAll(filepath.Join(dataDir, "inbounds", "certs", inboundID))
}

func certMatchesAndFresh(certPath, keyPath, serverName string) bool {
	if !fileNonEmpty(certPath) || !fileNonEmpty(keyPath) {
		return false
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil || len(pair.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return false
	}
	if time.Now().Add(certRenewLeadTime).After(leaf.NotAfter) {
		return false
	}
	cn := strings.TrimSpace(serverName)
	if cn == "" {
		cn = DefaultServerName
	}
	if leaf.Subject.CommonName != cn {
		return false
	}
	if ip := net.ParseIP(cn); ip != nil {
		for _, certIP := range leaf.IPAddresses {
			if certIP.Equal(ip) {
				return true
			}
		}
		return false
	}
	for _, dns := range leaf.DNSNames {
		if strings.EqualFold(dns, cn) {
			return true
		}
	}
	return false
}

func fileNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func generateSelfSignedCert(certPath, keyPath, serverName string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	cn := strings.TrimSpace(serverName)
	if cn == "" {
		cn = DefaultServerName
	}
	dnsNames := []string{"localhost", DefaultServerName}
	ips := []net.IP{net.ParseIP("127.0.0.1")}
	if ip := net.ParseIP(cn); ip != nil {
		ips = append(ips, ip)
	} else if cn != "localhost" && cn != DefaultServerName {
		dnsNames = append(dnsNames, cn)
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		serial = big.NewInt(time.Now().UnixNano())
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(3, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           ips,
		DNSNames:              dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDer, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDer})
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return errors.New("failed to encode self-signed TLS PEM")
	}
	if err := writePrivateFileAtomic(certPath, certPEM); err != nil {
		return err
	}
	return writePrivateFileAtomic(keyPath, keyPEM)
}

func writePrivateFileAtomic(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
