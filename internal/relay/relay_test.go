package relay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const greeting = "hello from upstream\n"

// dialRecorder records every dial the relay makes. Tests either refuse the
// dial or send it to a local fake upstream. No test reaches the internet.
type dialRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (d *dialRecorder) record(network, addr string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, network+" "+addr)
}

func (d *dialRecorder) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func (d *dialRecorder) refuse(ctx context.Context, network, addr string) (net.Conn, error) {
	d.record(network, addr)
	return nil, errors.New("test: dial must not happen")
}

func (d *dialRecorder) toUpstream(upstream string) dialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d.record(network, addr)
		var nd net.Dialer
		return nd.DialContext(ctx, "tcp4", upstream)
	}
}

func fakeLookup(table map[string][]net.IP) lookupFunc {
	return func(ctx context.Context, host string) ([]net.IP, error) {
		if ips, ok := table[host]; ok {
			return ips, nil
		}
		return nil, errors.New("test: unknown host")
	}
}

func mustIP(s string) net.IP {
	ip := net.ParseIP(s)
	if ip == nil {
		panic("bad test IP " + s)
	}
	return ip
}

func startRelay(t *testing.T, lookup lookupFunc, dial dialFunc) *Relay {
	t.Helper()
	rl := New()
	rl.lookup = lookup
	rl.dial = dial
	if err := rl.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rl.Close() })
	return rl
}

// echoUpstream is a local fake upstream. It sends greeting, then echoes.
func echoUpstream(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake upstream listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.WriteString(c, greeting)
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

// dialTunnel sends CONNECT and returns the tunnel once the relay answers 200.
func dialTunnel(addr, target string) (net.Conn, *bufio.Reader, error) {
	c, err := net.DialTimeout("tcp4", addr, 3*time.Second)
	if err != nil {
		return nil, nil, err
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		_ = c.Close()
		return nil, nil, err
	}
	br := bufio.NewReader(c)
	status, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 200") {
		_ = c.Close()
		return nil, nil, fmt.Errorf("CONNECT %s: status %q, err %v", target, status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = c.Close()
			return nil, nil, err
		}
		if line == "\r\n" {
			break
		}
	}
	return c, br, nil
}

func openTunnel(t *testing.T, addr, target string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, br, err := dialTunnel(addr, target)
	if err != nil {
		t.Fatalf("openTunnel: %v", err)
	}
	return c, br
}

// sendRaw sends one request with Connection: close and returns the status code and body.
func sendRaw(t *testing.T, addr, request string) (int, string) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatalf("write request: %v", err)
	}
	raw, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	fields := strings.Fields(head)
	if len(fields) < 2 {
		t.Fatalf("no status line in %q", head)
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("bad status line %q: %v", head, err)
	}
	return code, body
}

func connectReq(target string) string {
	return fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", target, target)
}

// waitIdle waits until every tunnel has ended and the slot is released.
func waitIdle(t *testing.T, rl *Relay) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if rl.Stats().Active == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("tunnel still active: %+v", rl.Stats())
}

func TestConnectRelaysBothWays(t *testing.T) {
	upstream := echoUpstream(t)
	var log dialRecorder
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}}), log.toUpstream(upstream))

	c, br := openTunnel(t, rl.Addr(), "ok.test:443")
	got := make([]byte, len(greeting))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("read greeting (upstream to client): %v", err)
	}
	if string(got) != greeting {
		t.Fatalf("greeting = %q", got)
	}
	msg := "ping through the relay"
	if _, err := io.WriteString(c, msg); err != nil {
		t.Fatalf("write (client to upstream): %v", err)
	}
	echo := make([]byte, len(msg))
	if _, err := io.ReadFull(br, echo); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(echo) != msg {
		t.Fatalf("echo = %q, want %q", echo, msg)
	}
	_ = c.Close()
	waitIdle(t, rl)

	calls := log.list()
	if len(calls) != 1 || calls[0] != "tcp4 93.184.216.34:443" {
		t.Fatalf("dial calls = %v", calls)
	}
	if st := rl.Stats(); st.Total != 1 || st.Refused != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestNonConnectGets405(t *testing.T) {
	var log dialRecorder
	rl := startRelay(t, fakeLookup(nil), log.refuse)
	code, body := sendRaw(t, rl.Addr(), "GET http://ok.test/ HTTP/1.1\r\nHost: ok.test\r\nConnection: close\r\n\r\n")
	if code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", code)
	}
	if !strings.Contains(body, methodText) {
		t.Fatalf("body = %q, want it to contain %q", body, methodText)
	}
	if calls := log.list(); len(calls) != 0 {
		t.Fatalf("dial calls = %v", calls)
	}
}

