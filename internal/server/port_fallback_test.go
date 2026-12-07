package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These tests never touch the default address (127.0.0.1:9001): every listen
// address comes from a port 0 listener, and the saved fallback is a free port.

// startForeignServer runs an HTTP server that is not DroidYard and returns its
// host:port.
func startForeignServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not DroidYard", http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// startFakeDroidYard runs a server that looks like DroidYard, over plain HTTP or
// over HTTPS with a self-signed certificate. With login set, GET /api/info answers
// 401 as a server with an access token does, and only GET /api/health says who
// it is. It returns the host:port.
func startFakeDroidYard(t *testing.T, useTLS, login bool) string {
	t.Helper()
	mux := http.NewServeMux()
	if login {
		mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"login required"}`, http.StatusUnauthorized)
		})
		mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.0.0-test"})
		})
	} else {
		mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.0.0-test", "root": "/fake/root"})
		})
	}
	var srv *httptest.Server
	if useTLS {
		srv = httptest.NewTLSServer(mux)
	} else {
		srv = httptest.NewServer(mux)
	}
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	return strings.TrimPrefix(addr, "https://")
}

// newManagerWithSavedListen makes a Manager whose listen address comes from the
// saved config, the way the server starts after the user saved it.
func newManagerWithSavedListen(t *testing.T, listen string) *Manager {
	t.Helper()
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.cfg.Listen = listen
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	m, err = New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if !m.listenSaved || m.listen != listen {
		t.Fatalf("listen = %q, saved = %v: want the saved address %s", m.listen, m.listenSaved, listen)
	}
	// The saved-address fallback is 127.0.0.1:9001 by default. Tests point it at
	// a free port so that a failed test can never reach the real default.
	m.fallbackListen = freeAddr(t)
	return m
}

// savedListenIn returns the listen address in root's state.json, or "" when
// there is no state file.
func savedListenIn(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, stateFileName))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Config struct {
			Listen string `json:"listen"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return st.Config.Listen
}

// waitForListenChange waits until the Manager's listen address is not busy any
// more, and returns it. It fails the test if ListenAndServe returns first.
func waitForListenChange(t *testing.T, m *Manager, busy string, errc <-chan error) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-errc:
			t.Fatalf("ListenAndServe returned before the address moved: %v", err)
		default:
		}
		m.mu.Lock()
		cur := m.listen
		m.mu.Unlock()
		if cur != busy {
			return cur
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("listen address stayed at %s", busy)
	return ""
}

// TestPortFallbackMovesPastForeignProgram: the saved port is held by another
// program, so the server binds the next free port on the same host and saves it.
func TestPortFallbackMovesPastForeignProgram(t *testing.T) {
	busy := startForeignServer(t)
	m := newManagerWithSavedListen(t, busy)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()

	moved := waitForListenChange(t, m, busy, errc)
	busyHost, busyPortText, err := net.SplitHostPort(busy)
	if err != nil {
		t.Fatal(err)
	}
	busyPort, _ := strconv.Atoi(busyPortText)
	movedHost, movedPortText, err := net.SplitHostPort(moved)
	if err != nil {
		t.Fatal(err)
	}
	movedPort, _ := strconv.Atoi(movedPortText)
	if movedHost != busyHost || movedPort <= busyPort || movedPort > busyPort+portFallbackSpan {
		t.Errorf("moved to %s from %s: want the same host and a port 1 to %d above", moved, busy, portFallbackSpan)
	}
	waitForAPI(t, "http://"+moved)
	if got := savedListenIn(t, m.root); got != moved {
		t.Errorf("saved listen = %q, want %q: the CLI reads this address", got, moved)
	}

	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Errorf("ListenAndServe: %v", err)
	}
}

// TestPortFallbackNeverMovesDroidYard: a busy port held by a DroidYard server is
// left alone. ListenAndServe returns the listen error, and the saved address is
// not changed.
func TestPortFallbackNeverMovesDroidYard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		useTLS bool
		login  bool
	}{
		{"plain HTTP", false, false},
		{"HTTPS", true, false},
		{"plain HTTP behind a login", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			busy := startFakeDroidYard(t, tc.useTLS, tc.login)
			m := newManagerWithSavedListen(t, busy)
			errc := make(chan error, 1)
			go func() { errc <- m.ListenAndServe(context.Background()) }()

			var err error
			select {
			case err = <-errc:
			case <-time.After(15 * time.Second):
				t.Fatal("ListenAndServe did not return: a DroidYard port must fail at once")
			}
			if err == nil || !strings.Contains(err.Error(), "listen on "+busy) {
				t.Fatalf("ListenAndServe error = %v, want a listen error for %s", err, busy)
			}
			m.mu.Lock()
			listen := m.listen
			m.mu.Unlock()
			if listen != busy {
				t.Errorf("listen = %q, want %q: a DroidYard must not be moved", listen, busy)
			}
			if got := savedListenIn(t, m.root); got != busy {
				t.Errorf("saved listen = %q, want %q unchanged", got, busy)
			}
			// The DroidYard still holds its port.
			conn, dialErr := net.Dial("tcp", busy)
			if dialErr != nil {
				t.Fatalf("the DroidYard port is no longer open: %v", dialErr)
			}
			_ = conn.Close()
		})
	}
}

// TestListenExplicitBusyAddressFails: an address given on the command line is
// never moved, even when a program that is not DroidYard holds it.
func TestListenExplicitBusyAddressFails(t *testing.T) {
	busy := startForeignServer(t)
	root := t.TempDir()
	m, err := New(Options{Listen: busy, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	m.fallbackListen = freeAddr(t)
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()

	select {
	case err = <-errc:
	case <-time.After(15 * time.Second):
		t.Fatal("ListenAndServe did not return: an explicit busy address must fail at once")
	}
	if err == nil || !strings.Contains(err.Error(), "listen on "+busy) {
		t.Fatalf("ListenAndServe error = %v, want a listen error for %s", err, busy)
	}
	m.mu.Lock()
	listen := m.listen
	m.mu.Unlock()
	if listen != busy {
		t.Errorf("listen = %q, want %q: an explicit address must not change", listen, busy)
	}
	if got := savedListenIn(t, root); got != "" {
		t.Errorf("saved listen = %q, want none: nothing may be saved for a failed explicit address", got)
	}
}
