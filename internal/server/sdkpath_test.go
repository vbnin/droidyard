package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// saveSDKPathState writes a state.json whose only setting is sdkPath.
func saveSDKPathState(t *testing.T, root, sdkPath string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"config": map[string]string{"sdkPath": sdkPath}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, stateFileName), string(data))
}

// postSDKPath sends POST /api/config with the given sdkPath, encoded as JSON so
// control characters reach the server exactly as written.
func postSDKPath(t *testing.T, m *Manager, sdkPath string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"sdkPath": sdkPath})
	if err != nil {
		t.Fatal(err)
	}
	return call(t, m, http.MethodPost, "/api/config", string(body), nil)
}

func TestSDKPathValidation(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a-file")
	writeTestFile(t, file, "not a folder")

	bad := []struct {
		name string
		path string
		want string // a fragment of the error message
	}{
		{"relative", "sdk/android", "absolute"},
		{"dot dot", "/a/../b", "clean"},
		{"trailing slash", "/a/", "clean"},
		{"control character", "/tmp/a\u0001b", "control"},
		{"newline", "/tmp/a\nb", "control"},
		{"NUL", "/tmp/a\u0000b", "control"},
		{"too long", "/" + strings.Repeat("a", 400), "at most 400"},
		{"file, not a folder", file, "folder"},
	}
	for _, tc := range bad {
		rec := postSDKPath(t, m, tc.path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", tc.name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), "sdkPath") || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body %q does not name sdkPath and %q", tc.name, rec.Body.String(), tc.want)
		}
		if m.cfg.SDKPath != "" {
			t.Errorf("%s: a refused path was saved: %q", tc.name, m.cfg.SDKPath)
		}
	}

	// 400 bytes is the limit, so a path of exactly that length is accepted. It
	// has short parts: one name over 255 bytes is refused by the file system.
	exact := "/" + strings.Repeat("abcdefgh/", 44) + "abc"
	if len(exact) != 400 {
		t.Fatalf("test path is %d bytes, want 400", len(exact))
	}
	wantStatus(t, postSDKPath(t, m, exact), http.StatusOK)

	// A folder that does not exist yet is allowed: the install creates it.
	missing := filepath.Join(root, "not-yet")
	wantStatus(t, postSDKPath(t, m, missing), http.StatusOK)
	if m.cfg.SDKPath != missing {
		t.Errorf("saved sdkPath = %q, want %q", m.cfg.SDKPath, missing)
	}

	// An existing directory is allowed.
	existing := t.TempDir()
	wantStatus(t, postSDKPath(t, m, existing), http.StatusOK)

	// An empty value clears the setting.
	rec := postSDKPath(t, m, "")
	wantStatus(t, rec, http.StatusOK)
	if m.cfg.SDKPath != "" {
		t.Errorf("empty sdkPath did not clear: %q", m.cfg.SDKPath)
	}
}

func TestSDKPathPostAppliesOnRestartOnly(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	before := m.sdkRoot
	target := filepath.Join(t.TempDir(), "sdk-later")
	wantStatus(t, postSDKPath(t, m, target), http.StatusOK)
	if m.sdkRoot != before {
		t.Errorf("active SDK folder changed to %q before a restart", m.sdkRoot)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("saving the path created it (err %v); it must wait for a start", err)
	}

	// The next start reads the saved value.
	m2, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m2.sdkRoot != target {
		t.Errorf("after restart sdkRoot = %q, want %q", m2.sdkRoot, target)
	}
	if m2.emu.SDKRoot != target {
		t.Errorf("after restart emu.SDKRoot = %q, want %q", m2.emu.SDKRoot, target)
	}
}

