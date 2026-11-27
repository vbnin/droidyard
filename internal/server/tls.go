package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"droidyard/internal/auth"
)

// HTTPS.
//
// TLS is opt-in (config tlsEnabled) and applies at start. The operator either
// points at their own PEM certificate and key, or leaves the paths empty and
// DroidYard keeps a self-signed pair in <root>/tls. When TLS is on and the
// configured pair cannot be loaded, the server logs a warning and uses the
// managed pair. It never falls back to plain HTTP. TLS 1.2 is the minimum.

const (
	selfSignedValidity = 365 * 24 * time.Hour
	selfSignedRenewAt  = 30 * 24 * time.Hour
	// maxPEMBytes caps a certificate or key file.
	maxPEMBytes = 1 << 20
	tlsDirName  = "tls"
)

func (m *Manager) tlsDir() string { return filepath.Join(m.root, tlsDirName) }

func (m *Manager) managedTLSPaths() (cert, key string) {
	return filepath.Join(m.tlsDir(), "cert.pem"), filepath.Join(m.tlsDir(), "key.pem")
}

// localSANs lists the names and addresses a self-signed certificate covers:
// localhost, this Mac's hostname, the loopback addresses and every other
// interface address.
func localSANs() ([]string, []net.IP) {
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		names = append(names, h)
		if short, _, _ := strings.Cut(h, "."); short != h {
			names = append(names, short)
		}
	}
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() && !n.IP.IsLoopback() {
				ips = append(ips, n.IP)
			}
		}
	}
	return names, ips
}

// newSelfSigned makes an ECDSA P-256 certificate and key, as PEM, valid from
// an hour before now for the given time.
func newSelfSigned(now time.Time, validity time.Duration, names []string, ips []net.IP) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "DroidYard", Organization: []string{"DroidYard (self-signed)"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              names,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

// writeManagedTLS stores the managed pair, both files with mode 0600.
func (m *Manager) writeManagedTLS(certPEM, keyPEM []byte) error {
	if err := os.MkdirAll(m.tlsDir(), 0o700); err != nil {
		return err
	}
	certPath, keyPath := m.managedTLSPaths()
	if err := auth.WriteFileAtomic(keyPath, keyPEM); err != nil {
		return err
	}
	return auth.WriteFileAtomic(certPath, certPEM)
}

// checkUserFile checks a certificate, key or log file the operator pointed at
// and returns its contents when maxBytes is above 0. The path must be clean and
// absolute and, after symlinks are followed, name a regular file this user can
// read, no larger than maxBytes (when set) and not one of the root's secret
// files. It runs when the setting is saved and again when the file is used.
// Callers do not hold m.mu: a slow disk must not stop the API.
func (m *Manager) checkUserFile(p string, maxBytes int64) ([]byte, error) {
	if p == "" {
		return nil, errors.New("must be an absolute path")
	}
	if err := validPath(p); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, fmt.Errorf("cannot be found: %v", pathErrText(err))
	}
	// Look at the file before opening it: opening a FIFO blocks until someone
	// writes to it. O_NONBLOCK covers a file swapped in between the two steps.
	pre, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %v", pathErrText(err))
	}
	if !pre.Mode().IsRegular() {
		return nil, errors.New("must be a regular file, not a folder or a device")
	}
	f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %v", pathErrText(err))
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %v", pathErrText(err))
	}
	if !fi.Mode().IsRegular() || !os.SameFile(pre, fi) {
		return nil, errors.New("must be a regular file, not a folder or a device")
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, fmt.Errorf("must be smaller than %d KiB", maxBytes>>10)
	}
	for _, name := range []string{auth.FileName, auth.ControlFileName} {
		if secret, err := os.Stat(filepath.Join(m.root, name)); err == nil && os.SameFile(fi, secret) {
			return nil, errors.New("must not point at a DroidYard secret file")
		}
	}
	if maxBytes <= 0 {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %v", pathErrText(err))
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("must be smaller than %d KiB", maxBytes>>10)
	}
	return data, nil
}

