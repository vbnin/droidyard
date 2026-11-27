package server

import (
	"crypto/tls"
	"fmt"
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

const (
	remoteHost     = "192.0.2.10:40000" // a documentation address: never loopback
	loopbackRemote = "127.0.0.1:40000"
)

// callFrom is call with a chosen peer address and extra headers.
func callFrom(t *testing.T, m *Manager, remote, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = testHost
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	return rec
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// newProtected returns a manager with a dashboard token and that token.
func newProtected(t *testing.T) (*Manager, string) {
	t.Helper()
	m := newTestManager(t)
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct{ Token string }
	decode(t, rec, &out)
	if !strings.HasPrefix(out.Token, "dy_") {
		t.Fatalf("token %q", out.Token)
	}
	return m, out.Token
}

func TestTokenGenerateRotateRevoke(t *testing.T) {
	m := newTestManager(t)

	// No token yet: open, as before.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusOK)

	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the token response may be cached")
	}
	var first struct{ Token string }
	decode(t, rec, &first)

	// Only the hash is stored, in a 0600 file.
	raw, err := os.ReadFile(filepath.Join(m.root, auth.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), first.Token) || !strings.Contains(string(raw), auth.Hash(first.Token)) {
		t.Errorf("auth.json holds the token or lacks its hash: %q", raw)
	}
	if fi, _ := os.Stat(filepath.Join(m.root, auth.FileName)); fi.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v", fi.Mode().Perm())
	}

	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(first.Token)), http.StatusOK)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(first.Token+"x")), http.StatusUnauthorized)

	// Rotate: the old token and its sessions stop working.
	cookie := loginCookie(t, m, first.Token)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", map[string]string{"Cookie": cookie}), http.StatusOK)
	rec = callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", bearer(first.Token))
	wantStatus(t, rec, http.StatusOK)
	var second struct{ Token string }
	decode(t, rec, &second)
	if second.Token == first.Token {
		t.Fatal("rotate returned the same token")
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(first.Token)), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", map[string]string{"Cookie": cookie}), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(second.Token)), http.StatusOK)

	// Revoke: open again.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/revoke", "", bearer(second.Token)), http.StatusOK)
	if _, err := os.Stat(filepath.Join(m.root, auth.FileName)); !os.IsNotExist(err) {
		t.Errorf("auth.json still there: %v", err)
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusOK)
}

// loginCookie signs in and returns the Cookie header value.
func loginCookie(t *testing.T, m *Manager, token string) string {
	t.Helper()
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("login set no session cookie")
	return ""
}

// routeRequest turns a mux pattern into the method and path to request.
func routeRequest(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, strings.TrimSuffix(path, "{$}")
}

func TestEveryRouteNeedsAuthExceptTheExemptOnes(t *testing.T) {
	m, token := newProtected(t)
	wantExempt := map[string]bool{
		"GET /{$}":                true,
		"GET /api/health":         true,
		"GET /api/auth/status":    true,
		"GET /api/auth/challenge": true,
		"POST /api/auth/login":    true,
	}
	routes := m.routeList()
	if len(routes) < 30 {
		t.Fatalf("route list has only %d routes", len(routes))
	}
	for i, rt := range routes {
		method, path := routeRequest(rt.pattern)
		if exempt := authExempt(method, path); exempt != wantExempt[rt.pattern] {
			t.Errorf("%s: exempt = %v, want %v", rt.pattern, exempt, wantExempt[rt.pattern])
		}
		// Each route has its own peer: the agent routes count wrong tokens per
		// address, and the walk must not lock out the next route.
		peer := fmt.Sprintf("198.51.100.%d:40000", i+1)
		rec := callFrom(t, m, peer, method, path, "", nil)
		if wantExempt[rt.pattern] {
			if rec.Code == http.StatusUnauthorized && rt.pattern != "POST /api/auth/login" {
				t.Errorf("%s: exempt route answered 401", rt.pattern)
			}
			continue
		}
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without credentials: got %d, want 401", rt.pattern, rec.Code)
		}
		// A wrong Bearer and a made-up session are refused too.
		rec = callFrom(t, m, peer, method, path, "", map[string]string{"Authorization": "Bearer nope", "Cookie": sessionCookie + "=nope"})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with bad credentials: got %d, want 401", rt.pattern, rec.Code)
		}
	}
	// Unknown paths and methods are also behind the guard.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/nothing", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodDelete, "/api/info", "", nil), http.StatusUnauthorized)
	_ = token
}

