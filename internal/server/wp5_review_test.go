package server

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"crypto/tls"

	"droidyard/internal/auth"
)

// Tests for the WP5 review fixes (security review S-x, code review C-x).

const goodNonce = "00112233445566778899aabbccddeeff"

func TestChallengeProvesTheControlKey(t *testing.T) {
	m, _ := newProtected(t)
	key := auth.ReadControlKey(m.root)
	rec := callFrom(t, m, loopbackRemote, http.MethodGet, "/api/auth/challenge?nonce="+goodNonce, "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct{ Proof, Cert, CertProof string }
	decode(t, rec, &got)
	if got.Proof != auth.ChallengeProof(key, goodNonce) || got.Cert != "" || got.CertProof != auth.CertProof(key, goodNonce, "") {
		t.Errorf("challenge reply = %+v", got)
	}
	if got.Proof == auth.ChallengeProof(key, goodNonce+"00") || got.Proof == auth.ChallengeProof(key+"x", goodNonce) {
		t.Error("the proof does not depend on the nonce and the key")
	}
	if strings.Contains(rec.Body.String(), key) {
		t.Error("the reply holds the control key")
	}
	// Independent computation of the documented value.
	if want := hmacHex(key, "droidyard-challenge"+goodNonce); got.Proof != want {
		t.Errorf("proof = %s, want HMAC-SHA256(key, \"droidyard-challenge\"+nonce) = %s", got.Proof, want)
	}
}

func hmacHex(key, msg string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(msg))
	return hex.EncodeToString(h.Sum(nil))
}

func TestChallengeIsLoopbackOnlyAndValidatesTheNonce(t *testing.T) {
	m, _ := newProtected(t)
	path := "/api/auth/challenge?nonce=" + goodNonce
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, path, "", nil), http.StatusNotFound)
	wantStatus(t, callFrom(t, m, "[::1]:40000", http.MethodGet, path, "", nil), http.StatusOK)
	for _, bad := range []string{"", "abc", strings.Repeat("a", minNonceLen-1), strings.Repeat("g", 40), strings.Repeat("a", maxNonceLen+2)} {
		wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodGet, "/api/auth/challenge?nonce="+bad, "", nil), http.StatusBadRequest)
	}
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/challenge?nonce="+goodNonce, "", nil), http.StatusUnauthorized)
}

func TestChallengeIsRateLimited(t *testing.T) {
	m, _ := newProtected(t)
	limited := false
	for i := 0; i < maxChallengesPerSec*3; i++ {
		if callFrom(t, m, loopbackRemote, http.MethodGet, "/api/auth/challenge?nonce="+goodNonce, "", nil).Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("no rate limit on the challenge route")
	}
}

func TestChallengeNamesTheServedCertificateNotTheDiskOne(t *testing.T) {
	m, _ := newProtected(t)
	key := auth.ReadControlKey(m.root)
	m.servedCert.Store("aa11")
	req := httptest.NewRequest(http.MethodGet, "/api/auth/challenge?nonce="+goodNonce, nil)
	req.Host, req.RemoteAddr, req.TLS = testHost, loopbackRemote, &tls.ConnectionState{}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	wantStatus(t, rec, http.StatusOK)
	var got struct{ Cert, CertProof string }
	decode(t, rec, &got)
	if got.Cert != "aa11" || got.CertProof != auth.CertProof(key, goodNonce, "aa11") {
		t.Errorf("reply = %+v", got)
	}
}

