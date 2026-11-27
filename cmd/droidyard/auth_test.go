package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"droidyard/internal/auth"
	"droidyard/internal/server"
)

// cliHome points HOME at a fresh folder and returns the data folder the CLI
// will use by default. It never touches the real one.
func cliHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DROIDYARD_ADDR", "")
	return filepath.Join(home, "Library", "Application Support", "DroidYard")
}

// deadAddr returns a loopback address nothing listens on. Offline tests pass it
// as --addr so they never reach a real server on the default port 9001.
func deadAddr(t *testing.T) string { return freePort(t) }

func cli(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut strings.Builder
	code := run(args, &out, &errOut, strings.NewReader(""))
	return code, out.String(), errOut.String()
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// startRealServer runs a real server on root and addr until the test ends or it is stopped.
// The returned channel is closed when the server has stopped.
func startRealServer(t *testing.T, root, addr string, tlsOn bool) <-chan struct{} {
	t.Helper()
	m, err := server.New(server.Options{Root: root, Listen: addr})
	if err != nil {
		t.Fatal(err)
	}
	if tlsOn {
		// Turn HTTPS on the way the user does, then start again so it applies.
		serveAndPost(t, m, "/api/tls/self-signed")
		if m, err = server.New(server.Options{Root: root, Listen: addr}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := m.ListenAndServe(ctx); err != nil {
			t.Errorf("test server: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("the test server did not stop")
		}
	})
	return done
}

// serveAndPost sends one POST to a manager's handler, with a loopback Host.
func serveAndPost(t *testing.T, m *server.Manager, path string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Host = "127.0.0.1:9001"
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body.String())
	}
}

func waitUp(t *testing.T, scheme, addr string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		code, out, _ := cli(t, "--addr", scheme+"://"+addr, "status")
		if code == 0 || strings.Contains(out, "running") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the test server never came up")
}

func TestTokenOffline(t *testing.T) {
	root := cliHome(t)
	dead := deadAddr(t)

	code, out, errOut := cli(t, "--addr", dead, "token", "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "not set") {
		t.Errorf("status = %q", out)
	}

	code, out, errOut = cli(t, "--addr", dead, "token", "generate")
	expectCode(t, code, 0, errOut)
	var token string
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "dy_") {
			token = f
		}
	}
	if len(token) != 46 {
		t.Fatalf("no token in %q", out)
	}
	if !strings.Contains(out, "cannot be shown again") {
		t.Errorf("no one-time warning in %q", out)
	}
	raw, err := os.ReadFile(filepath.Join(root, auth.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) || !strings.Contains(string(raw), auth.Hash(token)) {
		t.Errorf("auth.json = %s", raw)
	}
	if fi, _ := os.Stat(filepath.Join(root, auth.FileName)); fi.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v", fi.Mode().Perm())
	}

	// status never shows the token.
	code, out, errOut = cli(t, "--addr", dead, "token", "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "set") || strings.Contains(out, token) || strings.Contains(out, "not set") {
		t.Errorf("status = %q", out)
	}
	code, out, _ = cli(t, "--addr", dead, "--json", "token", "status")
	var st map[string]bool
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || !st["enabled"] {
		t.Errorf("json status = %q", out)
	}

	code, out, errOut = cli(t, "--addr", dead, "token", "revoke")
	expectCode(t, code, 0, errOut)
	if _, err := os.Stat(filepath.Join(root, auth.FileName)); !os.IsNotExist(err) {
		t.Errorf("auth.json remains: %v", err)
	}
}

func TestTokenRevokeOfflineRefusedWhileNetworkAccessIsSaved(t *testing.T) {
	root := cliHome(t)
	dead := deadAddr(t)
	if code, _, e := cli(t, "--addr", dead, "token", "generate"); code != 0 {
		t.Fatal(e)
	}
	saveListenIn(t, root, "0.0.0.0:9001")
	code, _, errOut := cli(t, "--addr", dead, "token", "revoke")
	if code == 0 || !strings.Contains(errOut, "Network access is on") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(root, auth.FileName)); err != nil {
		t.Errorf("auth.json was removed: %v", err)
	}
	saveListenIn(t, root, "127.0.0.1:9001")
	if code, _, e := cli(t, "--addr", dead, "token", "revoke"); code != 0 {
		t.Errorf("revoke on loopback: %s", e)
	}
}