func TestBearerAndSessionOpenProtectedRoutes(t *testing.T) {
	m, token := newProtected(t)
	cookie := loginCookie(t, m, token)
	for _, p := range []string{"/api/info", "/api/config", "/api/devices", "/api/readme", "/api/tls"} {
		wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, p, "", bearer(token)), http.StatusOK)
		wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, p, "", map[string]string{"Cookie": cookie}), http.StatusOK)
	}
	// The event stream is protected too.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/events", "", nil), http.StatusUnauthorized)
}

func TestExemptRoutes(t *testing.T) {
	m, _ := newProtected(t)
	rec := callFrom(t, m, remoteHost, http.MethodGet, "/", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "<html") {
		t.Error("the page shell did not load")
	}
	rec = callFrom(t, m, remoteHost, http.MethodGet, "/api/health", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var h struct {
		OK      bool
		Version string
	}
	decode(t, rec, &h)
	if !h.OK || h.Version == "" {
		t.Errorf("health = %+v", h)
	}
	rec = callFrom(t, m, remoteHost, http.MethodGet, "/api/auth/status", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var st struct {
		Enabled, Authenticated, Exposed, TLS bool
	}
	decode(t, rec, &st)
	if !st.Enabled || st.Authenticated || st.Exposed || st.TLS {
		t.Errorf("status = %+v", st)
	}
}

func TestAuthStatusFollowsCredentials(t *testing.T) {
	m := newTestManager(t)
	var st struct{ Enabled, Authenticated bool }
	decode(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/auth/status", "", nil), &st)
	if st.Enabled || !st.Authenticated {
		t.Errorf("no token: %+v", st)
	}
	m, token := newProtected(t)
	decode(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/auth/status", "", bearer(token)), &st)
	if !st.Enabled || !st.Authenticated {
		t.Errorf("with token: %+v", st)
	}
}

func TestSessionCookieFlags(t *testing.T) {
	m, token := newProtected(t)
	find := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, c := range rec.Result().Cookies() {
			if c.Name == sessionCookie {
				return c
			}
		}
		t.Fatal("no session cookie")
		return nil
	}
	c := find(callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil))
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure {
		t.Errorf("plain cookie: %+v", c)
	}
	if c.MaxAge != 7*24*3600 || len(c.Value) != 43 {
		t.Errorf("cookie lifetime or id: MaxAge %d, value length %d", c.MaxAge, len(c.Value))
	}

	// Over TLS the cookie is Secure.
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"`+token+`"}`))
	req.Host, req.RemoteAddr = testHost, remoteHost
	req.TLS = &tls.ConnectionState{}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	wantStatus(t, rec, http.StatusOK)
	if c := find(rec); !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("TLS cookie: %+v", c)
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	m, token := newProtected(t)
	cookie := loginCookie(t, m, token)
	hdr := map[string]string{"Cookie": cookie}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/logout", "", hdr), http.StatusOK)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", hdr), http.StatusUnauthorized)
}

func TestSessionExpires(t *testing.T) {
	m, token := newProtected(t)
	cookie := loginCookie(t, m, token)
	m.authSt.mu.Lock()
	for id := range m.authSt.sessions {
		m.authSt.sessions[id] = time.Now().Add(-time.Second)
	}
	m.authSt.mu.Unlock()
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", map[string]string{"Cookie": cookie}), http.StatusUnauthorized)
}

func TestLoginLockout(t *testing.T) {
	m, token := newProtected(t)
	bad := `{"token":"dy_wrong"}`
	for i := 0; i < loginMaxFails; i++ {
		rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", bad, nil)
		wantStatus(t, rec, http.StatusUnauthorized)
	}
	// Locked: even the right token is refused, with a wait time.
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil)
	wantStatus(t, rec, http.StatusTooManyRequests)
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After header")
	}
	// Another address is not affected.
	wantStatus(t, callFrom(t, m, "192.0.2.99:1", http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
	// When the lockout ends the right token works again.
	m.authSt.mu.Lock()
	m.authSt.fails["192.0.2.10"].until = time.Now().Add(-time.Second)
	m.authSt.mu.Unlock()
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
}

func TestLoginFailuresOutsideTheWindowDoNotAdd(t *testing.T) {
	m, token := newProtected(t)
	for i := 0; i < loginMaxFails-1; i++ {
		wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil), http.StatusUnauthorized)
	}
	m.authSt.mu.Lock()
	m.authSt.fails["192.0.2.10"].start = time.Now().Add(-2 * loginWindow)
	m.authSt.mu.Unlock()
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
}

func TestLoginBodyIsCapped(t *testing.T) {
	m, _ := newProtected(t)
	big := `{"token":"` + strings.Repeat("a", maxLoginBody) + `"}`
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", big, nil), http.StatusBadRequest)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `not json`, nil), http.StatusBadRequest)
}

func TestLoginKeepsTheOriginGuard(t *testing.T) {
	m, token := newProtected(t)
	hdr := map[string]string{"Origin": "http://evil.example"}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, hdr), http.StatusForbidden)
	cookie := loginCookie(t, m, token)
	// A cross-site POST that carries the session cookie is refused.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", map[string]string{"Cookie": cookie, "Origin": "http://evil.example"}), http.StatusForbidden)
}

func TestControlKeyOnlyFromLoopback(t *testing.T) {
	m, _ := newProtected(t)
	key := auth.ReadControlKey(m.root)
	if key == "" {
		t.Fatal("no control key in the root")
	}
	if fi, _ := os.Stat(filepath.Join(m.root, auth.ControlFileName)); fi.Mode().Perm() != 0o600 {
		t.Errorf("control.key mode %v", fi.Mode().Perm())
	}
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodGet, "/api/info", "", bearer(key)), http.StatusOK)
	wantStatus(t, callFrom(t, m, "[::1]:40000", http.MethodGet, "/api/info", "", bearer(key)), http.StatusOK)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(key)), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodGet, "/api/info", "", bearer(key+"x")), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	// The key is not a login token.
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/login", `{"token":"`+key+`"}`, nil), http.StatusUnauthorized)
}

func TestControlKeyFileIsRewrittenWhenMissing(t *testing.T) {
	m, _ := newProtected(t)
	key := auth.ReadControlKey(m.root)
	if err := os.Remove(filepath.Join(m.root, auth.ControlFileName)); err != nil {
		t.Fatal(err)
	}
	// A request from a loopback peer with no credentials brings the file back.
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	if got := auth.ReadControlKey(m.root); got != key {
		t.Errorf("control key after rewrite = %q, want the running key", got)
	}
}

func TestControlKeyIsStableAcrossStarts(t *testing.T) {
	root := t.TempDir()
	a, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if a.authSt.controlKey == "" || a.authSt.controlKey != b.authSt.controlKey {
		t.Error("a second manager on the same root replaced the control key")
	}
}

// withToken writes a token hash into root and returns the token.
func withToken(t *testing.T, root string) string {
	t.Helper()
	token, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Save(root, auth.Hash(token)); err != nil {
		t.Fatal(err)
	}
	return token
}

func TestNetworkListenNeedsAToken(t *testing.T) {
	root := t.TempDir()
	if _, err := New(Options{Root: root, Listen: "0.0.0.0:9001"}); err == nil || !strings.Contains(err.Error(), "access token") {
		t.Fatalf("no token: err = %v", err)
	}
	token := withToken(t, root)
	m, err := New(Options{Root: root, Listen: "0.0.0.0:9001"})
	if err != nil {
		t.Fatalf("with a token: %v", err)
	}
	if m.listen != "0.0.0.0:9001" {
		t.Errorf("listen = %q", m.listen)
	}
	// A saved network address is used only with a token.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9055"}`, bearer(token)), http.StatusOK)
	saved, err := New(Options{Root: root})
	if err != nil || saved.listen != "0.0.0.0:9055" {
		t.Fatalf("saved listen: %v, %v", saved, err)
	}
	if err := auth.Remove(root); err != nil {
		t.Fatal(err)
	}
	noToken, err := New(Options{Root: root})
	if err != nil || noToken.listen != defaultListen {
		t.Fatalf("saved listen without a token must be ignored: %v, %v", noToken, err)
	}
}

