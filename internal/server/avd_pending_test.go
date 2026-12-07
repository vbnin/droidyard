package server

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// setPendingAVDFolder saves a virtual devices folder that differs from the one
// in use, as a save without a restart does. It returns the saved folder, which
// does not exist on disk.
func setPendingAVDFolder(t *testing.T, m *Manager) string {
	t.Helper()
	saved := filepath.Join(t.TempDir(), "new-avd")
	m.mu.Lock()
	m.cfg.AVDPath = saved
	m.mu.Unlock()
	return saved
}

// diskListing returns the names in dir, or nil when dir does not exist.
func diskListing(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// assertPendingNothingWritten fails when the folder in use changed, or when the
// saved folder was created.
func assertPendingNothingWritten(t *testing.T, m *Manager, saved string, before []string) {
	t.Helper()
	if after := diskListing(t, m.emu.AVDHome); !reflect.DeepEqual(before, after) {
		t.Errorf("folder in use changed: before %v, after %v", before, after)
	}
	// A saved path that is a regular file (the unusable case) stays a file.
	if info, err := os.Stat(saved); err == nil && info.IsDir() {
		t.Errorf("saved folder %s was created", saved)
	}
}

// unusableMsg is the exact answer while the saved folder cannot be used.
func unusableMsg(saved, reason string) string {
	return "The virtual devices folder " + saved + " cannot be used (" + reason + "). Change it in Configuration, Android SDK Settings."
}

// unusableAVDFolderServer starts a server whose saved virtual devices folder is
// a regular file. The first start creates a stopped device, "kept", on Root/avd,
// and saves the bad folder. The second start is the real New path: it ignores
// the folder, records the reason and runs on Root/avd. It returns that server
// and the saved path.
func unusableAVDFolderServer(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	sdk := filepath.Join(t.TempDir(), "sdk")
	ctl := filepath.Join(t.TempDir(), "ctl")
	writeFakeSDK(t, sdk, ctl)
	saved := filepath.Join(t.TempDir(), "not-a-folder")
	writeTestFile(t, saved, "a file, not a folder\n")

	first, err := New(Options{Root: root, SDKRoot: sdk})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { settleEmulators(t, first) })
	first.hostMem = func() uint64 { return 16 << 30 }
	first.freeBytes = func(string) (int64, error) { return 100 << 30, nil }
	createViaAPI(t, first, "kept")
	first.mu.Lock()
	first.cfg.AVDPath = saved
	err = first.saveLocked()
	first.mu.Unlock()
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	m, err := New(Options{Root: root, SDKRoot: sdk})
	if err != nil {
		t.Fatalf("New after save: %v", err)
	}
	t.Cleanup(func() { settleEmulators(t, m) })
	m.hostMem = func() uint64 { return 16 << 30 }
	m.freeBytes = func(string) (int64, error) { return 100 << 30, nil }
	m.mu.Lock()
	m.cfg.MaxRunning = 4
	m.mu.Unlock()
	if m.avdIgnoredErr == "" {
		t.Fatal("New did not record that it ignored the saved folder")
	}
	if m.emu.AVDHome != filepath.Join(root, "avd") {
		t.Fatalf("in use %s, want Root/avd", m.emu.AVDHome)
	}
	return m, saved
}

