package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// These tests never touch the default address (127.0.0.1:9001). Every server
// they probe is an httptest server on a random loopback port.

// setFastProbeRetry cuts the wait between probes to 1 ms for one test.
func setFastProbeRetry(t *testing.T) {
	t.Helper()
	prev := probeRetryDelay
	probeRetryDelay = time.Millisecond
	t.Cleanup(func() { probeRetryDelay = prev })
}

// portOf returns the port of a host:port address.
func portOf(t *testing.T, addr string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// TestProbeAddrMapsWildcardToLoopback: an empty or wildcard host becomes the
// loopback address on the same port, and other addresses are unchanged.
func TestProbeAddrMapsWildcardToLoopback(t *testing.T) {
	cases := map[string]string{
		":9001":          "127.0.0.1:9001",
		"0.0.0.0:9001":   "127.0.0.1:9001",
		"[::]:9001":      "127.0.0.1:9001",
		"127.0.0.1:9001": "127.0.0.1:9001",
		"localhost:9001": "localhost:9001",
		"not-an-addr":    "not-an-addr",
	}
	for in, want := range cases {
		if got := probeAddr(in); got != want {
			t.Errorf("probeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestProbeFindsDroidYardOnWildcardAddress: a DroidYard on 127.0.0.1 is found
// when the probe is given the listen address as the server stores it, with an
// empty host or a wildcard host.
func TestProbeFindsDroidYardOnWildcardAddress(t *testing.T) {
	setFastProbeRetry(t)
	for _, tc := range []struct {
		name          string
		useTLS, login bool
	}{
		{"plain", false, false},
		{"login wall", false, true},
		{"https", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := startFakeDroidYard(t, tc.useTLS, tc.login)
			port := portOf(t, addr)
			for _, probe := range []string{":" + port, "0.0.0.0:" + port, "[::]:" + port, addr} {
				if !isDroidYard(probe) {
					t.Errorf("isDroidYard(%q) = false, want true", probe)
				}
			}
		})
	}
}

// TestProbeForeignServerIsNotDroidYard: a plain HTTP server that is not
// DroidYard is not DroidYard, on any form of its address.
func TestProbeForeignServerIsNotDroidYard(t *testing.T) {
	setFastProbeRetry(t)
	busy := startForeignServer(t)
	port := portOf(t, busy)
	for _, probe := range []string{busy, ":" + port, "0.0.0.0:" + port} {
		if isDroidYard(probe) {
			t.Errorf("isDroidYard(%q) = true for a server that is not DroidYard", probe)
		}
	}
}

// TestProbeForeignServerCostIsBounded: a plain HTTP foreign server gets one
// /api/info request from the first pass (HTTP; the HTTPS pass fails the TLS
// handshake without reaching the handler), then one per HTTP-only retry, so the
// total is 1+probeRetries requests.
func TestProbeForeignServerCostIsBounded(t *testing.T) {
	setFastProbeRetry(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			hits.Add(1)
		}
		http.Error(w, "not DroidYard", http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	if isDroidYard(addr) {
		t.Fatal("isDroidYard = true for a server that is not DroidYard")
	}
	if got, want := hits.Load(), int32(1+probeRetries); got != want {
		t.Errorf("/api/info requests = %d, want %d", got, want)
	}
}

// TestProbeRetriesUntilServing: a DroidYard that answers 503 for its first two
// probes (bound but not serving yet) is found on the third attempt.
func TestProbeRetriesUntilServing(t *testing.T) {
	setFastProbeRetry(t)
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= 2 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.0.0-test", "root": "/fake/root"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	if !isDroidYard(addr) {
		t.Fatal("isDroidYard = false, want true once the server is serving")
	}
	if got := hits.Load(); got != 3 {
		t.Errorf("/api/info requests = %d, want 3", got)
	}
}