// After POST /api/tls/self-signed the running listener still serves the old
// certificate: the status says a restart is needed.
func TestTLSStatusSaysRestartRequiredWhenTheServedCertificateDiffers(t *testing.T) {
	m := newTestManager(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/tls/self-signed", "", nil), http.StatusOK)
	view := m.tlsStatus()
	m.tlsActive.Store(true)
	m.servedCert.Store(view.Cert.SHA256)
	if got := m.tlsStatus(); got.RestartRequired {
		t.Error("restartRequired while the served certificate is the one on disk")
	}
	m.servedCert.Store("0000")
	if got := m.tlsStatus(); !got.RestartRequired {
		t.Error("no restartRequired although the listener serves another certificate")
	}
}

func TestSecurityHeadersReferrerAndHSTS(t *testing.T) {
	m := newTestManager(t)
	rec := callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", nil)
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", rec.Header().Get("Referrer-Policy"))
	}
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS over plain HTTP")
	}
	over := func(host string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Host, req.RemoteAddr, req.TLS = host, loopbackRemote, &tls.ConnectionState{}
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, req)
		return rec.Header().Get("Strict-Transport-Security")
	}
	if over("127.0.0.1:9001") != "" || over("localhost:9001") != "" {
		t.Error("HSTS for a loopback name would force https on every local dev server")
	}
	m.listen = "0.0.0.0:9001"
	m.refreshHosts()
	host, _ := os.Hostname()
	if got := over(host + ":9001"); got != "max-age=31536000" {
		t.Errorf("HSTS over TLS on a network name = %q", got)
	}
}

