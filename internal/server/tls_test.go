package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"droidyard/internal/auth"
)

// writeTestPair writes a self-signed certificate and key valid for validity
// from now and returns their paths.
func writeTestPair(t *testing.T, dir string, now time.Time, validity time.Duration) (certPath, keyPath string) {
	t.Helper()
	names, ips := localSANs()
	certPEM, keyPEM, err := newSelfSigned(now, validity, names, ips)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath = filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	writeTestFile(t, certPath, string(certPEM))
	writeTestFile(t, keyPath, string(keyPEM))
	return certPath, keyPath
}

func parseCertFile(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatalf("%s holds no PEM", path)
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSelfSignedEndpoint(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/tls/self-signed", "", nil)
	wantStatus(t, rec, http.StatusOK)

	certPath, keyPath := m.managedTLSPaths()
	cert := parseCertFile(t, certPath)
	for _, name := range []string{"localhost"} {
		if err := cert.VerifyHostname(name); err != nil {
			t.Errorf("SAN %s: %v", name, err)
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1"} {
		if err := cert.VerifyHostname(ip); err != nil {
			t.Errorf("SAN %s: %v", ip, err)
		}
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		if err := cert.VerifyHostname(host); err != nil {
			t.Errorf("SAN %s: %v", host, err)
		}
	}
	if _, ips := localSANs(); len(ips) > 2 {
		if err := cert.VerifyHostname(ips[2].String()); err != nil {
			t.Errorf("interface SAN %s: %v", ips[2], err)
		}
	}
	if k, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || k.Curve != elliptic.P256() {
		t.Errorf("public key %T, want ECDSA P-256", cert.PublicKey)
	}
	wantLife := time.Now().Add(selfSignedValidity)
	if d := cert.NotAfter.Sub(wantLife); d < -time.Minute || d > time.Minute {
		t.Errorf("NotAfter %v, want about %v", cert.NotAfter, wantLife)
	}
	for _, p := range []string{certPath, keyPath} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
	if fi, _ := os.Stat(m.tlsDir()); fi.Mode().Perm() != 0o700 {
		t.Errorf("tls dir mode %v", fi.Mode().Perm())
	}
	if !m.cfg.TLSEnabled || m.cfg.TLSCertPath != "" || m.cfg.TLSKeyPath != "" {
		t.Errorf("config after self-signed: %+v", m.cfg)
	}

	var view struct {
		Active, Enabled, Managed bool
		Cert                     struct {
			Subject    string
			NotAfter   time.Time
			SANs       []string
			SelfSigned bool
		}
	}
	decode(t, call(t, m, http.MethodGet, "/api/tls", "", nil), &view)
	if view.Active || !view.Enabled || !view.Managed || !view.Cert.SelfSigned || len(view.Cert.SANs) < 3 ||
		!view.Cert.NotAfter.Equal(cert.NotAfter) || !strings.Contains(view.Cert.Subject, "DroidYard") {
		t.Errorf("GET /api/tls = %+v", view)
	}
}

func TestTLSStatusWithoutACertificate(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/tls", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"cert"`) {
		t.Errorf("unexpected cert: %s", rec.Body.String())
	}
}

func TestManagedCertIsRenewedWithinThirtyDays(t *testing.T) {
	m := newTestManager(t)
	m.cfg.TLSEnabled = true

	near, _ := time.ParseDuration("240h") // 10 days left
	certPEM, keyPEM, err := newSelfSigned(time.Now(), near, []string{"localhost"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.writeManagedTLS(certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	certPath, _ := m.managedTLSPaths()
	if _, err := m.startupTLS(); err != nil {
		t.Fatal(err)
	}
	renewed := parseCertFile(t, certPath)
	if time.Until(renewed.NotAfter) < 300*24*time.Hour {
		t.Errorf("not renewed: expires %v", renewed.NotAfter)
	}

	// With 60 days left the pair is kept as it is.
	certPEM, keyPEM, err = newSelfSigned(time.Now(), 60*24*time.Hour, []string{"localhost"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.writeManagedTLS(certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	if _, err := m.startupTLS(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(certPath); string(got) != string(certPEM) {
		t.Error("a certificate with 60 days left was replaced")
	}
}

func TestStartupTLS(t *testing.T) {
	m := newTestManager(t)
	if cfg, err := m.startupTLS(); cfg != nil || err != nil {
		t.Fatalf("TLS off: %v, %v", cfg, err)
	}
	m.cfg.TLSEnabled = true
	cfg, err := m.startupTLS()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MinVersion != tls.VersionTLS12 || len(cfg.Certificates) != 1 {
		t.Errorf("config: MinVersion %x, %d certificates", cfg.MinVersion, len(cfg.Certificates))
	}
	if _, err := os.Stat(filepath.Join(m.tlsDir(), "cert.pem")); err != nil {
		t.Errorf("managed certificate not created: %v", err)
	}
}

func TestBadConfiguredCertificateFallsBackToTheManagedOne(t *testing.T) {
	good := t.TempDir()
	goodCert, goodKey := writeTestPair(t, good, time.Now(), selfSignedValidity)
	expiredCert, expiredKey := writeTestPair(t, t.TempDir(), time.Now().Add(-3*selfSignedValidity), selfSignedValidity)
	otherCert, _ := writeTestPair(t, t.TempDir(), time.Now(), selfSignedValidity)
	junk := filepath.Join(t.TempDir(), "junk.pem")
	writeTestFile(t, junk, "not a certificate")

	cases := map[string][2]string{
		"missing files":     {"/nonexistent/c.pem", "/nonexistent/k.pem"},
		"not PEM":           {junk, goodKey},
		"key does not fit":  {otherCert, goodKey},
		"expired":           {expiredCert, expiredKey},
		"only the cert set": {goodCert, ""},
	}
	for name, paths := range cases {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			m.cfg.TLSEnabled, m.cfg.TLSCertPath, m.cfg.TLSKeyPath = true, paths[0], paths[1]
			cfg, err := m.startupTLS()
			if err != nil || cfg == nil {
				t.Fatalf("startupTLS = %v, %v; the server must still start with TLS", cfg, err)
			}
			managed := parseCertFile(t, filepath.Join(m.tlsDir(), "cert.pem"))
			if string(cfg.Certificates[0].Certificate[0]) != string(managed.Raw) {
				t.Error("the served certificate is not the managed one")
			}
		})
	}

	// A good pair is used as it is.
	m := newTestManager(t)
	m.cfg.TLSEnabled, m.cfg.TLSCertPath, m.cfg.TLSKeyPath = true, goodCert, goodKey
	cfg, err := m.startupTLS()
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.Certificates[0].Certificate[0]) != string(parseCertFile(t, goodCert).Raw) {
		t.Error("a good configured pair was not used")
	}
	if _, err := os.Stat(filepath.Join(m.tlsDir(), "cert.pem")); err == nil {
		t.Error("a managed certificate was made although the configured pair works")
	}
}

func TestManagedCertWorksWhenTheTLSFolderCannotBeWritten(t *testing.T) {
	m := newTestManager(t)
	m.cfg.TLSEnabled = true
	writeTestFile(t, m.tlsDir(), "a file where the folder should be")
	cfg, err := m.startupTLS()
	if err != nil || cfg == nil {
		t.Fatalf("startupTLS = %v, %v; want an in-memory certificate", cfg, err)
	}
}

func TestCheckUserFile(t *testing.T) {
	m := newTestManager(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.pem")
	writeTestFile(t, good, "x")
	link := filepath.Join(dir, "link.pem")
	dirLink := filepath.Join(dir, "dirlink")
	subdir := filepath.Join(dir, "sub")
	big := filepath.Join(dir, "big.pem")
	secretLink := filepath.Join(dir, "auth-link.pem")
	controlLink := filepath.Join(dir, "control-link.pem")
	for _, s := range []struct{ target, link string }{
		{good, link},
		{subdir, dirLink},
		{filepath.Join(m.root, auth.FileName), secretLink},
		{filepath.Join(m.root, auth.ControlFileName), controlLink},
	} {
		if s.target == subdir {
			if err := os.Mkdir(subdir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if s.target == filepath.Join(m.root, auth.FileName) {
			if err := auth.Save(m.root, auth.Hash("x")); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(s.target, s.link); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, big, strings.Repeat("a", maxPEMBytes+1))

	cases := []struct {
		name    string
		path    string
		max     int64
		wantErr string
	}{
		{"good file", good, maxPEMBytes, ""},
		{"empty", "", maxPEMBytes, "absolute"},
		{"symlink to a file", link, maxPEMBytes, ""},
		{"relative", "good.pem", maxPEMBytes, "absolute"},
		{"unclean", dir + "/../" + filepath.Base(dir) + "/good.pem", maxPEMBytes, "clean"},
		{"doubled slash", dir + "//good.pem", maxPEMBytes, "clean"},
		{"missing", filepath.Join(dir, "nope.pem"), maxPEMBytes, "cannot be found"},
		{"directory", subdir, maxPEMBytes, "regular file"},
		{"symlink to a directory", dirLink, maxPEMBytes, "regular file"},
		{"too large", big, maxPEMBytes, "smaller than"},
		{"large but uncapped", big, 0, ""},
		{"root auth.json", filepath.Join(m.root, auth.FileName), maxPEMBytes, "secret"},
		{"root control.key", filepath.Join(m.root, auth.ControlFileName), maxPEMBytes, "secret"},
		{"symlink to auth.json", secretLink, maxPEMBytes, "secret"},
		{"symlink to control.key", controlLink, maxPEMBytes, "secret"},
		{"secret even when uncapped", secretLink, 0, "secret"},
		{"NUL", good + "\x00", maxPEMBytes, "NUL"},
		{"too long", "/" + strings.Repeat("a", maxPathLen), maxPEMBytes, "characters"},
	}
	for _, c := range cases {
		_, err := m.checkUserFile(c.path, c.max)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.wantErr)
		}
	}
}

func TestCheckUserFileRefusesAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	m := newTestManager(t)
	p := filepath.Join(t.TempDir(), "locked.pem")
	writeTestFile(t, p, "x")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.checkUserFile(p, maxPEMBytes); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("err = %v", err)
	}
}

func TestConfigRefusesBadFilePaths(t *testing.T) {
	m := newTestManager(t)
	dir := t.TempDir()
	good, key := writeTestPair(t, dir, time.Now(), selfSignedValidity)
	if err := auth.Save(m.root, auth.Hash("x")); err != nil {
		t.Fatal(err)
	}
	// auth.json now exists, so the manager would answer 401 without the token.
	hdr := bearer(auth.ReadControlKey(m.root))
	post := func(body string) *httptest.ResponseRecorder {
		return callFrom(t, m, loopbackRemote, http.MethodPost, "/api/config", body, hdr)
	}
	secret := filepath.Join(m.root, auth.FileName)
	for field, path := range map[string]string{
		"tlsCertPath": secret,
		"tlsKeyPath":  filepath.Join(m.root, auth.ControlFileName),
		"logPath":     secret,
	} {
		rec := post(`{"` + field + `":"` + path + `"}`)
		wantStatus(t, rec, http.StatusBadRequest)
		if !strings.Contains(rec.Body.String(), field) {
			t.Errorf("%s: message does not name the field: %s", field, rec.Body.String())
		}
	}
	wantStatus(t, post(`{"tlsCertPath":"`+dir+`"}`), http.StatusBadRequest)
	wantStatus(t, post(`{"logPath":"`+dir+`"}`), http.StatusBadRequest)
	wantStatus(t, post(`{"logPath":"`+dir+`/../x"}`), http.StatusBadRequest)

	// A good log file, then clearing it.
	wantStatus(t, post(`{"logPath":"`+good+`"}`), http.StatusOK)
	wantStatus(t, post(`{"logPath":""}`), http.StatusOK)

	// TLS on with one path, or with a pair that does not fit, is refused.
	wantStatus(t, post(`{"tlsEnabled":true,"tlsCertPath":"`+good+`"}`), http.StatusBadRequest)
	other, _ := writeTestPair(t, t.TempDir(), time.Now(), selfSignedValidity)
	wantStatus(t, post(`{"tlsEnabled":true,"tlsCertPath":"`+other+`","tlsKeyPath":"`+key+`"}`), http.StatusBadRequest)
	expC, expK := writeTestPair(t, t.TempDir(), time.Now().Add(-3*selfSignedValidity), selfSignedValidity)
	rec := post(`{"tlsEnabled":true,"tlsCertPath":"` + expC + `","tlsKeyPath":"` + expK + `"}`)
	wantStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("message: %s", rec.Body.String())
	}
	if m.cfg.TLSEnabled || m.cfg.TLSCertPath != "" {
		t.Errorf("a refused change was applied: %+v", m.cfg)
	}
	// A matching pair, and TLS on with empty paths (managed), are fine.
	wantStatus(t, post(`{"tlsEnabled":true,"tlsCertPath":"`+good+`","tlsKeyPath":"`+key+`"}`), http.StatusOK)
	wantStatus(t, post(`{"tlsEnabled":true,"tlsCertPath":"","tlsKeyPath":""}`), http.StatusOK)
	wantStatus(t, post(`{"tlsEnabled":false}`), http.StatusOK)
}

func TestHTTPSEndToEnd(t *testing.T) {
	addr := freeAddr(t)
	root := t.TempDir()
	m, err := New(Options{Listen: addr, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	token := withToken(t, root)
	m.cfg.TLSEnabled = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.ListenAndServe(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	certPath, _ := m.managedTLSPaths()
	pool := x509.NewCertPool()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(certPath); err == nil && pool.AppendCertsFromPEM(data) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no managed certificate")
		}
		time.Sleep(20 * time.Millisecond)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	get := func(path string, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		var resp *http.Response
		var err error
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			req, _ := http.NewRequest(http.MethodGet, "https://"+addr+path, nil)
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			if resp, err = client.Do(req); err == nil {
				break
			}
		}
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	resp, body := get("/api/health", nil)
	if resp.StatusCode != http.StatusOK || resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
		t.Fatalf("health over TLS: %d, %v", resp.StatusCode, resp.TLS)
	}
	if !strings.Contains(body, `"ok":true`) {
		t.Errorf("body %s", body)
	}
	if resp, _ := get("/api/info", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("info without token: %d", resp.StatusCode)
	}
	if resp, _ := get("/api/info", bearer(token)); resp.StatusCode != http.StatusOK {
		t.Errorf("info with token: %d", resp.StatusCode)
	}
	if _, body := get("/api/auth/status", nil); !strings.Contains(body, `"tls":true`) {
		t.Errorf("auth status does not report TLS: %s", body)
	}
	if _, body := get("/api/tls", bearer(token)); !strings.Contains(body, `"active":true`) {
		t.Errorf("tls status: %s", body)
	}

	// Sign in over HTTPS: the cookie is Secure.
	req, _ := http.NewRequest(http.MethodPost, "https://"+addr+"/api/auth/login", strings.NewReader(`{"token":"`+token+`"}`))
	loginResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	secure := false
	for _, c := range loginResp.Cookies() {
		if c.Name == sessionCookie {
			secure = c.Secure
		}
	}
	if !secure {
		t.Error("the session cookie is not Secure over HTTPS")
	}

	// TLS 1.1 is refused.
	old := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MaxVersion: tls.VersionTLS11}}}
	if r, err := old.Get("https://" + addr + "/api/health"); err == nil {
		r.Body.Close()
		t.Error("a TLS 1.1 client connected")
	}
	mustNotServePlainHTTP(t, addr)
}

// mustNotServePlainHTTP checks that a plain HTTP request to a TLS port gets
// no API answer: either a refusal or Go's 400 "sent an HTTP request to an
// HTTPS server".
func mustNotServePlainHTTP(t *testing.T, addr string) {
	t.Helper()
	plain := &http.Client{Timeout: 3 * time.Second}
	r, err := plain.Get("http://" + addr + "/api/health")
	if err != nil {
		return
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != http.StatusBadRequest || strings.Contains(string(body), `"ok"`) {
		t.Errorf("plain HTTP on the TLS port: %d %s", r.StatusCode, body)
	}
}

func TestTLSLoadFailureNeverMeansPlainHTTP(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.TLSEnabled, m.cfg.TLSCertPath, m.cfg.TLSKeyPath = true, "/nonexistent/c.pem", "/nonexistent/k.pem"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.ListenAndServe(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// The port answers TLS, not plain HTTP.
	deadline := time.Now().Add(10 * time.Second)
	for !m.tlsActive.Load() {
		if time.Now().After(deadline) {
			t.Fatal("TLS never became active")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			break
		}
	}
	mustNotServePlainHTTP(t, addr)
}
