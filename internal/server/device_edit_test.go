package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// avdPaths returns the .ini file, the .avd folder and config.ini of an AVD in
// the test server's AVD home. The home is a temp folder from newTestServer.
func avdPaths(t *testing.T, m *Manager, name string) (ini, dir, cfg string) {
	t.Helper()
	home, err := filepath.Abs(m.emu.AVDHome)
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(home, name+".avd")
	return filepath.Join(home, name+".ini"), dir, filepath.Join(dir, "config.ini")
}

// mustRead returns the whole file as text, or fails the test.
func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// editBody is the body of POST /api/device/edit.
func editBody(id, name string, ramMB int) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"ramMB":%d}`, id, name, ramMB)
}

func TestEditRenamesAndSetsRAM(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "old-name")
	iniOld, dirOld, cfgOld := avdPaths(t, m, "old-name")
	iniNew, dirNew, cfgNew := avdPaths(t, m, "new-name")
	iniBefore := mustRead(t, iniOld)
	cfgBefore := mustRead(t, cfgOld)
	if !strings.Contains(iniBefore, "path="+dirOld+"\n") {
		t.Fatalf("ini does not point at the old folder: %q", iniBefore)
	}
	if !strings.Contains(cfgBefore, "hw.ramSize=2048\n") {
		t.Fatalf("config does not hold ramSize 2048: %q", cfgBefore)
	}

	rec := call(t, m, http.MethodPost, "/api/device/edit", editBody(d.ID, "new-name", 3072), nil)
	wantStatus(t, rec, http.StatusOK)
	var got Device
	decode(t, rec, &got)
	if got.ID != d.ID || got.Name != "new-name" || got.RAMMB != 3072 || got.State != DeviceStopped || got.Serial != d.Serial {
		t.Errorf("answer %+v; want id %s, name new-name, ramMB 3072, serial %s", got, d.ID, d.Serial)
	}

	if fileExists(iniOld) || fileExists(dirOld) {
		t.Error("old AVD files are still on disk")
	}
	if !fileExists(iniNew) || !fileExists(dirNew) {
		t.Error("new AVD files are missing")
	}
	wantIni := strings.Replace(iniBefore, "path="+dirOld+"\n", "path="+dirNew+"\n", 1)
	if gotIni := mustRead(t, iniNew); gotIni != wantIni {
		t.Errorf("ini after rename:\n%q\nwant:\n%q", gotIni, wantIni)
	}
	// Only the RAM line changes in the config.
	wantCfg := strings.Replace(cfgBefore, "hw.ramSize=2048\n", "hw.ramSize=3072\n", 1)
	if gotCfg := mustRead(t, cfgNew); gotCfg != wantCfg {
		t.Errorf("config after edit:\n%q\nwant:\n%q", gotCfg, wantCfg)
	}

	stored, ok := deviceByID(m, d.ID)
	if !ok || stored.Name != "new-name" || stored.RAMMB != 3072 || stored.Serial != d.Serial {
		t.Errorf("stored device %+v (present %v); want name new-name, ramMB 3072, serial %s", stored, ok, d.Serial)
	}
}

func TestEditCaseOnlyRename(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "casey")
	rec := call(t, m, http.MethodPost, "/api/device/edit", editBody(d.ID, "Casey", 2048), nil)
	wantStatus(t, rec, http.StatusOK)

	home, err := filepath.Abs(m.emu.AVDHome)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	if !names["Casey.ini"] || !names["Casey.avd"] {
		t.Errorf("AVD home entries %v; want Casey.ini and Casey.avd", names)
	}
}

func TestEditRefusesRunningDevice(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "busy")
	ini, _, cfg := avdPaths(t, m, "busy")
	iniBefore := mustRead(t, ini)
	cfgBefore := mustRead(t, cfg)
	// The state alone is enough for the check. No emulator is started.
	if _, err := m.update(d.ID, func(x *Device) { x.State = DeviceRunning }); err != nil {
		t.Fatal(err)
	}

	rec := call(t, m, http.MethodPost, "/api/device/edit", editBody(d.ID, "renamed", 3072), nil)
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "stop the device before changing its name or memory") {
		t.Errorf("body %s", rec.Body.String())
	}
	renamedIni, renamedDir, _ := avdPaths(t, m, "renamed")
	if fileExists(renamedIni) || fileExists(renamedDir) {
		t.Error("a renamed AVD appeared")
	}
	if mustRead(t, ini) != iniBefore || mustRead(t, cfg) != cfgBefore {
		t.Error("AVD files changed")
	}
	stored, ok := deviceByID(m, d.ID)
	if !ok || stored.Name != "busy" || stored.RAMMB != 2048 {
		t.Errorf("stored device %+v (present %v); want name busy, ramMB 2048", stored, ok)
	}
}

func TestEditRefusesNameInUse(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "alpha")
	b := createViaAPI(t, m, "beta")
	for _, name := range []string{"alpha", "Alpha"} {
		rec := call(t, m, http.MethodPost, "/api/device/edit", editBody(b.ID, name, 2048), nil)
		wantStatus(t, rec, http.StatusConflict)
	}
	stored, ok := deviceByID(m, b.ID)
	if !ok || stored.Name != "beta" {
		t.Errorf("stored device %+v (present %v); want name beta", stored, ok)
	}
	ini, _, _ := avdPaths(t, m, "beta")
	if !fileExists(ini) {
		t.Error("beta's ini was moved")
	}
}

func TestEditRefusesNameTakenOnDisk(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "mine")
	ini, dir, cfg := avdPaths(t, m, "mine")
	iniBefore := mustRead(t, ini)
	cfgBefore := mustRead(t, cfg)
	// An AVD that no device record knows about.
	stray, _, _ := avdPaths(t, m, "stray")
	writeTestFile(t, stray, "path=/nowhere\n")

	rec := call(t, m, http.MethodPost, "/api/device/edit", editBody(d.ID, "stray", 2048), nil)
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "already exists on disk") {
		t.Errorf("body %s", rec.Body.String())
	}
	if got := mustRead(t, stray); got != "path=/nowhere\n" {
		t.Errorf("stray ini changed to %q", got)
	}
	if !fileExists(dir) || mustRead(t, ini) != iniBefore || mustRead(t, cfg) != cfgBefore {
		t.Error("mine's AVD files changed")
	}
	stored, ok := deviceByID(m, d.ID)
	if !ok || stored.Name != "mine" {
		t.Errorf("stored device %+v (present %v); want name mine", stored, ok)
	}
}

func TestEditRejectsBadInput(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		status int
		want   string // substring of the error message
	}{
		{"RAM below minimum", editBody("@ID@", "ok", 511), http.StatusBadRequest, "ramMB must be between 512 and 8192"},
		{"RAM above host half", editBody("@ID@", "ok", 8193), http.StatusBadRequest, "ramMB must be between 512 and 8192"},
		{"RAM missing", `{"id":"@ID@","name":"ok"}`, http.StatusBadRequest, "ramMB must be between"},
		{"bad name", editBody("@ID@", "my device", 2048), http.StatusBadRequest, "name must be"},
		{"bad JSON", `{"id":`, http.StatusBadRequest, "invalid JSON"},
		{"missing id", `{"name":"ok","ramMB":2048}`, http.StatusBadRequest, "id is required"},
		{"unknown id", `{"id":"d-000000","name":"ok","ramMB":2048}`, http.StatusNotFound, "no device with id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestServer(t)
			d := createViaAPI(t, m, "fixed")
			body := strings.ReplaceAll(tc.body, "@ID@", d.ID)
			ini, _, cfg := avdPaths(t, m, "fixed")
			iniBefore := mustRead(t, ini)
			cfgBefore := mustRead(t, cfg)

			rec := call(t, m, http.MethodPost, "/api/device/edit", body, nil)
			wantStatus(t, rec, tc.status)
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("body %s does not mention %q", rec.Body.String(), tc.want)
			}
			stored, ok := deviceByID(m, d.ID)
			if !ok || stored.Name != "fixed" || stored.RAMMB != 2048 {
				t.Errorf("stored device %+v (present %v); want name fixed, ramMB 2048", stored, ok)
			}
			if mustRead(t, ini) != iniBefore || mustRead(t, cfg) != cfgBefore {
				t.Error("AVD files changed")
			}
		})
	}
}
