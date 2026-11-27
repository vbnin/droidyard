// Package relay is a small HTTP CONNECT proxy that dials IPv4 only.
//
// Emulator guests have an IPv6 address but no IPv6 route. Android Device
// Policy fails with ConnectException when it reaches for an IPv6 address. With
// the guest's system proxy set to this relay (10.0.2.2:<port>, which is the
// Mac as seen from the guest), the Mac dials IPv4 on the guest's behalf.
//
// The relay listens on IPv4 loopback only and refuses destinations that point
// at the Mac itself. It never logs destinations, byte counts or secrets.
package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxTunnels        = 256
	dialTimeout       = 15 * time.Second
	defaultIdle       = 5 * time.Minute
	readHeaderTimeout = 10 * time.Second
	closeGrace        = 2 * time.Second
	methodText        = "DroidYard IPv4 relay: CONNECT only"
)

// Stats are the relay's counters. They hold no destinations, bytes or secrets.
type Stats struct {
	Active    int
	Total     int
	Refused   int
	LastError string
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type lookupFunc func(ctx context.Context, host string) ([]net.IP, error)

// Relay is an HTTP CONNECT proxy restricted to IPv4 destinations.
type Relay struct {
	dial        dialFunc
	lookup      lookupFunc
	idleTimeout time.Duration

	mu       sync.Mutex
	ln       net.Listener
	srv      *http.Server
	closed   bool
	conns    map[net.Conn]struct{}
	stats    Stats
	handlers sync.WaitGroup
}

// New returns a relay that dials the real network. It listens after Start.
func New() *Relay {
	rl := &Relay{
		conns:       make(map[net.Conn]struct{}),
		idleTimeout: defaultIdle,
	}
	rl.dial = (&net.Dialer{Timeout: dialTimeout}).DialContext
	rl.lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		return net.DefaultResolver.LookupIP(ctx, "ip4", host)
	}
	return rl
}

// Start listens on addr, which must be an IPv4 loopback host:port. Port 0
// picks a free port; use Addr to read it back.
func (rl *Relay) Start(addr string) error {
	host, port, err := parseListen(addr)
	if err != nil {
		return err
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.closed {
		return errors.New("relay is closed")
	}
	if rl.ln != nil {
		return errors.New("relay already started")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(rl.handle),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	rl.ln = ln
	rl.srv = srv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			rl.mu.Lock()
			rl.stats.LastError = "serve failed"
			rl.mu.Unlock()
		}
	}()
	return nil
}

// Addr returns the bound address, or "" before Start.
func (rl *Relay) Addr() string {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.ln == nil {
		return ""
	}
	return rl.ln.Addr().String()
}

// Close stops listening, closes every open tunnel and waits briefly for the
// tunnel handlers to finish. It is safe to call more than once.
func (rl *Relay) Close() error {
	rl.mu.Lock()
	if rl.closed {
		rl.mu.Unlock()
		return nil
	}
	rl.closed = true
	ln, srv := rl.ln, rl.srv
	open := make([]net.Conn, 0, len(rl.conns))
	for c := range rl.conns {
		open = append(open, c)
	}
	rl.mu.Unlock()

	var err error
	if ln != nil {
		err = ln.Close()
	}
	if srv != nil {
		_ = srv.Close()
	}
	for _, c := range open {
		_ = c.Close()
	}

	done := make(chan struct{})
	go func() {
		rl.handlers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeGrace):
	}
	return err
}

// Stats returns a copy of the counters. It is safe for concurrent use.
func (rl *Relay) Stats() Stats {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.stats
}

func (rl *Relay) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		w.Header().Set("Allow", http.MethodConnect)
		rl.reject(w, http.StatusMethodNotAllowed, methodText, "method not allowed")
		return
	}
	host, port, err := parseTarget(r.Host)
	if err != nil {
		rl.reject(w, http.StatusBadRequest, "bad CONNECT target", "bad target")
		return
	}
	if reason, ok := rl.reserve(); !ok {
		rl.reject(w, http.StatusServiceUnavailable, reason, reason)
		return
	}
	defer rl.release()

	ctx, cancel := context.WithTimeout(r.Context(), dialTimeout)
	defer cancel()

	ips, err := rl.resolve(ctx, host)
	if err != nil {
		rl.reject(w, http.StatusBadGateway, "cannot resolve host", "lookup failed")
		return
	}
	v4 := ipv4Only(ips)
	if len(v4) == 0 {
		rl.reject(w, http.StatusBadGateway, "no IPv4 address", "no IPv4 address")
		return
	}
	for _, ip := range v4 {
		if forbidden(ip) {
			rl.reject(w, http.StatusForbidden, "destination not allowed", "destination not allowed")
			return
		}
	}

	upstream, err := rl.dialAny(ctx, v4, port)
	if err != nil {
		rl.reject(w, http.StatusBadGateway, "cannot connect", "dial failed")
		return
	}

	client, bufrw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = upstream.Close()
		rl.reject(w, http.StatusInternalServerError, "cannot take over connection", "hijack failed")
		return
	}
	if !rl.track(client, upstream) {
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	defer rl.untrack(client, upstream)

	if _, err := bufrw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := bufrw.Flush(); err != nil {
		return
	}
	rl.mu.Lock()
	rl.stats.Total++
	rl.mu.Unlock()

	var pipes sync.WaitGroup
	pipes.Add(2)
	go func() {
		defer pipes.Done()
		rl.copyDir(upstream, client, bufrw.Reader)
	}()
	go func() {
		defer pipes.Done()
		rl.copyDir(client, upstream, upstream)
	}()
	pipes.Wait()
}

