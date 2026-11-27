package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cloneStatus returns the HTTP status an error from cloneDevice answers with.
func cloneStatus(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return http.StatusInternalServerError
}

// stoppedDevice creates a device through the API and returns it. It is stopped.
func stoppedDevice(t *testing.T, m *Manager, name string) Device {
	t.Helper()
	return createViaAPI(t, m, name)
}

func TestCloneCopiesStoppedDevice(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "template")
	if _, err := m.update(src.ID, func(d *Device) {
		d.Args = []string{"-gpu", "guest"}
		d.Notes = "operator notes"
		d.Tags = []string{"template"}
	}); err != nil {
		t.Fatal(err)
	}
	srcIni, err := os.ReadFile(filepath.Join(m.emu.AVDHome, "template.ini"))
	if err != nil {
		t.Fatal(err)
	}

	got, err := m.cloneDevice(src.ID, "copy-1")
	if err != nil {
		t.Fatalf("cloneDevice: %v", err)
	}
	if got.ID == src.ID || got.ID == "" {
		t.Errorf("clone id %q, source id %q: want a new id", got.ID, src.ID)
	}
	if got.Name != "copy-1" || got.Image != src.Image || got.Profile != src.Profile ||
		got.RAMMB != src.RAMMB || got.DiskGB != src.DiskGB {
		t.Errorf("clone fields %+v do not match source %+v", got, src)
	}
	if got.Serial == "" || got.Serial == src.Serial {
		t.Errorf("clone serial %q, source serial %q: want a new serial", got.Serial, src.Serial)
	}
	if !got.FreshID {
		t.Error("clone FreshID is false, want true")
	}
	if got.State != DeviceStopped || got.PID != 0 || got.Port != 0 {
		t.Errorf("clone state %s pid %d port %d, want stopped with no process", got.State, got.PID, got.Port)
	}
	if len(got.Args) != 2 || got.Args[0] != "-gpu" || got.Args[1] != "guest" {
		t.Errorf("clone args %v, want [-gpu guest]", got.Args)
	}
	if got.Notes != "" || len(got.Tags) != 0 {
		t.Errorf("clone copied notes %q or tags %v, want none", got.Notes, got.Tags)
	}
	if got.CreatedAt.IsZero() || got.CreatedAt.Location().String() != "UTC" {
		t.Errorf("clone createdAt %v, want a UTC time", got.CreatedAt)
	}

	if !fileExists(filepath.Join(m.emu.AVDHome, "copy-1.ini")) || !fileExists(filepath.Join(m.emu.AVDHome, "copy-1.avd")) {
		t.Error("AVD files for copy-1 were not written")
	}
	after, err := os.ReadFile(filepath.Join(m.emu.AVDHome, "template.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(srcIni) {
		t.Error("source template.ini changed during clone")
	}
	if !fileExists(filepath.Join(m.emu.AVDHome, "template.avd", "config.ini")) {
		t.Error("source AVD folder lost its config.ini")
	}
	if cur, ok := deviceByID(m, src.ID); !ok || cur.Name != "template" || cur.Notes != "operator notes" {
		t.Errorf("source device changed: %+v", cur)
	}
}

func TestCloneAppearsInList(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "listed-src")
	got, err := m.cloneDevice(src.ID, "listed-copy")
	if err != nil {
		t.Fatalf("cloneDevice: %v", err)
	}
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var list struct {
		Devices []Device `json:"devices"`
	}
	decode(t, rec, &list)
	found := false
	for _, d := range list.Devices {
		if d.ID == got.ID {
			found = true
			if d.Name != "listed-copy" || d.Serial != got.Serial {
				t.Errorf("listed clone %+v, want name listed-copy and serial %s", d, got.Serial)
			}
		}
	}
	if !found {
		t.Errorf("clone %s not in GET /api/devices: %+v", got.ID, list.Devices)
	}
}

func TestCloneRefusesRunningSource(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "busy-src")
	if _, err := m.update(src.ID, func(d *Device) { d.State = DeviceRunning }); err != nil {
		t.Fatal(err)
	}
	_, err := m.cloneDevice(src.ID, "busy-copy")
	if cloneStatus(err) != http.StatusConflict {
		t.Fatalf("cloning a running device: %v, want 409", err)
	}
	if !strings.Contains(err.Error(), "stop it before cloning it") {
		t.Errorf("message %q does not tell the operator to stop it", err)
	}
	if avdOnDisk(m.emu, "busy-copy") {
		t.Error("a refused clone left AVD files behind")
	}
}