func TestCreateRefusedWhenSavedAVDFolderCannotBeUsed(t *testing.T) {
	m, saved := unusableAVDFolderServer(t)
	before := diskListing(t, m.emu.AVDHome)

	rec := call(t, m, http.MethodPost, "/api/device/create", createBody("blocked-dev", 2048, 6), nil)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if want := unusableMsg(saved, "not a directory"); out["error"] != want {
		t.Errorf("message %q, want %q", out["error"], want)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 1 {
		t.Errorf("devices %d, want only the kept device", n)
	}
}

func TestCloneRefusedWhenSavedAVDFolderCannotBeUsed(t *testing.T) {
	m, saved := unusableAVDFolderServer(t)
	m.mu.Lock()
	id := m.devices[0].ID
	m.mu.Unlock()
	before := diskListing(t, m.emu.AVDHome)

	_, err := m.cloneDevice(id, "blocked-copy")
	if cloneStatus(err) != http.StatusConflict {
		t.Fatalf("clone: %v, want 409", err)
	}
	if want := unusableMsg(saved, "not a directory"); err.Error() != want {
		t.Errorf("message %q, want %q", err.Error(), want)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 1 {
		t.Errorf("devices %d, want only the kept device", n)
	}
}

func TestAgentCreateRefusedWhenSavedAVDFolderCannotBeUsed(t *testing.T) {
	m, saved := unusableAVDFolderServer(t)
	enableAgents(t, m, true, "kept")
	token := agentTokenFor(t, m, "bot")
	before := diskListing(t, m.emu.AVDHome)

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
		`{"template":"kept","label":"ci","wait":false}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if want := unusableMsg(saved, "not a directory"); out["error"] != want || out["code"] != "conflict" {
		t.Errorf("answer %v, want error %q and code conflict", out, want)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 1 {
		t.Errorf("devices %d, want only the kept device", n)
	}
}

func TestInfoReportsUnusableAVDFolder(t *testing.T) {
	m, saved := unusableAVDFolderServer(t)
	rec := call(t, m, http.MethodGet, "/api/info", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var info infoView
	decode(t, rec, &info)
	if info.AVDError != "not a directory" {
		t.Errorf("avdError %q, want %q", info.AVDError, "not a directory")
	}
	if info.AVDSavedPath != saved || info.AVDPath != m.emu.AVDHome {
		t.Errorf("saved %q in use %q, want %q and %q", info.AVDSavedPath, info.AVDPath, saved, m.emu.AVDHome)
	}
}

func TestInfoAVDErrorIsEmptyNormally(t *testing.T) {
	m, _ := newTestServer(t)
	rec := call(t, m, http.MethodGet, "/api/info", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"avdError":""`) {
		t.Errorf("info %s: want an empty avdError", rec.Body.String())
	}
}

func TestUnusableAVDFolderClearedIsAllowed(t *testing.T) {
	m, _ := unusableAVDFolderServer(t)
	m.mu.Lock()
	m.cfg.AVDPath = ""
	m.mu.Unlock()
	if msg := m.avdFolderRefusal(); msg != "" {
		t.Fatalf("refused with %q after the saved folder was cleared", msg)
	}
	rec := call(t, m, http.MethodPost, "/api/device/create", createBody("after-clear", 2048, 6), nil)
	wantStatus(t, rec, http.StatusOK)
}

func TestAVDFolderChangedAfterUnusableIsRestartPending(t *testing.T) {
	m, _ := unusableAVDFolderServer(t)
	m.mu.Lock()
	m.cfg.AVDPath = t.TempDir()
	m.mu.Unlock()
	if msg := m.avdFolderRefusal(); msg != avdFolderPendingMsg {
		t.Errorf("refusal %q, want the restart message", msg)
	}
}

func TestAVDFolderPendingOnlyWhenSavedFolderDiffers(t *testing.T) {
	m, _ := newTestServer(t)
	inUse := m.emu.AVDHome
	custom := t.TempDir()
	cases := []struct {
		name  string
		inUse string
		saved string
		want  bool
	}{
		{"default folder, nothing saved", inUse, "", false},
		{"default folder, same folder saved", inUse, inUse, false},
		{"default folder, same folder saved with a trailing slash", inUse, inUse + string(filepath.Separator), false},
		{"default folder, other folder saved", inUse, custom, true},
		{"custom folder in use, default saved", custom, "", true},
		{"custom folder in use, same folder saved", custom, custom, false},
	}
	for _, c := range cases {
		m.emu.AVDHome = c.inUse
		m.mu.Lock()
		m.cfg.AVDPath = c.saved
		m.mu.Unlock()
		if got := m.avdFolderRefusal() != ""; got != c.want {
			t.Errorf("%s: refused = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCreateRefusedWhileAVDFolderPending(t *testing.T) {
	m, _ := newTestServer(t)
	saved := setPendingAVDFolder(t, m)
	before := diskListing(t, m.emu.AVDHome)

	rec := call(t, m, http.MethodPost, "/api/device/create", createBody("pending-dev", 2048, 6), nil)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["error"] != avdFolderPendingMsg {
		t.Errorf("message %q, want %q", out["error"], avdFolderPendingMsg)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 0 {
		t.Errorf("devices %d, want 0", n)
	}
}

func TestCloneRefusedWhileAVDFolderPending(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "pending-src")
	saved := setPendingAVDFolder(t, m)
	before := diskListing(t, m.emu.AVDHome)

	_, err := m.cloneDevice(src.ID, "pending-copy")
	if cloneStatus(err) != http.StatusConflict {
		t.Fatalf("clone while pending: %v, want 409", err)
	}
	if err.Error() != avdFolderPendingMsg {
		t.Errorf("message %q, want %q", err.Error(), avdFolderPendingMsg)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 1 {
		t.Errorf("devices %d, want only the source", n)
	}
}

func TestAgentCreateRefusedWhileAVDFolderPending(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	saved := setPendingAVDFolder(t, m)
	before := diskListing(t, m.emu.AVDHome)

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","label":"ci","wait":false}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["error"] != avdFolderPendingMsg || out["code"] != "conflict" {
		t.Errorf("answer %v, want error %q and code conflict", out, avdFolderPendingMsg)
	}
	assertPendingNothingWritten(t, m, saved, before)
	if n := deviceCount(m); n != 1 {
		t.Errorf("devices %d, want only the template", n)
	}
}

func TestCreateAndCloneUnchangedWithoutPendingFolder(t *testing.T) {
	m, _ := newTestServer(t)
	// The saved folder is the folder in use, as after a restart that applied it.
	m.mu.Lock()
	m.cfg.AVDPath = m.emu.AVDHome
	m.mu.Unlock()
	if m.avdFolderRefusal() != "" {
		t.Fatal("saved folder is the folder in use: nothing should be pending")
	}
	src := createViaAPI(t, m, "plain-src")
	if _, err := m.cloneDevice(src.ID, "plain-copy"); err != nil {
		t.Fatalf("clone with no pending folder: %v", err)
	}
	if n := deviceCount(m); n != 2 {
		t.Errorf("devices %d, want 2", n)
	}
}
