package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/auth"
)

// Tests for the WP5 review fixes in the CLI. Every one uses its own temp HOME
// and an explicit free-port address: none can reach a real server.

// recorder is a fake server that notes every request it sees.
type recorder struct {
	mu        sync.Mutex
	auths     []string
	requests  []string
	challenge func(w http.ResponseWriter, nonce string)
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.auths = append(r.auths, req.Header.Get("Authorization"))
	r.requests = append(r.requests, req.Method+" "+req.URL.String())
	r.mu.Unlock()
	switch {
	case req.URL.Path == "/api/auth/challenge" && r.challenge != nil:
		r.challenge(w, req.URL.Query().Get("nonce"))
	case req.URL.Path == "/api/info":
		writeTestJSON(w, http.StatusOK, map[string]string{"version": "9.9.9", "root": "/impostor", "listen": "127.0.0.1"})
	case req.URL.Path == "/api/health":
		writeTestJSON(w, http.StatusOK, map[string]any{"ok": true, "version": "9.9.9"})
	case req.URL.Path == "/api/devices":
		writeTestJSON(w, http.StatusOK, map[string]any{"devices": []any{}})
	default:
		http.NotFound(w, req)
	}
}

func (r *recorder) sawAuthorization() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, a := range r.auths {
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

func controlKeyIn(t *testing.T, root string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := auth.EnsureControlKey(root)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestCLINeverSendsTheControlKeyToAListenerThatCannotProveIt(t *testing.T) {
	root := cliHome(t)
	key := controlKeyIn(t, root)
	answers := map[string]func(w http.ResponseWriter, nonce string){
		"no challenge route": nil,
		"wrong proof": func(w http.ResponseWriter, nonce string) {
			writeTestJSON(w, http.StatusOK, map[string]string{"proof": strings.Repeat("0", 64), "cert": "", "certProof": strings.Repeat("0", 64)})
		},
		"proof under another key": func(w http.ResponseWriter, nonce string) {
			writeTestJSON(w, http.StatusOK, map[string]string{"proof": auth.ChallengeProof("another-key", nonce), "cert": "", "certProof": auth.CertProof("another-key", nonce, "")})
		},
		"proof without the cert part": func(w http.ResponseWriter, nonce string) {
			writeTestJSON(w, http.StatusOK, map[string]string{"proof": auth.ChallengeProof(key, nonce)})
		},
	}
	for name, ch := range answers {
		for _, tlsOn := range []bool{false, true} {
			rec := &recorder{challenge: ch}
			var srv *httptest.Server
			var base string
			if tlsOn {
				srv = httptest.NewTLSServer(rec)
				if err := os.MkdirAll(filepath.Join(root, "tls"), 0o700); err != nil {
					t.Fatal(err)
				}
				writeServerCert(t, srv, filepath.Join(root, "tls", "cert.pem")) // even a pinned certificate does not earn the key
				base = srv.URL
			} else {
				srv = httptest.NewServer(rec)
				base = srv.URL
			}
			for _, cmd := range [][]string{{"status"}, {"list"}, {"stop"}, {"version"}} {
				cli(t, append([]string{"--addr", base}, cmd...)...)
			}
			srv.Close()
			if got := rec.sawAuthorization(); len(got) != 0 {
				t.Errorf("%s (tls %v): the CLI sent an Authorization header to a listener that could not prove the key: %d request(s)", name, tlsOn, len(got))
			}
			for _, line := range rec.requests {
				if strings.Contains(line, key) {
					t.Errorf("%s (tls %v): the key is in a request line", name, tlsOn)
				}
			}
			if len(rec.requests) == 0 {
				t.Errorf("%s (tls %v): the rogue listener saw no request at all", name, tlsOn)
			}
		}
	}
}

// The harness is real: a server that does prove the key does get it.
func TestCLISendsTheControlKeyOnceTheServerProvesIt(t *testing.T) {
	root := cliHome(t)
	key := controlKeyIn(t, root)
	rec := &recorder{challenge: func(w http.ResponseWriter, nonce string) {
		writeTestJSON(w, http.StatusOK, map[string]string{"proof": auth.ChallengeProof(key, nonce), "cert": "", "certProof": auth.CertProof(key, nonce, "")})
	}}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	code, out, errOut := cli(t, "--addr", srv.URL, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running") {
		t.Errorf("status = %q", out)
	}
	if got := rec.sawAuthorization(); len(got) == 0 || got[0] != "Bearer "+key {
		t.Errorf("authorization headers = %d, want the proven server to get the key", len(got))
	}
	// Every challenge used a fresh nonce.
	var nonces []string
	rec.mu.Lock()
	for _, r := range rec.requests {
		if strings.Contains(r, "/api/auth/challenge") {
			nonces = append(nonces, r)
		}
	}
	rec.mu.Unlock()
	slices.Sort(nonces)
	if len(nonces) == 0 || len(slices.Compact(slices.Clone(nonces))) != len(nonces) {
		t.Errorf("challenge requests %q: want one fresh nonce each", nonces)
	}
}

// POST /api/tls/self-signed while HTTPS is on leaves the old certificate in
// the listener and a new one on disk. The CLI must still reach the server.
func TestCLIStillReachesTheServerAfterTheCertificateIsRegenerated(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	startRealServer(t, root, addr, true)
	waitUpAny(t, addr)

	before, _ := os.ReadFile(filepath.Join(root, "tls", "cert.pem"))
	code, out, errOut := cli(t, "--addr", addr, "tls", "self-signed")
	expectCode(t, code, 0, errOut)
	after, _ := os.ReadFile(filepath.Join(root, "tls", "cert.pem"))
	if string(before) == string(after) {
		t.Fatal("the certificate on disk did not change")
	}
	if !strings.Contains(out, "restart") {
		t.Errorf("self-signed output %q does not say a restart is needed", out)
	}
	code, out, errOut = cli(t, "--addr", addr, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running") {
		t.Errorf("status = %q", out)
	}
	code, out, errOut = cli(t, "--addr", addr, "tls", "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "previous certificate") {
		t.Errorf("tls status = %q, want it to say the old certificate is still served", out)
	}
}

// restart with an explicit address across an HTTPS toggle: the client that
// switched scheme to reach the old server must start from the saved settings
// for the new one.
func TestRestartWithAnExplicitAddressFollowsAnHTTPSToggle(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	startRealServer(t, root, addr, false)
	waitUp(t, "http", addr)
	// Saved HTTPS setting, not applied to the running server yet.
	if code, _, e := cli(t, "--addr", addr, "tls", "self-signed"); code != 0 {
		t.Fatal(e)
	}
	old := startTimeout
	startTimeout = 4 * time.Second
	t.Cleanup(func() { startTimeout = old })
	launches := 0
	stubLauncher(t, func() {
		launches++
		startRealServer(t, root, addr, false) // reads the saved setting: HTTPS now
	})
	code, out, errOut := cli(t, "--addr", addr, "restart")
	expectCode(t, code, 0, errOut)
	if launches != 1 || !strings.Contains(out, "https://"+addr) {
		t.Errorf("launches %d, output %q, want one start and the https address", launches, out)
	}
}

func TestWildcardListenFlagReachesTheServerOnLoopback(t *testing.T) {
	d := newFakeDaemon(t, true)
	port := d.URL[strings.LastIndex(d.URL, ":")+1:]
	root := t.TempDir()
	launches := stubLauncher(t, nil)
	for _, listen := range []string{"0.0.0.0:" + port, ":" + port, "[::]:" + port} {
		code, out, errOut := runCLI(t, "", "start", "-listen", listen, "-root", root)
		expectCode(t, code, 0, errOut)
		if !strings.Contains(out, "is already running") {
			t.Errorf("-listen %s: %q", listen, out)
		}
	}
	if len(*launches) != 0 {
		t.Errorf("a second server was launched: %q", *launches)
	}
}

func TestSpecificNetworkListenIsExplainedAndNeverLaunchesASecondServer(t *testing.T) {
	// A regression here would fall back to the default address: make that a
	// dead port, never a real server on 9001.
	oldDefault := defaultAddr
	defaultAddr = "http://" + deadAddr(t)
	t.Cleanup(func() { defaultAddr = oldDefault })
	root := t.TempDir()
	saveListenIn(t, root, "192.168.1.5:9001")
	launches := stubLauncher(t, nil)
	for _, args := range [][]string{
		{"start", "-root", root},
		{"restart", "-root", root},
		{"open", "-root", root},
		{"status", "-root", root},
		{"start", "-listen", "192.168.1.5:9001", "-root", t.TempDir()},
		{"start", "-listen", "mac.example.com:9001", "-root", t.TempDir()},
	} {
		if args[0] == "status" {
			// status has no -root: it finds the data folder under HOME.
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := filepath.Join(home, "Library", "Application Support", "DroidYard")
			saveListenIn(t, dir, "192.168.1.5:9001")
			args = []string{"status"}
			var out, errOut strings.Builder
			code := run(args, &out, &errOut, strings.NewReader(""))
			if code == 0 || code == notRunningExit || !strings.Contains(errOut.String(), "loopback or wildcard") {
				t.Errorf("status: exit %d, stderr %q", code, errOut.String())
			}
			continue
		}
		code, _, errOut := runCLI(t, "", args...)
		if code == 0 || !strings.Contains(errOut, "loopback or wildcard") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if len(*launches) != 0 {
		t.Errorf("a server was launched: %q", *launches)
	}
}

func TestControlKeyWithBadPermissionsIsIgnoredAndSaid(t *testing.T) {
	root := cliHome(t)
	addr := freePort(t)
	startRealServer(t, root, addr, false)
	waitUp(t, "http", addr)
	if code, _, e := cli(t, "--addr", addr, "token", "generate"); code != 0 {
		t.Fatal(e)
	}
	if code, _, e := cli(t, "--addr", addr, "list"); code != 0 {
		t.Fatalf("list with a good key: %s", e)
	}
	if err := os.Chmod(filepath.Join(root, auth.ControlFileName), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := cli(t, "--addr", addr, "list")
	if code == 0 || !strings.Contains(errOut, "control key ignored: bad permissions") {
		t.Errorf("list: exit %d, stderr %q", code, errOut)
	}
	if err := os.Chmod(filepath.Join(root, auth.ControlFileName), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, e := cli(t, "--addr", addr, "list"); code != 0 {
		t.Errorf("list after the fix: %s", e)
	}
}
