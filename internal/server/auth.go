package server

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"droidyard"
	"droidyard/internal/auth"
)

// Dashboard access token.
//
// Without a token the server behaves as before: loopback only, no login. With
// one, every route except the exempt ones (see authExempt) needs a credential:
// a session cookie from POST /api/auth/login, the token as a Bearer header, or
// the local control key (loopback peers only). Only the token's SHA-256 hash is
// stored, in auth.json. The rules are in docs/dev/notes/auth-and-tls.md.

const (
	sessionCookie = "droidyard_session"
	sessionTTL    = 7 * 24 * time.Hour
	maxSessions   = 100
	loginMaxFails = 5
	loginWindow   = time.Minute
	loginLockout  = time.Minute
	maxLoginBody  = 4096
	// maxFailEntry caps the lockout table. Past it the oldest entry goes.
	maxFailEntry = 4096
	// maxChallengesPerSec is the light rate limit of GET /api/auth/challenge.
	maxChallengesPerSec = 50
	minNonceLen         = 32 // hex characters (16 bytes)
	maxNonceLen         = 128
)

// jsonReadTimeout is how long a handler that reads a JSON body waits for the
// whole body. A client that stalls is cut off. Tests shorten it.
var jsonReadTimeout = 10 * time.Second

// limitRead sets the read deadline for a request body (S-L1). It does not
// touch the write side, so it is safe on a plain handler. Event streams never
// call it.
func limitRead(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(jsonReadTimeout))
}

// fileSig identifies one version of auth.json. Size and inode are compared as
// well as the modification time, so a file replaced by another with the same
// mtime is still noticed.
type fileSig struct {
	mtime time.Time
	size  int64
	ino   uint64
}

func sigOf(fi os.FileInfo) fileSig {
	sig := fileSig{mtime: fi.ModTime(), size: fi.Size()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		sig.ino = uint64(st.Ino)
	}
	return sig
}

func (a fileSig) equal(b fileSig) bool {
	return a.mtime.Equal(b.mtime) && a.size == b.size && a.ino == b.ino
}

type loginFail struct {
	count int
	start time.Time // first failure of the current window
	until time.Time // lockout end; zero when not locked
}

// authState is the token hash, the browser sessions and the login lockouts.
// The hash is re-read from auth.json when its mtime, size or inode changes, so
// a token made or removed by the CLI while the server runs takes effect at once.
type authState struct {
	dir        string
	controlKey string

	// writeMu serializes writes of auth.json, so the file is written and
	// synced outside mu and requests are not held up by the disk.
	writeMu sync.Mutex

	mu       sync.Mutex
	hash     string
	sig      fileSig
	loaded   bool
	sessions map[string]time.Time
	watchers map[string]map[chan struct{}]struct{} // closed when the session ends
	fails    map[string]*loginFail

	chMu     sync.Mutex // rate limit of the challenge route
	chWindow time.Time
	chCount  int
}

func newAuthState(dir, controlKey string) *authState {
	return &authState{
		dir:        dir,
		controlKey: controlKey,
		sessions:   map[string]time.Time{},
		watchers:   map[string]map[chan struct{}]struct{}{},
		fails:      map[string]*loginFail{},
	}
}

// current returns the stored token hash: "" when no token is set, auth.Locked
// when auth.json is damaged. A changed hash ends every session.
func (a *authState) current() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshLocked()
}

func (a *authState) refreshLocked() string {
	fi, err := os.Stat(filepath.Join(a.dir, auth.FileName))
	hash := ""
	switch {
	case err == nil:
		if a.loaded && sigOf(fi).equal(a.sig) {
			return a.hash
		}
		loaded, lerr := auth.Load(a.dir)
		if lerr != nil {
			loaded = auth.Locked // a damaged file closes the dashboard
		}
		hash, a.sig = loaded, sigOf(fi)
	case errors.Is(err, os.ErrNotExist):
		a.sig = fileSig{} // so a file put back later, even with an old mtime, is read
	default:
		a.sig = fileSig{}
		hash = auth.Locked // cannot tell: fail closed
	}
	a.loaded = true
	if hash != a.hash {
		a.hash = hash
		a.dropAllSessionsLocked()
	}
	return a.hash
}

