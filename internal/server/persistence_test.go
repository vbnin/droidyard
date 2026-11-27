package server

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	m, err := New(Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return m
}

func saveForTest(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.saveLocked(); err != nil {
		t.Fatalf("saveLocked: %v", err)
	}
}

func TestStateRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.cfg.MaxRunning = 3
	m.devices = append(m.devices, Device{
		ID:        "d-1a2b3c",
		Name:      "pixel-test",
		Image:     "system-images;android-35;google_apis;arm64-v8a",
		Profile:   "pixel_6",
		RAMMB:     2048,
		DiskGB:    6,
		Port:      5570,
		State:     DeviceStopped,
		CreatedAt: time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC),
	})
	saveForTest(t, m)

	again, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !reflect.DeepEqual(again.cfg, m.cfg) {
		t.Errorf("config: got %+v, want %+v", again.cfg, m.cfg)
	}
	if !reflect.DeepEqual(again.devices, m.devices) {
		t.Errorf("devices: got %+v, want %+v", again.devices, m.devices)
	}
}

func TestStateFileUsesContractKeys(t *testing.T) {
	m := newTestManager(t)
	saveForTest(t, m)
	data, err := os.ReadFile(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"config"`, `"maxRunning"`, `"devices"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("state.json lacks %s:\n%s", key, data)
		}
	}
}

func TestMissingFieldsGetDefaults(t *testing.T) {
	cases := map[string]string{
		"no config key":       `{"devices":[{"id":"d-1","name":"old"}]}`,
		"empty config":        `{"config":{},"devices":[{"id":"d-1","name":"old"}]}`,
		"null config":         `{"config":null,"devices":[{"id":"d-1","name":"old","state":""}]}`,
		"zero maxRunning":     `{"config":{"maxRunning":0},"devices":[{"id":"d-1","name":"old"}]}`,
		"out of range config": `{"config":{"maxRunning":500},"devices":[{"id":"d-1","name":"old"}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			if err := os.WriteFile(m.statePath, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := m.load(); err != nil {
				t.Fatalf("load: %v", err)
			}
			if m.cfg.MaxRunning < minMaxRunning || m.cfg.MaxRunning > maxMaxRunning {
				t.Errorf("maxRunning %d outside [%d, %d]", m.cfg.MaxRunning, minMaxRunning, maxMaxRunning)
			}
			if len(m.devices) != 1 {
				t.Fatalf("devices: got %d, want 1", len(m.devices))
			}
			if m.devices[0].State != DeviceStopped {
				t.Errorf("state: got %q, want %q", m.devices[0].State, DeviceStopped)
			}
		})
	}
}

func TestMissingMaxRunningUsesDefaultFour(t *testing.T) {
	m := newTestManager(t)
	if err := os.WriteFile(m.statePath, []byte(`{"config":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	if m.cfg.MaxRunning != 4 {
		t.Errorf("maxRunning: got %d, want default 4", m.cfg.MaxRunning)
	}
}

func TestExplicitMaxRunningIsKept(t *testing.T) {
	m := newTestManager(t)
	if err := os.WriteFile(m.statePath, []byte(`{"config":{"maxRunning":2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	if m.cfg.MaxRunning != 2 {
		t.Errorf("maxRunning: got %d, want 2", m.cfg.MaxRunning)
	}
}

func TestUnknownFieldsAreIgnored(t *testing.T) {
	m := newTestManager(t)
	body := `{
		"config": {"maxRunning": 2, "futureKnob": true},
		"devices": [{"id": "d-1", "name": "a", "state": "stopped", "futureField": {"x": 1}}],
		"someNewTopLevel": [1, 2, 3]
	}`
	if err := os.WriteFile(m.statePath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatalf("load with unknown fields: %v", err)
	}
	if m.cfg.MaxRunning != 2 || len(m.devices) != 1 || m.devices[0].ID != "d-1" {
		t.Errorf("known fields not loaded: cfg=%+v devices=%+v", m.cfg, m.devices)
	}
}

func TestCorruptStateIsNotOverwritten(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, stateFileName)
	const corrupt = "{ this is not json"
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Root: root}); err == nil {
		t.Fatal("New accepted a corrupt state file")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != corrupt {
		t.Errorf("corrupt state file was modified: %q", got)
	}
}

func TestSaveWritesMode0600AndNoTempFiles(t *testing.T) {
	// New creates this directory itself, so it gets the 0700 mode.
	m, err := New(Options{Root: filepath.Join(t.TempDir(), "data")})
	if err != nil {
		t.Fatal(err)
	}
	saveForTest(t, m)
	saveForTest(t, m)

	fi, err := os.Stat(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("state.json mode: got %o, want 600", perm)
	}
	di, err := os.Stat(m.root)
	if err != nil {
		t.Fatal(err)
	}
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Errorf("root mode: got %o, want 700", perm)
	}
	entries, err := os.ReadDir(m.root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// control.key is the server's own secret; it is the only other file.
	if len(names) != 2 || names[0] != "control.key" || names[1] != stateFileName {
		t.Errorf("root contains %v, want control.key and %s", names, stateFileName)
	}
}

func TestWriteFileAtomicReplacesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := writeFileAtomic(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second" {
		t.Errorf("content: got %q, want %q", got, "second")
	}
}

func TestWriteFileAtomicKeepsOldFileOnFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the failure cannot be forced")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := writeFileAtomic(path, []byte("new")); err == nil {
		t.Fatal("writeFileAtomic succeeded in a read-only directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("old file changed after failed write: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp file left behind: %d entries", len(entries))
	}
}