func TestConfigNetworkListenNeedsAToken(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9001"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "Network access needs an access token. Create one first.") {
		t.Errorf("message: %s", rec.Body.String())
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/auth/token", "", nil), http.StatusOK)
	m.authSt.mu.Lock()
	m.authSt.sessions = map[string]time.Time{} // forget the cookie-less session
	m.authSt.mu.Unlock()
	token := withToken(t, m.root)
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9001"}`, bearer(token)), http.StatusOK)
	if m.cfg.Listen != "0.0.0.0:9001" {
		t.Errorf("listen = %q", m.cfg.Listen)
	}
}

func TestRevokeRefusedWhileNetworkAccessIsOn(t *testing.T) {
	root := t.TempDir()
	token := withToken(t, root)
	// Active listen is a network address.
	m, err := New(Options{Root: root, Listen: "0.0.0.0:9001"})
	if err != nil {
		t.Fatal(err)
	}
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/revoke", "", bearer(token))
	wantStatus(t, rec, http.StatusConflict)
	if _, err := os.Stat(filepath.Join(root, auth.FileName)); err != nil {
		t.Errorf("auth.json went away: %v", err)
	}

	// Active listen is loopback but the saved one is not: still refused.
	root2 := t.TempDir()
	token2 := withToken(t, root2)
	m2, err := New(Options{Root: root2})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, callFrom(t, m2, remoteHost, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9001"}`, bearer(token2)), http.StatusOK)
	wantStatus(t, callFrom(t, m2, remoteHost, http.MethodPost, "/api/auth/revoke", "", bearer(token2)), http.StatusConflict)
	// Back to loopback, saved and active: allowed.
	wantStatus(t, callFrom(t, m2, remoteHost, http.MethodPost, "/api/config", `{"listen":"127.0.0.1:9001"}`, bearer(token2)), http.StatusOK)
	wantStatus(t, callFrom(t, m2, remoteHost, http.MethodPost, "/api/auth/revoke", "", bearer(token2)), http.StatusOK)
}

func TestExposedServerWithoutAuthFileStaysClosed(t *testing.T) {
	root := t.TempDir()
	withToken(t, root)
	m, err := New(Options{Root: root, Listen: "0.0.0.0:9001"})
	if err != nil {
		t.Fatal(err)
	}
	// Someone deletes auth.json under a running, exposed server.
	if err := auth.Remove(root); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/server/stop", "", nil), http.StatusUnauthorized)
	// The local CLI can still repair it.
	key := auth.ReadControlKey(root)
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/token", "", bearer(key)), http.StatusOK)
}

func TestDamagedAuthFileLocksTheServer(t *testing.T) {
	m, token := newProtected(t)
	if err := os.WriteFile(filepath.Join(m.root, auth.FileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Force a re-read: the mtime of the new file may equal the old one.
	m.authSt.mu.Lock()
	m.authSt.loaded = false
	m.authSt.mu.Unlock()
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(token)), http.StatusUnauthorized)
}

func TestHostRuleWithNetworkListen(t *testing.T) {
	root := t.TempDir()
	withToken(t, root)
	exposed, err := New(Options{Root: root, Listen: "0.0.0.0:9001"})
	if err != nil {
		t.Fatal(err)
	}
	specific, err := New(Options{Root: root, Listen: "10.1.2.3:9001"})
	if err != nil {
		t.Fatal(err)
	}
	loopback := newTestManager(t)

	host, _ := os.Hostname()
	short, _, _ := strings.Cut(host, ".")
	var ifaceIP string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
				ifaceIP = n.IP.String()
				break
			}
		}
	}

	type tc struct {
		m    *Manager
		host string
		want bool
	}
	cases := []tc{
		// Loopback names are always accepted.
		{exposed, "localhost:9001", true},
		{exposed, "127.0.0.1:9001", true},
		{exposed, "[::1]:9001", true},
		{loopback, "127.0.0.1:9001", true},
		// Names an attacker controls are refused, however the server listens.
		{exposed, "evil.example:9001", false},
		{exposed, "evil.example", false},
		{exposed, "localhost.evil.example:9001", false},
		{exposed, short + ".evil.example", false},
		{exposed, "192.0.2.77:9001", false}, // not an address of this Mac
		{exposed, "", false},
		{exposed, "0.0.0.0:9001", false},
		// This Mac's hostname, in any case.
		{exposed, strings.ToUpper(host) + ":9001", true},
		{exposed, short, true},
		{exposed, short + ".local:9001", true},
		// The configured host, when it is not a wildcard.
		{specific, "10.1.2.3:9001", true},
		{specific, "10.1.2.4:9001", false},
		// A loopback listen accepts no network name, not even this Mac's own.
		{loopback, host + ":9001", false},
		{loopback, short, false},
		{loopback, "10.1.2.3", false},
		{loopback, "evil.example", false},
	}
	if ifaceIP != "" {
		cases = append(cases,
			tc{exposed, ifaceIP + ":9001", true},
			tc{exposed, ifaceIP, true},
			tc{loopback, ifaceIP + ":9001", false},
		)
	}
	for _, c := range cases {
		if got := c.m.hostAllowed(c.host); got != c.want {
			t.Errorf("listen %q, Host %q: allowed = %v, want %v", c.m.listen, c.host, got, c.want)
		}
	}

	// Through the guard: the 403 keeps its message.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Host = "evil.example:9001"
	rec := httptest.NewRecorder()
	exposed.Handler().ServeHTTP(rec, req)
	wantStatus(t, rec, http.StatusForbidden)
}