func TestTokenAndTLSUsage(t *testing.T) {
	cliHome(t)
	dead := deadAddr(t)
	for _, args := range [][]string{{"token"}, {"token", "bogus"}, {"token", "generate", "extra"}, {"tls"}, {"tls", "bogus"}} {
		if code, _, _ := cli(t, append([]string{"--addr", dead}, args...)...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestTLSSelfSignedNeedsARunningServer(t *testing.T) {
	cliHome(t)
	code, _, errOut := cli(t, "--addr", deadAddr(t), "tls", "self-signed")
	if code == 0 || !strings.Contains(errOut, "not running") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestCLIAgainstATokenProtectedServer(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	done := startRealServer(t, root, addr, false)
	waitUp(t, "http", addr)

	// Generate through the CLI: the running server makes the token.
	code, out, errOut := cli(t, "--addr", addr, "token", "generate")
	expectCode(t, code, 0, errOut)
	var token string
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "dy_") {
			token = f
		}
	}
	if token == "" {
		t.Fatalf("no token in %q", out)
	}

	// Without credentials the API answers 401, with the token 200.
	get := func(hdr string) int {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/info", nil)
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get(""); got != http.StatusUnauthorized {
		t.Fatalf("no credentials: %d", got)
	}
	if got := get("Bearer " + token); got != http.StatusOK {
		t.Fatalf("token: %d", got)
	}

	// The CLI works without the user's token, through the control key.
	code, out, errOut = cli(t, "--addr", addr, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running") || !strings.Contains(out, root) {
		t.Errorf("status = %q (want the data folder, which needs the control key)", out)
	}
	if code, out, errOut = cli(t, "--addr", addr, "list"); code != 0 {
		t.Errorf("list: exit %d %s %s", code, out, errOut)
	}

	// With no control key the CLI says what is wrong and does not call it stopped.
	key := filepath.Join(root, auth.ControlFileName)
	saved, _ := os.ReadFile(key)
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = cli(t, "--addr", addr, "list")
	if code == 0 || !strings.Contains(errOut, "control key") {
		t.Errorf("list without the key: exit %d, stderr %q", code, errOut)
	}
	code, out, _ = cli(t, "--addr", addr, "status")
	if code != 0 || !strings.Contains(out, "is running") {
		t.Errorf("status without the key: exit %d, %q", code, out)
	}
	if err := os.WriteFile(key, saved, 0o600); err != nil {
		t.Fatal(err)
	}

	// Revoke while on loopback works; stop works.
	if code, _, e := cli(t, "--addr", addr, "token", "revoke"); code != 0 {
		t.Errorf("revoke: %s", e)
	}
	if code, out, e := cli(t, "--addr", addr, "stop"); code != 0 || !strings.Contains(out, "stopped") {
		t.Errorf("stop: exit %d %q %q", code, out, e)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Error("the server is still running after stop")
	}
}

func TestStopWorksWhileTheTokenIsSet(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	done := startRealServer(t, root, addr, false)
	waitUp(t, "http", addr)
	if code, _, e := cli(t, "--addr", addr, "token", "generate"); code != 0 {
		t.Fatal(e)
	}
	code, out, errOut := cli(t, "--addr", addr, "stop")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "stopped") {
		t.Errorf("stop = %q", out)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Error("the server is still running after stop")
	}
}

func TestCLIOverHTTPS(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	startRealServer(t, root, addr, true)
	waitUpAny(t, addr)

	// Saved setting says HTTPS, so the CLI goes there first.
	code, out, errOut := cli(t, "tls", "status", "--addr", addr)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "HTTPS: on") || !strings.Contains(out, "managed self-signed") {
		t.Errorf("tls status = %q", out)
	}
	code, out, errOut = cli(t, "--addr", addr, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "https://"+addr) {
		t.Errorf("status = %q, want the https address", out)
	}
	// An explicit http:// address still finds the TLS server.
	code, out, errOut = cli(t, "--addr", "http://"+addr, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "https://"+addr) {
		t.Errorf("status over http:// = %q", out)
	}
	// Saved TLS off while the server still runs TLS: the CLI still connects.
	if err := os.WriteFile(filepath.Join(root, "state.json"), []byte(`{"config":{"tlsEnabled":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, e := cli(t, "--addr", addr, "status"); code != 0 || !strings.Contains(out, "https://") {
		t.Errorf("status with stale saved setting: %d %q %q", code, out, e)
	}
}

// waitUpAny waits for a server on addr that speaks HTTPS.
func waitUpAny(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if code, _, _ := cli(t, "--addr", addr, "status"); code == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the HTTPS test server never came up")
}

func TestCLIRefusesACertificateItDoesNotKnow(t *testing.T) {
	root := cliHome(t)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	// A TLS server whose certificate is not in the data folder.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"version":"9.9.9","root":"/impostor"}`))
	}))
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "https://")

	code, out, _ := cli(t, "--addr", "https://"+addr, "status")
	if code == 0 || strings.Contains(out, "impostor") || strings.Contains(out, "9.9.9") {
		t.Errorf("the CLI trusted an unknown certificate: exit %d, %q", code, out)
	}

	// Once that certificate is the one in the data folder, it is accepted.
	if err := os.MkdirAll(filepath.Join(root, "tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeServerCert(t, srv, filepath.Join(root, "tls", "cert.pem"))
	code, out, errOut := cli(t, "--addr", "https://"+addr, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "9.9.9") {
		t.Errorf("status = %q", out)
	}
}

func writeServerCert(t *testing.T, srv *httptest.Server, path string) {
	t.Helper()
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSavedListenMapsWildcardsToLoopback(t *testing.T) {
	root := t.TempDir()
	for listen, want := range map[string]string{
		"0.0.0.0:9055":     "127.0.0.1:9055",
		":9056":            "127.0.0.1:9056",
		"[::]:9057":        "127.0.0.1:9057",
		"127.0.0.1:9060":   "127.0.0.1:9060",
		"192.168.1.5:9058": "",
		"example.com:9059": "",
	} {
		saveListenIn(t, root, listen)
		got, err := savedListen(root)
		if got != want {
			t.Errorf("savedListen(%q) = %q, want %q", listen, got, want)
		}
		if (want == "") != (err != nil) {
			t.Errorf("savedListen(%q) error = %v", listen, err)
		}
		if err != nil && !strings.Contains(err.Error(), "loopback or wildcard") {
			t.Errorf("savedListen(%q) error %q does not explain what to do", listen, err)
		}
	}
}

func TestParseAddrHTTPS(t *testing.T) {
	for in, want := range map[string]string{
		"https://127.0.0.1:9001": "https://127.0.0.1:9001",
		"https://localhost":      "https://localhost:9001",
		"https://[::1]:9443":     "https://[::1]:9443",
	} {
		if got, err := parseAddr(in); err != nil || got != want {
			t.Errorf("parseAddr(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"https://example.com", "https://192.168.1.2:9001", "ftp://127.0.0.1"} {
		if got, err := parseAddr(in); err == nil {
			t.Errorf("parseAddr(%q) = %q; want a refusal", in, got)
		}
	}
}