// reserve takes a tunnel slot. It fails when the relay is closing or full.
func (rl *Relay) reserve() (string, bool) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.closed {
		return "relay is stopping", false
	}
	if rl.stats.Active >= maxTunnels {
		return "too many tunnels", false
	}
	rl.stats.Active++
	rl.handlers.Add(1)
	return "", true
}

func (rl *Relay) release() {
	rl.mu.Lock()
	rl.stats.Active--
	rl.mu.Unlock()
	rl.handlers.Done()
}

// reject writes the error response and records a fixed label in LastError.
// The label never contains the destination.
func (rl *Relay) reject(w http.ResponseWriter, code int, text, lastErr string) {
	rl.mu.Lock()
	rl.stats.LastError = lastErr
	if code == http.StatusForbidden {
		rl.stats.Refused++
	}
	rl.mu.Unlock()
	http.Error(w, text, code)
}

func (rl *Relay) track(conns ...net.Conn) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.closed {
		return false
	}
	for _, c := range conns {
		rl.conns[c] = struct{}{}
	}
	return true
}

func (rl *Relay) untrack(conns ...net.Conn) {
	rl.mu.Lock()
	for _, c := range conns {
		delete(rl.conns, c)
	}
	rl.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (rl *Relay) resolve(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	return rl.lookup(ctx, host)
}

// dialAny tries each IPv4 address in turn with network "tcp4". It dials the
// addresses that passed the destination check, not the host name, so the
// check and the connection use the same address.
func (rl *Relay) dialAny(ctx context.Context, ips []net.IP, port int) (net.Conn, error) {
	var lastErr error = errors.New("no address")
	for _, ip := range ips {
		c, err := rl.dial(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if err == nil && c != nil {
			return c, nil
		}
		if err == nil {
			err = errors.New("nil connection")
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// copyDir copies src to dst until src ends or the idle timeout passes, then
// half-closes dst. srcR is src, or a reader that still holds bytes buffered
// from the client.
func (rl *Relay) copyDir(dst, src net.Conn, srcR io.Reader) {
	idle := rl.idleTimeout
	_, _ = io.Copy(deadlineWriter{conn: dst, idle: idle}, deadlineReader{r: srcR, conn: src, idle: idle})
	closeWrite(dst)
}

// deadlineReader refreshes the read deadline on every read, so the deadline
// measures idle time, not total time.
type deadlineReader struct {
	r    io.Reader
	conn net.Conn
	idle time.Duration
}

func (d deadlineReader) Read(p []byte) (int, error) {
	_ = d.conn.SetReadDeadline(time.Now().Add(d.idle))
	return d.r.Read(p)
}

type deadlineWriter struct {
	conn net.Conn
	idle time.Duration
}

func (d deadlineWriter) Write(p []byte) (int, error) {
	_ = d.conn.SetWriteDeadline(time.Now().Add(d.idle))
	return d.conn.Write(p)
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		if err := tc.CloseWrite(); err == nil {
			return
		}
	}
	_ = c.Close()
}

// parseListen accepts only an IPv4 loopback address, with port 0 to 65535.
func parseListen(addr string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, errors.New("relay address must be an IPv4 loopback host:port")
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || !ip.IsLoopback() {
		return "", 0, errors.New("relay address must be an IPv4 loopback host:port")
	}
	port, ok := parsePort(portStr, 0)
	if !ok {
		return "", 0, errors.New("relay port must be 0 to 65535")
	}
	return ip.To4().String(), port, nil
}

var errBadTarget = errors.New("bad CONNECT target")

// parseTarget checks a CONNECT target. The host must be a bracket-less name or
// IPv4 literal made of letters, digits, dots and hyphens, and the port must be
// 1 to 65535.
func parseTarget(hostport string) (string, int, error) {
	if hostport == "" || len(hostport) > 300 {
		return "", 0, errBadTarget
	}
	for i := 0; i < len(hostport); i++ {
		if c := hostport[i]; c <= 0x20 || c >= 0x7f {
			return "", 0, errBadTarget
		}
	}
	if strings.HasPrefix(hostport, "[") {
		return "", 0, errBadTarget
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil || host == "" || len(host) > 253 {
		return "", 0, errBadTarget
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-':
		default:
			return "", 0, errBadTarget
		}
	}
	port, ok := parsePort(portStr, 1)
	if !ok {
		return "", 0, errBadTarget
	}
	return host, port, nil
}

// parsePort accepts only decimal digits in the range [lo, 65535].
func parsePort(s string, lo int) (int, bool) {
	if s == "" || len(s) > 5 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > 65535 {
		return 0, false
	}
	return n, true
}

// ipv4Only keeps the IPv4 addresses (including IPv4-mapped ones) in ips.
func ipv4Only(ips []net.IP) []net.IP {
	var out []net.IP
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			out = append(out, v4)
		}
	}
	return out
}

// forbidden reports destinations that would reach the Mac itself or a
// non-unicast address: loopback, unspecified, link-local and multicast.
func forbidden(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast()
}