func TestHostListRefreshesOnAMiss(t *testing.T) {
	root := t.TempDir()
	withToken(t, root)
	m, err := New(Options{Root: root, Listen: "10.1.2.3:9001"})
	if err != nil {
		t.Fatal(err)
	}
	m.refreshHosts()
	// Pretend the list is old and the listen host was never in it.
	m.hosts.mu.Lock()
	delete(m.hosts.names, "10.1.2.3")
	m.hosts.built = time.Now().Add(-time.Hour)
	m.hosts.mu.Unlock()
	if !m.hostAllowed("10.1.2.3") {
		t.Error("a stale list was not rebuilt on a miss")
	}
	// A fresh list is not rebuilt for an unknown name.
	m.hosts.mu.Lock()
	m.hosts.built = time.Now()
	m.hosts.mu.Unlock()
	if m.hostAllowed("evil.example") {
		t.Error("an unknown name was allowed")
	}
}

func TestListenExposed(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:9001": false,
		"localhost:9001": false,
		"[::1]:9001":     false,
		"0.0.0.0:9001":   true,
		":9001":          true,
		"[::]:9001":      true,
		"10.0.0.5:9001":  true,
		"example.com:80": true,
		"garbage":        true,
		"":               true,
	} {
		if got := listenExposed(addr); got != want {
			t.Errorf("listenExposed(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	m := newTestManager(t)
	rec := callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil)
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers: %v", rec.Header())
	}
}

// A token file that is removed and then put back with its old modification
// time (a move or a restore from backup) must count again at once.
func TestAuthFileRestoredWithAnOldMtimeIsSeen(t *testing.T) {
	m, token := newProtected(t)
	path := filepath.Join(m.root, auth.FileName)
	aside := filepath.Join(t.TempDir(), "auth.json")
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusOK) // loopback listen: no token, no login
	if err := os.Rename(aside, path); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(token)), http.StatusOK)
}