func TestStatusReportsLockedAndLoginDoesNotCountIt(t *testing.T) {
	m, _ := newProtected(t)
	if err := os.WriteFile(filepath.Join(m.root, auth.FileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	var st struct{ Enabled, Locked bool }
	decode(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/auth/status", "", nil), &st)
	if !st.Enabled || !st.Locked {
		t.Errorf("status = %+v", st)
	}
	for i := 0; i < loginMaxFails*2; i++ {
		rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil)
		wantStatus(t, rec, http.StatusLocked)
		if !strings.Contains(rec.Body.String(), "droidyard token generate") || strings.Contains(rec.Body.String(), "not valid") {
			t.Fatalf("locked login says %s", rec.Body.String())
		}
	}
	// Not counted: after a repair the first wrong token is a plain 401, not a lockout.
	if err := os.Remove(filepath.Join(m.root, auth.FileName)); err != nil {
		t.Fatal(err)
	}
	token := withToken(t, m.root)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)

	// An exposed server without a token is locked too.
	root := t.TempDir()
	withToken(t, root)
	exposed, err := New(Options{Root: root, Listen: "0.0.0.0:9001"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(root, auth.FileName))
	decode(t, callFrom(t, exposed, remoteHost, http.MethodGet, "/api/auth/status", "", nil), &st)
	if !st.Locked {
		t.Errorf("exposed without token: %+v", st)
	}
}

// --- lockout ---

func TestLockoutKeysIPv6ByItsSlash64(t *testing.T) {
	m, token := newProtected(t)
	for i := 0; i < loginMaxFails; i++ {
		ip := fmt.Sprintf("[2001:db8:1:2::%x]:40000", i+1) // five hosts, one /64
		wantStatus(t, callFrom(t, m, ip, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil), http.StatusUnauthorized)
	}
	wantStatus(t, callFrom(t, m, "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:1", http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusTooManyRequests)
	// Another /64 is not affected.
	wantStatus(t, callFrom(t, m, "[2001:db8:1:3::1]:1", http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
}

func TestLockoutTableIsCappedOldestFirst(t *testing.T) {
	m, _ := newProtected(t)
	a := m.authSt
	base := time.Now().Add(-30 * time.Second)
	a.mu.Lock()
	for i := 0; i < maxFailEntry; i++ {
		a.fails[fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&255, i&255)] = &loginFail{count: 1, start: base.Add(time.Duration(i) * time.Millisecond)}
	}
	a.mu.Unlock()
	for i := 0; i < 10; i++ {
		a.beginLogin(fmt.Sprintf("192.0.2.%d", i+1))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.fails) > maxFailEntry {
		t.Fatalf("lockout table has %d entries, cap %d", len(a.fails), maxFailEntry)
	}
	if _, ok := a.fails["10.0.0.0"]; ok {
		t.Error("the oldest entry survived")
	}
	if _, ok := a.fails["192.0.2.10"]; !ok {
		t.Error("the newest entry was dropped")
	}
}

func TestLoopbackLoginsAreNeverLockedOut(t *testing.T) {
	m, token := newProtected(t)
	for i := 0; i < loginMaxFails*3; i++ {
		wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/login", `{"token":"x"}`, nil), http.StatusUnauthorized)
	}
	wantStatus(t, callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
	wantStatus(t, callFrom(t, m, "[::1]:5", http.MethodPost, "/api/auth/login", `{"token":"`+token+`"}`, nil), http.StatusOK)
}

// Parallel guesses must not all pass before the first failure is recorded.
func TestParallelWrongLoginsAreLimitedAtomically(t *testing.T) {
	m, _ := newProtected(t)
	var wg sync.WaitGroup
	var unauthorized, limited atomic.Int32
	start := make(chan struct{})
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"x"}`))
			req.Host, req.RemoteAddr = testHost, remoteHost
			rec := httptest.NewRecorder()
			m.Handler().ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusUnauthorized:
				unauthorized.Add(1)
			case http.StatusTooManyRequests:
				limited.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := unauthorized.Load(); n > loginMaxFails {
		t.Errorf("%d guesses were evaluated, at most %d are allowed a minute", n, loginMaxFails)
	}
}

// --- files ---

func TestCheckUserFileDoesNotBlockOnAFIFO(t *testing.T) {
	m := newTestManager(t)
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Frees a reader that a regression would leave blocked in open().
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	})
	for _, p := range []string{fifo, link} {
		done := make(chan error, 1)
		go func() {
			_, err := m.checkUserFile(p, maxPEMBytes)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "regular file") {
				t.Errorf("%s: err = %v, want a regular file refusal", p, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("checkUserFile(%s) blocked on a FIFO", p)
		}
	}
}

func TestConfigWithAFIFOPathAnswersAtOnce(t *testing.T) {
	m := newTestManager(t)
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	})
	done := make(chan int, 1)
	go func() { done <- call(t, m, http.MethodPost, "/api/config", `{"logPath":"`+fifo+`"}`, nil).Code }()
	select {
	case code := <-done:
		if code != http.StatusBadRequest {
			t.Errorf("status %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("POST /api/config blocked on a FIFO")
	}
	// The config lock is free.
	got := make(chan struct{})
	go func() { m.mu.Lock(); m.mu.Unlock(); close(got) }()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("m.mu is still held")
	}
}

// --- http.Server ---

func TestHTTPServerLimits(t *testing.T) {
	srv := newTestManager(t).newHTTPServer()
	if srv.IdleTimeout != 120*time.Second || srv.MaxHeaderBytes != 16<<10 || srv.ReadHeaderTimeout == 0 {
		t.Errorf("idle %v, max header %d, read header %v", srv.IdleTimeout, srv.MaxHeaderBytes, srv.ReadHeaderTimeout)
	}
	if srv.WriteTimeout != 0 {
		t.Error("a write timeout would cut the /events stream")
	}
}

func TestSlowJSONBodyIsCutOff(t *testing.T) {
	old := jsonReadTimeout
	jsonReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { jsonReadTimeout = old })
	m := newTestManager(t)
	ts := httptest.NewServer(m.Handler())
	t.Cleanup(ts.Close)
	for _, path := range []string{"/api/config", "/api/auth/login"} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(ts.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		// Promises 100 bytes, sends 3, then stalls.
		fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"t", path, strings.TrimPrefix(ts.URL, "http://"))
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		line, err := bufio.NewReader(conn).ReadString('\n')
		conn.Close()
		if err != nil || !strings.Contains(line, "400") {
			t.Errorf("%s: the stalled body got %q, %v; want a prompt 400", path, line, err)
		}
	}
}

// --- event streams ---

// openStream opens GET /events and returns a channel closed when the stream ends.
func openStream(t *testing.T, base string, hdr map[string]string) (<-chan struct{}, func()) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/events", nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("open /events: %v %v", resp, err)
	}
	r := bufio.NewReader(resp.Body)
	if line, err := r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "event: state") {
		t.Fatalf("first line %q, %v", line, err)
	}
	ended := make(chan struct{})
	go func() {
		_, _ = r.WriteTo(discard{})
		close(ended)
	}()
	return ended, func() { resp.Body.Close() }
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func streamEnds(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

func TestEventStreamEndsWithItsSession(t *testing.T) {
	m, token := newProtected(t)
	ts := httptest.NewServer(m.Handler())
	t.Cleanup(ts.Close)
	login := func() string {
		resp, err := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"token":"`+token+`"}`))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("login: %v %v", resp, err)
		}
		for _, c := range resp.Cookies() {
			if c.Name == sessionCookie {
				return c.Name + "=" + c.Value
			}
		}
		t.Fatal("no cookie")
		return ""
	}
	post := func(path, cookie string, extra map[string]string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, nil)
		req.Header.Set("Cookie", cookie)
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s: %v %v", path, resp, err)
		}
		resp.Body.Close()
	}

	// Logout.
	cookie := login()
	ended, closeBody := openStream(t, ts.URL, map[string]string{"Cookie": cookie})
	defer closeBody()
	if streamEnds(ended, 200*time.Millisecond) {
		t.Fatal("the stream ended by itself")
	}
	post("/api/auth/logout", cookie, nil)
	if !streamEnds(ended, 3*time.Second) {
		t.Error("the stream stayed open after logout")
	}

	// Rotation by another credential ends the browser's stream; a stream opened
	// with the control key survives it.
	cookie = login()
	endedSession, closeA := openStream(t, ts.URL, map[string]string{"Cookie": cookie})
	defer closeA()
	endedKey, closeB := openStream(t, ts.URL, bearer(auth.ReadControlKey(m.root)))
	defer closeB()
	post("/api/auth/token", "", bearer(auth.ReadControlKey(m.root)))
	if !streamEnds(endedSession, 3*time.Second) {
		t.Error("the stream stayed open after the token was rotated")
	}
	if streamEnds(endedKey, 300*time.Millisecond) {
		t.Error("a control-key stream was closed by a rotation")
	}
}