// dropSessionLocked ends one session and closes the event streams bound to it.
func (a *authState) dropSessionLocked(id string) {
	delete(a.sessions, id)
	for ch := range a.watchers[id] {
		close(ch)
	}
	delete(a.watchers, id)
}

// dropAllSessionsLocked ends every session and every stream bound to one.
func (a *authState) dropAllSessionsLocked() {
	for id := range a.watchers {
		for ch := range a.watchers[id] {
			close(ch)
		}
	}
	a.watchers = map[string]map[chan struct{}]struct{}{}
	a.sessions = map[string]time.Time{}
}

// watch returns a channel that closes when session id ends (logout, rotation,
// revoke, expiry, or an auth.json change). It is already closed when the
// session is not live. Call cancel when the stream ends.
func (a *authState) watch(id string) (ended <-chan struct{}, cancel func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	exp, ok := a.sessions[id]
	if !ok || time.Now().After(exp) {
		close(ch)
		return ch, func() {}
	}
	set := a.watchers[id]
	if set == nil {
		set = map[chan struct{}]struct{}{}
		a.watchers[id] = set
	}
	set[ch] = struct{}{}
	return ch, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if set := a.watchers[id]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(a.watchers, id)
			}
		}
	}
}

// set stores a new hash, or removes the token when hash is "", and ends every
// session. The file is written outside mu (writeMu serializes writers).
func (a *authState) set(hash string) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	var err error
	if hash == "" {
		err = auth.Remove(a.dir)
	} else {
		err = auth.Save(a.dir, hash)
	}
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loaded = false
	a.hash = ""
	a.dropAllSessionsLocked()
	a.refreshLocked()
	return nil
}

func (a *authState) newSession() (string, error) {
	id, err := auth.NewSessionID()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, exp := range a.sessions {
		if now.After(exp) {
			a.dropSessionLocked(k)
		}
	}
	for len(a.sessions) >= maxSessions {
		var oldest string
		for k, exp := range a.sessions {
			if oldest == "" || exp.Before(a.sessions[oldest]) {
				oldest = k
			}
		}
		a.dropSessionLocked(oldest)
	}
	a.sessions[id] = now.Add(sessionTTL)
	return id, nil
}

func (a *authState) validSession(id string) bool {
	if id == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[id]
	if ok && time.Now().After(exp) {
		a.dropSessionLocked(id)
		return false
	}
	return ok
}

func (a *authState) endSession(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dropSessionLocked(id)
}

// failKey is the lockout key for a client address: the address itself for
// IPv4, the /64 network for IPv6 (one host owns a whole /64, so per-address
// counting would be no limit at all).
func failKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// beginLogin checks the lockout for ip and counts this attempt in one step, so
// parallel guesses cannot all slip through before a failure is recorded. It
// returns false and the wait when ip is locked out. A good login calls
// clearLogin. Loopback peers are never counted: the token is 256 bits, and
// locking the owner out of their own machine is worse than the risk (S-L3).
func (a *authState) beginLogin(ip string) (time.Duration, bool) {
	if parsed := net.ParseIP(ip); parsed != nil && parsed.IsLoopback() {
		return 0, true
	}
	key := failKey(ip)
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	f := a.fails[key]
	if f != nil && now.Before(f.until) {
		return f.until.Sub(now), false
	}
	if f == nil {
		a.makeRoomLocked(now)
		f = &loginFail{start: now}
		a.fails[key] = f
	}
	if f.count == 0 || now.Sub(f.start) > loginWindow {
		f.count, f.start = 0, now
	}
	if f.count++; f.count >= loginMaxFails {
		f.count = 0
		f.until = now.Add(loginLockout)
	}
	return 0, true
}

// clearLogin forgets the failures of ip after a good login.
func (a *authState) clearLogin(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.fails, failKey(ip))
}

// makeRoomLocked keeps the lockout table under maxFailEntry: expired entries
// go first, then the oldest.
func (a *authState) makeRoomLocked(now time.Time) {
	if len(a.fails) < maxFailEntry {
		return
	}
	for k, f := range a.fails {
		if now.After(f.until) && now.Sub(f.start) > loginWindow {
			delete(a.fails, k)
		}
	}
	for len(a.fails) >= maxFailEntry {
		var oldest string
		for k, f := range a.fails {
			if oldest == "" || f.start.Before(a.fails[oldest].start) {
				oldest = k
			}
		}
		delete(a.fails, oldest)
	}
}

