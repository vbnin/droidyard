package main

import (
	"net"
	"os"
	"strings"
	"testing"
)

// TestMain keeps every test in this package away from the user's live server
// (127.0.0.1:9001) and his real home folder. The default address points at a
// port that was free a moment ago and is closed again, and HOME points at a
// temp dir, so anything that falls back to the default reaches nothing real.
func TestMain(m *testing.M) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Stderr.WriteString("test guard: cannot pick a dead port: " + err.Error() + "\n")
		os.Exit(1)
	}
	deadAddr := ln.Addr().String()
	ln.Close()
	defaultAddr = "http://" + deadAddr

	tmpHome, err := os.MkdirTemp("", "droidyard-test-home-")
	if err != nil {
		os.Stderr.WriteString("test guard: cannot create temp home: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Setenv("HOME", tmpHome)
	os.Unsetenv("DROIDYARD_ADDR")
	// A test server started here must not fetch the latest release from GitHub.
	os.Setenv("DROIDYARD_NO_UPDATE_CHECK", "1")

	code := m.Run()

	os.RemoveAll(tmpHome)
	os.Exit(code)
}

// TestUpdateCheckIsOffInTests fails if TestMain did not turn the update check
// off. Without it a server started by a test could reach GitHub.
func TestUpdateCheckIsOffInTests(t *testing.T) {
	if os.Getenv("DROIDYARD_NO_UPDATE_CHECK") == "" {
		t.Fatal("DROIDYARD_NO_UPDATE_CHECK is not set: a test here could reach GitHub")
	}
}

// TestDefaultAddrIsNotTheLiveServer fails if TestMain did not move the default
// address off 9001, or if HOME is not a temp dir.
func TestDefaultAddrIsNotTheLiveServer(t *testing.T) {
	if strings.Contains(defaultAddr, ":9001") {
		t.Fatalf("defaultAddr %q points at the live server port 9001", defaultAddr)
	}
	home := os.Getenv("HOME")
	if !strings.HasPrefix(home, os.TempDir()) &&
		!strings.HasPrefix(home, "/var/folders") &&
		!strings.HasPrefix(home, "/private/var/folders") {
		t.Fatalf("HOME %q is not a temp dir", home)
	}
}