func TestCloneUnknownSourceIs404(t *testing.T) {
	m, _ := newTestServer(t)
	_, err := m.cloneDevice("d-nosuch", "whatever")
	if cloneStatus(err) != http.StatusNotFound || !strings.Contains(err.Error(), `no device with id "d-nosuch"`) {
		t.Fatalf("unknown source: %v, want 404 no device with id", err)
	}
}

func TestCloneTakenNameIs400(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "taken-src")
	stoppedDevice(t, m, "taken-other")
	_, err := m.cloneDevice(src.ID, "TAKEN-OTHER")
	if cloneStatus(err) != http.StatusBadRequest {
		t.Fatalf("taken name (case-insensitive): %v, want 400", err)
	}
}

func TestCloneNameOnDiskIs409(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "disk-src")
	writeTestFile(t, filepath.Join(m.emu.AVDHome, "orphan.ini"), "path=x\n")
	_, err := m.cloneDevice(src.ID, "orphan")
	if cloneStatus(err) != http.StatusConflict {
		t.Fatalf("AVD already on disk: %v, want 409", err)
	}
}

func TestCloneBadNameIs400(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "bad-src")
	for _, name := range []string{"", "has space", "dots.are.bad", strings.Repeat("x", 41)} {
		if _, err := m.cloneDevice(src.ID, name); cloneStatus(err) != http.StatusBadRequest {
			t.Errorf("name %q: %v, want 400", name, err)
		}
	}
}

func TestCloneRefusesWithoutFreeDisk(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "full-src")
	m.freeBytes = func(string) (int64, error) { return 1 << 30, nil }
	_, err := m.cloneDevice(src.ID, "full-copy")
	if cloneStatus(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "not enough free disk space to clone") {
		t.Fatalf("low disk: %v, want 400 not enough free disk space to clone", err)
	}
	if avdOnDisk(m.emu, "full-copy") {
		t.Error("a refused clone left AVD files behind")
	}
}

func TestCloneKeepsSourceSerialWhenNotRandom(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "keep-src")
	got, err := m.cloneDeviceSerial(src.ID, "keep-copy", false)
	if err != nil {
		t.Fatalf("cloneDeviceSerial: %v", err)
	}
	if got.Serial != src.Serial {
		t.Errorf("clone serial %q, want the source's serial %q", got.Serial, src.Serial)
	}
	if got.State != DeviceStopped || got.PID != 0 {
		t.Errorf("clone state %s pid %d, want stopped with no process", got.State, got.PID)
	}
	if cur, ok := deviceByID(m, src.ID); !ok || cur.Serial != src.Serial {
		t.Errorf("source serial changed: %+v", cur)
	}
}

func TestCloneRandomSerialIsNew(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "rand-src")
	byDefault, err := m.cloneDevice(src.ID, "rand-default")
	if err != nil {
		t.Fatalf("cloneDevice: %v", err)
	}
	explicit, err := m.cloneDeviceSerial(src.ID, "rand-true", true)
	if err != nil {
		t.Fatalf("cloneDeviceSerial true: %v", err)
	}
	for _, got := range []Device{byDefault, explicit} {
		if got.Serial == "" || got.Serial == src.Serial {
			t.Errorf("clone %s serial %q, want a new serial different from %q", got.Name, got.Serial, src.Serial)
		}
	}
	if byDefault.Serial == explicit.Serial {
		t.Errorf("two random clones share serial %q", byDefault.Serial)
	}
}

func TestCloneKeptSerialFromSourceWithoutSerial(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "nosn-src")
	if _, err := m.update(src.ID, func(d *Device) { d.Serial = "" }); err != nil {
		t.Fatal(err)
	}
	got, err := m.cloneDeviceSerial(src.ID, "nosn-copy", false)
	if err != nil {
		t.Fatalf("cloneDeviceSerial: %v", err)
	}
	if got.Serial == "" {
		t.Error("clone of a serial-less source has no serial, want a fresh one")
	}
}