// challengeAllow is the light rate limit of the challenge route.
func (a *authState) challengeAllow() bool {
	a.chMu.Lock()
	defer a.chMu.Unlock()
	now := time.Now()
	if now.Sub(a.chWindow) >= time.Second {
		a.chWindow, a.chCount = now, 0
	}
	a.chCount++
	return a.chCount <= maxChallengesPerSec
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLoopbackRequest(r *http.Request) bool {
	ip := net.ParseIP(remoteIP(r))
	return ip != nil && ip.IsLoopback()
}

// credential reports whether the request carries a credential for a protected
// route: the token as Bearer, the control key (loopback peers only), or a live
// session cookie. sid is the session id when the cookie is what let it in, so
// an event stream can end with its session.
func (a *authState) credential(r *http.Request, hash string) (ok bool, sid string) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		secret := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		if auth.Match(hash, secret) {
			return true, ""
		}
		if a.isControlKey(r, secret) {
			return true, ""
		}
	}
	if c, err := r.Cookie(sessionCookie); err == nil && a.validSession(c.Value) {
		return true, c.Value
	}
	return false, ""
}

func (a *authState) authenticated(r *http.Request, hash string) bool {
	ok, _ := a.credential(r, hash)
	return ok
}

// isControlKey reports whether secret is the control key and the peer is loopback.
func (a *authState) isControlKey(r *http.Request, secret string) bool {
	return a.controlKey != "" && isLoopbackRequest(r) &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(a.controlKey)) == 1
}

// usesControlKey reports whether the request's Bearer value is the control key.
func (a *authState) usesControlKey(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	return strings.HasPrefix(h, "Bearer ") && a.isControlKey(r, strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")))
}

// ensureControlFile writes the control key back when control.key went missing
// while the server runs, so the local CLI can read it again.
func (a *authState) ensureControlFile() {
	if a.controlKey == "" {
		return
	}
	if _, err := os.Stat(filepath.Join(a.dir, auth.ControlFileName)); errors.Is(err, os.ErrNotExist) {
		if err := auth.WriteControlKey(a.dir, a.controlKey); err != nil {
			log.Printf("cannot rewrite %s: %v", auth.ControlFileName, err)
		}
	}
}

// tokenHash is the hash the guard enforces. A network listen with no token is
// treated as locked, so deleting auth.json from outside never opens an exposed
// server.
func (m *Manager) tokenHash() string {
	hash := m.authSt.current()
	if hash == "" && listenExposed(m.listen) {
		return auth.Locked
	}
	return hash
}

// authExempt lists what works without credentials: the page shell (it holds
// no secrets and renders the login form), the auth status probe, the login
// call, the health probe and the challenge (loopback peers only, and it
// reveals nothing but a proof).
func authExempt(method, path string) bool {
	switch {
	case method == http.MethodGet || method == http.MethodHead:
		return path == "/" || path == "/api/auth/status" || path == "/api/health" || path == "/api/auth/challenge"
	case method == http.MethodPost:
		return path == "/api/auth/login"
	}
	return false
}

// authGuard enforces the token on every non-exempt request once one is set.
// It also sets the headers that keep the page out of frames and caches.
func (m *Manager) authGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Browsers apply HSTS to a whole host name, whatever the port, so it
		// is not sent for loopback names: it would force https on every other
		// local dev server at http://localhost.
		if r.TLS != nil && !isLoopbackHost(r.Host) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		// Agent routes check their own agent token (agentHandler). The dashboard
		// token, the control key and sessions are not accepted there.
		if strings.HasPrefix(r.URL.Path, agentPathPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		hash := m.tokenHash()
		if hash == "" || authExempt(r.Method, r.URL.Path) || m.authSt.authenticated(r, hash) {
			next.ServeHTTP(w, r)
			return
		}
		if isLoopbackRequest(r) {
			m.authSt.ensureControlFile()
		}
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusUnauthorized, "authentication required")
	})
}

func (m *Manager) setSessionCookie(w http.ResponseWriter, r *http.Request, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	})
}

// listenExposed reports whether a listen address accepts non-local clients.
// An empty host, a wildcard, a name other than localhost and a bad address all
// count as exposed.
func listenExposed(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return true
	}
	return !isLoopbackName(host)
}