func TestEventStreamEndsWhenItsSessionExpires(t *testing.T) {
	old := sseKeepalive
	sseKeepalive = 50 * time.Millisecond
	t.Cleanup(func() { sseKeepalive = old })
	m, token := newProtected(t)
	ts := httptest.NewServer(m.Handler())
	t.Cleanup(ts.Close)
	resp, err := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"token":"`+token+`"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %v %v", resp, err)
	}
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			cookie = c.Name + "=" + c.Value
		}
	}
	ended, closeBody := openStream(t, ts.URL, map[string]string{"Cookie": cookie})
	defer closeBody()
	m.authSt.mu.Lock()
	for id := range m.authSt.sessions {
		m.authSt.sessions[id] = time.Now().Add(-time.Second)
	}
	m.authSt.mu.Unlock()
	if !streamEnds(ended, 3*time.Second) {
		t.Error("the stream stayed open after the session expired")
	}
}

func TestEventStreamWithoutATokenIsNotTiedToASession(t *testing.T) {
	m := newTestManager(t)
	ts := httptest.NewServer(m.Handler())
	t.Cleanup(ts.Close)
	ended, closeBody := openStream(t, ts.URL, nil)
	defer closeBody()
	if streamEnds(ended, 300*time.Millisecond) {
		t.Error("an open server's stream ended")
	}
}

// --- listen host ---