func TestBadTargetsGet400(t *testing.T) {
	var log dialRecorder
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}}), log.refuse)
	targets := []string{
		"example.test",
		"ok.test:0",
		"ok.test:65536",
		"ok.test:abc",
		"ok.test:",
		"[::1]:443",
		"::1:443",
		"[93.184.216.34]:443",
		"bad_host.test:443",
	}
	for _, target := range targets {
		if code, _ := sendRaw(t, rl.Addr(), connectReq(target)); code != http.StatusBadRequest {
			t.Errorf("target %q: status %d, want 400", target, code)
		}
	}
	if calls := log.list(); len(calls) != 0 {
		t.Fatalf("dial calls = %v", calls)
	}
}

func TestParseTarget(t *testing.T) {
	good := []struct {
		in   string
		host string
		port int
	}{
		{"example.com:443", "example.com", 443},
		{"93.184.216.34:443", "93.184.216.34", 443},
		{"a-b.c.d:1", "a-b.c.d", 1},
		{"x:65535", "x", 65535},
	}
	for _, g := range good {
		host, port, err := parseTarget(g.in)
		if err != nil || host != g.host || port != g.port {
			t.Errorf("parseTarget(%q) = %q, %d, %v", g.in, host, port, err)
		}
	}
	bad := []string{
		"",
		"example.com",
		"example.com:",
		"example.com:0",
		"example.com:65536",
		"example.com:+443",
		"example.com:44a",
		":443",
		"[::1]:443",
		"[93.184.216.34]:443",
		"::1:443",
		"fe80::1%en0:443",
		"bad_host:443",
		"ok.test\x01:443",
		"ok.test\x7f:443",
		"ok.test :443",
		"héllo.test:443",
		"a:b:443",
		strings.Repeat("a", 254) + ":443",
	}
	for _, in := range bad {
		if host, port, err := parseTarget(in); err == nil {
			t.Errorf("parseTarget(%q) accepted as %q, %d", in, host, port)
		}
	}
}

func TestDeniedDestinationsGet403(t *testing.T) {
	table := map[string][]net.IP{
		"loop.test":      {mustIP("127.0.0.1")},
		"zero.test":      {mustIP("0.0.0.0")},
		"linklocal.test": {mustIP("169.254.10.20")},
		"mcast.test":     {mustIP("224.0.0.251")},
		"mixed.test":     {mustIP("93.184.216.34"), mustIP("127.0.0.1")},
	}
	var log dialRecorder
	rl := startRelay(t, fakeLookup(table), log.refuse)
	targets := []string{
		"loop.test:443",
		"zero.test:443",
		"linklocal.test:443",
		"mcast.test:443",
		"mixed.test:443",
		"127.0.0.1:443",
		"0.0.0.0:443",
		"169.254.10.20:80",
		"224.0.0.251:5353",
	}
	for _, target := range targets {
		if code, _ := sendRaw(t, rl.Addr(), connectReq(target)); code != http.StatusForbidden {
			t.Errorf("target %q: status %d, want 403", target, code)
		}
	}
	if calls := log.list(); len(calls) != 0 {
		t.Fatalf("dial calls = %v", calls)
	}
	if got := rl.Stats().Refused; got != len(targets) {
		t.Fatalf("Refused = %d, want %d", got, len(targets))
	}
}

func TestIPv6OnlyHostGets502(t *testing.T) {
	var log dialRecorder
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"v6only.test": {mustIP("2001:db8::1")}}), log.refuse)
	if code, _ := sendRaw(t, rl.Addr(), connectReq("v6only.test:443")); code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", code)
	}
	for _, call := range log.list() {
		if !strings.HasPrefix(call, "tcp4 ") {
			t.Fatalf("dialer called with non-tcp4 network: %q", call)
		}
	}
	if rl.Stats().LastError == "" {
		t.Fatal("LastError is empty after a 502")
	}
}

func TestStatsCounters(t *testing.T) {
	upstream := echoUpstream(t)
	var log dialRecorder
	table := map[string][]net.IP{
		"ok.test":   {mustIP("93.184.216.34")},
		"loop.test": {mustIP("127.0.0.1")},
	}
	rl := startRelay(t, fakeLookup(table), log.toUpstream(upstream))

	if code, _ := sendRaw(t, rl.Addr(), connectReq("loop.test:443")); code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", code)
	}
	c, _ := openTunnel(t, rl.Addr(), "ok.test:443")
	_ = c.Close()
	waitIdle(t, rl)

	st := rl.Stats()
	if st.Total != 1 || st.Refused != 1 || st.Active != 0 || st.LastError == "" {
		t.Fatalf("stats = %+v", st)
	}
}

