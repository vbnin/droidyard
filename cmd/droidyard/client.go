package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"droidyard/internal/auth"
)

const (
	defaultPort    = "9001"
	maxReplyBytes  = 8 << 20
	requestTimeout = 60 * time.Second
	probeTimeout   = 2 * time.Second
)

// client is a thin HTTP client for the DroidYard API. It only ever talks to
// a loopback address; newClient refuses anything else.
//
// With a data folder (root) it also does two things for a protected server.
// It sends the control key from root/control.key as a Bearer token, which the
// server accepts only from loopback peers, but only after the server has
// proved it holds that key (see prove). And when the server uses HTTPS it
// trusts only a certificate from the data folder or one the server's proof
// vouches for (see transport).
type client struct {
	base     string // scheme, host and port, for example http://127.0.0.1:9001
	orig     string // the address this client was made for
	root     string // data folder; empty when unknown
	switched bool   // the other scheme was tried and works
	keyBad   bool   // control.key exists but has bad permissions, so it is ignored
}

// networkListenMsg is what the CLI says about a listen address it cannot reach.
const networkListenMsg = "the CLI controls only loopback or wildcard listens; use the UI or set the listen address to 0.0.0.0"

// serverInfo is the reply of GET /api/info.
type serverInfo struct {
	Version string `json:"version"`
	Root    string `json:"root"`
	Listen  string `json:"listen"`
}

func (e *env) client() (*client, error) {
	return e.clientAt(defaultRoot())
}

// clientAt returns the client for the server. Without an explicit address
// (--addr or DROIDYARD_ADDR) it looks for the server where root's saved config
// says it listens, so a listen address changed in the UI still works.
func (e *env) clientAt(root string) (*client, error) {
	addr := e.addr
	if !e.addrGiven {
		saved, err := savedListen(root)
		if err != nil {
			return nil, err
		}
		if saved != "" {
			addr = saved
		}
	}
	return newClientAt(addr, root)
}

// savedConfig is the part of root/state.json the CLI reads.
type savedConfig struct {
	Listen      string `json:"listen"`
	TLSEnabled  bool   `json:"tlsEnabled"`
	TLSCertPath string `json:"tlsCertPath"`
}

// readSavedConfig reads the config from root/state.json. It returns the zero
// value when the file is missing, unreadable or corrupt. It never writes.
func readSavedConfig(root string) savedConfig {
	if root == "" {
		return savedConfig{}
	}
	data, err := os.ReadFile(filepath.Join(root, "state.json"))
	if err != nil {
		return savedConfig{}
	}
	var st struct {
		Config savedConfig `json:"config"`
	}
	if json.Unmarshal(data, &st) != nil {
		return savedConfig{}
	}
	return st.Config
}

// savedListen returns the address the CLI should use for the server that
// root's saved config describes: "" when none is saved or the saved address is
// unusable (bad port or bad host). A wildcard address (0.0.0.0, ::, or only a
// port) is reached on loopback with the same port. A specific non-loopback
// address cannot be reached by the CLI: that is an error with a clear message,
// so the CLI never takes "not reachable" for "not running" and never starts a
// second server.
func savedListen(root string) (string, error) {
	listen := readSavedConfig(root).Listen
	if listen == "" {
		return "", nil
	}
	addr, err := loopbackFor(listen)
	if err != nil {
		if host, _, splitErr := net.SplitHostPort(listen); splitErr == nil && plainHostChars(host) {
			return "", err
		}
		return "", nil
	}
	if _, err := parseAddr(addr); err != nil {
		return "", nil
	}
	return addr, nil
}

// plainHostChars reports whether host looks like an IP address or a plain host
// name, the only kind the server accepts as a listen host.
func plainHostChars(host string) bool {
	if host == "" {
		return false
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}

// loopbackFor maps a server listen address to the address the CLI uses: a
// wildcard (0.0.0.0, ::, or only a port) becomes 127.0.0.1 with the same port,
// a loopback address stays. Any other host cannot be reached from the CLI.
func loopbackFor(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		return net.JoinHostPort("127.0.0.1", port), nil
	}
	if !isLoopback(host) {
		return "", fmt.Errorf("the listen address %s is not on loopback: %s", listen, networkListenMsg)
	}
	return listen, nil
}

func newClient(addr string) (*client, error) {
	return newClientAt(addr, "")
}

// newClientAt makes a client for addr that finds the control key and the
// pinned certificate in root. The saved TLS setting picks the first scheme to
// try; the other one is tried when the first fails.
func newClientAt(addr, root string) (*client, error) {
	base, err := parseAddr(addr)
	if err != nil {
		return nil, err
	}
	c := &client{base: base, orig: addr, root: root}
	if strings.HasPrefix(base, "http://") && readSavedConfig(root).TLSEnabled {
		c.base = "https://" + strings.TrimPrefix(base, "http://")
	}
	return c, nil
}

