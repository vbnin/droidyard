package server

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestListenAndServeRemovesCloneTemp: a clone temp folder left by a crashed
// copy is gone once the server is answering, and the server still starts.
func TestListenAndServeRemovesCloneTemp(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(m.emu.AVDHome, ".old.clone-tmp")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()

	waitForAPI(t, "http://"+addr)
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("leftover clone folder still there after start: stat err = %v", err)
	}

	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Errorf("ListenAndServe: %v", err)
	}
}

// freeAddr returns a loopback address with a free port.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// waitForAPI polls GET /api/info until the server answers or the deadline passes.
func waitForAPI(t *testing.T, base string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/api/info")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server at %s did not become ready", base)
}

func waitForReturn(t *testing.T, errc <-chan error) error {
	t.Helper()
	select {
	case err := <-errc:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("ListenAndServe did not return after shutdown was requested")
		return nil
	}
}

func TestListenAndServeStopsWhenContextIsCancelled(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()
	base := "http://" + addr
	waitForAPI(t, base)

	// An open event stream must not hold up shutdown.
	streamCtx, streamCancel := context.WithCancel(context.Background())
	defer streamCancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, base+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe after cancel: %v", err)
	}
	if _, err := (&http.Client{Timeout: time.Second}).Get(base + "/api/info"); err == nil {
		t.Error("server still answers after shutdown")
	}
}

func TestStopEndpointEndsListenAndServe(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	base := "http://" + addr
	waitForAPI(t, base)

	resp, err := http.Post(base+"/api/server/stop", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/server/stop: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("stop status: got %d", resp.StatusCode)
	}
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe after stop: %v", err)
	}
}

func TestListenAndServeFailsOnBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m, err := New(Options{Listen: ln.Addr().String(), Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ListenAndServe(context.Background()); err == nil {
		t.Fatal("ListenAndServe succeeded on a port that is already in use")
	}
}

func TestNewListenValidation(t *testing.T) {
	cases := []struct {
		addr    string
		want    string
		wantErr bool
	}{
		{"", defaultListen, false},
		{"localhost:9001", "localhost:9001", false},
		{"[::1]:9001", "[::1]:9001", false},
		{"127.0.0.1:0", "127.0.0.1:0", false},
		{"0.0.0.0:9001", "", true},
		{":9001", "", true},
		{"192.168.1.5:9001", "", true},
		{"example.com:9001", "", true},
		{"127.0.0.1:notaport", "", true},
		{"127.0.0.1:70000", "", true},
		{"127.0.0.1", "", true},
	}
	for _, tc := range cases {
		m, err := New(Options{Listen: tc.addr, Root: t.TempDir()})
		if tc.wantErr {
			if err == nil {
				t.Errorf("Listen %q: accepted, want error", tc.addr)
			}
			continue
		}
		if err != nil {
			t.Errorf("Listen %q: %v", tc.addr, err)
			continue
		}
		if m.listen != tc.want {
			t.Errorf("Listen %q: got %q, want %q", tc.addr, m.listen, tc.want)
		}
	}
}

func TestNewRequiresRoot(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("New accepted an empty Root")
	}
}

func TestNewCreatesRootAbsolute(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "data")
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m.root != root || !filepath.IsAbs(m.root) {
		t.Errorf("root: got %q, want absolute %q", m.root, root)
	}
	if !strings.HasSuffix(m.statePath, stateFileName) {
		t.Errorf("statePath: got %q", m.statePath)
	}
}

func TestAVDPathStartupPrecedence(t *testing.T) {
	t.Run("default without saved folder", func(t *testing.T) {
		root := t.TempDir()
		m, err := New(Options{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(root, "avd"); m.emu.AVDHome != want {
			t.Errorf("emu.AVDHome = %q, want %q", m.emu.AVDHome, want)
		}
	})

	t.Run("saved folder is used and created", func(t *testing.T) {
		root := t.TempDir()
		saved := filepath.Join(t.TempDir(), "avd-saved")
		saveAVDPathState(t, root, saved)
		m, err := New(Options{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if m.emu.AVDHome != saved {
			t.Errorf("emu.AVDHome = %q, want %q", m.emu.AVDHome, saved)
		}
		if info, err := os.Stat(saved); err != nil || !info.IsDir() {
			t.Errorf("saved folder not created: %v", err)
		}
		// The SDK folder is not affected by avdPath.
		if want := filepath.Join(root, "sdk"); m.sdkRoot != want {
			t.Errorf("sdkRoot = %q, want the default %q", m.sdkRoot, want)
		}
	})
}

func TestAVDPathInvalidSavedValueIsIgnored(t *testing.T) {
	var logs bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(orig) })

	// A file where the folder should be: it cannot hold AVDs.
	fileBase := t.TempDir()
	plainFile := filepath.Join(fileBase, "plain")
	writeTestFile(t, plainFile, "x")

	cases := []struct {
		name      string
		saved     string
		wantSaved string // cfg.AVDPath after load
		wantLog   bool   // the folder was refused and a line was logged
	}{
		{"relative", "avd/devices", "", true},
		{"control character", "/tmp/a\u0001b", "", true},
		{"too long", "/" + strings.Repeat("a", 400), "", true},
		{"a file, not a folder", plainFile, plainFile, true},
		{"under a file, cannot be created", filepath.Join(plainFile, "avd"), filepath.Join(plainFile, "avd"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			root := t.TempDir()
			saveAVDPathState(t, root, tc.saved)
			m, err := New(Options{Root: root})
			if err != nil {
				t.Fatalf("New failed on a bad saved AVD folder: %v", err)
			}
			if want := filepath.Join(root, "avd"); m.emu.AVDHome != want {
				t.Errorf("emu.AVDHome = %q, want the default %q", m.emu.AVDHome, want)
			}
			if m.cfg.AVDPath != tc.wantSaved {
				t.Errorf("cfg.AVDPath = %q, want %q", m.cfg.AVDPath, tc.wantSaved)
			}
			if tc.wantLog && !strings.Contains(logs.String(), "saved AVD folder") {
				t.Errorf("no log line for the ignored folder; log = %q", logs.String())
			}
		})
	}
}