// hasToken reports whether a token is set, from the file alone. A damaged
// file counts as set.
func hasToken(root string) bool {
	hash, err := auth.Load(root)
	return err != nil || hash != ""
}

func (m *Manager) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": droidyard.Version})
}

func (m *Manager) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	hash := m.tokenHash()
	m.mu.Lock()
	saved := m.cfg.Listen
	m.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":       hash != "",
		"locked":        hash == auth.Locked,
		"authenticated": hash == "" || m.authSt.authenticated(r, hash),
		"exposed":       listenExposed(m.listen) || (saved != "" && listenExposed(saved)),
		"tls":           m.tlsActive.Load() || r.TLS != nil,
	})
}

// handleChallenge lets the local CLI check that the server on a port holds the
// control key before it sends that key. The nonce is the CLI's own, so a proof
// cannot be replayed. Loopback peers only.
func (m *Manager) handleChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	key := m.authSt.controlKey
	if key == "" || !isLoopbackRequest(r) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !m.authSt.challengeAllow() {
		writeError(w, http.StatusTooManyRequests, "too many challenges")
		return
	}
	nonce := r.URL.Query().Get("nonce")
	if _, err := hex.DecodeString(nonce); err != nil || len(nonce) < minNonceLen || len(nonce) > maxNonceLen {
		writeError(w, http.StatusBadRequest, "nonce must be 32 to 128 hex characters")
		return
	}
	cert := ""
	if r.TLS != nil {
		cert, _ = m.servedCert.Load().(string)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"proof":     auth.ChallengeProof(key, nonce),
		"cert":      cert,
		"certProof": auth.CertProof(key, nonce, cert),
	})
}

func (m *Manager) handleLogin(w http.ResponseWriter, r *http.Request) {
	limitRead(w)
	ip := remoteIP(r)
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	hash := m.tokenHash()
	if hash == "" {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) // nothing to sign in to
		return
	}
	if hash == auth.Locked {
		// Nothing can match, so this is no guess and is not counted.
		writeError(w, http.StatusLocked, "The dashboard is locked. Run droidyard token generate on the Mac that runs DroidYard.")
		return
	}
	if wait, ok := m.authSt.beginLogin(ip); !ok {
		secs := int(wait/time.Second) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts. Try again in "+strconv.Itoa(secs)+" seconds.")
		return
	}
	if !auth.Match(hash, strings.TrimSpace(body.Token)) {
		log.Printf("rejected dashboard login from %s", ip)
		writeError(w, http.StatusUnauthorized, "That token is not valid.")
		return
	}
	m.authSt.clearLogin(ip)
	id, err := m.authSt.newSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start a session: "+err.Error())
		return
	}
	m.setSessionCookie(w, r, id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Manager) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		m.authSt.endSession(c.Value)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleGenerateToken makes a token, or replaces the existing one. The token is
// in this response and nowhere else: only its hash is stored. Every other
// session ends and the caller gets a new one (a browser, not the CLI).
func (m *Manager) handleGenerateToken(w http.ResponseWriter, r *http.Request) {
	limitRead(w)
	token, err := auth.NewToken()
	if err == nil {
		err = m.authSt.set(auth.Hash(token))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the token: "+err.Error())
		return
	}
	log.Printf("dashboard access token generated")
	// The CLI (control key) has no browser to give a session to.
	if !m.authSt.usesControlKey(r) {
		if id, err := m.authSt.newSession(); err == nil {
			m.setSessionCookie(w, r, id)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// handleRevokeToken removes the token. It is refused while the server listens,
// or is saved to listen, on a network address: removing the token then would
// leave an open server.
func (m *Manager) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	// One lock with the config listen check, so a revoke and a new network
	// listen address cannot both pass on the old state.
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	saved := m.cfg.Listen
	m.mu.Unlock()
	if listenExposed(m.listen) || (saved != "" && listenExposed(saved)) {
		writeError(w, http.StatusConflict, "Network access is on. Set the listen address to 127.0.0.1:9001, save, and restart the server before removing the token.")
		return
	}
	if err := m.authSt.set(""); err != nil {
		writeError(w, http.StatusInternalServerError, "could not remove the token: "+err.Error())
		return
	}
	log.Printf("dashboard access token removed")
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