// parseAddr checks an --addr value and returns it as scheme://host:port. The
// CLI sends requests only to loopback hosts. A value without a scheme is http.
func parseAddr(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", usageError{fmt.Sprintf("--addr %q is not a valid address", raw)}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", usageError{fmt.Sprintf("--addr %q: only http:// and https:// are supported", raw)}
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", usageError{fmt.Sprintf("--addr %q: give only scheme, host and port", raw)}
	}
	if !isLoopback(u.Hostname()) {
		return "", usageError{fmt.Sprintf("refusing --addr %q: the CLI talks only to a loopback address (127.0.0.1, ::1 or localhost)", raw)}
	}
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", usageError{fmt.Sprintf("--addr %q: the port must be 1 to 65535", raw)}
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// pinnedCerts returns the DER of the certificates the CLI trusts: the managed
// self-signed one in root/tls and the one the saved config points at.
func (c *client) pinnedCerts() [][]byte {
	if c.root == "" {
		return nil
	}
	var out [][]byte
	for _, path := range []string{filepath.Join(c.root, "tls", "cert.pem"), readSavedConfig(c.root).TLSCertPath} {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > maxPEMBytes {
			continue
		}
		if block, _ := pem.Decode(data); block != nil && block.Type == "CERTIFICATE" {
			out = append(out, block.Bytes)
		}
	}
	return out
}

// maxPEMBytes caps a certificate file the CLI reads.
const maxPEMBytes = 1 << 20

// transport returns the HTTP transport for scheme. For https it trusts exactly
// the pinned certificates. A self-signed certificate has no chain to check and
// a user's certificate may not name 127.0.0.1, so normal verification is
// turned off (InsecureSkipVerify) and VerifyConnection compares the server's
// certificate with the pinned ones byte for byte. A server whose certificate is
// not in the data folder is refused (unless it proves the key, below). This
// only ever connects to loopback.
//
// A running server can serve a certificate that is not (or no longer) the one
// on disk: POST /api/tls/self-signed writes a new file and the listener keeps
// the old one until a restart. So a certificate is also accepted when the
// server proved it holds the control key and named this very certificate
// (st.proven, see prove). During that one unauthenticated challenge request
// (st.probing) any certificate is accepted, because nothing secret is sent.
func (c *client) transport(scheme string, st *connState) *http.Transport {
	t := &http.Transport{MaxIdleConns: 1, IdleConnTimeout: 5 * time.Second}
	if scheme == "https" {
		t.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // replaced by the pin check below
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("the server sent no certificate")
				}
				raw := cs.PeerCertificates[0].Raw
				sum := sha256.Sum256(raw)
				fp := hex.EncodeToString(sum[:])
				st.mu.Lock()
				st.seen = fp
				ok := st.probing || (st.proven != "" && st.proven == fp)
				st.mu.Unlock()
				if ok {
					return nil
				}
				for _, pin := range c.pinnedCerts() {
					if bytes.Equal(pin, raw) {
						return nil
					}
				}
				return errors.New("the server's certificate is not the one in the DroidYard data folder")
			},
		}
	}
	return t
}

// connState is what one request learned about the server's certificate.
type connState struct {
	mu      sync.Mutex
	probing bool   // during the challenge: accept any certificate
	seen    string // SHA-256 (hex) of the certificate of the latest handshake
	proven  string // certificate the server proved it holds the key for
}