func TestValidHostPortRejectsHostsThatBendLinks(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:9001", ":9001", "0.0.0.0:80", "[::1]:9001", "[::]:9001", "localhost:9001", "mac-mini.local:9001", "a.b.c:1", "10.0.0.5:65535"} {
		if err := validHostPort(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"evil.com@10.0.0.5:9001", "a/b:9001", "host?x:9001", "host#x:9001", "ho st:9001", "-a:9001", "a-:9001", "a..b:9001", "a_b:9001", "host:0", "host:+80", "host:65536", "host", "user:pw@host:80", "%zone:80"} {
		if err := validHostPort(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/config", `{"listen":"a@b:9001"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	if _, err := checkListen("a@b:9001"); err == nil {
		t.Error("checkListen accepted a@b:9001")
	}
}

// --- files and keys ---

func TestRootIsTightenedTo0700(t *testing.T) {
	root := filepath.Join(t.TempDir(), "yard")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Root: root}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(root); fi.Mode().Perm() != 0o700 {
		t.Errorf("root mode %v, want 0700", fi.Mode().Perm())
	}
}

func TestAuthFileReplacedWithTheSameMtimeIsSeen(t *testing.T) {
	m, token := newProtected(t)
	path := filepath.Join(m.root, auth.FileName)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(token)), http.StatusOK)
	fi, _ := os.Stat(path)
	// Another token, same size (a hash is always 64 characters), same mtime.
	other, _ := auth.NewToken()
	tmp := filepath.Join(m.root, "swap")
	if err := auth.Save(m.root, auth.Hash(other)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	nfi, _ := os.Stat(path)
	if !nfi.ModTime().Equal(fi.ModTime()) || nfi.Size() != fi.Size() {
		t.Fatalf("test setup: mtime or size differs")
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(token)), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(other)), http.StatusOK)
}

func TestSetWritesTheFileOutsideTheStateLock(t *testing.T) {
	m := newTestManager(t)
	a := m.authSt
	a.mu.Lock() // a request holding the state lock must not wait for the disk, nor the disk for it
	done := make(chan error, 1)
	go func() { done <- a.set(auth.Hash("dy_x")) }()
	deadline := time.Now().Add(3 * time.Second)
	written := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(m.root, auth.FileName)); err == nil {
			written = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !written {
		t.Error("set did not write auth.json before it took the state lock")
	}
}

func TestControlKeyCallerGetsNoSessionOnTokenGenerate(t *testing.T) {
	m := newTestManager(t)
	key := auth.ReadControlKey(m.root)
	cookies := func(rec *httptest.ResponseRecorder) int {
		n := 0
		for _, c := range rec.Result().Cookies() {
			if c.Name == sessionCookie && c.Value != "" {
				n++
			}
		}
		return n
	}
	rec := callFrom(t, m, loopbackRemote, http.MethodPost, "/api/auth/token", "", bearer(key))
	wantStatus(t, rec, http.StatusOK)
	if cookies(rec) != 0 {
		t.Error("the CLI got a session cookie")
	}
	m.authSt.mu.Lock()
	n := len(m.authSt.sessions)
	m.authSt.mu.Unlock()
	if n != 0 {
		t.Errorf("%d sessions created for the CLI", n)
	}
	// A browser (no control key) still gets one.
	m2 := newTestManager(t)
	rec = callFrom(t, m2, loopbackRemote, http.MethodPost, "/api/auth/token", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if cookies(rec) != 1 {
		t.Error("the browser got no session")
	}
}

// A revoke and a network listen address must not both succeed on the old state.
func TestRevokeAndNetworkListenNeverBothWin(t *testing.T) {
	for i := 0; i < 40; i++ {
		m, token := newProtected(t)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/revoke", "", bearer(token))
		}()
		go func() {
			defer wg.Done()
			callFrom(t, m, remoteHost, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9012"}`, bearer(token))
		}()
		wg.Wait()
		m.mu.Lock()
		saved := m.cfg.Listen
		m.mu.Unlock()
		if m.authSt.current() == "" && saved != "" && listenExposed(saved) {
			t.Fatalf("round %d: the token is gone and the saved listen address %s is on the network", i, saved)
		}
	}
}