// pathErrText drops the path from an os error, which the caller already named.
func pathErrText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// parsePair loads a certificate and key together and checks the validity dates.
func parsePair(certPEM, keyPEM []byte) (tls.Certificate, *x509.Certificate, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("the certificate and key do not match or are not PEM: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("cannot read the certificate: %v", err)
	}
	now := time.Now()
	switch {
	case now.After(leaf.NotAfter):
		return tls.Certificate{}, nil, errors.New("the certificate has expired")
	case now.Before(leaf.NotBefore):
		return tls.Certificate{}, nil, errors.New("the certificate is not valid yet")
	}
	return pair, leaf, nil
}

// loadUserPair reads and checks the operator's certificate and key files.
func (m *Manager) loadUserPair(certPath, keyPath string) (tls.Certificate, *x509.Certificate, error) {
	if certPath == "" || keyPath == "" {
		return tls.Certificate{}, nil, errors.New("the certificate path and the key path must both be set")
	}
	certPEM, err := m.checkUserFile(certPath, maxPEMBytes)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("certificate file: %v", err)
	}
	keyPEM, err := m.checkUserFile(keyPath, maxPEMBytes)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("key file: %v", err)
	}
	return parsePair(certPEM, keyPEM)
}

// managedPair returns the managed self-signed pair, creating it when it is
// missing, unreadable or within 30 days of expiry. If the new pair cannot be
// written to disk it is used from memory, so the server still starts.
func (m *Manager) managedPair() (tls.Certificate, error) {
	m.tlsMu.Lock()
	defer m.tlsMu.Unlock()
	certPath, keyPath := m.managedTLSPaths()
	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, err := os.ReadFile(keyPath); err == nil {
			if pair, leaf, err := parsePair(certPEM, keyPEM); err == nil && time.Until(leaf.NotAfter) > selfSignedRenewAt {
				return pair, nil
			}
		}
	}
	names, ips := localSANs()
	certPEM, keyPEM, err := newSelfSigned(time.Now(), selfSignedValidity, names, ips)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("self-signed certificate: %v", err)
	}
	if err := m.writeManagedTLS(certPEM, keyPEM); err != nil {
		log.Printf("WARNING: cannot save the self-signed certificate in %s (%v); using it for this run only", m.tlsDir(), err)
	} else {
		log.Printf("created a self-signed certificate in %s", m.tlsDir())
	}
	pair, _, err := parsePair(certPEM, keyPEM)
	return pair, err
}

// startupTLS returns the listener's TLS config, or nil when HTTPS is off.
func (m *Manager) startupTLS() (*tls.Config, error) {
	m.mu.Lock()
	enabled, certPath, keyPath := m.cfg.TLSEnabled, m.cfg.TLSCertPath, m.cfg.TLSKeyPath
	m.mu.Unlock()
	if !enabled {
		return nil, nil
	}
	var pair tls.Certificate
	loaded := false
	if certPath != "" || keyPath != "" {
		p, leaf, err := m.loadUserPair(certPath, keyPath)
		if err == nil {
			pair, loaded = p, true
			if time.Until(leaf.NotAfter) < selfSignedRenewAt {
				log.Printf("WARNING: the TLS certificate %s expires on %s", certPath, leaf.NotAfter.Format("2006-01-02"))
			}
		} else {
			log.Printf("WARNING: cannot use the configured TLS certificate (%v). Using the managed self-signed certificate instead. Fix the paths in Configuration, Server Settings.", err)
		}
	}
	if !loaded {
		p, err := m.managedPair()
		if err != nil {
			return nil, err
		}
		pair = p
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
		NextProtos:   []string{"http/1.1"},
	}, nil
}