func TestSDKPathPrecedence(t *testing.T) {
	flagDir := filepath.Join(t.TempDir(), "flag")
	savedDir := filepath.Join(t.TempDir(), "saved")

	t.Run("flag beats saved", func(t *testing.T) {
		root := t.TempDir()
		saveSDKPathState(t, root, savedDir)
		m, err := New(Options{Root: root, SDKRoot: flagDir})
		if err != nil {
			t.Fatal(err)
		}
		if m.sdkRoot != flagDir || m.emu.SDKRoot != flagDir {
			t.Errorf("sdkRoot = %q, emu.SDKRoot = %q, want %q", m.sdkRoot, m.emu.SDKRoot, flagDir)
		}
		// The saved folder is not used, so the startup check never touches it.
		if _, err := os.Stat(savedDir); !os.IsNotExist(err) {
			t.Errorf("the saved folder was used although -sdk was given (stat err %v)", err)
		}
	})

	t.Run("saved beats default", func(t *testing.T) {
		root := t.TempDir()
		saveSDKPathState(t, root, savedDir)
		m, err := New(Options{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if m.sdkRoot != savedDir || m.emu.SDKRoot != savedDir {
			t.Errorf("sdkRoot = %q, emu.SDKRoot = %q, want %q", m.sdkRoot, m.emu.SDKRoot, savedDir)
		}
		// A missing saved folder is created at startup.
		if info, err := os.Stat(savedDir); err != nil || !info.IsDir() {
			t.Errorf("saved folder not created: %v", err)
		}
	})

	t.Run("default without saved or flag", func(t *testing.T) {
		root := t.TempDir()
		m, err := New(Options{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(root, "sdk")
		if m.sdkRoot != want || m.emu.SDKRoot != want {
			t.Errorf("sdkRoot = %q, emu.SDKRoot = %q, want %q", m.sdkRoot, m.emu.SDKRoot, want)
		}
	})
}

func TestSDKPathInfoFields(t *testing.T) {
	root := t.TempDir()
	saved := t.TempDir()
	saveSDKPathState(t, root, saved)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		SDKPath      string `json:"sdkPath"`
		SDKSavedPath string `json:"sdkSavedPath"`
	}
	decode(t, call(t, m, http.MethodGet, "/api/info", "", nil), &info)
	if info.SDKPath != saved || info.SDKSavedPath != saved {
		t.Fatalf("info = %+v, want both %q", info, saved)
	}

	// After a change the active folder stays and the saved one moves on.
	next := filepath.Join(t.TempDir(), "next")
	wantStatus(t, postSDKPath(t, m, next), http.StatusOK)
	decode(t, call(t, m, http.MethodGet, "/api/info", "", nil), &info)
	if info.SDKPath != saved {
		t.Errorf("sdkPath = %q, want the active %q until restart", info.SDKPath, saved)
	}
	if info.SDKSavedPath != next {
		t.Errorf("sdkSavedPath = %q, want %q", info.SDKSavedPath, next)
	}

	// With nothing saved the saved field is an empty string, not missing.
	m3, err := New(Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	decode(t, call(t, m3, http.MethodGet, "/api/info", "", nil), &raw)
	if v, ok := raw["sdkSavedPath"]; !ok || v != "" {
		t.Errorf("sdkSavedPath = %#v (present %v), want empty string", v, ok)
	}
	if raw["sdkPath"] != filepath.Join(m3.root, "sdk") {
		t.Errorf("sdkPath = %#v, want the default folder", raw["sdkPath"])
	}
}

func TestSDKPathOldStateFileLoadsWithDefault(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName), `{"config":{"maxRunning":2}}`)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m.cfg.SDKPath != "" {
		t.Errorf("cfg.SDKPath = %q, want empty", m.cfg.SDKPath)
	}
	if m.sdkRoot != filepath.Join(root, "sdk") {
		t.Errorf("sdkRoot = %q, want the default", m.sdkRoot)
	}
	var raw map[string]any
	decode(t, call(t, m, http.MethodGet, "/api/config", "", nil), &raw)
	if v, ok := raw["sdkPath"]; !ok || v != "" {
		t.Errorf("GET /api/config sdkPath = %#v (present %v), want empty string", v, ok)
	}
}

func TestSDKPathInvalidSavedValueIsIgnored(t *testing.T) {
	var logs bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(orig) })

	// A file where the folder should be: its contents are not a SDK folder.
	fileBase := t.TempDir()
	plainFile := filepath.Join(fileBase, "plain")
	writeTestFile(t, plainFile, "x")

	cases := []struct {
		name      string
		saved     string
		wantSaved string // cfg.SDKPath after load
	}{
		{"relative", "sdk/android", ""},
		{"control character", "/tmp/a\u0001b", ""},
		{"too long", "/" + strings.Repeat("a", 400), ""},
		{"a file, not a folder", plainFile, plainFile},
		{"under a file, cannot be created", filepath.Join(plainFile, "sdk"), filepath.Join(plainFile, "sdk")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			root := t.TempDir()
			saveSDKPathState(t, root, tc.saved)
			m, err := New(Options{Root: root})
			if err != nil {
				t.Fatalf("New failed on a bad saved SDK folder: %v", err)
			}
			if want := filepath.Join(root, "sdk"); m.sdkRoot != want || m.emu.SDKRoot != want {
				t.Errorf("sdkRoot = %q, emu.SDKRoot = %q, want the default %q", m.sdkRoot, m.emu.SDKRoot, want)
			}
			if m.cfg.SDKPath != tc.wantSaved {
				t.Errorf("cfg.SDKPath = %q, want %q", m.cfg.SDKPath, tc.wantSaved)
			}
			if !strings.Contains(logs.String(), "saved SDK folder") {
				t.Errorf("no log line for the ignored folder; log = %q", logs.String())
			}
		})
	}
}