// prove sends a fresh nonce to GET /api/auth/challenge and checks the answer.
// It reports true only when the server returned the right HMAC under the
// control key (so it holds the key), and, over HTTPS, named the certificate it
// presented in the handshake (so a relay with another certificate fails). Only
// then does the CLI send the key itself. A rogue listener on the port cannot
// compute the proof, so it never receives the key.
func (c *client) prove(hc *http.Client, st *connState, key string) bool {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return false
	}
	nonce := hex.EncodeToString(raw)
	st.mu.Lock()
	st.probing = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.probing = false
		st.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/auth/challenge?nonce="+nonce, nil)
	if err != nil {
		return false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || resp.StatusCode != http.StatusOK {
		return false
	}
	var reply struct {
		Proof     string `json:"proof"`
		Cert      string `json:"cert"`
		CertProof string `json:"certProof"`
	}
	if json.Unmarshal(body, &reply) != nil ||
		!auth.ProofEqual(reply.Proof, auth.ChallengeProof(key, nonce)) ||
		!auth.ProofEqual(reply.CertProof, auth.CertProof(key, nonce, reply.Cert)) {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if strings.HasPrefix(c.base, "https://") {
		if reply.Cert == "" || reply.Cert != st.seen {
			return false
		}
		st.proven = reply.Cert
	} else if reply.Cert != "" {
		return false
	}
	return true
}

// controlKey returns the key in the data folder, or "". A key file with bad
// permissions is ignored and remembered in c.keyBad.
func (c *client) controlKey() string {
	if c.root == "" {
		return ""
	}
	key, err := auth.ReadControlKeyChecked(c.root)
	c.keyBad = err != nil
	return key
}

// idleCloser closes the connection pool together with the response body.
type idleCloser struct {
	io.ReadCloser
	tr *http.Transport
}

func (b idleCloser) Close() error {
	err := b.ReadCloser.Close()
	b.tr.CloseIdleConnections()
	return err
}

// once sends one request to c.base.
func (c *client) once(method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	scheme := "http"
	if strings.HasPrefix(c.base, "https://") {
		scheme = "https"
	}
	st := &connState{}
	tr := c.transport(scheme, st)
	hc := &http.Client{Timeout: timeout, Transport: tr}
	// The challenge and the request share one connection, so nothing can take
	// the port between the proof and the key.
	if key := c.controlKey(); key != "" {
		if c.prove(hc, st, key) {
			req.Header.Set("Authorization", "Bearer "+key)
		} else {
			// The challenge connection may hold a certificate nobody vouched
			// for: the request must handshake again under the strict rules.
			tr.CloseIdleConnections()
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}
	resp.Body = idleCloser{resp.Body, tr}
	return resp, nil
}

// wrongScheme reports whether resp is Go's answer to plain HTTP sent to a TLS
// port. It puts the bytes it read back, so the body can still be read.
func wrongScheme(resp *http.Response) bool {
	if resp.StatusCode != http.StatusBadRequest || resp.Request == nil || resp.Request.URL.Scheme != "http" {
		return false
	}
	peek, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(peek), resp.Body), resp.Body}
	return bytes.Contains(peek, []byte("HTTP request to an HTTPS server"))
}

// send sends a request. When the server does not answer on this scheme, or
// answers like a TLS port, it tries the other scheme once and remembers the one
// that works. This covers a saved TLS setting that is not applied yet.
func (c *client) send(method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	resp, err := c.once(method, path, body, timeout)
	if c.switched || (err == nil && !wrongScheme(resp)) {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	orig := c.base
	if strings.HasPrefix(orig, "https://") {
		c.base = "http://" + strings.TrimPrefix(orig, "https://")
	} else {
		c.base = "https://" + strings.TrimPrefix(orig, "http://")
	}
	resp2, err2 := c.once(method, path, body, timeout)
	if err2 != nil || wrongScheme(resp2) {
		if resp2 != nil {
			resp2.Body.Close()
		}
		c.base = orig
		if err == nil {
			err = err2
		}
		return nil, err
	}
	c.switched = true
	return resp2, nil
}

// do sends one request. A non-2xx reply becomes an error carrying the
// server's {"error":...} text. When reply is not nil, the body is decoded into
// it. The raw body is returned for --json output.
func (c *client) do(method, path string, body, reply any) ([]byte, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = b
	}
	resp, err := c.send(method, path, payload, requestTimeout)
	if err != nil {
		if strings.Contains(err.Error(), "not the one in the DroidYard data folder") {
			return nil, fmt.Errorf("the server at %s uses a certificate this data folder does not know, and it did not prove that it holds the control key (is -root the folder the server uses?)", c.base)
		}
		return nil, fmt.Errorf("no DroidYard server answers at %s (start one with: droidyard start)", c.base)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if c.keyBad {
			return nil, errors.New("the server wants a login; control key ignored: bad permissions (control.key in the data folder must be a regular file you own, mode 600)")
		}
		return nil, errors.New("the server wants a login and did not accept this machine's control key, or could not prove it holds it (is the data folder the same one the server uses? try: -root)")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, serverError(resp.StatusCode, raw)
	}
	if reply != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, reply); err != nil {
			return nil, fmt.Errorf("unexpected reply from server: %w", err)
		}
	}
	return raw, nil
}

func serverError(code int, raw []byte) error {
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Error != "" {
		return errors.New(body.Error)
	}
	return fmt.Errorf("server returned HTTP %d", code)
}

// info asks the server at c.base who it is. ok is false when nothing answers.
func (c *client) info() (serverInfo, bool) {
	resp, err := c.send(http.MethodGet, "/api/info", nil, probeTimeout)
	if err != nil {
		return serverInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		// A server that wants a login is running. Without the control key the
		// health probe still tells us its version.
		return c.health()
	}
	var in serverInfo
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&in) != nil {
		return serverInfo{}, false
	}
	return in, true
}

// health asks GET /api/health, which needs no login.
func (c *client) health() (serverInfo, bool) {
	resp, err := c.send(http.MethodGet, "/api/health", nil, probeTimeout)
	if err != nil {
		return serverInfo{}, false
	}
	defer resp.Body.Close()
	var h struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&h) != nil || !h.OK {
		return serverInfo{}, false
	}
	return serverInfo{Version: h.Version}, true
}
