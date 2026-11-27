package server

import (
	"errors"
	"net/http"
	"os"
	"runtime"
	"testing"

	"droidyard/internal/sdk"
)

func getSetup(t *testing.T, m *Manager) setupView {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/setup/check", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var v setupView
	decode(t, rec, &v)
	return v
}

func TestSetupCheckEnoughSpace(t *testing.T) {
	m := newSDKManager(t, "")
	var asked string
	m.freeBytes = func(p string) (int64, error) { asked = p; return recommendedFreeBytes, nil }
	v := getSetup(t, m)
	if asked != m.root {
		t.Errorf("free space measured at %q, want the data folder %q", asked, m.root)
	}
	s := v.Storage
	if s.Path != m.root || s.SDKPath != m.sdkRoot || s.AVDPath != m.emu.AVDHome {
		t.Errorf("paths = %q %q %q", s.Path, s.SDKPath, s.AVDPath)
	}
	if s.RequiredBytes != 10<<30 || s.FreeBytes != recommendedFreeBytes || !s.Enough || !s.Exists || s.Error != "" {
		t.Errorf("storage = %+v, want exactly enough, existing and no error", s)
	}
	if v.Host.Arch != runtime.GOARCH {
		t.Errorf("host arch = %q, want %q", v.Host.Arch, runtime.GOARCH)
	}
	if v.Prereq.Emulator || v.Prereq.PlatformTools || v.Prereq.Ready {
		t.Errorf("prereq = %+v on an empty SDK", v.Prereq)
	}
}

func TestSetupCheckNotEnoughSpace(t *testing.T) {
	m := newSDKManager(t, "")
	m.freeBytes = func(string) (int64, error) { return recommendedFreeBytes - 1, nil }
	s := getSetup(t, m).Storage
	if s.Enough || s.FreeBytes != recommendedFreeBytes-1 || s.Error != "" {
		t.Errorf("storage = %+v, want not enough and no error", s)
	}
}

func TestSetupCheckPathError(t *testing.T) {
	m := newSDKManager(t, "")
	m.freeBytes = func(string) (int64, error) { return 0, errors.New("no such volume") }
	if err := os.RemoveAll(m.root); err != nil {
		t.Fatal(err)
	}
	s := getSetup(t, m).Storage
	if s.Error != "no such volume" || s.Enough || s.FreeBytes != 0 || s.Exists {
		t.Errorf("storage = %+v, want the error, not enough and not existing", s)
	}
	if s.Path != m.root || s.RequiredBytes != recommendedFreeBytes {
		t.Errorf("path and required bytes must still be reported: %+v", s)
	}
}

func TestSetupCheckPrereqSummary(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())
	m.freeBytes = func(string) (int64, error) { return recommendedFreeBytes, nil }
	rec := postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK)
	var out taskList
	decode(t, rec, &out)
	for _, task := range out.Tasks {
		waitForTask(t, m, task.ID, taskDone)
	}
	if ok, _ := sdk.IsInstalled(m.sdkRoot, "emulator"); !ok {
		t.Fatal("emulator not installed by the fake repository")
	}
	p := getSetup(t, m).Prereq
	if !p.Emulator || !p.PlatformTools || !p.Ready {
		t.Errorf("prereq = %+v, want all true after install", p)
	}
}

func TestSetupCheckRejectsPost(t *testing.T) {
	m := newSDKManager(t, "")
	wantStatus(t, call(t, m, http.MethodPost, "/api/setup/check", "{}", nil), http.StatusMethodNotAllowed)
}

// TestSetupCheckJSONShape pins the key names the UI reads (api-contract.md).
func TestSetupCheckJSONShape(t *testing.T) {
	m := newSDKManager(t, "")
	m.freeBytes = func(string) (int64, error) { return 1 << 30, nil }
	rec := call(t, m, http.MethodGet, "/api/setup/check", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]map[string]any
	decode(t, rec, &raw)
	for section, keys := range map[string][]string{
		"host":    {"arch", "osVersion"},
		"storage": {"path", "sdkPath", "avdPath", "requiredBytes", "freeBytes", "enough", "exists"},
		"prereq":  {"emulator", "platformTools", "ready"},
	} {
		for _, k := range keys {
			if _, ok := raw[section][k]; !ok {
				t.Errorf("%s.%s is missing from the response", section, k)
			}
		}
	}
	if _, ok := raw["storage"]["error"]; ok {
		t.Error("storage.error must be omitted when there is no error")
	}
}