// checkTLSConfig validates the TLS fields of a config that is about to be
// saved. A path is checked when it is set. With TLS on, a certificate path
// and a key path must be both set or both empty, and a pair must load.
func (m *Manager) checkTLSConfig(next Config) error {
	if next.TLSCertPath != "" {
		if _, err := m.checkUserFile(next.TLSCertPath, maxPEMBytes); err != nil {
			return fmt.Errorf("tlsCertPath %v", err)
		}
	}
	if next.TLSKeyPath != "" {
		if _, err := m.checkUserFile(next.TLSKeyPath, maxPEMBytes); err != nil {
			return fmt.Errorf("tlsKeyPath %v", err)
		}
	}
	if !next.TLSEnabled {
		return nil
	}
	if (next.TLSCertPath == "") != (next.TLSKeyPath == "") {
		return errors.New("tlsCertPath and tlsKeyPath: set both, or leave both empty to use a self-signed certificate")
	}
	if next.TLSCertPath != "" {
		if _, _, err := m.loadUserPair(next.TLSCertPath, next.TLSKeyPath); err != nil {
			return fmt.Errorf("tlsCertPath: %v", err)
		}
	}
	return nil
}

// certView is the certificate summary the API returns.
type certView struct {
	SHA256     string    `json:"sha256"`
	Subject    string    `json:"subject"`
	NotAfter   time.Time `json:"notAfter"`
	SANs       []string  `json:"sans"`
	SelfSigned bool      `json:"selfSigned"`
}

func viewOfCert(c *x509.Certificate) *certView {
	sans := append([]string{}, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		sans = append(sans, ip.String())
	}
	sum := sha256.Sum256(c.Raw)
	return &certView{
		SHA256:     hex.EncodeToString(sum[:]),
		Subject:    c.Subject.String(),
		NotAfter:   c.NotAfter,
		SANs:       sans,
		SelfSigned: bytes.Equal(c.RawSubject, c.RawIssuer) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil,
	}
}

// readCertView describes the first certificate in a checked PEM file.
func (m *Manager) readCertView(path string) *certView {
	data, err := m.checkUserFile(path, maxPEMBytes)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return viewOfCert(c)
}

type tlsView struct {
	Active  bool `json:"active"`
	Enabled bool `json:"enabled"`
	Managed bool `json:"managed"`
	// RestartRequired is true while the listener serves a certificate other
	// than the one that applies now (a new self-signed one was made).
	RestartRequired bool      `json:"restartRequired"`
	Cert            *certView `json:"cert,omitempty"`
}

func (m *Manager) tlsStatus() tlsView {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	managed := cfg.TLSCertPath == "" && cfg.TLSKeyPath == ""
	path := cfg.TLSCertPath
	if managed {
		path, _ = m.managedTLSPaths()
	}
	view := tlsView{Active: m.tlsActive.Load(), Enabled: cfg.TLSEnabled, Managed: managed, Cert: m.readCertView(path)}
	if served, _ := m.servedCert.Load().(string); view.Active && served != "" && view.Cert != nil && view.Cert.SHA256 != served {
		view.RestartRequired = true
	}
	return view
}

func (m *Manager) handleTLSStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.tlsStatus())
}

// handleTLSSelfSigned makes a new managed self-signed certificate and selects
// it: tlsEnabled turns on and the certificate and key paths are cleared. It
// applies at the next restart.
func (m *Manager) handleTLSSelfSigned(w http.ResponseWriter, r *http.Request) {
	names, ips := localSANs()
	certPEM, keyPEM, err := newSelfSigned(time.Now(), selfSignedValidity, names, ips)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create the certificate: "+err.Error())
		return
	}
	m.tlsMu.Lock()
	err = m.writeManagedTLS(certPEM, keyPEM)
	m.tlsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the certificate: "+err.Error())
		return
	}
	m.mu.Lock()
	prev := m.cfg
	prevHistory := append([]RunEvent(nil), m.history...)
	m.cfg.TLSEnabled, m.cfg.TLSCertPath, m.cfg.TLSKeyPath = true, "", ""
	if err := m.saveLocked(); err != nil {
		m.cfg = prev
		m.history = prevHistory
		m.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "could not save state: "+err.Error())
		return
	}
	m.mu.Unlock()
	log.Printf("created a self-signed certificate in %s; HTTPS applies after a restart", m.tlsDir())
	writeJSON(w, http.StatusOK, m.tlsStatus())
}
