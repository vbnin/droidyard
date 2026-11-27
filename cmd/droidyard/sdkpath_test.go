package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// busyListen holds a loopback port open and returns its address. serve builds
// the server first and then fails to bind that port, so a test sees what serve
// set up without a real server ever running.
func busyListen(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String()
}

// saveSDKPathIn writes a state.json whose only setting is sdkPath.
func saveSDKPathIn(t *testing.T, root, sdk string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"config": map[string]string{"sdkPath": sdk}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The server creates a saved SDK folder at startup, and never creates the -sdk
// folder. So a saved folder that is missing afterwards was not the one used.
func TestServeSDKFlagBeatsSavedFolder(t *testing.T) {
	root := t.TempDir()
	saved := filepath.Join(t.TempDir(), "saved")
	flagDir := filepath.Join(t.TempDir(), "flag")
	saveSDKPathIn(t, root, saved)

	code, _, errOut := runCLI(t, "", "serve", "-listen", busyListen(t), "-root", root, "-sdk", flagDir)
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "listen on") {
		t.Fatalf("serve did not get as far as the bind step: stderr = %q", errOut)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("the saved SDK folder was used although -sdk was given (stat err %v)", err)
	}
}

func TestServeUsesSavedSDKFolderWithoutFlag(t *testing.T) {
	root := t.TempDir()
	saved := filepath.Join(t.TempDir(), "saved")
	saveSDKPathIn(t, root, saved)

	code, _, errOut := runCLI(t, "", "serve", "-listen", busyListen(t), "-root", root)
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "listen on") {
		t.Fatalf("serve did not get as far as the bind step: stderr = %q", errOut)
	}
	if info, err := os.Stat(saved); err != nil || !info.IsDir() {
		t.Errorf("the saved SDK folder was not used at startup: %v", err)
	}
}