func TestConcurrencyCapReturns503(t *testing.T) {
	if err := raiseFileLimit(1024); err != nil {
		t.Skipf("cannot raise file limit for %d tunnels: %v", maxTunnels, err)
	}
	var mu sync.Mutex
	var far []net.Conn
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		near, other := net.Pipe()
		mu.Lock()
		far = append(far, other)
		mu.Unlock()
		return near, nil
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range far {
			_ = c.Close()
		}
	})
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}}), dial)

	tunnels := make([]net.Conn, 0, maxTunnels)
	t.Cleanup(func() {
		for _, c := range tunnels {
			_ = c.Close()
		}
	})
	for i := 0; i < maxTunnels; i++ {
		c, _ := openTunnel(t, rl.Addr(), "ok.test:443")
		tunnels = append(tunnels, c)
	}
	if st := rl.Stats(); st.Active != maxTunnels {
		t.Fatalf("Active = %d, want %d", st.Active, maxTunnels)
	}
	if code, _ := sendRaw(t, rl.Addr(), connectReq("ok.test:443")); code != http.StatusServiceUnavailable {
		t.Fatalf("tunnel %d: status = %d, want 503", maxTunnels+1, code)
	}
	if got := rl.Stats().Refused; got != 0 {
		t.Fatalf("Refused = %d, want 0 (503 is not a destination refusal)", got)
	}
}

func TestIdleTimeoutClosesSilentTunnel(t *testing.T) {
	var mu sync.Mutex
	var far []net.Conn
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		near, other := net.Pipe()
		mu.Lock()
		far = append(far, other)
		mu.Unlock()
		return near, nil
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range far {
			_ = c.Close()
		}
	})
	rl := New()
	rl.lookup = fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}})
	rl.dial = dial
	rl.idleTimeout = 300 * time.Millisecond
	if err := rl.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rl.Close() })

	c, _ := openTunnel(t, rl.Addr(), "ok.test:443")
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := c.Read(make([]byte, 1))
	var ne net.Error
	if err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("silent tunnel was not closed by the idle timeout: %v", err)
	}
	waitIdle(t, rl)
}

func TestCloseEndsActiveTunnels(t *testing.T) {
	upstream := echoUpstream(t)
	var log dialRecorder
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}}), log.toUpstream(upstream))

	c, _ := openTunnel(t, rl.Addr(), "ok.test:443")
	defer c.Close()
	if err := rl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The greeting may still be unread, so drain until the relay closes the tunnel.
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatalf("tunnel survived Close (read ended with %v, not EOF)", err)
	}
	waitIdle(t, rl)
	if err := rl.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestStartRefusesNonLoopback(t *testing.T) {
	refused := []string{
		"",
		":0",
		"0.0.0.0:0",
		"192.168.1.5:0",
		"10.0.2.15:9000",
		"localhost:0",
		"[::1]:0",
		"[::ffff:192.0.2.1]:0",
		"127.0.0.1",
		"127.0.0.1:70000",
		"127.0.0.1:-1",
		"127.0.0.1:",
		"example.com:80",
	}
	for _, addr := range refused {
		rl := New()
		if err := rl.Start(addr); err == nil {
			_ = rl.Close()
			t.Errorf("Start(%q) was accepted", addr)
		}
	}

	rl := New()
	if err := rl.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start on loopback: %v", err)
	}
	defer rl.Close()
	addr := rl.Addr()
	if !strings.HasPrefix(addr, "127.0.0.1:") || strings.HasSuffix(addr, ":0") {
		t.Fatalf("Addr() = %q", addr)
	}
	if err := rl.Start("127.0.0.1:0"); err == nil {
		t.Fatal("second Start was accepted")
	}
}

func TestConcurrentTunnelsAndStats(t *testing.T) {
	upstream := echoUpstream(t)
	var log dialRecorder
	rl := startRelay(t, fakeLookup(map[string][]net.IP{"ok.test": {mustIP("93.184.216.34")}}), log.toUpstream(upstream))

	stop := make(chan struct{})
	var pollers sync.WaitGroup
	pollers.Add(1)
	go func() {
		defer pollers.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = rl.Stats()
			}
		}
	}()

	const n = 20
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, br, err := dialTunnel(rl.Addr(), "ok.test:443")
			if err != nil {
				errs <- err
				return
			}
			defer c.Close()
			msg := "ping"
			if _, err := io.WriteString(c, msg); err != nil {
				errs <- err
				return
			}
			buf := make([]byte, len(greeting)+len(msg))
			if _, err := io.ReadFull(br, buf); err != nil {
				errs <- err
				return
			}
			if string(buf) != greeting+msg {
				errs <- fmt.Errorf("got %q", buf)
			}
		}()
	}
	wg.Wait()
	close(stop)
	pollers.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	waitIdle(t, rl)
	if got := rl.Stats().Total; got != n {
		t.Fatalf("Total = %d, want %d", got, n)
	}
}

// raiseFileLimit lifts the soft open-file limit so 256 tunnels (each with a
// client socket and an accepted socket) fit. It is a test-only change.
func raiseFileLimit(want uint64) error {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return err
	}
	if lim.Cur >= want {
		return nil
	}
	lim.Cur = want
	return syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
}
