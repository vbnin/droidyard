package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"droidyard/internal/emulator"
)

// newADBTestManager is New with no listen address, so nothing binds a port.
func newADBTestManager(t *testing.T, adbPort int) *Manager {
	t.Helper()
	m, err := New(Options{Root: t.TempDir(), ADBPort: adbPort})
	if err != nil {
		t.Fatalf("New(ADBPort: %d): %v", adbPort, err)
	}
	return m
}

func TestADBPortDefaultReachesEnv(t *testing.T) {
	m := newADBTestManager(t, 0)
	if m.emu.ADBPort != emulator.DefaultADBPort {
		t.Fatalf("emu.ADBPort = %d, want %d", m.emu.ADBPort, emulator.DefaultADBPort)
	}
	if !slices.Contains(m.emu.Environ(), "ANDROID_ADB_SERVER_PORT=5038") {
		t.Fatalf("Environ() lacks ANDROID_ADB_SERVER_PORT=5038: %v", m.emu.Environ())
	}
}

func TestADBPortOverrideReachesEnv(t *testing.T) {
	m := newADBTestManager(t, 5100)
	if m.emu.ADBPort != 5100 {
		t.Fatalf("emu.ADBPort = %d, want 5100", m.emu.ADBPort)
	}
	if !slices.Contains(m.emu.Environ(), "ANDROID_ADB_SERVER_PORT=5100") {
		t.Fatalf("Environ() lacks ANDROID_ADB_SERVER_PORT=5100: %v", m.emu.Environ())
	}
}

func TestADBPortOptionRefusesBadPorts(t *testing.T) {
	for _, port := range []int{-1, 1, 80, 1023, 5037, 65536, 70000} {
		if _, err := New(Options{Root: t.TempDir(), ADBPort: port}); err == nil {
			t.Errorf("New(ADBPort: %d) succeeded, want an error", port)
		}
	}
}

func TestParseADBPortTable(t *testing.T) {
	cases := []struct {
		text    string
		want    int
		wantErr bool
	}{
		{"", 0, true},
		{"abc", 0, true},
		{"80", 0, true},
		{"1023", 0, true},
		{"5037", 0, true},
		{"70000", 0, true},
		{"65536", 0, true},
		{" 5100", 0, true},
		{"1024", 1024, false},
		{"5100", 5100, false},
		{"65535", 65535, false},
	}
	for _, tc := range cases {
		got, err := ParseADBPort(tc.text)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseADBPort(%q) = %d, want an error", tc.text, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ParseADBPort(%q) = %d, %v; want %d", tc.text, got, err, tc.want)
		}
	}
}

func TestInfoShowsADBPort(t *testing.T) {
	m := newADBTestManager(t, 5100)
	rec := call(t, m, http.MethodGet, "/api/info", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var info struct {
		ADBPort int `json:"adbPort"`
	}
	decode(t, rec, &info)
	if info.ADBPort != 5100 {
		t.Fatalf("adbPort = %d, want 5100 (body %s)", info.ADBPort, rec.Body.String())
	}
}

func TestInfoShowsDefaultADBPort(t *testing.T) {
	m := newADBTestManager(t, 0)
	var raw map[string]json.RawMessage
	rec := call(t, m, http.MethodGet, "/api/info", "", nil)
	wantStatus(t, rec, http.StatusOK)
	decode(t, rec, &raw)
	if string(raw["adbPort"]) != "5038" {
		t.Fatalf("adbPort = %s, want 5038", raw["adbPort"])
	}
}
